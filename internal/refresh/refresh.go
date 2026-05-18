package refresh

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"multicast-relay/internal/config"
)

const (
	channelsScriptTimeout = 2 * time.Minute
	epgScriptTimeout      = time.Minute
)

// Status describes the latest refresh run.
type Status struct {
	Running      bool      `json:"running"`
	LastStart    time.Time `json:"lastStart,omitempty"`
	LastEnd      time.Time `json:"lastEnd,omitempty"`
	LastSuccess  bool      `json:"lastSuccess"`
	LastError    string    `json:"lastError,omitempty"`
	ChannelCount int       `json:"channelCount"`
	EPGSuccess   int       `json:"epgSuccess"`
	EPGFailed    int       `json:"epgFailed"`
}

// Refresher runs external scripts to update playlist and EPG JSON files.
type Refresher struct {
	cfg        *config.Config
	statusPath string
	mu         sync.Mutex
	st         Status
}

// New creates a refresher for cfg.
func New(cfg *config.Config) *Refresher {
	r := &Refresher{cfg: cfg, statusPath: filepath.Join(cfg.EPGDir, "refresh-status.json")}
	if err := r.loadStatus(); err != nil {
		log.Printf("load refresh status: %v", err)
	}
	return r
}

// Start starts scheduled refreshes.
func (r *Refresher) Start(ctx context.Context) {
	if r == nil || !r.cfg.RefreshEnabled {
		return
	}
	if r.cfg.RefreshOnStart {
		go r.RunOnce(ctx)
	}
	go func() {
		ticker := time.NewTicker(time.Duration(r.cfg.RefreshIntervalHours) * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				r.RunOnce(ctx)
			case <-ctx.Done():
				return
			}
		}
	}()
}

// Status returns the latest refresh status.
func (r *Refresher) Status() Status {
	if r == nil {
		return Status{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// RunOnce executes one playlist and EPG refresh.
func (r *Refresher) RunOnce(ctx context.Context) Status {
	if r == nil {
		return Status{}
	}
	if !r.markStart() {
		return r.Status()
	}

	st := Status{LastStart: time.Now(), Running: true}
	defer func() {
		st.Running = false
		st.LastEnd = time.Now()
		r.mu.Lock()
		r.st = st
		r.mu.Unlock()
		if err := r.saveStatus(st); err != nil {
			log.Printf("save refresh status: %v", err)
		}
	}()

	if err := os.MkdirAll(filepath.Dir(r.cfg.PlaylistJSON), 0755); err != nil {
		st.LastError = err.Error()
		return st
	}
	if err := os.MkdirAll(r.cfg.EPGDir, 0755); err != nil {
		st.LastError = err.Error()
		return st
	}

	if err := runScriptToFile(ctx, r.cfg.ChannelsScript, nil, r.cfg.PlaylistJSON, channelsScriptTimeout); err != nil {
		st.LastError = fmt.Sprintf("refresh playlist: %v", err)
		return st
	}

	channels, err := config.LoadPlaylistJSON(r.cfg.PlaylistJSON)
	if err != nil {
		st.LastError = err.Error()
		return st
	}
	st.ChannelCount = len(channels)

	seen := make(map[string]bool)
	for _, ch := range channels {
		id := strings.TrimSpace(ch.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		path := filepath.Join(r.cfg.EPGDir, id+"_epg.json")
		if err := runScriptToFile(ctx, r.cfg.EPGScript, []string{id}, path, epgScriptTimeout); err != nil {
			st.EPGFailed++
			log.Printf("refresh epg %s: %v", id, err)
			continue
		}
		st.EPGSuccess++
	}

	st.LastSuccess = st.LastError == "" && st.EPGFailed == 0
	if st.EPGFailed > 0 {
		st.LastError = fmt.Sprintf("%d EPG refreshes failed", st.EPGFailed)
	}
	return st
}

func (r *Refresher) markStart() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.Running {
		return false
	}
	r.st.Running = true
	r.st.LastStart = time.Now()
	r.st.LastError = ""
	return true
}

func (r *Refresher) loadStatus() error {
	data, err := os.ReadFile(r.statusPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var st Status
	if err := json.Unmarshal(data, &st); err != nil {
		return err
	}
	st.Running = false
	r.st = st
	return nil
}

func (r *Refresher) saveStatus(st Status) error {
	st.Running = false
	if err := os.MkdirAll(filepath.Dir(r.statusPath), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := r.statusPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, r.statusPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func runScriptToFile(ctx context.Context, script string, args []string, path string, timeout time.Duration) error {
	if strings.TrimSpace(script) == "" {
		return fmt.Errorf("script path is empty")
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, script, args...)
	out, err := cmd.Output()
	if cmdCtx.Err() != nil {
		return cmdCtx.Err()
	}
	if err != nil {
		return err
	}
	if len(out) == 0 {
		return fmt.Errorf("script returned empty output")
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
