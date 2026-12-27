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
	"multicast-relay/internal/provider"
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
	Source       string    `json:"source,omitempty"`
	ChannelCount int       `json:"channelCount"`
	EPGSuccess   int       `json:"epgSuccess"`
	EPGFailed    int       `json:"epgFailed"`
	STRMFiles    int       `json:"strmFiles,omitempty"`
}

// Refresher updates playlist, EPG JSON files, and optional Jellyfin STRM replay library.
type Refresher struct {
	cfg        *config.Config
	providers  *provider.ScriptRuntime
	statusPath string
	mu         sync.Mutex
	st         Status
}

// New creates a refresher for cfg.
func New(cfg *config.Config, providers *provider.ScriptRuntime) *Refresher {
	r := &Refresher{
		cfg:        cfg,
		providers:  providers,
		statusPath: filepath.Join(cfg.EPGDir, "refresh-status.json"),
	}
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

// RunOnce executes one playlist, EPG, and optional STRM refresh.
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

	providerName := r.cfg.ActiveProvider
	if providerName == "" {
		providerName = "default"
	}
	usedProvider := false

	// Prefer Provider JS runtime (which uses auto-extracted STB credentials).
	if r.providers != nil && r.providers.HasProvider(providerName) {
		if err := r.refreshPlaylistViaProvider(ctx, providerName); err == nil {
			usedProvider = true
			st.Source = "provider:" + providerName
		} else {
			log.Printf("refresh playlist via provider %s failed (%v), falling back to script", providerName, err)
		}
	}
	if !usedProvider {
		if err := runScriptToFile(ctx, r.cfg.ChannelsScript, nil, r.cfg.PlaylistJSON, channelsScriptTimeout); err != nil {
			st.LastError = fmt.Sprintf("refresh playlist: %v", err)
			return st
		}
		st.Source = "script"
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
		var err error
		if usedProvider {
			err = r.refreshEPGViaProvider(ctx, providerName, id, path)
			if err != nil && r.cfg.EPGScript != "" {
				err = runScriptToFile(ctx, r.cfg.EPGScript, []string{id}, path, epgScriptTimeout)
			}
		} else {
			err = runScriptToFile(ctx, r.cfg.EPGScript, []string{id}, path, epgScriptTimeout)
		}
		if err != nil {
			st.EPGFailed++
			log.Printf("refresh epg %s: %v", id, err)
			continue
		}
		st.EPGSuccess++
	}

	if r.cfg.STRMEnabled && r.cfg.STRMDir != "" {
		count, err := r.SyncSTRMLibrary(channels)
		if err != nil {
			log.Printf("sync strm replay library: %v", err)
		} else {
			st.STRMFiles = count
		}
	}

	st.LastSuccess = st.LastError == "" && st.EPGFailed == 0
	if st.EPGFailed > 0 {
		st.LastError = fmt.Sprintf("%d EPG refreshes failed", st.EPGFailed)
	}
	return st
}

func (r *Refresher) refreshPlaylistViaProvider(ctx context.Context, providerName string) error {
	reqCtx, cancel := context.WithTimeout(ctx, channelsScriptTimeout)
	defer cancel()
	raw, err := r.providers.Custom(reqCtx, providerName, "rawChannels", provider.CustomInput{})
	if err != nil {
		return err
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	// Verify it contains channelList before overwriting.
	var check struct {
		ChannelList []any `json:"channelList"`
	}
	if err := json.Unmarshal(data, &check); err != nil || len(check.ChannelList) == 0 {
		return fmt.Errorf("provider returned empty channelList")
	}
	return atomicWriteFile(r.cfg.PlaylistJSON, data)
}

func (r *Refresher) refreshEPGViaProvider(ctx context.Context, providerName, channelID, outPath string) error {
	reqCtx, cancel := context.WithTimeout(ctx, epgScriptTimeout)
	defer cancel()
	raw, err := r.providers.Custom(reqCtx, providerName, "rawPlaybills", provider.CustomInput{"channelId": channelID})
	if err != nil {
		return err
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var check struct {
		Datas []any `json:"datas"`
	}
	if err := json.Unmarshal(data, &check); err != nil || len(check.Datas) == 0 {
		return fmt.Errorf("provider returned empty playbill datas")
	}
	return atomicWriteFile(outPath, data)
}

// SyncSTRMLibrary builds a Jellyfin-scannable STRM library of replayable IPTV programs.
func (r *Refresher) SyncSTRMLibrary(channels []config.ChannelMapping) (int, error) {
	if r.cfg.STRMDir == "" {
		return 0, nil
	}
	baseURL := strings.TrimRight(r.cfg.STRMBaseURL, "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(r.cfg.FFmpegInputBaseURL, "/")
	}
	if baseURL == "" {
		baseURL = "http://127.0.0.1" + listenPort(r.cfg.HTTPListen)
	}
	if err := os.MkdirAll(r.cfg.STRMDir, 0755); err != nil {
		return 0, err
	}

	retention := r.cfg.STRMRetentionDays
	if retention <= 0 {
		retention = 7
	}
	keepFiles := make(map[string]bool)
	written := 0

	for _, ch := range channels {
		if ch.ID == "" || !ch.HasCatchup {
			continue
		}
		epgPath := filepath.Join(r.cfg.EPGDir, ch.ID+"_epg.json")
		programs, err := config.LoadReplayablePrograms(epgPath, ch.ID, retention)
		if err != nil || len(programs) == 0 {
			continue
		}
		chDirName := sanitizeFilename(ch.Name)
		if chDirName == "" {
			chDirName = ch.ID
		}
		for _, prog := range programs {
			if !prog.CanReplay || prog.StartCompact == "" || prog.StopCompact == "" {
				continue
			}
			dayStr := prog.StartCompact[:8]
			if len(dayStr) == 8 {
				dayStr = dayStr[:4] + "-" + dayStr[4:6] + "-" + dayStr[6:8]
			}
			timeStr := strings.ReplaceAll(prog.Start, ":", "")
			title := sanitizeFilename(prog.Title)
			if title == "" {
				title = "program"
			}
			dir := filepath.Join(r.cfg.STRMDir, chDirName, dayStr)
			if err := os.MkdirAll(dir, 0755); err != nil {
				continue
			}
			fileName := fmt.Sprintf("%s-%s.strm", timeStr, title)
			fullPath := filepath.Join(dir, fileName)
			keepFiles[fullPath] = true

			streamURL := fmt.Sprintf("%s/replay/%s/index.m3u8?start=%s&end=%s\n",
				baseURL, ch.ID, prog.StartCompact, prog.StopCompact)
			if existing, err := os.ReadFile(fullPath); err == nil && string(existing) == streamURL {
				written++
				continue
			}
			if err := os.WriteFile(fullPath, []byte(streamURL), 0644); err == nil {
				written++
			}
		}
	}

	// Prune stale .strm files outside retention window.
	_ = filepath.Walk(r.cfg.STRMDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(path), ".strm") && !keepFiles[path] {
			_ = os.Remove(path)
		}
		return nil
	})
	return written, nil
}

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "-", "*", "", "?", "", "\"", "", "<", "", ">", "", "|", "_", "\n", " ", "\r", " ",
	)
	name = strings.TrimSpace(replacer.Replace(name))
	if len(name) > 90 {
		runes := []rune(name)
		if len(runes) > 45 {
			name = string(runes[:45])
		}
	}
	return name
}

func listenPort(listen string) string {
	idx := strings.LastIndex(listen, ":")
	if idx < 0 || idx+1 >= len(listen) {
		return ":8088"
	}
	return listen[idx:]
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
	return atomicWriteFile(r.statusPath, data)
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
	return atomicWriteFile(path, out)
}

func atomicWriteFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
