package remux

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// HLSFragment represents one HLS media segment.
type HLSFragment struct {
	Data     []byte
	Duration time.Duration
	MSN      uint64
}

// LLHLSRemuxer receives media data and generates an HLS playlist.
type LLHLSRemuxer struct {
	mu             sync.RWMutex
	dir            string
	streamKey      string
	baseURL        string
	fragments      []HLSFragment
	currentMSN     uint64
	playlistData   []byte
	notify         chan struct{}
	enabled        bool
	closed         bool
	tsBuf          []byte
	tsSegmentStart time.Time
}

// NewLLHLSRemuxer creates a new HLS remuxer.
// dir is the directory for segment storage (e.g., /tmp/multicast-relay/hls/udp/239.1.1.1:5000/)
func NewLLHLSRemuxer(dir, streamKey, baseURL string) (*LLHLSRemuxer, error) {
	if err := os.RemoveAll(dir); err != nil {
		return nil, fmt.Errorf("clean hls dir: %w", err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create hls dir: %w", err)
	}

	return &LLHLSRemuxer{
		dir:       dir,
		streamKey: streamKey,
		baseURL:   baseURL,
		notify:    make(chan struct{}, 1),
	}, nil
}

// WriteFragment appends a new fMP4 HLS segment.
func (r *LLHLSRemuxer) WriteFragment(data []byte, duration time.Duration) error {
	return r.writeSegment(data, duration, ".cmfv")
}

// WriteTSPacket appends MPEG-TS data and flushes one HLS segment about once per second.
func (r *LLHLSRemuxer) WriteTSPacket(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return fmt.Errorf("remuxer closed")
	}
	if !r.enabled {
		return nil
	}

	now := time.Now()
	if r.tsSegmentStart.IsZero() {
		r.tsSegmentStart = now
	}
	r.tsBuf = append(r.tsBuf, data...)

	duration := now.Sub(r.tsSegmentStart)
	if duration < time.Second || len(r.tsBuf) == 0 {
		return nil
	}

	seg := make([]byte, len(r.tsBuf))
	copy(seg, r.tsBuf)
	r.tsBuf = r.tsBuf[:0]
	r.tsSegmentStart = now

	return r.writeSegmentLocked(seg, duration, ".ts")
}

func (r *LLHLSRemuxer) writeSegment(data []byte, duration time.Duration, ext string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return fmt.Errorf("remuxer closed")
	}
	if !r.enabled {
		return nil
	}

	return r.writeSegmentLocked(data, duration, ext)
}

func (r *LLHLSRemuxer) writeSegmentLocked(data []byte, duration time.Duration, ext string) error {
	msn := r.currentMSN
	filename := fmt.Sprintf("seg%d%s", msn, ext)
	fp := filepath.Join(r.dir, filename)
	if err := os.WriteFile(fp, data, 0644); err != nil {
		return fmt.Errorf("write segment: %w", err)
	}

	r.currentMSN++
	r.fragments = append(r.fragments, HLSFragment{
		Data:     []byte(filename),
		Duration: duration,
		MSN:      msn,
	})
	if len(r.fragments) > 30 {
		old := r.fragments[0]
		os.Remove(filepath.Join(r.dir, string(old.Data)))
		r.fragments = r.fragments[1:]
	}

	r.updatePlaylist()

	select {
	case r.notify <- struct{}{}:
	default:
	}

	return nil
}

func (r *LLHLSRemuxer) updatePlaylist() {
	if len(r.fragments) == 0 {
		return
	}

	playlist := "#EXTM3U\n"
	playlist += "#EXT-X-VERSION:3\n"
	playlist += "#EXT-X-TARGETDURATION:2\n"
	playlist += "#EXT-X-MEDIA-SEQUENCE:" + fmt.Sprintf("%d", r.fragments[0].MSN) + "\n"

	for _, frag := range r.fragments {
		playlist += "#EXTINF:" + fmt.Sprintf("%.3f", frag.Duration.Seconds()) + ",\n"
		playlist += string(frag.Data) + "\n"
	}

	r.playlistData = []byte(playlist)
	os.WriteFile(filepath.Join(r.dir, "index.m3u8"), r.playlistData, 0644)
}

func (r *LLHLSRemuxer) Enable() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = true
}

// Playlist returns the current playlist data.
func (r *LLHLSRemuxer) Playlist() []byte {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.playlistData
}

// NotifyCh returns a channel signaled when new fragments are available.
func (r *LLHLSRemuxer) NotifyCh() <-chan struct{} {
	return r.notify
}

// Dir returns the segment directory.
func (r *LLHLSRemuxer) Dir() string {
	return r.dir
}

// Close cleans up the remuxer.
func (r *LLHLSRemuxer) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return os.RemoveAll(r.dir)
}
