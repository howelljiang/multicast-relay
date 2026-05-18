package stream

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"multicast-relay/internal/config"
	"multicast-relay/internal/demux"
	"multicast-relay/internal/multicast"
	"multicast-relay/internal/remux"
	"multicast-relay/internal/tsutil"

	"github.com/yapingcat/gomedia/go-mpeg2"
)

const streamReadTimeout = 10 * time.Second

// StreamStatus holds runtime statistics for a stream.
type StreamStatus struct {
	Key             string    `json:"key"`
	Proto           string    `json:"proto"`
	Addr            string    `json:"addr"`
	StartTime       time.Time `json:"startTime"`
	BytesRead       uint64    `json:"bytesRead"`
	PacketsRead     uint64    `json:"packetsRead"`
	RTPPackets      uint64    `json:"rtpPackets"`
	RTPInvalid      uint64    `json:"rtpInvalid"`
	TSPackets       uint64    `json:"tsPackets"`
	TSDiscontinuity uint64    `json:"tsDiscontinuity"`
	TSSyncLoss      uint64    `json:"tsSyncLoss"`
	TSInvalid       uint64    `json:"tsInvalid"`
	SubscriberCount int       `json:"subscriberCount"`
}

// Stream represents a single active IPTV stream pipeline.
type Stream struct {
	Key        string
	Proto      string
	Addr       string
	Port       int
	Iface      string
	BufferSize int

	reader    *multicast.Reader
	demuxer   *demux.Demuxer
	fmp4Muxer *remux.FMP4Muxer
	hlsMuxer  *remux.LLHLSRemuxer

	pmtInfo     *demux.PMTInfo
	initSegment []byte

	subscribers map[string]*Subscriber
	subMu       sync.RWMutex

	ctx    context.Context
	cancel context.CancelFunc

	startTime time.Time
	bytesRead uint64
	pktsRead  uint64

	rtpPackets      uint64
	rtpInvalid      uint64
	tsPackets       uint64
	tsDiscontinuity uint64
	tsSyncLoss      uint64
	tsInvalid       uint64
	tsChecker       *tsutil.ContinuityChecker

	running int32
}

// NewStream creates a new stream pipeline (does not start it).
func NewStream(cfg *config.Config, proto, addr string, port int, iface string) (*Stream, error) {
	ctx, cancel := context.WithCancel(context.Background())

	key := config.StreamKey(proto, addr, fmt.Sprintf("%d", port))

	s := &Stream{
		Key:         key,
		Proto:       proto,
		Addr:        addr,
		Port:        port,
		Iface:       iface,
		BufferSize:  cfg.SocketBufferSize,
		demuxer:     demux.NewDemuxer(),
		tsChecker:   tsutil.NewContinuityChecker(),
		subscribers: make(map[string]*Subscriber),
		ctx:         ctx,
		cancel:      cancel,
	}

	s.fmp4Muxer = remux.NewFMP4Muxer(func(data []byte) {
		s.broadcastFragment(data)
	})

	return s, nil
}

// Start begins reading from the multicast group and processing.
func (s *Stream) Start() error {
	reader, err := multicast.NewReader(s.Addr, s.Port, s.Iface, s.BufferSize)
	if err != nil {
		return fmt.Errorf("create reader: %w", err)
	}
	s.reader = reader
	s.startTime = time.Now()

	// Initialize LL-HLS remuxer
	hlsDir := fmt.Sprintf("/tmp/multicast-relay/hls/%s/%s:%d", s.Proto, s.Addr, s.Port)
	hls, err := remux.NewLLHLSRemuxer(hlsDir, s.Key, fmt.Sprintf("/hls/%s/%s:%d", s.Proto, s.Addr, s.Port))
	if err != nil {
		reader.Close()
		return fmt.Errorf("create hls remuxer: %w", err)
	}
	s.hlsMuxer = hls
	hls.Enable()

	atomic.StoreInt32(&s.running, 1)
	go s.runLoop()

	return nil
}

func (s *Stream) runLoop() {
	defer func() {
		atomic.StoreInt32(&s.running, 0)
		s.reader.Close()
		s.demuxer.Close()
		s.fmp4Muxer.Close()
		if s.hlsMuxer != nil {
			s.hlsMuxer.Close()
		}
	}()

	pmtReady := s.demuxer.PMTReady()
	pmtAcquired := false

	for {
		select {
		case <-s.ctx.Done():
			return
		default:
		}

		data, err := s.reader.ReadPacketTimeout(streamReadTimeout)
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
				if err == multicast.ErrReadTimeout {
					log.Printf("stream %s: no packets for %s, reconnecting", s.Key, streamReadTimeout)
					if err := s.reconnectReader(); err != nil {
						log.Printf("stream %s: reconnect failed: %v", s.Key, err)
						time.Sleep(time.Second)
					}
					continue
				}
				log.Printf("stream %s: read error: %v", s.Key, err)
				continue
			}
		}

		if s.Proto == "rtp" && !tsutil.LooksLikeTS(data) {
			atomic.AddUint64(&s.rtpPackets, 1)
			payload, err := tsutil.StripRTP(data)
			if err != nil {
				atomic.AddUint64(&s.rtpInvalid, 1)
				log.Printf("stream %s: rtp error: %v", s.Key, err)
				continue
			}
			data = payload
		}

		atomic.AddUint64(&s.bytesRead, uint64(len(data)))
		atomic.AddUint64(&s.pktsRead, 1)

		stats := s.tsChecker.Check(data)
		atomic.AddUint64(&s.tsPackets, stats.Packets)
		atomic.AddUint64(&s.tsDiscontinuity, stats.Discontinuity)
		atomic.AddUint64(&s.tsSyncLoss, stats.SyncLoss)
		atomic.AddUint64(&s.tsInvalid, stats.Invalid)

		if err := s.demuxer.Feed(data); err != nil {
			log.Printf("stream %s: demux error: %v", s.Key, err)
			continue
		}

		// Wait for PMT once
		if !pmtAcquired {
			select {
			case <-pmtReady:
				s.pmtInfo = s.demuxer.PMT()
				pmtAcquired = true
				s.buildInitSegment()
			default:
			}
		}

		// Drain video PES
		s.drainVideo()
		// Drain audio PES
		s.drainAudio()

		if s.hlsMuxer != nil {
			s.hlsMuxer.WriteTSPacket(data)
		}
	}
}

func (s *Stream) reconnectReader() error {
	reader, err := multicast.NewReader(s.Addr, s.Port, s.Iface, s.BufferSize)
	if err != nil {
		return err
	}
	oldReader := s.reader
	s.reader = reader
	if oldReader != nil {
		oldReader.Close()
	}
	return nil
}

func (s *Stream) drainVideo() {
	for {
		select {
		case pkt := <-s.demuxer.VideoPES():
			codec := cidToCodecStr(pkt.CID)
			if err := s.fmp4Muxer.WriteVideo(pkt.PTS, pkt.DTS, pkt.Data, pkt.KeyFrame, codec); err != nil {
				log.Printf("stream %s: write video error: %v", s.Key, err)
			}
		default:
			return
		}
	}
}

func (s *Stream) drainAudio() {
	for {
		select {
		case pkt := <-s.demuxer.AudioPES():
			codec := cidToCodecStr(pkt.CID)
			if err := s.fmp4Muxer.WriteAudio(pkt.PTS, pkt.Data, codec); err != nil {
				log.Printf("stream %s: write audio error: %v", s.Key, err)
			}
		default:
			return
		}
	}
}

func (s *Stream) buildInitSegment() {
	if s.pmtInfo == nil {
		return
	}

	if err := s.fmp4Muxer.Initialize(s.pmtInfo.VideoCodec, s.pmtInfo.AudioCodec); err != nil {
		log.Printf("stream %s: muxer init error: %v", s.Key, err)
		return
	}

	// Init segment is generated on first keyframe flush (deferred until
	// SPS/PPS are collected from sample data). Wait for it in background.
	go func() {
		<-s.fmp4Muxer.InitReady()
		s.initSegment = s.fmp4Muxer.InitSegment()
	}()
}

func (s *Stream) writeHLSInit() bool {
	if s.hlsMuxer == nil || len(s.initSegment) == 0 {
		return false
	}
	initPath := s.hlsMuxer.Dir() + "/init.mp4"
	return os.WriteFile(initPath, s.initSegment, 0644) == nil
}

func (s *Stream) broadcastFragment(data []byte) {
	// Also feed to HLS remuxer
	if false && s.hlsMuxer != nil {
		duration := 500 * time.Millisecond // approximate GOP duration
		s.hlsMuxer.WriteFragment(data, duration)
	}

	s.subMu.RLock()
	defer s.subMu.RUnlock()

	for _, sub := range s.subscribers {
		sub.Send(data)
	}
}

// Subscribe adds a client subscriber.
func (s *Stream) Subscribe(id string) *Subscriber {
	sub := NewSubscriber(id)
	s.subMu.Lock()
	s.subscribers[id] = sub
	s.subMu.Unlock()
	return sub
}

// Unsubscribe removes a client subscriber.
func (s *Stream) Unsubscribe(id string) bool {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if sub, ok := s.subscribers[id]; ok {
		sub.Close()
		delete(s.subscribers, id)
		return true
	}
	return false
}

// SubscriberCount returns the current subscriber count.
func (s *Stream) SubscriberCount() int {
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	return len(s.subscribers)
}

// InitSegment returns the cached init segment.
func (s *Stream) InitSegment() []byte {
	if s.initSegment != nil {
		return s.initSegment
	}
	return s.fmp4Muxer.InitSegment()
}

// PMTInfo returns the PMT info for this stream.
func (s *Stream) PMTInfo() *demux.PMTInfo {
	return s.pmtInfo
}

// HLSMuxer returns the LL-HLS remuxer.
func (s *Stream) HLSMuxer() *remux.LLHLSRemuxer {
	return s.hlsMuxer
}

// FMP4Muxer returns the fMP4 muxer (for access to InitReady, etc.).
func (s *Stream) FMP4Muxer() *remux.FMP4Muxer {
	return s.fmp4Muxer
}

// Status returns runtime statistics.
func (s *Stream) Status() StreamStatus {
	s.subMu.RLock()
	subCount := len(s.subscribers)
	s.subMu.RUnlock()

	return StreamStatus{
		Key:             s.Key,
		Proto:           s.Proto,
		Addr:            fmt.Sprintf("%s:%d", s.Addr, s.Port),
		StartTime:       s.startTime,
		BytesRead:       atomic.LoadUint64(&s.bytesRead),
		PacketsRead:     atomic.LoadUint64(&s.pktsRead),
		RTPPackets:      atomic.LoadUint64(&s.rtpPackets),
		RTPInvalid:      atomic.LoadUint64(&s.rtpInvalid),
		TSPackets:       atomic.LoadUint64(&s.tsPackets),
		TSDiscontinuity: atomic.LoadUint64(&s.tsDiscontinuity),
		TSSyncLoss:      atomic.LoadUint64(&s.tsSyncLoss),
		TSInvalid:       atomic.LoadUint64(&s.tsInvalid),
		SubscriberCount: subCount,
	}
}

// Stop shuts down the stream pipeline.
func (s *Stream) Stop() {
	s.cancel()
}

// IsRunning returns true if the stream pipeline is active.
func (s *Stream) IsRunning() bool {
	return atomic.LoadInt32(&s.running) == 1
}

func cidToCodecStr(cid mpeg2.TS_STREAM_TYPE) string {
	switch cid {
	case mpeg2.TS_STREAM_H264:
		return "h264"
	case mpeg2.TS_STREAM_H265:
		return "hevc"
	case mpeg2.TS_STREAM_AAC:
		return "aac"
	case mpeg2.TS_STREAM_AUDIO_MPEG1, mpeg2.TS_STREAM_AUDIO_MPEG2:
		return "mp2"
	default:
		return "unknown"
	}
}
