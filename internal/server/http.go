package server

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"multicast-relay/internal/config"
	"multicast-relay/internal/multicast"
	"multicast-relay/internal/refresh"
	"multicast-relay/internal/sniff"
	"multicast-relay/internal/stream"
	"multicast-relay/internal/tsutil"
)

const (
	rawTSReadTimeout     = 10 * time.Second
	rawHTTPClientTimeout = 30 * time.Second
	iconCacheMaxAge      = 24 * time.Hour
	iconFetchTimeout     = 10 * time.Second
	iconMaxBytes         = 2 * 1024 * 1024
)

//go:embed web/*
var webAssets embed.FS

// Server wraps the HTTP server and stream manager.
type Server struct {
	http      *http.Server
	cfg       *config.Config
	manager   *stream.Manager
	refresher *refresh.Refresher
	sniffer   *sniff.Manager
}

// New creates a new HTTP server with all routes configured.
func New(cfg *config.Config, manager *stream.Manager, refresher *refresh.Refresher, sniffer *sniff.Manager) (*Server, error) {
	s := &Server{
		cfg:       cfg,
		manager:   manager,
		refresher: refresher,
		sniffer:   sniffer,
	}

	mux := http.NewServeMux()

	// Static web player assets
	webFS, err := fs.Sub(webAssets, "web")
	if err != nil {
		return nil, fmt.Errorf("embed web assets: %w", err)
	}
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/channel/", s.handleChannelURL)
	mux.HandleFunc("/icon/", s.handleIconProxy)
	mux.Handle("/", http.FileServer(http.FS(webFS)))

	// udpxy-style stream URLs
	mux.HandleFunc("/udp/", func(w http.ResponseWriter, r *http.Request) {
		s.handleStreamURL(w, r, "udp")
	})
	mux.HandleFunc("/rtp/", func(w http.ResponseWriter, r *http.Request) {
		s.handleStreamURL(w, r, "rtp")
	})

	// Raw MPEG-TS streaming for mpegts.js
	mux.HandleFunc("/ts/", s.handleRawTS)

	// FFmpeg-cleaned stream for Jellyfin
	mux.HandleFunc("/ffmpeg/", s.handleFFmpegRemux)

	// Browser-compatible transcoded stream
	mux.HandleFunc("/transcode/", s.handleTranscode)

	// WebSocket for MSE push
	mux.HandleFunc("/ws/", s.handleWebSocket)

	// Browser compatibility HLS is a separate path so playlist-relative segments stay on the same profile.
	mux.HandleFunc("/hls-compat/", s.handleHLSCompat)
	mux.HandleFunc("/hls-fmp4/", s.handleHLSFMP4)

	// HLS segment serving
	mux.HandleFunc("/hls/", s.handleHLS)

	// M3U playlist and XMLTV EPG
	mux.HandleFunc("/playlist.m3u", s.handleM3U)
	mux.HandleFunc("/playlist-hls.m3u", s.handleHLSM3U)
	mux.HandleFunc("/playlist-hls-compat.m3u", s.handleHLSCompatM3U)
	mux.HandleFunc("/playlist-hls-fmp4.m3u", s.handleHLSFMP4M3U)
	mux.HandleFunc("/epg.xml", s.handleEPG)

	// API endpoints
	mux.HandleFunc("/api/streams", s.handleAPIStreams)
	mux.HandleFunc("/api/stats", s.handleAPIStats)
	mux.HandleFunc("/api/clients", s.handleAPIClients)
	mux.HandleFunc("/api/clients/kick", s.handleAPIKickClient)
	mux.HandleFunc("/api/channels", s.handleAPIChannels)
	mux.HandleFunc("/api/guide", s.handleAPIGuide)
	mux.HandleFunc("/api/refresh", s.handleAPIRefresh)
	mux.HandleFunc("/api/refresh/status", s.handleAPIRefreshStatus)
	mux.HandleFunc("/api/sniff/status", s.handleAPISniffStatus)
	mux.HandleFunc("/api/sniff/start", s.handleAPISniffStart)
	mux.HandleFunc("/api/sniff/stop", s.handleAPISniffStop)
	mux.HandleFunc("/api/sniff/candidates", s.handleAPISniffCandidates)
	mux.HandleFunc("/api/sniff/confirm", s.handleAPISniffConfirm)
	mux.HandleFunc("/api/sniff/templates", s.handleAPISniffTemplates)
	mux.HandleFunc("/api/sniff/generate", s.handleAPISniffGenerate)

	go s.cleanupIdleRawHTTPClients()

	s.http = &http.Server{
		Addr:    cfg.HTTPListen,
		Handler: withCORS(withLogging(mux)),
	}

	return s, nil
}

func (s *Server) cleanupIdleRawHTTPClients() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		s.manager.CancelIdleRawHTTPClients(rawHTTPClientTimeout)
	}
}

// ListenAndServe starts the HTTP server.
func (s *Server) ListenAndServe() error {
	log.Printf("HTTP server listening on %s", s.cfg.HTTPListen)
	return s.http.ListenAndServe()
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

func (s *Server) findChannelByID(id string) (apiChannel, bool) {
	for _, ch := range s.apiChannels() {
		if ch.ID == id {
			return ch, true
		}
	}
	return apiChannel{}, false
}

func (s *Server) handleChannelURL(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/channel/")
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "invalid channel id", http.StatusBadRequest)
		return
	}
	ch, ok := s.findChannelByID(id)
	if !ok {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}
	proto, host, port, err := config.ParseStreamURL(ch.URL)
	if err != nil {
		http.Error(w, "invalid channel url", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("mode") == "hls" {
		http.Redirect(w, r, fmt.Sprintf("/hls/%s/%s:%s/index.m3u8", proto, host, port), http.StatusFound)
		return
	}
	accept := r.Header.Get("Accept")
	isBrowser := strings.Contains(accept, "text/html")
	isVLC := strings.Contains(r.UserAgent(), "VLC") || strings.Contains(r.UserAgent(), "Lavf")
	if !isBrowser && (isVLC || accept == "" || strings.Contains(accept, "*/*")) {
		http.Redirect(w, r, fmt.Sprintf("/ts/%s/%s:%s", proto, host, port), http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	playerHTML, err := webAssets.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "player page not found", http.StatusNotFound)
		return
	}
	w.Write(playerHTML)
}

// handleStreamURL handles /udp/<addr>:<port> and /rtp/<addr>:<port> requests.
func (s *Server) handleStreamURL(w http.ResponseWriter, r *http.Request, proto string) {
	// Parse URL path: /udp/239.1.1.1:5000 or /rtp/239.1.1.1:5000
	path := strings.TrimPrefix(r.URL.Path, "/"+proto+"/")
	if path == "" {
		http.Error(w, "missing multicast address", http.StatusBadRequest)
		return
	}

	host, portStr, err := net.SplitHostPort(path)
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid address: %v", err), http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}

	// Check Accept header to determine response type
	accept := r.Header.Get("Accept")
	forceHLS := r.URL.Query().Get("mode") == "hls"
	isBrowser := strings.Contains(accept, "text/html")
	isVLC := strings.Contains(r.UserAgent(), "VLC") || strings.Contains(r.UserAgent(), "Lavf")

	if forceHLS {
		hlsURL := fmt.Sprintf("/hls/%s/%s:%d/index.m3u8", proto, host, port)
		http.Redirect(w, r, hlsURL, http.StatusFound)
		return
	}

	if !isBrowser && (isVLC || accept == "" || strings.Contains(accept, "*/*")) {
		tsURL := fmt.Sprintf("/ts/%s/%s:%d", proto, host, port)
		http.Redirect(w, r, tsURL, http.StatusFound)
		return
	}

	// Serve the player page (it will connect via WebSocket automatically)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	playerHTML, err := webAssets.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "player page not found", http.StatusNotFound)
		return
	}
	w.Write(playerHTML)
}

// handleRawTS streams multicast MPEG-TS bytes directly over HTTP.
func (s *Server) handleRawTS(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/ts/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 {
		http.Error(w, "invalid path, expected /ts/<proto>/<addr>:<port>", http.StatusBadRequest)
		return
	}

	proto := parts[0]
	if proto != "udp" && proto != "rtp" {
		http.Error(w, "invalid protocol, expected udp or rtp", http.StatusBadRequest)
		return
	}

	host, portStr, err := net.SplitHostPort(parts[1])
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid address: %v", err), http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}

	reader, err := multicast.NewReader(host, port, s.cfg.MulticastInterface, s.cfg.SocketBufferSize)
	if err != nil {
		http.Error(w, fmt.Sprintf("create reader: %v", err), http.StatusInternalServerError)
		return
	}
	defer reader.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		<-ctx.Done()
		reader.Close()
	}()
	clientID, ok := s.manager.RegisterRawHTTPClient(stream.RawHTTPClientInfo{
		Proto:      proto,
		Addr:       host,
		Port:       port,
		RemoteAddr: r.RemoteAddr,
		UserAgent:  r.UserAgent(),
		Endpoint:   "/ts",
	}, cancel)
	if !ok {
		http.Error(w, "too many clients", http.StatusServiceUnavailable)
		return
	}
	defer s.manager.UnregisterRawHTTPClient(clientID)

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	var tsBuf []byte
	cleaner := newRawTSCleaner(proto, fmt.Sprintf("%s:%s:%d", proto, host, port))
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		data, err := reader.ReadPacketTimeout(rawTSReadTimeout)
		if err != nil {
			if err == multicast.ErrReadTimeout {
				log.Printf("raw ts %s:%s:%d: no packets for %s, reconnecting", proto, host, port, rawTSReadTimeout)
				newReader, err := multicast.NewReader(host, port, s.cfg.MulticastInterface, s.cfg.SocketBufferSize)
				if err != nil {
					log.Printf("raw ts %s:%s:%d: reconnect failed: %v", proto, host, port, err)
					time.Sleep(time.Second)
					continue
				}
				reader.Close()
				reader = newReader
				continue
			}
			log.Printf("raw ts %s:%s:%d: read error: %v", proto, host, port, err)
			return
		}
		if cleaned := cleaner.feed(data); len(cleaned) > 0 {
			tsBuf = append(tsBuf, cleaned...)
		} else {
			continue
		}

		packets, rest := splitTSPackets(tsBuf, cleaner)
		tsBuf = rest
		packets = cleaner.cleanPackets(packets)
		if len(packets) == 0 {
			continue
		}
		n, err := w.Write(packets)
		if err != nil {
			return
		}
		s.manager.AddRawHTTPClientBytes(clientID, n)
		flusher.Flush()
	}
}

type rawTSCleaner struct {
	proto          string
	label          string
	lastReport     time.Time
	lastRTPSeq     uint16
	hasRTPSeq      bool
	pat            []byte
	pmts           map[uint16][]byte
	pmtPIDs        map[uint16]struct{}
	packetSincePSI int
	diag           rawTSDiagnostics
}

type rawTSDiagnostics struct {
	rtpPackets          uint64
	rtpInvalid          uint64
	rtpDiscontinuity    uint64
	inputBytes          uint64
	outputPackets       uint64
	syncLoss            uint64
	invalidTSPackets    uint64
	transportErrorDrops uint64
	patSeen             uint64
	pmtSeen             uint64
	psiInjected         uint64
}

func newRawTSCleaner(proto, label string) *rawTSCleaner {
	return &rawTSCleaner{
		proto:      proto,
		label:      label,
		lastReport: time.Now(),
		pmts:       make(map[uint16][]byte),
		pmtPIDs:    make(map[uint16]struct{}),
	}
}

func (c *rawTSCleaner) feed(data []byte) []byte {
	c.diag.inputBytes += uint64(len(data))
	if c.proto == "rtp" && !tsutil.LooksLikeTS(data) {
		c.diag.rtpPackets++
		seq, payload, err := stripRTPWithSeq(data)
		if err != nil {
			c.diag.rtpInvalid++
			return nil
		}
		if c.hasRTPSeq && seq != c.lastRTPSeq+1 {
			c.diag.rtpDiscontinuity++
		}
		c.lastRTPSeq = seq
		c.hasRTPSeq = true
		data = payload
	}
	return data
}

func (c *rawTSCleaner) cleanPackets(data []byte) []byte {
	if len(data) == 0 {
		return nil
	}
	out := make([]byte, 0, len(data)+len(c.pat)+len(c.pmts)*188)
	for len(data) >= 188 {
		packet := data[:188]
		data = data[188:]
		if !validTSPacket(packet) {
			c.diag.invalidTSPackets++
			continue
		}
		if packet[1]&0x80 != 0 {
			c.diag.transportErrorDrops++
			continue
		}
		pid := tsPID(packet)
		if pid == 0 {
			c.diag.patSeen++
			c.cachePAT(packet)
		} else if _, ok := c.pmtPIDs[pid]; ok {
			c.diag.pmtSeen++
			c.pmts[pid] = clonePacket(packet)
		}
		if c.packetSincePSI >= 200 {
			psi := c.psiPackets()
			out = append(out, psi...)
			c.diag.psiInjected += uint64(len(psi) / 188)
			c.packetSincePSI = 0
		}
		out = append(out, packet...)
		c.packetSincePSI++
		c.diag.outputPackets++
	}
	c.report()
	return out
}

func (c *rawTSCleaner) report() {
	if time.Since(c.lastReport) < 10*time.Second {
		return
	}
	c.lastReport = time.Now()
	log.Printf("raw ts diag %s: input=%dB rtp=%d rtp_invalid=%d rtp_discontinuity=%d output_packets=%d sync_loss=%d invalid_ts=%d tei_drops=%d pat=%d pmt=%d cached_pmt=%d psi_injected=%d",
		c.label,
		c.diag.inputBytes,
		c.diag.rtpPackets,
		c.diag.rtpInvalid,
		c.diag.rtpDiscontinuity,
		c.diag.outputPackets,
		c.diag.syncLoss,
		c.diag.invalidTSPackets,
		c.diag.transportErrorDrops,
		c.diag.patSeen,
		c.diag.pmtSeen,
		len(c.pmts),
		c.diag.psiInjected,
	)
	c.diag = rawTSDiagnostics{}
}

func (c *rawTSCleaner) cachePAT(packet []byte) {
	c.pat = clonePacket(packet)
	payload := tsPayload(packet)
	if len(payload) == 0 {
		return
	}
	if packet[1]&0x40 != 0 {
		pointer := int(payload[0])
		if len(payload) <= pointer+1 {
			return
		}
		payload = payload[pointer+1:]
	}
	if len(payload) < 12 || payload[0] != 0x00 {
		return
	}
	sectionLength := int(payload[1]&0x0f)<<8 | int(payload[2])
	end := 3 + sectionLength - 4
	if end > len(payload) {
		return
	}
	for i := 8; i+4 <= end; i += 4 {
		program := uint16(payload[i])<<8 | uint16(payload[i+1])
		pid := uint16(payload[i+2]&0x1f)<<8 | uint16(payload[i+3])
		if program != 0 {
			c.pmtPIDs[pid] = struct{}{}
		}
	}
}

func (c *rawTSCleaner) psiPackets() []byte {
	if len(c.pat) == 0 {
		return nil
	}
	out := make([]byte, 0, (1+len(c.pmts))*188)
	out = append(out, c.pat...)
	for _, pmt := range c.pmts {
		out = append(out, pmt...)
	}
	return out
}

func tsPID(packet []byte) uint16 {
	return uint16(packet[1]&0x1f)<<8 | uint16(packet[2])
}

func tsPayload(packet []byte) []byte {
	adaptationFieldControl := (packet[3] >> 4) & 0x03
	if adaptationFieldControl == 1 {
		return packet[4:]
	}
	if adaptationFieldControl != 3 || len(packet) < 5 {
		return nil
	}
	payloadStart := 5 + int(packet[4])
	if payloadStart > len(packet) {
		return nil
	}
	return packet[payloadStart:]
}

func clonePacket(packet []byte) []byte {
	out := make([]byte, 188)
	copy(out, packet[:188])
	return out
}

func stripRTPWithSeq(data []byte) (uint16, []byte, error) {
	if len(data) < tsutil.RTPHeaderMinLen {
		return 0, nil, fmt.Errorf("short rtp packet")
	}
	seq := uint16(data[2])<<8 | uint16(data[3])
	payload, err := tsutil.StripRTP(data)
	if err != nil {
		return 0, nil, err
	}
	return seq, payload, nil
}

func splitTSPackets(data []byte, cleaner *rawTSCleaner) ([]byte, []byte) {
	idx := findTSSync(data)
	if idx < 0 {
		if len(data) > 187 {
			if cleaner != nil {
				cleaner.diag.syncLoss += uint64(len(data) - 187)
			}
			return nil, data[len(data)-187:]
		}
		return nil, data
	}
	if idx > 0 && cleaner != nil {
		cleaner.diag.syncLoss += uint64(idx)
	}

	data = data[idx:]
	packetCount := len(data) / 188
	if packetCount == 0 {
		return nil, data
	}

	out := make([]byte, 0, packetCount*188)
	for i := 0; i < packetCount; i++ {
		packet := data[i*188 : (i+1)*188]
		if validTSPacket(packet) {
			out = append(out, packet...)
		}
	}
	return out, data[packetCount*188:]
}

func findTSSync(data []byte) int {
	for i := 0; i < len(data); i++ {
		if data[i] != 0x47 {
			continue
		}
		if i+188 < len(data) && data[i+188] != 0x47 {
			continue
		}
		if i+376 < len(data) && data[i+376] != 0x47 {
			continue
		}
		return i
	}
	return -1
}

func validTSPackets(data []byte) bool {
	if len(data)%188 != 0 {
		return false
	}
	for i := 0; i < len(data); i += 188 {
		if !validTSPacket(data[i : i+188]) {
			return false
		}
	}
	return true
}

func validTSPacket(packet []byte) bool {
	if len(packet) != 188 || packet[0] != 0x47 {
		return false
	}
	adaptationFieldControl := (packet[3] >> 4) & 0x03
	if adaptationFieldControl == 0 {
		return false
	}
	if adaptationFieldControl == 2 || adaptationFieldControl == 3 {
		adaptationFieldLength := int(packet[4])
		if adaptationFieldLength > 183 {
			return false
		}
		if adaptationFieldControl == 3 && 5+adaptationFieldLength > 188 {
			return false
		}
	}
	return true
}

func parseStreamPath(path, prefix string) (string, string, int, error) {
	path = strings.TrimPrefix(path, prefix)
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 {
		return "", "", 0, fmt.Errorf("invalid path")
	}

	proto := parts[0]
	if proto != "udp" && proto != "rtp" {
		return "", "", 0, fmt.Errorf("invalid protocol, expected udp or rtp")
	}

	host, portStr, err := net.SplitHostPort(parts[1])
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid address: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid port")
	}
	return proto, host, port, nil
}

func (s *Server) ffmpegInputBaseURL(r *http.Request) string {
	if s.cfg.FFmpegInputBaseURL != "" {
		return strings.TrimRight(s.cfg.FFmpegInputBaseURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1" + localListenPort(s.cfg.HTTPListen)
	}
	return scheme + "://" + host
}

func (s *Server) proxyFFmpegWorker(w http.ResponseWriter, r *http.Request, proto, host string, port int, endpoint string) {
	s.proxyFFmpegWorkerPath(w, r, proto, host, port, endpoint, "", "")
}

func (s *Server) proxyFFmpegWorkerPath(w http.ResponseWriter, r *http.Request, proto, host string, port int, endpoint string, suffix string, forcedProfile string) {
	workerBase := strings.TrimRight(s.cfg.FFmpegWorkerURL, "/")
	if workerBase == "" {
		if s.cfg.FFmpegFallbackDirect {
			http.Redirect(w, r, fmt.Sprintf("/ts/%s/%s:%d", proto, host, port), http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "ffmpeg worker not configured", http.StatusServiceUnavailable)
		return
	}

	workerURL, err := url.Parse(workerBase)
	if err != nil || workerURL.Scheme == "" || workerURL.Host == "" {
		http.Error(w, "invalid ffmpeg worker url", http.StatusInternalServerError)
		return
	}
	inputURL := fmt.Sprintf("%s/ts/%s/%s:%d", s.ffmpegInputBaseURL(r), proto, host, port)
	targetPath := fmt.Sprintf("%s/%s/%s:%d", strings.TrimRight(endpoint, "/"), proto, host, port)
	if suffix != "" {
		targetPath += "/" + strings.TrimLeft(suffix, "/")
	}
	proxy := httputil.NewSingleHostReverseProxy(workerURL)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.URL.Path = targetPath
		query := url.Values{}
		query.Set("input", inputURL)
		if forcedProfile != "" {
			query.Set("profile", forcedProfile)
		} else if profile := r.URL.Query().Get("profile"); profile != "" {
			query.Set("profile", profile)
		}
		req.URL.RawQuery = query.Encode()
		req.Host = workerURL.Host
		req.Header.Set("X-Forwarded-Host", r.Host)
		req.Header.Set("X-Forwarded-Proto", "http")
		if r.TLS != nil {
			req.Header.Set("X-Forwarded-Proto", "https")
		}
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, req *http.Request, err error) {
		log.Printf("ffmpeg worker %s %s:%s:%d: %v", endpoint, proto, host, port, err)
		if s.cfg.FFmpegFallbackDirect {
			http.Redirect(w, r, fmt.Sprintf("/ts/%s/%s:%d", proto, host, port), http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "ffmpeg worker unavailable", http.StatusBadGateway)
	}
	proxy.ServeHTTP(w, r)
}

func (s *Server) handleFFmpegRemux(w http.ResponseWriter, r *http.Request) {
	proto, host, port, err := parseStreamPath(r.URL.Path, "/ffmpeg/")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	s.proxyFFmpegWorker(w, r, proto, host, port, "/ffmpeg")
}

func (s *Server) handleTranscode(w http.ResponseWriter, r *http.Request) {
	proto, host, port, err := parseStreamPath(r.URL.Path, "/transcode/")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	s.proxyFFmpegWorker(w, r, proto, host, port, "/transcode")
}

func localListenPort(listen string) string {
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return ":8088"
	}
	return ":" + port
}

// handleWebSocket handles WebSocket upgrade for MSE push.
func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	// Parse URL path: /ws/udp/239.1.1.1:5000 or /ws/rtp/239.1.1.1:5000
	path := strings.TrimPrefix(r.URL.Path, "/ws/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 {
		http.Error(w, "invalid path, expected /ws/<proto>/<addr>:<port>", http.StatusBadRequest)
		return
	}

	proto := parts[0]
	if proto != "udp" && proto != "rtp" {
		http.Error(w, "invalid protocol, expected udp or rtp", http.StatusBadRequest)
		return
	}

	host, portStr, err := net.SplitHostPort(parts[1])
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid address: %v", err), http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}

	handleWS(w, r, s.manager, s.cfg, proto, host, port)
}

// handleHLS serves HLS playlist and segment files.
func (s *Server) handleHLS(w http.ResponseWriter, r *http.Request) {
	s.handleHLSWithProfile(w, r, "/hls/", "")
}

func (s *Server) handleHLSCompat(w http.ResponseWriter, r *http.Request) {
	s.handleHLSWithProfile(w, r, "/hls-compat/", "compat-1080p")
}

func (s *Server) handleHLSFMP4(w http.ResponseWriter, r *http.Request) {
	s.handleHLSWithProfile(w, r, "/hls-fmp4/", "remux-fmp4")
}

func (s *Server) handleHLSWithProfile(w http.ResponseWriter, r *http.Request, prefix string, profile string) {
	// Parse URL: /hls/udp/239.1.1.1:5000/index.m3u8 or /hls/udp/239.1.1.1:5000/seg0.ts
	path := strings.TrimPrefix(r.URL.Path, prefix)
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	proto := parts[0]
	if proto != "udp" && proto != "rtp" {
		http.Error(w, "invalid protocol, expected udp or rtp", http.StatusBadRequest)
		return
	}
	addrPart := parts[1]

	idx := strings.Index(addrPart, "/")
	var hostPort, file string
	if idx >= 0 {
		hostPort = addrPart[:idx]
		file = addrPart[idx+1:]
	} else {
		hostPort = addrPart
	}

	host, portStr, err := net.SplitHostPort(hostPort)
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid address: %v", err), http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}
	if s.cfg.FFmpegWorkerURL != "" {
		s.proxyFFmpegWorkerPath(w, r, proto, host, port, "/hls", file, profile)
		return
	}

	st, err := s.manager.GetOrCreate(proto, host, port, s.cfg.MulticastInterface)
	if err != nil {
		http.Error(w, fmt.Sprintf("stream error: %v", err), http.StatusInternalServerError)
		return
	}

	_ = r.URL.Query().Get("_HLS_msn")
	_ = r.URL.Query().Get("_HLS_part")

	if file == "" || file == "index.m3u8" {
		hls := st.HLSMuxer()
		if hls == nil {
			http.Error(w, "HLS not available", http.StatusServiceUnavailable)
			return
		}

		playlist := hls.Playlist()
		if playlist == nil {
			select {
			case <-hls.NotifyCh():
				playlist = hls.Playlist()
			case <-r.Context().Done():
				return
			}
		}

		if playlist == nil {
			http.Error(w, "no data yet", http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write(playlist)
		return
	}

	hls := st.HLSMuxer()
	if hls == nil {
		http.Error(w, "HLS not available", http.StatusServiceUnavailable)
		return
	}

	segmentPath := hls.Dir() + "/" + file
	http.ServeFile(w, r, segmentPath)
}

// handleM3U generates an M3U playlist from configured channel mappings.
func (s *Server) handleM3U(w http.ResponseWriter, r *http.Request) {
	s.writeM3U(w, r, "")
}

func (s *Server) handleHLSM3U(w http.ResponseWriter, r *http.Request) {
	s.writeM3U(w, r, "/hls")
}

func (s *Server) handleHLSCompatM3U(w http.ResponseWriter, r *http.Request) {
	s.writeM3U(w, r, "/hls-compat")
}

func (s *Server) handleHLSFMP4M3U(w http.ResponseWriter, r *http.Request) {
	s.writeM3U(w, r, "/hls-fmp4")
}

func (s *Server) writeM3U(w http.ResponseWriter, r *http.Request, pathPrefix string) {
	w.Header().Set("Content-Type", "audio/x-mpegurl")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	w.Write([]byte("#EXTM3U\n"))

	host := r.Host

	channels := s.configuredChannels()

	for _, ch := range channels {
		proto, addr, port, err := config.ParseStreamURL(ch.URL)
		if err != nil {
			continue
		}

		extInf := fmt.Sprintf("#EXTINF:-1")
		if ch.ID != "" {
			extInf += fmt.Sprintf(" tvg-id=\"%s\"", ch.ID)
		}
		if ch.Name != "" {
			extInf += fmt.Sprintf(" tvg-name=\"%s\"", ch.Name)
		}
		if ch.Logo != "" {
			extInf += fmt.Sprintf(" tvg-logo=\"%s\"", absoluteURL(r, proxiedLogoURL(ch.Logo)))
		}
		extInf += fmt.Sprintf(" group-title=\"IPTV\",%s", ch.Name)

		url := fmt.Sprintf("http://%s%s/%s/%s:%s", host, pathPrefix, proto, addr, port)
		if pathPrefix == "/hls" || pathPrefix == "/hls-compat" || pathPrefix == "/hls-fmp4" {
			url += "/index.m3u8"
		}
		if ch.ID != "" {
			url += fmt.Sprintf("?channelId=%s", ch.ID)
		}

		w.Write([]byte(extInf + "\n"))
		w.Write([]byte(url + "\n"))
	}
}

// handleEPG generates an XMLTV guide from external EPG JSON files.
func (s *Server) handleEPG(w http.ResponseWriter, r *http.Request) {
	if s.cfg.PlaylistJSON == "" {
		http.Error(w, "playlist_json is not configured", http.StatusServiceUnavailable)
		return
	}
	xmltv, err := config.BuildXMLTV(s.cfg.PlaylistJSON, s.cfg.EPGDir)
	if err != nil {
		log.Printf("build epg xml: %v", err)
		http.Error(w, "EPG not available", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Write(xmltv)
}

type apiChannel struct {
	Category string                `json:"category,omitempty"`
	ID       string                `json:"id,omitempty"`
	Logo     string                `json:"logo,omitempty"`
	Name     string                `json:"name"`
	URL      string                `json:"url"`
	Programs []config.GuideProgram `json:"programs,omitempty"`
}

type apiGuide struct {
	Date     string       `json:"date"`
	Start    string       `json:"start"`
	End      string       `json:"end"`
	Channels []apiChannel `json:"channels"`
}

// handleAPIStreams returns active stream information as JSON.
func (s *Server) handleAPIStreams(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	streams := s.manager.ActiveStreams()
	json.NewEncoder(w).Encode(streams)
}

// handleAPIChannels returns configured channels as JSON.
func (s *Server) handleAPIChannels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	channels := s.apiChannels()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(channels)
}

// handleAPIGuide returns guide data grouped by channel for one local date.
func (s *Server) handleAPIGuide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	date := r.URL.Query().Get("date")
	var day time.Time
	var err error
	if date == "" {
		now := time.Now()
		day = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		date = day.Format("2006-01-02")
	} else {
		day, err = time.ParseInLocation("2006-01-02", date, time.Local)
		if err != nil {
			http.Error(w, "invalid date", http.StatusBadRequest)
			return
		}
	}
	dayEnd := day.Add(24 * time.Hour)

	channels := s.apiChannels()
	if s.cfg.EPGDir != "" {
		for i := range channels {
			id := channels[i].ID
			if id == "" || strings.ContainsAny(id, `/\\`) {
				continue
			}
			programs, err := config.LoadGuidePrograms(filepath.Join(s.cfg.EPGDir, id+"_epg.json"), id, day, dayEnd)
			if err != nil {
				continue
			}
			channels[i].Programs = programs
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(apiGuide{
		Date:     date,
		Start:    day.Format("2006-01-02"),
		End:      dayEnd.Format("2006-01-02"),
		Channels: channels,
	})
}

func (s *Server) configuredChannels() []config.ChannelMapping {
	channels := s.cfg.Channels
	if s.cfg.PlaylistJSON != "" {
		loaded, err := config.LoadPlaylistJSON(s.cfg.PlaylistJSON)
		if err != nil {
			log.Printf("load playlist_json %s: %v", s.cfg.PlaylistJSON, err)
		} else {
			channels = loaded
		}
	}
	return channels
}

func proxiedLogoPath(raw string) string {
	if !proxyableLogoURL(raw) {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "/icon/" + hex.EncodeToString(sum[:])
}

func proxiedLogoURL(raw string) string {
	return proxiedLogoPath(raw)
}

func absoluteURL(r *http.Request, path string) string {
	if !strings.HasPrefix(path, "/") {
		return path
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded == "http" || forwarded == "https" {
		scheme = forwarded
	}
	return scheme + "://" + r.Host + path
}

func proxyableLogoURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func (s *Server) logoURLByProxyKey(key string) (string, bool) {
	for _, ch := range s.configuredChannels() {
		if ch.Logo == "" || !proxyableLogoURL(ch.Logo) {
			continue
		}
		if strings.TrimPrefix(proxiedLogoPath(ch.Logo), "/icon/") == key {
			return ch.Logo, true
		}
	}
	return "", false
}

func (s *Server) handleIconProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/icon/")
	if !safeIconKey(key) {
		http.Error(w, "invalid icon id", http.StatusBadRequest)
		return
	}
	logoURL, ok := s.logoURLByProxyKey(key)
	if !ok {
		http.Error(w, "icon not found", http.StatusNotFound)
		return
	}

	cachePath := filepath.Join(os.TempDir(), "multicast-relay", "icon-cache", key)
	if info, err := os.Stat(cachePath); err == nil && time.Since(info.ModTime()) < iconCacheMaxAge {
		serveCachedIcon(w, r, cachePath)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), iconFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, logoURL, nil)
	if err != nil {
		http.Error(w, "invalid icon url", http.StatusBadRequest)
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if _, statErr := os.Stat(cachePath); statErr == nil {
			serveCachedIcon(w, r, cachePath)
			return
		}
		http.Error(w, "fetch icon failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		http.Error(w, "fetch icon failed", http.StatusBadGateway)
		return
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, iconMaxBytes+1))
	if err != nil {
		http.Error(w, "read icon failed", http.StatusBadGateway)
		return
	}
	if len(data) > iconMaxBytes {
		http.Error(w, "icon too large", http.StatusBadGateway)
		return
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err == nil {
		if writeErr := os.WriteFile(cachePath, data, 0644); writeErr != nil {
			log.Printf("cache icon %s: %v", key, writeErr)
		}
	} else {
		log.Printf("create icon cache dir: %v", err)
	}
	serveIconBytes(w, r, data)
}

func safeIconKey(key string) bool {
	if len(key) != sha256.Size*2 {
		return false
	}
	for _, r := range key {
		if (r >= 'a' && r <= 'f') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func serveCachedIcon(w http.ResponseWriter, r *http.Request, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, "read cached icon failed", http.StatusInternalServerError)
		return
	}
	serveIconBytes(w, r, data)
}

func serveIconBytes(w http.ResponseWriter, r *http.Request, data []byte) {
	contentType := http.DetectContentType(data)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		return
	}
	w.Write(data)
}

func (s *Server) apiChannels() []apiChannel {
	channels := s.configuredChannels()
	result := make([]apiChannel, 0, len(channels))
	for _, ch := range channels {
		result = append(result, apiChannel{
			Category: ch.Category,
			ID:       ch.ID,
			Logo:     proxiedLogoURL(ch.Logo),
			Name:     ch.Name,
			URL:      ch.URL,
		})
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Category != result[j].Category {
			return result[i].Category < result[j].Category
		}
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].ID < result[j].ID
	})
	return result
}

// handleAPIClients returns raw HTTP streaming clients as JSON.
func (s *Server) handleAPIClients(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(s.manager.RawHTTPClients())
}

// handleAPIKickClient disconnects one raw HTTP streaming client.
func (s *Server) handleAPIKickClient(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	id := r.URL.Query().Get("id")
	if id == "" {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
			id = req.ID
		}
	}
	if id == "" {
		http.Error(w, "missing client id", http.StatusBadRequest)
		return
	}
	if !s.manager.KickRawHTTPClient(id) {
		http.Error(w, "client not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAPIRefreshStatus returns playlist/EPG refresh status.
func (s *Server) handleAPIRefreshStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(s.refresher.Status())
}

// handleAPIRefresh starts one playlist/EPG refresh in the background.
func (s *Server) handleAPIRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	go s.refresher.RunOnce(context.Background())
	w.WriteHeader(http.StatusAccepted)
}

// handleAPISniffStatus returns the current HTTP sniffing status.
func (s *Server) handleAPISniffStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.sniffer.Status())
}

func (s *Server) handleAPISniffStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.sniffer.Start(context.Background()); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleAPISniffStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.sniffer.Stop()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAPISniffCandidates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Query().Get("id")
	w.Header().Set("Content-Type", "application/json")
	if id != "" {
		if !safeSniffID(id) {
			http.Error(w, "invalid id", http.StatusBadRequest)
			return
		}
		record, ok := s.sniffer.Candidate(id)
		if !ok {
			http.Error(w, "candidate not found", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(record)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"candidates": s.sniffer.Candidates()})
}

func (s *Server) handleAPISniffConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req sniff.ConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if !safeSniffID(req.ID) {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	if err := s.sniffer.Confirm(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAPISniffTemplates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"templates": s.sniffer.Templates()})
}

func (s *Server) handleAPISniffGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req sniff.GenerateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	result, err := s.sniffer.Generate(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func safeSniffID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

// handleAPIStats returns global statistics.
func (s *Server) handleAPIStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	streams := s.manager.ActiveStreams()

	totalBytes := uint64(0)
	totalClients := 0
	for _, st := range streams {
		totalBytes += st.BytesRead
		totalClients += st.SubscriberCount
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"serviceRunning":      true,
		"activeStreams":       len(streams),
		"totalBytes":          totalBytes,
		"totalClients":        totalClients,
		"rawHTTPClients":      s.manager.RawHTTPClientCount(),
		"maxClients":          s.cfg.MaxClients,
		"maxClientsPerStream": s.cfg.MaxClientsPerStream,
		"multicastInterface":  s.cfg.MulticastInterface,
		"playlistJSON":        s.cfg.PlaylistJSON,
		"epgDir":              s.cfg.EPGDir,
		"listenAddr":          s.cfg.HTTPListen,
		"rawFlushSize":        s.cfg.RawFlushSize,
		"rawFlushIntervalMS":  s.cfg.RawFlushIntervalMS,
	})
}

// withLogging logs each HTTP request.
func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s %s", r.Method, r.URL.Path, r.RemoteAddr)
		next.ServeHTTP(w, r)
	})
}

// withCORS adds CORS headers for browser access.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Ensure internal imports are used
var _ = fmt.Sprintf
