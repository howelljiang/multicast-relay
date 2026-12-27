package transcode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"multicast-relay/internal/config"
)

const (
	defaultHLSRoot           = "/tmp/multicast-relay/hls"
	defaultHLSIdleTimeout    = 40 * time.Second
	defaultPipeIdleTimeout   = 5 * time.Second
	defaultPipeMaxGOPBytes   = 3 * 1024 * 1024
	defaultJobStartTimeout   = 20 * time.Second
	defaultHLSSegmentTime    = 2
	defaultHLSListSize       = 5
)

// Capabilities describes detected local native FFmpeg and GPU hardware acceleration support.
type Capabilities struct {
	Available         bool   `json:"available"`
	FFmpegPath        string `json:"ffmpegPath"`
	FFprobePath       string `json:"ffprobePath,omitempty"`
	Version           string `json:"version,omitempty"`
	HWAccelDevice     string `json:"hwaccelDevice,omitempty"`
	DRMDevicePresent  bool   `json:"drmDevicePresent"`
	VAAPIAvailable    bool   `json:"vaapiAvailable"`
	QSVAvailable      bool   `json:"qsvAvailable"`
	SoftwareH264      bool   `json:"softwareH264"`
	RecommendedMode   string `json:"recommendedMode"`
	MaxConcurrentJobs int    `json:"maxConcurrentJobs"`
}

// JobStatus represents a running local native FFmpeg transcode/remux/HLS job.
type JobStatus struct {
	ID        string    `json:"id"`
	Mode      string    `json:"mode"`
	Profile   string    `json:"profile,omitempty"`
	Source    string    `json:"source"`
	Input     string    `json:"input"`
	PID       int       `json:"pid,omitempty"`
	StartTime time.Time `json:"startTime"`
	Duration  string    `json:"duration"`
	Executor  string    `json:"executor"`
}

type activeJob struct {
	id        string
	mode      string
	profile   string
	source    string
	input     string
	pid       int
	startTime time.Time
	cancel    context.CancelFunc
}

type hlsSession struct {
	id         string
	key        string
	profile    string
	source     string
	input      string
	dir        string
	playlist   string
	startedAt  time.Time
	lastAccess atomic.Int64
	pid        atomic.Int32
	ready      chan struct{}
	done       chan struct{}
	cancel     context.CancelFunc
	startErr   atomic.Value
}

type pipeSub struct {
	ch     chan []byte
	closed bool
}

type sharedPipeSession struct {
	id         string
	key        string
	mode       string
	profile    string
	source     string
	input      string
	startedAt  time.Time
	pid        atomic.Int32
	ready      chan struct{}
	done       chan struct{}
	cancel     context.CancelFunc
	startErr   atomic.Value

	mu          sync.Mutex
	subs        map[*pipeSub]struct{}
	waiters     int
	readyClosed bool
	ring        []byte
	lastZeroAt  time.Time
	stopped     bool
}

// Manager runs native local FFmpeg jobs (hardware VAAPI/QSV or stream copy) without Docker.
type Manager struct {
	cfg     *config.Config
	caps    Capabilities
	hlsRoot string
	sem     chan struct{}

	mu       sync.RWMutex
	jobs     map[string]*activeJob
	pipeJobs map[string]*sharedPipeSession
	hlsJobs  map[string]*hlsSession
	jobSeq   atomic.Uint64
	stopCh   chan struct{}
	stopOnce sync.Once
}

// NewManager creates and probes a native local FFmpeg manager.
func NewManager(cfg *config.Config) *Manager {
	maxJobs := cfg.MaxTranscodeJobs
	if maxJobs <= 0 {
		maxJobs = 4
	}
	m := &Manager{
		cfg:      cfg,
		hlsRoot:  defaultHLSRoot,
		sem:      make(chan struct{}, maxJobs),
		jobs:     make(map[string]*activeJob),
		pipeJobs: make(map[string]*sharedPipeSession),
		hlsJobs:  make(map[string]*hlsSession),
		stopCh:   make(chan struct{}),
	}
	m.caps = detectCapabilities(cfg)
	_ = os.MkdirAll(m.hlsRoot, 0755)
	go m.cleanupLoop()
	log.Printf("native transcoder initialized: ffmpeg=%q mode=%s vaapi=%v qsv=%v drm=%v (%s)",
		m.caps.FFmpegPath, m.caps.RecommendedMode, m.caps.VAAPIAvailable, m.caps.QSVAvailable, m.caps.DRMDevicePresent, m.caps.HWAccelDevice)
	return m
}

func (m *Manager) Capabilities() Capabilities {
	return m.caps
}

func (m *Manager) Available() bool {
	return m.caps.Available
}

func (m *Manager) Jobs() []JobStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now()
	out := make([]JobStatus, 0, len(m.jobs)+len(m.pipeJobs)+len(m.hlsJobs))
	for _, j := range m.jobs {
		out = append(out, JobStatus{
			ID:        j.id,
			Mode:      j.mode,
			Profile:   j.profile,
			Source:    j.source,
			Input:     j.input,
			PID:       j.pid,
			StartTime: j.startTime,
			Duration:  now.Sub(j.startTime).Round(time.Second).String(),
			Executor:  "local-native",
		})
	}
	for _, p := range m.pipeJobs {
		out = append(out, JobStatus{
			ID:        p.id,
			Mode:      p.mode,
			Profile:   p.profile,
			Source:    p.source,
			Input:     p.input,
			PID:       int(p.pid.Load()),
			StartTime: p.startedAt,
			Duration:  now.Sub(p.startedAt).Round(time.Second).String(),
			Executor:  "local-native",
		})
	}
	for _, s := range m.hlsJobs {
		out = append(out, JobStatus{
			ID:        s.id,
			Mode:      "hls",
			Profile:   s.profile,
			Source:    s.source,
			Input:     s.input,
			PID:       int(s.pid.Load()),
			StartTime: s.startedAt,
			Duration:  now.Sub(s.startedAt).Round(time.Second).String(),
			Executor:  "local-native",
		})
	}
	return out
}

func (m *Manager) Shutdown() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.mu.Lock()
	for _, j := range m.jobs {
		j.cancel()
	}
	for _, p := range m.pipeJobs {
		p.cancel()
	}
	for _, s := range m.hlsJobs {
		s.cancel()
	}
	m.mu.Unlock()
}

func (m *Manager) cleanupLoop() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			cutoff := time.Now().Add(-defaultHLSIdleTimeout).UnixNano()
			var stale []*hlsSession
			var stalePipes []*sharedPipeSession
			m.mu.RLock()
			for _, s := range m.hlsJobs {
				if s.lastAccess.Load() < cutoff {
					stale = append(stale, s)
				}
			}
			for _, p := range m.pipeJobs {
				p.mu.Lock()
				if len(p.subs) == 0 && p.waiters == 0 && !p.lastZeroAt.IsZero() && time.Since(p.lastZeroAt) >= defaultPipeIdleTimeout {
					stalePipes = append(stalePipes, p)
				}
				p.mu.Unlock()
			}
			m.mu.RUnlock()
			for _, s := range stale {
				log.Printf("native transcoder: stopping idle HLS session %s (%s)", s.id, s.profile)
				s.cancel()
			}
			for _, p := range stalePipes {
				log.Printf("native transcoder: stopping idle %s session %s (%s)", p.mode, p.id, p.source)
				p.cancel()
			}
		}
	}
}

// ServeRemuxTS streams a shared low-latency remuxed MPEG-TS from inputURL via native FFmpeg.
func (m *Manager) ServeRemuxTS(w http.ResponseWriter, r *http.Request, sourceLabel, inputURL string) {
	if !m.caps.Available {
		http.Error(w, "native ffmpeg unavailable", http.StatusServiceUnavailable)
		return
	}
	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-fflags", "+nobuffer+genpts+discardcorrupt",
		"-flags", "low_delay",
		"-analyzeduration", "600000", "-probesize", "1500000",
		"-i", inputURL,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-c", "copy",
		"-flush_packets", "1",
		"-f", "mpegts", "pipe:1",
	}
	m.serveSharedPipe(w, r, "remux", "copy", sourceLabel, inputURL, args)
}

// ServeTranscodeTS streams a shared low-latency hardware-transcoded (VAAPI/QSV) H.264/AAC MPEG-TS stream.
func (m *Manager) ServeTranscodeTS(w http.ResponseWriter, r *http.Request, sourceLabel, inputURL string, profile config.FFmpegProfile, interlaced bool) {
	if !m.caps.Available {
		http.Error(w, "native ffmpeg unavailable", http.StatusServiceUnavailable)
		return
	}
	inputArgs, outputArgs := m.resolveFFmpegArgs(profile, interlaced)
	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-fflags", "+nobuffer+genpts+discardcorrupt",
		"-flags", "low_delay",
		"-analyzeduration", "600000", "-probesize", "2000000",
	}
	args = append(args, inputArgs...)
	args = append(args, "-i", inputURL, "-map", "0:v:0", "-map", "0:a:0?")
	args = append(args, outputArgs...)
	args = append(args, "-flush_packets", "1", "-f", "mpegts", "pipe:1")
	m.serveSharedPipe(w, r, "transcode", profile.Name, sourceLabel, inputURL, args)
}

func (m *Manager) serveSharedPipe(w http.ResponseWriter, r *http.Request, mode, profileName, sourceLabel, inputURL string, args []string) {
	sess, err := m.getOrStartPipe(mode, profileName, sourceLabel, inputURL, args)
	if err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	attached := false
	defer func() {
		if !attached {
			sess.releaseWaiter()
		}
	}()

	// Wait until FFmpeg produces its first TS packets (instant if already warm).
	select {
	case <-sess.ready:
	case <-sess.done:
		msg := "ffmpeg failed to produce stream"
		if v := sess.startErr.Load(); v != nil {
			msg = v.(string)
		}
		http.Error(w, msg, http.StatusBadGateway)
		return
	case <-time.After(defaultJobStartTimeout):
		http.Error(w, "ffmpeg start timeout", http.StatusGatewayTimeout)
		return
	case <-r.Context().Done():
		return
	}

	sub, burst, ok := sess.attach()
	attached = true
	if !ok {
		http.Error(w, "ffmpeg session ended", http.StatusBadGateway)
		return
	}
	defer sess.unsubscribe(sub)

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	if len(burst) > 0 {
		if _, err := w.Write(burst); err != nil {
			return
		}
	}
	if flusher != nil {
		flusher.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case chunk, ok := <-sub.ch:
			if !ok {
				return
			}
			if len(chunk) == 0 {
				continue
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (m *Manager) getOrStartPipe(mode, profileName, sourceLabel, inputURL string, args []string) (*sharedPipeSession, error) {
	key := mode + "|" + profileName + "|" + sourceLabel
	m.mu.Lock()

	if sess, ok := m.pipeJobs[key]; ok {
		sess.mu.Lock()
		stopped := sess.stopped
		if !stopped {
			sess.waiters++
			sess.lastZeroAt = time.Time{}
		}
		sess.mu.Unlock()
		if !stopped {
			m.mu.Unlock()
			return sess, nil
		}
	}

	// Evict any lingering idle pipes for OTHER channels immediately so their upstream
	// IGMP multicast group is released before the new channel joins (important for ISP
	// OLTs with strict concurrent IGMP group limits).
	var toEvict []*sharedPipeSession
	for k, p := range m.pipeJobs {
		if k == key {
			continue
		}
		p.mu.Lock()
		if !p.stopped && len(p.subs) == 0 && p.waiters == 0 {
			toEvict = append(toEvict, p)
		}
		p.mu.Unlock()
	}
	m.mu.Unlock()

	for _, p := range toEvict {
		log.Printf("native transcoder: evicting idle %s session %s (%s) for new channel %s", p.mode, p.id, p.source, sourceLabel)
		p.cancel()
		select {
		case <-p.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if sess, ok := m.pipeJobs[key]; ok {
		sess.mu.Lock()
		stopped := sess.stopped
		if !stopped {
			sess.waiters++
			sess.lastZeroAt = time.Time{}
		}
		sess.mu.Unlock()
		if !stopped {
			return sess, nil
		}
	}

	select {
	case m.sem <- struct{}{}:
	default:
		return nil, fmt.Errorf("too many concurrent transcode jobs")
	}

	ctx, cancel := context.WithCancel(context.Background())
	sess := &sharedPipeSession{
		id:        fmt.Sprintf("%s-%d", mode, m.jobSeq.Add(1)),
		key:       key,
		mode:      mode,
		profile:   profileName,
		source:    sourceLabel,
		input:     inputURL,
		startedAt: time.Now(),
		ready:     make(chan struct{}),
		done:      make(chan struct{}),
		cancel:    cancel,
		subs:      make(map[*pipeSub]struct{}),
		waiters:   1,
	}
	m.pipeJobs[key] = sess
	go m.runSharedPipe(ctx, sess, args)
	return sess, nil
}

func (s *sharedPipeSession) releaseWaiter() {
	var cancelNow bool
	s.mu.Lock()
	if s.waiters > 0 {
		s.waiters--
	}
	if len(s.subs) == 0 && s.waiters == 0 {
		s.lastZeroAt = time.Now()
		if !s.readyClosed && !s.stopped {
			cancelNow = true
		}
	}
	s.mu.Unlock()
	if cancelNow {
		s.cancel()
	}
}

func (s *sharedPipeSession) attach() (*pipeSub, []byte, bool) {
	sub := &pipeSub{ch: make(chan []byte, 128)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiters > 0 {
		s.waiters--
	}
	if s.stopped {
		return nil, nil, false
	}
	s.subs[sub] = struct{}{}
	s.lastZeroAt = time.Time{}
	var burst []byte
	if len(s.ring) > 0 {
		burst = make([]byte, len(s.ring))
		copy(burst, s.ring)
	}
	return sub, burst, true
}

func (s *sharedPipeSession) unsubscribe(sub *pipeSub) {
	s.mu.Lock()
	if _, ok := s.subs[sub]; ok {
		delete(s.subs, sub)
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
	}
	if len(s.subs) == 0 && s.waiters == 0 {
		s.lastZeroAt = time.Now()
	}
	s.mu.Unlock()
}

func (m *Manager) runSharedPipe(ctx context.Context, sess *sharedPipeSession, args []string) {
	defer func() {
		<-m.sem
		m.mu.Lock()
		if m.pipeJobs[sess.key] == sess {
			delete(m.pipeJobs, sess.key)
		}
		m.mu.Unlock()
		sess.mu.Lock()
		sess.stopped = true
		for sub := range sess.subs {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
		sess.subs = nil
		sess.mu.Unlock()
		close(sess.done)
	}()

	cmd := exec.CommandContext(ctx, m.caps.FFmpegPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		sess.startErr.Store("stdout pipe: " + err.Error())
		return
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderrBuf, limit: 8192}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		sess.startErr.Store("start ffmpeg: " + err.Error())
		return
	}
	sess.pid.Store(int32(cmd.Process.Pid))
	log.Printf("native shared %s started id=%s pid=%d profile=%s source=%s", sess.mode, sess.id, cmd.Process.Pid, sess.profile, sess.source)

	defer func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
		log.Printf("native shared %s exited id=%s source=%s", sess.mode, sess.id, sess.source)
	}()

	readyClosed := false
	buf := make([]byte, 32*1024)
	var pending []byte
	var patPkt []byte
	var pmtPkt []byte
	var pmtPID uint16
	var videoPID uint16

	for {
		n, err := stdout.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			// Align to 188-byte MPEG-TS packet boundary.
			if len(pending) > 0 && pending[0] != 0x47 {
				if idx := bytes.IndexByte(pending, 0x47); idx >= 0 {
					pending = pending[idx:]
				} else {
					pending = pending[:0]
				}
			}
			fullLen := (len(pending) / 188) * 188
			if fullLen > 0 {
				chunk := make([]byte, fullLen)
				copy(chunk, pending[:fullLen])
				if len(pending) > fullLen {
					remaining := len(pending) - fullLen
					copy(pending[:remaining], pending[fullLen:])
					pending = pending[:remaining]
				} else {
					pending = pending[:0]
				}

				sess.mu.Lock()
				// Maintain TS-aligned GOP ring starting at PAT+PMT+Video Keyframe for clean instant joins.
				for i := 0; i+188 <= len(chunk); i += 188 {
					pkt := chunk[i : i+188]
					if pkt[0] != 0x47 {
						continue
					}
					pid := uint16(pkt[1]&0x1f)<<8 | uint16(pkt[2])
					if pid == 0 {
						patPkt = append(patPkt[:0], pkt...)
						if p := extractPMTPIDFromPAT(pkt); p != 0 {
							pmtPID = p
						}
					} else if pmtPID != 0 && pid == pmtPID {
						pmtPkt = append(pmtPkt[:0], pkt...)
						if v := extractVideoPIDFromPMT(pkt); v != 0 {
							videoPID = v
						}
					}
					// Reset ring ONLY on video PID random_access_indicator (never on audio packets!).
					afc := (pkt[3] >> 4) & 0x03
					isVideoKeyframe := videoPID != 0 && pid == videoPID && (afc == 2 || afc == 3) && pkt[4] >= 1 && (pkt[5]&0x40) != 0
					if isVideoKeyframe && len(patPkt) == 188 && len(pmtPkt) == 188 {
						sess.ring = append(sess.ring[:0], patPkt...)
						sess.ring = append(sess.ring, pmtPkt...)
					}
					if len(sess.ring)+188 <= defaultPipeMaxGOPBytes {
						sess.ring = append(sess.ring, pkt...)
					} else if len(patPkt) == 188 && len(pmtPkt) == 188 {
						sess.ring = append(sess.ring[:0], patPkt...)
						sess.ring = append(sess.ring, pmtPkt...)
						sess.ring = append(sess.ring, pkt...)
					}
				}

				for sub := range sess.subs {
					if sub.closed {
						continue
					}
					select {
					case sub.ch <- chunk:
					default:
						select {
						case <-sub.ch:
						default:
						}
						select {
						case sub.ch <- chunk:
						default:
						}
					}
				}
				if !readyClosed && len(sess.ring) > 0 {
					sess.readyClosed = true
					if len(sess.subs) == 0 && sess.waiters == 0 && sess.lastZeroAt.IsZero() {
						sess.lastZeroAt = time.Now()
					}
					close(sess.ready)
					readyClosed = true
				}
				sess.mu.Unlock()
			}
		}
		if err != nil {
			if !readyClosed {
				msg := strings.TrimSpace(stderrBuf.String())
				if msg == "" {
					msg = err.Error()
				}
				sess.startErr.Store(msg)
			}
			return
		}
	}
}

func extractVideoPIDFromPMT(packet []byte) uint16 {
	if len(packet) < 188 || packet[0] != 0x47 {
		return 0
	}
	afc := (packet[3] >> 4) & 0x03
	var payload []byte
	if afc == 1 {
		payload = packet[4:]
	} else if afc == 3 && 5+int(packet[4]) <= 188 {
		payload = packet[5+int(packet[4]):]
	} else {
		return 0
	}
	if packet[1]&0x40 != 0 {
		if len(payload) == 0 || len(payload) <= int(payload[0])+1 {
			return 0
		}
		payload = payload[int(payload[0])+1:]
	}
	if len(payload) < 12 || payload[0] != 0x02 {
		return 0
	}
	secLen := int(payload[1]&0x0f)<<8 | int(payload[2])
	end := 3 + secLen - 4
	if end > len(payload) || end < 12 {
		return 0
	}
	progInfoLen := int(payload[10]&0x0f)<<8 | int(payload[11])
	pos := 12 + progInfoLen
	for pos+5 <= end {
		streamType := payload[pos]
		elemPID := uint16(payload[pos+1]&0x1f)<<8 | uint16(payload[pos+2])
		esInfoLen := int(payload[pos+3]&0x0f)<<8 | int(payload[pos+4])
		if streamType == 0x02 || streamType == 0x1b || streamType == 0x24 || streamType == 0x42 || streamType == 0xd2 {
			return elemPID
		}
		pos += 5 + esInfoLen
	}
	return 0
}

func extractPMTPIDFromPAT(packet []byte) uint16 {
	if len(packet) < 188 || packet[0] != 0x47 {
		return 0
	}
	afc := (packet[3] >> 4) & 0x03
	var payload []byte
	if afc == 1 {
		payload = packet[4:]
	} else if afc == 3 && 5+int(packet[4]) <= 188 {
		payload = packet[5+int(packet[4]):]
	} else {
		return 0
	}
	if packet[1]&0x40 != 0 {
		if len(payload) == 0 || len(payload) <= int(payload[0])+1 {
			return 0
		}
		payload = payload[int(payload[0])+1:]
	}
	if len(payload) < 12 || payload[0] != 0x00 {
		return 0
	}
	secLen := int(payload[1]&0x0f)<<8 | int(payload[2])
	end := 3 + secLen - 4
	if end > len(payload) {
		return 0
	}
	for i := 8; i+4 <= end; i += 4 {
		prog := uint16(payload[i])<<8 | uint16(payload[i+1])
		pid := uint16(payload[i+2]&0x1f)<<8 | uint16(payload[i+3])
		if prog != 0 {
			return pid
		}
	}
	return 0
}

// ServeHLS serves an HLS playlist or segment produced by a shared local native FFmpeg session.
func (m *Manager) ServeHLS(w http.ResponseWriter, r *http.Request, sourceLabel, inputURL, file string, profile config.FFmpegProfile, interlaced bool) {
	if !m.caps.Available {
		http.Error(w, "native ffmpeg unavailable", http.StatusServiceUnavailable)
		return
	}
	if file == "" {
		file = "index.m3u8"
	}
	if strings.Contains(file, "/") || strings.Contains(file, "..") {
		http.Error(w, "invalid hls file", http.StatusBadRequest)
		return
	}

	sess, err := m.getOrStartHLS(sourceLabel, inputURL, profile, interlaced)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	sess.lastAccess.Store(time.Now().UnixNano())

	if file == "index.m3u8" {
		select {
		case <-sess.ready:
		case <-sess.done:
			msg := "hls transcode exited before ready"
			if v := sess.startErr.Load(); v != nil {
				msg = v.(string)
			}
			http.Error(w, msg, http.StatusBadGateway)
			return
		case <-time.After(defaultJobStartTimeout):
			http.Error(w, "hls startup timeout", http.StatusGatewayTimeout)
			return
		case <-r.Context().Done():
			return
		}
		data, err := os.ReadFile(sess.playlist)
		if err != nil {
			http.Error(w, "playlist not ready", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write(data)
		return
	}

	segPath := filepath.Join(sess.dir, file)
	if _, err := os.Stat(segPath); err != nil {
		http.Error(w, "segment not found", http.StatusNotFound)
		return
	}
	switch filepath.Ext(file) {
	case ".ts":
		w.Header().Set("Content-Type", "video/mp2t")
	case ".m4s", ".mp4":
		w.Header().Set("Content-Type", "video/iso.segment")
	case ".m3u8":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeFile(w, r, segPath)
}

func (m *Manager) getOrStartHLS(sourceLabel, inputURL string, profile config.FFmpegProfile, interlaced bool) (*hlsSession, error) {
	key := profile.Name + "|" + sourceLabel
	m.mu.Lock()
	if existing, ok := m.hlsJobs[key]; ok {
		existing.lastAccess.Store(time.Now().UnixNano())
		m.mu.Unlock()
		return existing, nil
	}

	select {
	case m.sem <- struct{}{}:
	default:
		m.mu.Unlock()
		return nil, fmt.Errorf("too many concurrent transcode jobs")
	}

	sum := sha256.Sum256([]byte(key))
	dir := filepath.Join(m.hlsRoot, hex.EncodeToString(sum[:8]))
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		<-m.sem
		m.mu.Unlock()
		return nil, fmt.Errorf("create hls dir: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	sess := &hlsSession{
		id:        fmt.Sprintf("hls-%d", m.jobSeq.Add(1)),
		key:       key,
		profile:   profile.Name,
		source:    sourceLabel,
		input:     inputURL,
		dir:       dir,
		playlist:  filepath.Join(dir, "index.m3u8"),
		startedAt: time.Now(),
		ready:     make(chan struct{}),
		done:      make(chan struct{}),
		cancel:    cancel,
	}
	sess.lastAccess.Store(time.Now().UnixNano())
	m.hlsJobs[key] = sess
	m.mu.Unlock()

	go m.runHLSSession(ctx, sess, profile, interlaced)
	return sess, nil
}

func (m *Manager) runHLSSession(ctx context.Context, sess *hlsSession, profile config.FFmpegProfile, interlaced bool) {
	defer func() {
		<-m.sem
		m.mu.Lock()
		if m.hlsJobs[sess.key] == sess {
			delete(m.hlsJobs, sess.key)
		}
		m.mu.Unlock()
		_ = os.RemoveAll(sess.dir)
		close(sess.done)
	}()

	segType := profile.HLSSegmentType
	if segType == "" {
		segType = "mpegts"
	}
	segExt := profile.HLSSegmentExt
	if segExt == "" {
		if segType == "fmp4" {
			segExt = ".m4s"
		} else {
			segExt = ".ts"
		}
	}

	inputArgs, outputArgs := m.resolveFFmpegArgs(profile, interlaced)
	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-fflags", "+genpts+discardcorrupt",
		"-analyzeduration", "3000000", "-probesize", "5000000",
	}
	args = append(args, inputArgs...)
	args = append(args, "-i", sess.input, "-map", "0:v:0", "-map", "0:a:0?")
	args = append(args, outputArgs...)
	args = append(args,
		"-f", "hls",
		"-hls_time", fmt.Sprintf("%d", defaultHLSSegmentTime),
		"-hls_list_size", fmt.Sprintf("%d", defaultHLSListSize),
		"-hls_flags", "delete_segments+omit_endlist+independent_segments",
		"-hls_segment_type", segType,
	)
	if segType == "fmp4" {
		args = append(args, "-hls_fmp4_init_filename", "init.mp4")
	}
	args = append(args,
		"-hls_segment_filename", filepath.Join(sess.dir, "seg_%05d"+segExt),
		sess.playlist,
	)

	cmd := exec.CommandContext(ctx, m.caps.FFmpegPath, args...)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderrBuf, limit: 8192}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		sess.startErr.Store("start ffmpeg: " + err.Error())
		return
	}
	sess.pid.Store(int32(cmd.Process.Pid))
	log.Printf("native hls started id=%s pid=%d profile=%s source=%s", sess.id, cmd.Process.Pid, sess.profile, sess.source)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	readyClosed := false
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-waitDone:
			if !readyClosed {
				msg := strings.TrimSpace(stderrBuf.String())
				if msg == "" && err != nil {
					msg = err.Error()
				}
				if msg != "" {
					sess.startErr.Store(msg)
				}
			}
			log.Printf("native hls exited id=%s profile=%s source=%s err=%v", sess.id, sess.profile, sess.source, err)
			return
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			<-waitDone
			return
		case <-ticker.C:
			if !readyClosed && playlistReady(sess.playlist) {
				close(sess.ready)
				readyClosed = true
			}
		}
	}
}

func playlistReady(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return false
	}
	text := string(data)
	return strings.Contains(text, "#EXTINF:")
}

func (m *Manager) resolveFFmpegArgs(profile config.FFmpegProfile, interlaced bool) ([]string, []string) {
	if strings.TrimSpace(profile.FFmpegArgs) != "" {
		return splitShellArgs(profile.FFmpegInputArgs), splitShellArgs(profile.FFmpegArgs)
	}
	// Built-in intelligent defaults matching detected N6005 hardware capabilities.
	switch profile.Name {
	case "hls-remux-fmp4":
		return nil, []string{"-c:v", "copy", "-tag:v", "hvc1", "-c:a", "aac", "-b:a", "160k", "-ac", "2", "-ar", "48000"}
	case "hls-remux-ts":
		return nil, []string{"-c", "copy"}
	default:
		if m.caps.VAAPIAvailable && m.caps.DRMDevicePresent {
			vf := "scale_vaapi=w='min(1920,iw)':h=-2:format=nv12"
			if interlaced {
				vf = "deinterlace_vaapi=rate=frame," + vf
			}
			return []string{
					"-hwaccel", "vaapi",
					"-hwaccel_device", m.caps.HWAccelDevice,
					"-hwaccel_output_format", "vaapi",
				}, []string{
					"-vf", vf,
					"-c:v", "h264_vaapi", "-rc_mode", "CQP", "-qp", "23",
					"-profile:v", "high", "-level", "4.1",
					"-g", "25", "-keyint_min", "25",
					"-c:a", "aac", "-b:a", "128k", "-ac", "2", "-ar", "48000",
				}
		}
		if m.caps.SoftwareH264 {
			vf := "scale='min(1920,iw)':-2,format=yuv420p"
			if interlaced {
				vf = "bwdif," + vf
			}
			return nil, []string{
				"-vf", vf,
				"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
				"-g", "50", "-keyint_min", "50",
				"-c:a", "aac", "-b:a", "128k", "-ac", "2", "-ar", "48000",
			}
		}
		return nil, []string{"-c", "copy"}
	}
}

func detectCapabilities(cfg *config.Config) Capabilities {
	dev := cfg.HWAccelDevice
	if dev == "" {
		dev = "/dev/dri/renderD128"
	}
	caps := Capabilities{
		HWAccelDevice:     dev,
		MaxConcurrentJobs: cfg.MaxTranscodeJobs,
	}
	if _, err := os.Stat(dev); err == nil {
		caps.DRMDevicePresent = true
	}

	ffCandidates := []string{
		cfg.FFmpegPath,
		"/usr/bin/multicast-relay-ffmpeg",
		"/usr/lib/jellyfin-ffmpeg/ffmpeg",
		"ffmpeg",
	}
	for _, cand := range ffCandidates {
		if strings.TrimSpace(cand) == "" {
			continue
		}
		if resolved, err := exec.LookPath(cand); err == nil {
			caps.FFmpegPath = resolved
			break
		}
	}

	probeCandidates := []string{
		cfg.FFprobePath,
		"/usr/bin/multicast-relay-ffprobe",
		"/usr/lib/jellyfin-ffmpeg/ffprobe",
		"ffprobe",
	}
	for _, cand := range probeCandidates {
		if strings.TrimSpace(cand) == "" {
			continue
		}
		if resolved, err := exec.LookPath(cand); err == nil {
			caps.FFprobePath = resolved
			break
		}
	}

	if caps.FFmpegPath == "" {
		caps.RecommendedMode = "none"
		return caps
	}
	caps.Available = true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, caps.FFmpegPath, "-hide_banner", "-version").Output(); err == nil {
		if line, _, _ := strings.Cut(string(out), "\n"); line != "" {
			caps.Version = strings.TrimSpace(line)
		}
	}
	if out, err := exec.CommandContext(ctx, caps.FFmpegPath, "-hide_banner", "-encoders").Output(); err == nil {
		text := string(out)
		caps.VAAPIAvailable = strings.Contains(text, "h264_vaapi")
		caps.QSVAvailable = strings.Contains(text, "h264_qsv")
		caps.SoftwareH264 = strings.Contains(text, "libx264")
	}

	switch {
	case caps.DRMDevicePresent && caps.VAAPIAvailable:
		caps.RecommendedMode = "vaapi"
	case caps.DRMDevicePresent && caps.QSVAvailable:
		caps.RecommendedMode = "qsv"
	case caps.SoftwareH264:
		caps.RecommendedMode = "software"
	default:
		caps.RecommendedMode = "copy-only"
	}
	return caps
}

// splitShellArgs splits a shell-like FFmpeg argument string respecting single and double quotes.
func splitShellArgs(input string) []string {
	var args []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		if cur.Len() > 0 {
			args = append(args, cur.String())
			cur.Reset()
		}
	}

	for _, r := range input {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		switch r {
		case '\\':
			if inSingle {
				cur.WriteRune(r)
			} else {
				escaped = true
			}
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			} else {
				cur.WriteRune(r)
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			} else {
				cur.WriteRune(r)
			}
		case ' ', '\t', '\n', '\r':
			if inSingle || inDouble {
				cur.WriteRune(r)
			} else {
				flush()
			}
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return args
}

type limitedWriter struct {
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	rem := w.limit - w.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

var _ io.Writer = (*limitedWriter)(nil)
