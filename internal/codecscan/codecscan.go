package codecscan

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"multicast-relay/internal/codec"
	"multicast-relay/internal/config"
	"multicast-relay/internal/demux"
	"multicast-relay/internal/multicast"
	"multicast-relay/internal/tsutil"
)

const (
	StatusPending = "pending"
	StatusOK      = "ok"
	StatusTimeout = "timeout"
	StatusError   = "error"
)

type Config struct {
	Interface        string
	SocketBufferSize int
	ReadTimeout      time.Duration
	ScanTimeout      time.Duration
	MaxPackets       int
}

type Result struct {
	Codec     *codec.CodecInfo `json:"codec,omitempty"`
	Status    string           `json:"status"`
	Error     string           `json:"error,omitempty"`
	ScannedAt time.Time        `json:"scannedAt,omitempty"`
}

type Scanner struct {
	cfg     Config
	mu      sync.RWMutex
	results map[string]Result
}

func New(cfg Config) *Scanner {
	if cfg.SocketBufferSize <= 0 {
		cfg.SocketBufferSize = 4 * 1024 * 1024
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = time.Second
	}
	if cfg.ScanTimeout <= 0 {
		cfg.ScanTimeout = 5 * time.Second
	}
	if cfg.MaxPackets <= 0 {
		cfg.MaxPackets = 512
	}
	return &Scanner{cfg: cfg, results: make(map[string]Result)}
}

func (s *Scanner) Start(ctx context.Context, channels []config.ChannelMapping) {
	keys := make([]scanTarget, 0, len(channels))
	seen := make(map[string]bool)
	for _, ch := range channels {
		proto, host, port, err := config.ParseStreamURL(ch.URL)
		if err != nil {
			continue
		}
		key := config.StreamKey(proto, host, port)
		if seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, scanTarget{Key: key, Proto: proto, Host: host, Port: port})
	}

	s.mu.Lock()
	for _, target := range keys {
		s.results[target.Key] = Result{Status: StatusPending}
	}
	s.mu.Unlock()

	go s.scan(ctx, keys)
}

func (s *Scanner) Lookup(rawURL string) (Result, bool) {
	proto, host, port, err := config.ParseStreamURL(rawURL)
	if err != nil {
		return Result{}, false
	}
	key := config.StreamKey(proto, host, port)
	s.mu.RLock()
	defer s.mu.RUnlock()
	result, ok := s.results[key]
	return result, ok
}

type scanTarget struct {
	Key   string
	Proto string
	Host  string
	Port  string
}

func (s *Scanner) scan(ctx context.Context, targets []scanTarget) {
	log.Printf("codec scan start channels=%d", len(targets))
	for _, target := range targets {
		if ctx.Err() != nil {
			return
		}
		result := s.scanOne(ctx, target)
		s.mu.Lock()
		s.results[target.Key] = result
		s.mu.Unlock()
		if result.Status == StatusOK && result.Codec != nil {
			log.Printf("codec scan ok stream=%s video=%s audio=%s size=%dx%d", target.Key, result.Codec.VideoCodec, result.Codec.AudioCodec, result.Codec.Width, result.Codec.Height)
		} else if result.Status != StatusOK {
			log.Printf("codec scan %s stream=%s error=%s", result.Status, target.Key, result.Error)
		}
	}
	log.Printf("codec scan done channels=%d", len(targets))
}

func (s *Scanner) scanOne(ctx context.Context, target scanTarget) Result {
	port, err := strconv.Atoi(target.Port)
	if err != nil {
		return Result{Status: StatusError, Error: "invalid port", ScannedAt: time.Now()}
	}
	reader, err := multicast.NewReader(target.Host, port, s.cfg.Interface, s.cfg.SocketBufferSize)
	if err != nil {
		return Result{Status: StatusError, Error: err.Error(), ScannedAt: time.Now()}
	}
	defer reader.Close()

	d := demux.NewDemuxer()
	defer d.Close()

	deadline := time.NewTimer(s.cfg.ScanTimeout)
	defer deadline.Stop()

	for packets := 0; packets < s.cfg.MaxPackets; packets++ {
		select {
		case <-ctx.Done():
			return Result{Status: StatusError, Error: ctx.Err().Error(), ScannedAt: time.Now()}
		case <-deadline.C:
			return resultFromDemuxer(d)
		default:
		}

		data, err := reader.ReadPacketTimeout(s.cfg.ReadTimeout)
		if err != nil {
			if errors.Is(err, multicast.ErrReadTimeout) {
				continue
			}
			return Result{Status: StatusError, Error: err.Error(), ScannedAt: time.Now()}
		}
		if target.Proto == "rtp" && !tsutil.LooksLikeTS(data) {
			payload, err := tsutil.StripRTP(data)
			if err != nil {
				continue
			}
			data = payload
		}
		if !tsutil.LooksLikeTS(data) {
			continue
		}
		if err := d.Feed(data); err != nil {
			return Result{Status: StatusError, Error: fmt.Sprintf("feed ts: %v", err), ScannedAt: time.Now()}
		}
		select {
		case <-d.PMTReady():
			if pmt := d.PMTSnapshot(); pmt != nil && pmt.HasVideo && pmt.HasAudio {
				return Result{Status: StatusOK, Codec: codec.DetectFromPMT(pmt), ScannedAt: time.Now()}
			}
		default:
		}
	}
	return resultFromDemuxer(d)
}

func resultFromDemuxer(d *demux.Demuxer) Result {
	pmt := d.PMTSnapshot()
	if pmt != nil && (pmt.HasVideo || pmt.HasAudio) {
		return Result{Status: StatusOK, Codec: codec.DetectFromPMT(pmt), ScannedAt: time.Now()}
	}
	return Result{Status: StatusTimeout, ScannedAt: time.Now()}
}
