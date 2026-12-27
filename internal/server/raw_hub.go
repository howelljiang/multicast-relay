package server

import (
	"bytes"
	"fmt"
	"log"
	"sync"
	"time"

	"multicast-relay/internal/multicast"
)

const (
	rawHubLingerDuration = 5 * time.Second
	rawHubMaxGOPBytes    = 16 * 1024 * 1024 // 16MB cap (~3s of 40Mbps 4K HEVC so a full 4K GOP never truncates)
	rawHubSubChanSize    = 128
)

// rawTSHub shares a single multicast reader per channel across concurrent HTTP clients
// (e.g. Jellyfin ffprobe -> ffmpeg, VLC, local VAAPI transcoder) and maintains a
// keyframe-aligned GOP buffer so newly connected clients receive [PAT + PMT + latest IDR]
// immediately for instant channel startup.
type rawTSHub struct {
	mu      sync.Mutex
	streams map[string]*rawHubStream
}

type rawHubStream struct {
	hub        *rawTSHub
	key        string
	proto      string
	host       string
	port       int
	iface      string
	bufSize    int

	mu         sync.Mutex
	reader     *multicast.Reader
	subs       map[*rawHubSub]struct{}
	gopBuf     []byte
	pat             []byte
	pmts            map[uint16][]byte
	videoPID        uint16
	videoStreamType byte
	lastZeroAt      time.Time
	evicted    bool
	stopped    bool
	stopCh     chan struct{}
}

type rawHubSub struct {
	ch     chan []byte
	closed bool
}

func newRawTSHub() *rawTSHub {
	return &rawTSHub{
		streams: make(map[string]*rawHubStream),
	}
}

func (h *rawTSHub) Subscribe(proto, host string, port int, iface string, bufSize int) (*rawHubStream, *rawHubSub, []byte, error) {
	key := fmt.Sprintf("%s:%s:%d", proto, host, port)
	h.mu.Lock()
	st, ok := h.streams[key]
	if ok {
		st.mu.Lock()
		if st.stopped {
			ok = false
		}
		st.mu.Unlock()
	}
	if !ok {
		// Evict any lingering idle multicast groups on OTHER channels immediately so
		// switching channels does not collide with ISP OLT concurrent IGMP limits.
		var toEvict []*rawHubStream
		for k, other := range h.streams {
			if k == key {
				continue
			}
			other.mu.Lock()
			if !other.stopped && len(other.subs) == 0 {
				other.evicted = true
				if other.reader != nil {
					_ = other.reader.Close()
				}
				toEvict = append(toEvict, other)
			}
			other.mu.Unlock()
		}
		if len(toEvict) > 0 {
			h.mu.Unlock()
			for _, other := range toEvict {
				select {
				case <-other.stopCh:
				case <-time.After(300 * time.Millisecond):
				}
			}
			h.mu.Lock()
		}

		st = &rawHubStream{
			hub:     h,
			key:     key,
			proto:   proto,
			host:    host,
			port:    port,
			iface:   iface,
			bufSize: bufSize,
			subs:    make(map[*rawHubSub]struct{}),
			pmts:    make(map[uint16][]byte),
			stopCh:  make(chan struct{}),
		}
		reader, err := multicast.NewReader(host, port, iface, bufSize)
		if err != nil {
			h.mu.Unlock()
			return nil, nil, nil, err
		}
		st.reader = reader
		h.streams[key] = st
		go st.run(reader)
	}
	h.mu.Unlock()

	sub := &rawHubSub{ch: make(chan []byte, rawHubSubChanSize)}
	st.mu.Lock()
	if st.stopped {
		st.mu.Unlock()
		return h.Subscribe(proto, host, port, iface, bufSize)
	}
	st.subs[sub] = struct{}{}
	st.lastZeroAt = time.Time{}
	burst := st.buildInitialBurstLocked()
	st.mu.Unlock()
	return st, sub, burst, nil
}

func (st *rawHubStream) Unsubscribe(sub *rawHubSub) {
	st.mu.Lock()
	if _, ok := st.subs[sub]; ok {
		delete(st.subs, sub)
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
	}
	if len(st.subs) == 0 {
		st.lastZeroAt = time.Now()
	}
	st.mu.Unlock()
}

func (st *rawHubStream) buildInitialBurstLocked() []byte {
	if len(st.pat) == 0 || len(st.gopBuf) == 0 {
		return nil
	}
	psiSize := len(st.pat) + len(st.pmts)*188
	out := make([]byte, 0, psiSize+len(st.gopBuf))
	out = append(out, st.pat...)
	for _, pmt := range st.pmts {
		out = append(out, pmt...)
	}
	out = append(out, st.gopBuf...)
	return out
}

func (st *rawHubStream) run(reader *multicast.Reader) {
	defer func() {
		reader.Close()
		st.hub.mu.Lock()
		if st.hub.streams[st.key] == st {
			delete(st.hub.streams, st.key)
		}
		st.hub.mu.Unlock()

		st.mu.Lock()
		st.stopped = true
		for sub := range st.subs {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
		st.subs = nil
		st.mu.Unlock()
		close(st.stopCh)
		log.Printf("raw hub stopped (idle): %s", st.key)
	}()

	var tsBuf []byte
	cleaner := newRawTSCleaner(st.proto, st.key)
	sentInitialPSI := false

	for {
		// Check idle linger expiration or immediate eviction when no subscribers remain.
		st.mu.Lock()
		idleExpired := st.evicted || (len(st.subs) == 0 && !st.lastZeroAt.IsZero() && time.Since(st.lastZeroAt) >= rawHubLingerDuration)
		st.mu.Unlock()
		if idleExpired {
			return
		}

		data, err := reader.ReadPacketTimeout(2 * time.Second)
		if err != nil {
			st.mu.Lock()
			evicted := st.evicted
			hasSubs := len(st.subs) > 0
			idleExpired = evicted || (!hasSubs && !st.lastZeroAt.IsZero() && time.Since(st.lastZeroAt) >= rawHubLingerDuration)
			st.mu.Unlock()
			if idleExpired {
				return
			}
			if err == multicast.ErrReadTimeout {
				if hasSubs {
					log.Printf("raw hub %s: read timeout, reconnecting multicast socket", st.key)
					if newReader, rerr := multicast.NewReader(st.host, st.port, st.iface, st.bufSize); rerr == nil {
						reader.Close()
						reader = newReader
						st.mu.Lock()
						st.reader = newReader
						st.mu.Unlock()
					}
				}
				continue
			}
			log.Printf("raw hub %s: read error: %v", st.key, err)
			return
		}

		cleaned := cleaner.feed(data)
		if len(cleaned) == 0 {
			continue
		}
		tsBuf = append(tsBuf, cleaned...)
		packets, rest := splitTSPackets(tsBuf, cleaner)
		tsBuf = rest
		packets = cleaner.cleanPackets(packets)
		if len(packets) == 0 {
			continue
		}

		// Ensure PAT+PMT are injected immediately on cold start once cached.
		if !sentInitialPSI && len(cleaner.pat) > 0 && len(cleaner.pmts) > 0 {
			psi := cleaner.psiPackets()
			packets = append(psi, packets...)
			sentInitialPSI = true
		}

		st.ingestAndBroadcast(packets, cleaner)
	}
}

func (st *rawHubStream) ingestAndBroadcast(packets []byte, cleaner *rawTSCleaner) {
	st.mu.Lock()
	if len(cleaner.pat) > 0 {
		st.pat = clonePacket(cleaner.pat)
	}
	for pid, pmt := range cleaner.pmts {
		st.pmts[pid] = clonePacket(pmt)
		if st.videoPID == 0 {
			if vpid, vtype := extractVideoPIDFromPMT(pmt); vpid != 0 {
				st.videoPID = vpid
				st.videoStreamType = vtype
			}
		}
	}

	// Scan packets for keyframe start so gopBuf always starts right at the newest IDR/RAI.
	for i := 0; i+188 <= len(packets); i += 188 {
		pkt := packets[i : i+188]
		if isVideoKeyframePacket(pkt, st.videoPID, st.videoStreamType) {
			st.gopBuf = st.gopBuf[:0]
		}
		if len(st.gopBuf)+188 <= rawHubMaxGOPBytes {
			st.gopBuf = append(st.gopBuf, pkt...)
		} else {
			// Cap ring buffer size if GOP is unusually long.
			st.gopBuf = append(st.gopBuf[:0], pkt...)
		}
	}

	for sub := range st.subs {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- packets:
		default:
			// Slow subscriber: drop oldest chunk to keep latency low.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- packets:
			default:
			}
		}
	}
	st.mu.Unlock()
}

// extractVideoPIDFromPMT parses a single-packet MPEG-TS PMT section to find the video elementary PID and stream type.
func extractVideoPIDFromPMT(packet []byte) (uint16, byte) {
	payload := tsPayload(packet)
	if len(payload) == 0 {
		return 0, 0
	}
	if packet[1]&0x40 != 0 {
		ptr := int(payload[0])
		if len(payload) <= ptr+1 {
			return 0, 0
		}
		payload = payload[ptr+1:]
	}
	if len(payload) < 12 || payload[0] != 0x02 {
		return 0, 0
	}
	sectionLen := int(payload[1]&0x0f)<<8 | int(payload[2])
	end := 3 + sectionLen - 4
	if end > len(payload) || end < 12 {
		return 0, 0
	}
	progInfoLen := int(payload[10]&0x0f)<<8 | int(payload[11])
	pos := 12 + progInfoLen
	for pos+5 <= end {
		streamType := payload[pos]
		elemPID := uint16(payload[pos+1]&0x1f)<<8 | uint16(payload[pos+2])
		esInfoLen := int(payload[pos+3]&0x0f)<<8 | int(payload[pos+4])
		// MPEG-2 (0x02), H.264 (0x1b), HEVC (0x24), AVS/AVS+ (0x42), AVS2 (0xd2)
		if streamType == 0x02 || streamType == 0x1b || streamType == 0x24 || streamType == 0x42 || streamType == 0xd2 {
			return elemPID, streamType
		}
		pos += 5 + esInfoLen
	}
	return 0, 0
}

// isVideoKeyframePacket detects MPEG-TS packets that start a random-access video keyframe
// (either via TS adaptation field random_access_indicator or codec-specific SPS/VPS/IDR start codes).
func isVideoKeyframePacket(packet []byte, videoPID uint16, streamType byte) bool {
	if len(packet) < 188 || packet[0] != 0x47 {
		return false
	}
	pid := tsPID(packet)
	if pid == 0 || (videoPID != 0 && pid != videoPID) {
		return false
	}
	// Check TS adaptation field random_access_indicator (bit 6 of flags byte 5).
	afc := (packet[3] >> 4) & 0x03
	if (afc == 2 || afc == 3) && packet[4] >= 1 && (packet[5]&0x40) != 0 {
		return true
	}
	// If payload_unit_start_indicator is set on the video PID, scan for codec-specific keyframe NALs.
	if packet[1]&0x40 == 0 || videoPID == 0 {
		return false
	}
	payload := tsPayload(packet)
	if len(payload) < 16 {
		return false
	}
	return containsKeyframeNAL(payload, streamType)
}

func containsKeyframeNAL(payload []byte, streamType byte) bool {
	for i := 0; i+4 < len(payload); i++ {
		if payload[i] == 0 && payload[i+1] == 0 {
			var nalIdx int
			if payload[i+2] == 1 {
				nalIdx = i + 3
			} else if payload[i+2] == 0 && payload[i+3] == 1 && i+4 < len(payload) {
				nalIdx = i + 4
			} else {
				continue
			}
			b := payload[nalIdx]
			switch streamType {
			case 0x1b: // H.264: SPS (7) or IDR (5)
				h264Type := b & 0x1f
				if h264Type == 5 || h264Type == 7 {
					return true
				}
			case 0x24: // HEVC: VPS (32), SPS (33), IDR (19, 20), CRA (21)
				hevcType := (b >> 1) & 0x3f
				if hevcType == 19 || hevcType == 20 || hevcType == 21 || hevcType == 32 || hevcType == 33 {
					return true
				}
			case 0x02: // MPEG-2: sequence header (0xb3)
				if b == 0xb3 {
					return true
				}
			}
		}
	}
	return false
}

var _ = bytes.Index
