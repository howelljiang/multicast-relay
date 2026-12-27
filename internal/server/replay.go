package server

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"multicast-relay/internal/config"
	"multicast-relay/internal/provider"
)

const (
	defaultSTBUA       = "Dalvik/2.1.0 (Linux; U; Android 9; SY910 Build/PI)"
	replayHTTPTimeout  = 15 * time.Second
	replayMaxRedirects = 10
)

func newReplaySigningKey() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

func (s *Server) signReplayURL(targetURL string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(targetURL))
	mac := hmac.New(sha256.New, s.replayKey)
	mac.Write([]byte(encoded))
	sig := hex.EncodeToString(mac.Sum(nil))[:24]
	return "/replay/seg?u=" + encoded + "&s=" + sig
}

func (s *Server) verifyReplayURL(encoded, sig string) (string, bool) {
	if encoded == "" || sig == "" {
		return "", false
	}
	mac := hmac.New(sha256.New, s.replayKey)
	mac.Write([]byte(encoded))
	expected := hex.EncodeToString(mac.Sum(nil))[:24]
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", false
	}
	u, err := url.Parse(string(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	return u.String(), true
}

// handleReplay handles:
//   - /replay/seg?u=...&s=...
//   - /replay/<channelId>/index.m3u8?start=...&end=...
//   - /replay/<channelId>.ts?start=...&end=...
//   - /replay/<channelId>?start=...&end=...
func (s *Server) handleReplay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/replay/")
	if rel == "" {
		http.Error(w, "missing channelId", http.StatusBadRequest)
		return
	}
	if rel == "seg" {
		s.handleReplaySeg(w, r)
		return
	}

	var channelID string
	wantTS := false
	if strings.HasSuffix(rel, ".ts") {
		channelID = strings.TrimSuffix(rel, ".ts")
		wantTS = true
	} else if idx := strings.Index(rel, "/"); idx >= 0 {
		channelID = rel[:idx]
		tail := rel[idx+1:]
		if strings.HasSuffix(tail, ".ts") {
			wantTS = true
		}
	} else {
		channelID = rel
		if strings.EqualFold(r.URL.Query().Get("format"), "ts") {
			wantTS = true
		}
	}

	startStr, endStr, latest, err := parseReplayTimeParams(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.serveReplayStream(w, r, channelID, startStr, endStr, latest, wantTS)
}

// handleCatchup handles catchup URLs from M3U players:
//   - /catchup/<channelId>/<start>/<end>.m3u8
//   - /catchup/<channelId>/<start>/<end>.ts
func (s *Server) handleCatchup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/catchup/"), "/")
	parts := strings.Split(rel, "/")
	if len(parts) < 3 {
		http.Error(w, "expected /catchup/<channelId>/<start>/<end>.m3u8", http.StatusBadRequest)
		return
	}
	channelID := parts[0]
	startCompact, err := normalizeCompactTime(parts[1])
	if err != nil {
		http.Error(w, "invalid start time: "+err.Error(), http.StatusBadRequest)
		return
	}
	endRaw := parts[2]
	wantTS := strings.HasSuffix(endRaw, ".ts")
	endRaw = strings.TrimSuffix(strings.TrimSuffix(endRaw, ".m3u8"), ".ts")
	endCompact, err := normalizeCompactTime(endRaw)
	if err != nil {
		http.Error(w, "invalid end time: "+err.Error(), http.StatusBadRequest)
		return
	}
	s.serveReplayStream(w, r, channelID, startCompact, endCompact, false, wantTS)
}

func (s *Server) serveReplayStream(w http.ResponseWriter, r *http.Request, channelID, startCompact, endCompact string, latest, wantTS bool) {
	if channelID == "" || strings.ContainsAny(channelID, `/\`) {
		http.Error(w, "invalid channelId", http.StatusBadRequest)
		return
	}

	// If latest requested and no explicit start/end, resolve from local EPG first (fast, no extra RTT).
	if latest && (startCompact == "" || endCompact == "") && s.cfg.EPGDir != "" {
		if progs, err := config.LoadReplayablePrograms(filepath.Join(s.cfg.EPGDir, channelID+"_epg.json"), channelID, 7); err == nil {
			for i := len(progs) - 1; i >= 0; i-- {
				if progs[i].CanReplay && progs[i].StartCompact != "" && progs[i].StopCompact != "" {
					startCompact = progs[i].StartCompact
					endCompact = progs[i].StopCompact
					break
				}
			}
		}
	}

	providerName := s.cfg.ActiveProvider
	if providerName == "" {
		providerName = "default"
	}
	res, err := s.providers.Replay(r.Context(), providerName, provider.ReplayInput{
		ChannelID: channelID,
		StartTime: startCompact,
		EndTime:   endCompact,
		Latest:    latest,
	})
	if err != nil {
		log.Printf("replay resolve failed channel=%s start=%s end=%s: %v", channelID, startCompact, endCompact, err)
		http.Error(w, "resolve replay failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if res == nil || strings.TrimSpace(res.URL) == "" {
		http.Error(w, "empty replay url", http.StatusBadGateway)
		return
	}

	ua := defaultSTBUA
	if v := res.Headers["User-Agent"]; v != "" {
		ua = v
	}

	if wantTS {
		s.streamReplayAsTS(w, r, res.URL, ua)
		return
	}

	finalURL, body, contentType, err := fetchReplayResource(r.Context(), res.URL, ua)
	if err != nil {
		log.Printf("replay fetch failed url=%s: %v", res.URL, err)
		http.Error(w, "fetch replay playlist failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	rewritten := s.rewriteM3U8(finalURL, body)
	w.Header().Set("Content-Type", firstNonEmptyString(contentType, "application/vnd.apple.mpegurl"))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(rewritten)))
		return
	}
	_, _ = w.Write(rewritten)
}

func (s *Server) handleReplaySeg(w http.ResponseWriter, r *http.Request) {
	targetURL, ok := s.verifyReplayURL(r.URL.Query().Get("u"), r.URL.Query().Get("s"))
	if !ok {
		http.Error(w, "invalid or unauthorized replay segment signature", http.StatusForbidden)
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		http.Error(w, "bad target url", http.StatusBadRequest)
		return
	}
	req.Header.Set("User-Agent", defaultSTBUA)

	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "upstream segment error: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		http.Error(w, fmt.Sprintf("upstream returned %s", resp.Status), http.StatusBadGateway)
		return
	}

	ct := resp.Header.Get("Content-Type")
	isPlaylist := strings.Contains(strings.ToLower(ct), "mpegurl") ||
		strings.Contains(strings.ToLower(targetURL), ".m3u8")

	if isPlaylist {
		data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if err != nil {
			http.Error(w, "read upstream playlist failed", http.StatusBadGateway)
			return
		}
		rewritten := s.rewriteM3U8(resp.Request.URL.String(), data)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(rewritten)))
			return
		}
		_, _ = w.Write(rewritten)
		return
	}

	if ct == "" {
		ct = "video/mp2t"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if resp.ContentLength > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) streamReplayAsTS(w http.ResponseWriter, r *http.Request, entryURL, ua string) {
	segments, err := resolveMediaSegments(r.Context(), entryURL, ua, 0)
	if err != nil || len(segments) == 0 {
		http.Error(w, fmt.Sprintf("resolve replay segments failed: %v", err), http.StatusBadGateway)
		return
	}

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	if flusher != nil {
		flusher.Flush()
	}
	if r.Method == http.MethodHead {
		return
	}

	client := &http.Client{Timeout: 30 * time.Second}
	buf := make([]byte, 64*1024)
	for _, segURL := range segments {
		if r.Context().Err() != nil {
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, segURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("replay ts fetch segment error: %v", err)
			return
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			_, copyErr := io.CopyBuffer(w, resp.Body, buf)
			resp.Body.Close()
			if copyErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		} else {
			resp.Body.Close()
		}
	}
}

func resolveMediaSegments(ctx context.Context, playlistURL, ua string, depth int) ([]string, error) {
	if depth > 4 {
		return nil, fmt.Errorf("too many nested playlists")
	}
	finalURL, body, _, err := fetchReplayResource(ctx, playlistURL, ua)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(finalURL)
	if err != nil {
		return nil, err
	}

	var variantURL string
	var segments []string
	scanner := bufio.NewScanner(strings.NewReader(string(body)))
	expectVariant := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF") {
			expectVariant = true
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		resolved := resolveRef(base, line)
		if expectVariant || strings.Contains(strings.ToLower(line), ".m3u8") {
			expectVariant = false
			if variantURL == "" {
				variantURL = resolved
			}
			continue
		}
		segments = append(segments, resolved)
	}
	if len(segments) > 0 {
		return segments, nil
	}
	if variantURL != "" {
		return resolveMediaSegments(ctx, variantURL, ua, depth+1)
	}
	return nil, fmt.Errorf("no media segments found in playlist")
}

func fetchReplayResource(ctx context.Context, rawURL, ua string) (string, []byte, string, error) {
	client := &http.Client{
		Timeout: replayHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= replayMaxRedirects {
				return fmt.Errorf("too many redirects")
			}
			req.Header.Set("User-Agent", ua)
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", nil, "", err
	}
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, "", fmt.Errorf("upstream status %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return "", nil, "", err
	}
	return resp.Request.URL.String(), data, resp.Header.Get("Content-Type"), nil
}

func (s *Server) rewriteM3U8(baseURL string, body []byte) []byte {
	base, err := url.Parse(baseURL)
	if err != nil {
		return body
	}
	var out strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(string(body)))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out.WriteString("\n")
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			// Rewrite URI="..." inside #EXT-X-MAP or #EXT-X-KEY if present.
			out.WriteString(s.rewriteM3U8TagURI(base, line))
			out.WriteString("\n")
			continue
		}
		abs := resolveRef(base, trimmed)
		out.WriteString(s.signReplayURL(abs))
		out.WriteString("\n")
	}
	return []byte(out.String())
}

func (s *Server) rewriteM3U8TagURI(base *url.URL, line string) string {
	idx := strings.Index(line, `URI="`)
	if idx < 0 {
		return line
	}
	start := idx + len(`URI="`)
	end := strings.Index(line[start:], `"`)
	if end < 0 {
		return line
	}
	rawRef := line[start : start+end]
	abs := resolveRef(base, rawRef)
	return line[:start] + s.signReplayURL(abs) + line[start+end:]
}

func resolveRef(base *url.URL, ref string) string {
	u, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return base.ResolveReference(u).String()
}

func parseReplayTimeParams(r *http.Request) (string, string, bool, error) {
	q := r.URL.Query()
	latest := q.Get("latest") == "1" || strings.EqualFold(q.Get("latest"), "true")
	rawStart := firstNonEmptyString(q.Get("start"), q.Get("beginTime"), q.Get("starttime"), q.Get("begin"))
	rawEnd := firstNonEmptyString(q.Get("end"), q.Get("endTime"), q.Get("endtime"))

	if latest && rawStart == "" && rawEnd == "" {
		return "", "", true, nil
	}
	if rawStart == "" {
		return "", "", false, fmt.Errorf("missing start (or latest=1)")
	}
	startTime, err := parseFlexibleTime(rawStart)
	if err != nil {
		return "", "", false, fmt.Errorf("invalid start time: %w", err)
	}
	var endTime time.Time
	if rawEnd != "" {
		endTime, err = parseFlexibleTime(rawEnd)
		if err != nil {
			return "", "", false, fmt.Errorf("invalid end time: %w", err)
		}
	} else if durStr := q.Get("duration"); durStr != "" {
		sec, err := strconv.Atoi(durStr)
		if err != nil || sec <= 0 {
			return "", "", false, fmt.Errorf("invalid duration")
		}
		endTime = startTime.Add(time.Duration(sec) * time.Second)
	} else {
		endTime = startTime.Add(time.Hour)
	}
	return startTime.Format("20060102150405"), endTime.Format("20060102150405"), false, nil
}

func normalizeCompactTime(raw string) (string, error) {
	t, err := parseFlexibleTime(raw)
	if err != nil {
		return "", err
	}
	return t.Format("20060102150405"), nil
}

func parseFlexibleTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	// Unix seconds (10 digits)
	if len(raw) == 10 && allDigits(raw) {
		sec, err := strconv.ParseInt(raw, 10, 64)
		if err == nil {
			return time.Unix(sec, 0).In(time.Local), nil
		}
	}
	// Compact YYYYMMDDHHMMSS or YYYYMMDDHHMM
	compact := strings.NewReplacer("-", "", ":", "", " ", "", "T", "", "Z", "").Replace(raw)
	if len(compact) == 14 && allDigits(compact) {
		if strings.HasSuffix(raw, "Z") {
			if t, err := time.Parse("20060102150405", compact); err == nil {
				return t.In(time.Local), nil
			}
		}
		if t, err := time.ParseInLocation("20060102150405", compact, time.Local); err == nil {
			return t, nil
		}
	}
	if len(compact) == 12 && allDigits(compact) {
		if t, err := time.ParseInLocation("200601021504", compact, time.Local); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported time format %q", raw)
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// handleReplayM3U serves a VLC-compatible M3U playlist of recent replayable programs.
func (s *Server) handleReplayM3U(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	channelFilter := strings.TrimSpace(r.URL.Query().Get("channel"))
	dateFilter := strings.TrimSpace(r.URL.Query().Get("date"))
	days := atoiDefault(r.URL.Query().Get("days"), 2)
	if days <= 0 || days > 7 {
		days = 2
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 500)
	if limit <= 0 || limit > 5000 {
		limit = 500
	}

	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodHead {
		return
	}

	var out strings.Builder
	out.WriteString("#EXTM3U\n")
	base := absoluteURL(r, "")
	if base == "" {
		base = "http://" + r.Host
	}

	count := 0
	for _, ch := range s.configuredChannels() {
		if ch.ID == "" || !ch.HasCatchup {
			continue
		}
		if channelFilter != "" && ch.ID != channelFilter && !strings.Contains(strings.ToLower(ch.Name), strings.ToLower(channelFilter)) {
			continue
		}
		epgPath := filepath.Join(s.cfg.EPGDir, ch.ID+"_epg.json")
		progs, err := config.LoadReplayablePrograms(epgPath, ch.ID, days)
		if err != nil {
			continue
		}
		for i := len(progs) - 1; i >= 0; i-- {
			prog := progs[i]
			if !prog.CanReplay || prog.StartCompact == "" || prog.StopCompact == "" {
				continue
			}
			progDate := prog.StartCompact[:8]
			if dateFilter != "" && strings.ReplaceAll(dateFilter, "-", "") != progDate {
				continue
			}
			label := fmt.Sprintf("[%s %s-%s] %s", progDate[4:6]+"-"+progDate[6:8], prog.Start, prog.Stop, prog.Title)
			extInf := fmt.Sprintf("#EXTINF:-1 tvg-id=%q tvg-name=%q", ch.ID, ch.Name)
			if ch.Logo != "" {
				extInf += fmt.Sprintf(" tvg-logo=%q", absoluteURL(r, proxiedLogoURL(ch.Logo)))
			}
			extInf += fmt.Sprintf(" group-title=%q,%s - %s\n", ch.Name+" 回放", ch.Name, label)
			out.WriteString(extInf)
			out.WriteString(fmt.Sprintf("%s/replay/%s/index.m3u8?start=%s&end=%s\n", base, ch.ID, prog.StartCompact, prog.StopCompact))
			count++
			if count >= limit {
				break
			}
		}
		if count >= limit {
			break
		}
	}
	_, _ = w.Write([]byte(out.String()))
}
