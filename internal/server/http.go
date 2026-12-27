package server

import (
	"bytes"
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
	"sync"
	"time"

	"multicast-relay/internal/codec"
	"multicast-relay/internal/codecscan"
	"multicast-relay/internal/config"
	"multicast-relay/internal/igmpproxy"
	"multicast-relay/internal/provider"
	"multicast-relay/internal/refresh"
	"multicast-relay/internal/sniff"
	"multicast-relay/internal/stream"
	"multicast-relay/internal/transcode"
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
	http       *http.Server
	cfg        *config.Config
	manager    *stream.Manager
	refresher  *refresh.Refresher
	sniffer    *sniff.Manager
	scanner    *codecscan.Scanner
	providers  *provider.ScriptRuntime
	igmp       *igmpproxy.Proxy
	transcoder *transcode.Manager
	rawHub     *rawTSHub
	replayKey  []byte

	profileSyncMu       sync.Mutex
	profileSyncHashes   map[string]string
	profileSyncInFlight map[string]*profileSyncCall

	workerClientsMu sync.Mutex
	workerClients   map[string]*workerClient
}

type workerClient struct {
	id          string
	baseURL     string
	remoteAddr  string
	connectedAt time.Time
	lastHash    string
	send        chan workerEvent
}

type workerEvent struct {
	event string
	data  []byte
	hash  string
}

type profileSyncCall struct {
	done chan struct{}
	err  error
}

func newProviderRuntime(cfg *config.Config) *provider.ScriptRuntime {
	scripts, err := provider.LoadScripts(cfg.ProviderDir)
	if err != nil {
		log.Printf("load providers from %s: %v", cfg.ProviderDir, err)
		return provider.NewScriptRuntime(nil)
	}
	return provider.NewScriptRuntime(scripts)
}

// New creates a new HTTP server with all routes configured.
func New(cfg *config.Config, manager *stream.Manager, refresher *refresh.Refresher, sniffer *sniff.Manager, scanner *codecscan.Scanner, providers *provider.ScriptRuntime, igmp *igmpproxy.Proxy, transcoder *transcode.Manager) (*Server, error) {
	if providers == nil {
		providers = newProviderRuntime(cfg)
	}
	s := &Server{
		cfg:                 cfg,
		manager:             manager,
		refresher:           refresher,
		sniffer:             sniffer,
		scanner:             scanner,
		providers:           providers,
		igmp:                igmp,
		transcoder:          transcoder,
		rawHub:              newRawTSHub(),
		replayKey:           newReplaySigningKey(),
		profileSyncHashes:   make(map[string]string),
		profileSyncInFlight: make(map[string]*profileSyncCall),
		workerClients:       make(map[string]*workerClient),
	}

	mux := http.NewServeMux()

	// Static web player assets
	webFS, err := fs.Sub(webAssets, "web")
	if err != nil {
		return nil, fmt.Errorf("embed web assets: %w", err)
	}
	staticHandler := http.FileServer(http.FS(webFS))
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/channel/", s.handleChannelURL)
	mux.HandleFunc("/icon/", s.handleIconProxy)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.maybeHandleDynamicProfile(w, r) {
			return
		}
		staticHandler.ServeHTTP(w, r)
	})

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

	// Replay & Catchup proxy (Hunan Telecom / Provider replay HLS & TS)
	mux.HandleFunc("/replay/", s.handleReplay)
	mux.HandleFunc("/catchup/", s.handleCatchup)

	// M3U playlists and XMLTV EPG (Jellyfin & VLC)
	mux.HandleFunc("/playlist.m3u", s.handleM3U)
	mux.HandleFunc("/playlist-ffmpeg.m3u", func(w http.ResponseWriter, r *http.Request) {
		s.writeM3U(w, r, "/ffmpeg")
	})
	mux.HandleFunc("/playlist-transcode.m3u", func(w http.ResponseWriter, r *http.Request) {
		s.writeM3U(w, r, "/transcode")
	})
	mux.HandleFunc("/playlist-hls.m3u", s.handleHLSM3U)
	mux.HandleFunc("/playlist-replay.m3u", s.handleReplayM3U)
	mux.HandleFunc("/channels.json", s.handleChannelsJSON)
	mux.HandleFunc("/epg.xml", s.handleEPG)

	for _, profile := range s.ffmpegProfiles() {
		path := "/" + profile.Name + ".m3u"
		profileName := profile.Name
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			s.writeM3U(w, r, "/"+profileName)
		})
	}

	// API endpoints
	mux.HandleFunc("/api/streams", s.handleAPIStreams)
	mux.HandleFunc("/api/stats", s.handleAPIStats)
	mux.HandleFunc("/api/clients", s.handleAPIClients)
	mux.HandleFunc("/api/clients/kick", s.handleAPIKickClient)
	mux.HandleFunc("/api/channels", s.handleAPIChannels)
	mux.HandleFunc("/api/guide", s.handleAPIGuide)
	mux.HandleFunc("/api/ffmpeg/capabilities", s.handleAPIFFmpegCapabilities)
	mux.HandleFunc("/api/ffmpeg/profiles", s.handleAPIFFmpegProfiles)
	mux.HandleFunc("/api/ffmpeg/jobs", s.handleAPIFFmpegJobs)
	mux.HandleFunc("/api/igmp/status", s.handleAPIIGMPStatus)
	mux.HandleFunc("/api/igmp/start", s.handleAPIIGMPStart)
	mux.HandleFunc("/api/igmp/stop", s.handleAPIIGMPStop)
	mux.HandleFunc("/api/jellyfin/info", s.handleAPIJellyfinInfo)
	mux.HandleFunc("/api/strm/sync", s.handleAPISTRMSync)
	mux.HandleFunc("/api/workers/register", s.handleAPIWorkerRegister)
	mux.HandleFunc("/api/workers/events", s.handleAPIWorkerEvents)
	mux.HandleFunc("/api/refresh", s.handleAPIRefresh)
	mux.HandleFunc("/api/refresh/status", s.handleAPIRefreshStatus)
	mux.HandleFunc("/api/providers", s.handleAPIProviders)
	mux.HandleFunc("/api/providers/reload", s.handleAPIProvidersReload)
	mux.HandleFunc("/api/providers/", s.handleAPIProvider)
	mux.HandleFunc("/api/iptv/", s.handleAPIIPTV)
	mux.HandleFunc("/api/sniff/status", s.handleAPISniffStatus)
	mux.HandleFunc("/api/sniff/start", s.handleAPISniffStart)
	mux.HandleFunc("/api/sniff/stop", s.handleAPISniffStop)
	mux.HandleFunc("/api/sniff/credentials", s.handleAPISniffCredentials)
	mux.HandleFunc("/api/sniff/import", s.handleAPISniffImport)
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

// handleRawTS streams multicast MPEG-TS bytes over HTTP via the shared keyframe-buffered hub
// so clients (Jellyfin, VLC, local VAAPI transcoder) get instant first-frame startup.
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

	s.serveRawTS(w, r, proto, host, port, "/ts")
}

func (s *Server) serveRawTS(w http.ResponseWriter, r *http.Request, proto, host string, port int, endpoint string) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	clientID, ok := s.manager.RegisterRawHTTPClient(stream.RawHTTPClientInfo{
		Proto:      proto,
		Addr:       host,
		Port:       port,
		RemoteAddr: r.RemoteAddr,
		UserAgent:  r.UserAgent(),
		Endpoint:   endpoint,
	}, cancel)
	if !ok {
		http.Error(w, "too many clients", http.StatusServiceUnavailable)
		return
	}
	defer s.manager.UnregisterRawHTTPClient(clientID)

	hubStream, sub, burst, err := s.rawHub.Subscribe(proto, host, port, s.cfg.MulticastInterface, s.cfg.SocketBufferSize)
	if err != nil {
		http.Error(w, fmt.Sprintf("create reader: %v", err), http.StatusInternalServerError)
		return
	}
	defer hubStream.Unsubscribe(sub)

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)

	if len(burst) > 0 {
		n, err := w.Write(burst)
		if err != nil {
			return
		}
		s.manager.AddRawHTTPClientBytes(clientID, n)
	}
	flusher.Flush()

	for {
		select {
		case <-ctx.Done():
			return
		case packets, ok := <-sub.ch:
			if !ok {
				return
			}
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

func (s *Server) lookupScanByStream(proto, host string, port int) (codecscan.Result, bool) {
	if s.scanner == nil {
		return codecscan.Result{}, false
	}
	return s.scanner.Lookup(fmt.Sprintf("%s://%s:%d", proto, host, port))
}

func (s *Server) proxyFFmpegWorker(w http.ResponseWriter, r *http.Request, proto, host string, port int, endpoint string) {
	s.proxyFFmpegWorkerPath(w, r, proto, host, port, endpoint, "", "", "")
}

func (s *Server) proxyFFmpegWorkerPath(w http.ResponseWriter, r *http.Request, proto, host string, port int, endpoint string, suffix string, forcedProfile string, workerOverride string) {
	s.proxyFFmpegWorkerPathRetry(w, r, proto, host, port, endpoint, suffix, forcedProfile, workerOverride, false)
}

func (s *Server) proxyFFmpegWorkerPathRetry(w http.ResponseWriter, r *http.Request, proto, host string, port int, endpoint string, suffix string, forcedProfile string, workerOverride string, retried bool) {
	workerBase := strings.TrimRight(workerOverride, "/")
	if workerBase == "" {
		workerBase = strings.TrimRight(s.cfg.FFmpegWorkerURL, "/")
	}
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
		requestedProfile := forcedProfile
		if requestedProfile == "" {
			requestedProfile = r.URL.Query().Get("profile")
		}
		if requestedProfile != "" {
			query.Set("profile", requestedProfile)
		}
		if scan, ok := s.lookupScanByStream(proto, host, port); ok && scan.Status == codecscan.StatusOK && scan.Codec != nil {
			if scan.Codec.VideoCodec != "" {
				query.Set("source_video_codec", scan.Codec.VideoCodec)
			}
			if scan.Codec.AudioCodec != "" {
				query.Set("source_audio_codec", scan.Codec.AudioCodec)
			}
			if scan.Codec.Width > 0 {
				query.Set("source_width", strconv.Itoa(scan.Codec.Width))
			}
			if scan.Codec.Height > 0 {
				query.Set("source_height", strconv.Itoa(scan.Codec.Height))
			}
			if scan.Codec.Interlaced {
				query.Set("source_interlaced", "1")
			}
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
		s.invalidateProfileSync(workerBase)
		log.Printf("ffmpeg worker %s %s:%s:%d: %v", endpoint, proto, host, port, err)
		if s.cfg.FFmpegFallbackDirect {
			http.Redirect(w, r, fmt.Sprintf("/ts/%s/%s:%d", proto, host, port), http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "ffmpeg worker unavailable", http.StatusBadGateway)
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		requestedProfile := forcedProfile
		if requestedProfile == "" {
			requestedProfile = r.URL.Query().Get("profile")
		}
		if retried || requestedProfile == "" || resp.StatusCode < 400 || endpoint != "/hls" {
			return nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if !isProfileWorkerError(resp.StatusCode, body) {
			resp.Body = io.NopCloser(bytes.NewReader(body))
			resp.ContentLength = int64(len(body))
			return nil
		}
		log.Printf("ffmpeg worker profile sync retry worker=%s profile=%s status=%d body=%q", workerBase, requestedProfile, resp.StatusCode, strings.TrimSpace(string(body)))
		s.invalidateProfileSync(workerBase)
		if !s.pushProfilesToConnectedWorker(workerBase, true) {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if err := s.forceSyncProfilesToWorker(ctx, workerBase); err != nil {
				resp.Body = io.NopCloser(bytes.NewReader(body))
				resp.ContentLength = int64(len(body))
				log.Printf("sync ffmpeg profiles to %s: %v", workerBase, err)
				return nil
			}
		} else {
			time.Sleep(200 * time.Millisecond)
		}
		resp.Request = resp.Request.Clone(resp.Request.Context())
		resp.Request.Header.Set("X-IPTV-Profile-Retry", "1")
		return fmt.Errorf("retry profile-bound worker request")
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, req *http.Request, err error) {
		if retried || req.Header.Get("X-IPTV-Profile-Retry") != "1" {
			s.invalidateProfileSync(workerBase)
			log.Printf("ffmpeg worker %s %s:%s:%d: %v", endpoint, proto, host, port, err)
			if s.cfg.FFmpegFallbackDirect {
				http.Redirect(w, r, fmt.Sprintf("/ts/%s/%s:%d", proto, host, port), http.StatusTemporaryRedirect)
				return
			}
			http.Error(w, "ffmpeg worker unavailable", http.StatusBadGateway)
			return
		}
		s.proxyFFmpegWorkerPathRetry(w, r, proto, host, port, endpoint, suffix, forcedProfile, workerOverride, true)
	}
	proxy.ServeHTTP(w, r)
}

func isProfileWorkerError(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusNotFound && status != http.StatusBadGateway {
		return false
	}
	text := strings.ToLower(string(body))
	return strings.Contains(text, "profile") || strings.Contains(text, "unknown hls")
}

func isLocalWorker(workerURL string) bool {
	trimmed := strings.TrimSpace(workerURL)
	return trimmed == "" || strings.EqualFold(trimmed, "local")
}

func (s *Server) localTSInputURL(proto, host string, port int) string {
	return fmt.Sprintf("http://127.0.0.1%s/ts/%s/%s:%d", localListenPort(s.cfg.HTTPListen), proto, host, port)
}

func (s *Server) sourceInterlaced(proto, host string, port int) bool {
	if scan, ok := s.lookupScanByStream(proto, host, port); ok && scan.Status == codecscan.StatusOK && scan.Codec != nil {
		return scan.Codec.Interlaced
	}
	return false
}

func (s *Server) handleFFmpegRemux(w http.ResponseWriter, r *http.Request) {
	proto, host, port, err := parseStreamPath(r.URL.Path, "/ffmpeg/")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if isLocalWorker(s.cfg.FFmpegWorkerURL) && s.transcoder != nil && s.transcoder.Available() {
		sourceLabel := fmt.Sprintf("%s:%s:%d", proto, host, port)
		s.transcoder.ServeRemuxTS(w, r, sourceLabel, s.localTSInputURL(proto, host, port))
		return
	}
	s.proxyFFmpegWorker(w, r, proto, host, port, "/ffmpeg")
}

func isUHDText(text string) bool {
	upper := strings.ToUpper(text)
	return strings.Contains(upper, "4K") || strings.Contains(upper, "UHD") || strings.Contains(text, "超高清")
}

func (s *Server) isUHDCodec(proto, host string, port int) bool {
	if scan, ok := s.lookupScanByStream(proto, host, port); ok && scan.Status == codecscan.StatusOK && scan.Codec != nil {
		vc := strings.ToLower(strings.TrimSpace(scan.Codec.VideoCodec))
		if vc == "hevc" || vc == "h265" || scan.Codec.Width >= 3000 {
			return true
		}
	}
	return false
}

func (s *Server) isUHDChannel(ch config.ChannelMapping, proto, host string, port int) bool {
	if isUHDText(ch.Name) || isUHDText(ch.Category) {
		return true
	}
	return s.isUHDCodec(proto, host, port)
}

func (s *Server) isUHDStream(proto, host string, port int) bool {
	if s.isUHDCodec(proto, host, port) {
		return true
	}
	target := fmt.Sprintf("%s://%s:%d", proto, host, port)
	for _, ch := range s.configuredChannels() {
		if strings.EqualFold(strings.TrimSpace(ch.URL), target) {
			if isUHDText(ch.Name) || isUHDText(ch.Category) {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleTranscode(w http.ResponseWriter, r *http.Request) {
	proto, host, port, err := parseStreamPath(r.URL.Path, "/transcode/")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	explicitProfile := strings.TrimSpace(r.URL.Query().Get("profile"))
	// Smart 4K passthrough: unless a specific transcode profile is explicitly requested,
	// serve 4K/UHD/HEVC channels directly as lossless original MPEG-TS so 4K quality is preserved.
	if explicitProfile == "" && s.isUHDStream(proto, host, port) {
		log.Printf("transcode smart passthrough (4K/HEVC original): %s://%s:%d", proto, host, port)
		s.serveRawTS(w, r, proto, host, port, "/transcode(4k-passthrough)")
		return
	}
	profileName := explicitProfile
	if profileName == "" {
		profileName = "hls-h264-1080p-mpegts"
	}
	profile, ok := s.profileForName(profileName)
	workerURL := s.cfg.FFmpegWorkerURL
	if ok && profile.WorkerURL != "" {
		workerURL = profile.WorkerURL
	}
	if isLocalWorker(workerURL) && s.transcoder != nil && s.transcoder.Available() {
		if !ok {
			profile = config.FFmpegProfile{Enabled: true, Name: profileName}
		}
		sourceLabel := fmt.Sprintf("%s:%s:%d", proto, host, port)
		s.transcoder.ServeTranscodeTS(w, r, sourceLabel, s.localTSInputURL(proto, host, port), profile, s.sourceInterlaced(proto, host, port))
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
	s.handleHLSWithProfile(w, r, "/hls-compat/", "hls-h264-1080p-mpegts")
}

func (s *Server) handleHLSFMP4(w http.ResponseWriter, r *http.Request) {
	s.handleHLSWithProfile(w, r, "/hls-fmp4/", "hls-remux-fmp4")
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
	requestedProfile := profile
	if requestedProfile == "" {
		requestedProfile = r.URL.Query().Get("profile")
	}
	if requestedProfile != "" {
		profileConfig, ok := s.profileForName(requestedProfile)
		if !ok {
			http.Error(w, "ffmpeg profile not configured", http.StatusNotFound)
			return
		}
		workerURL := s.workerURLForProfile(profileConfig)
		if isLocalWorker(workerURL) {
			if s.transcoder != nil && s.transcoder.Available() {
				sourceLabel := fmt.Sprintf("%s:%s:%d", proto, host, port)
				s.transcoder.ServeHLS(w, r, sourceLabel, s.localTSInputURL(proto, host, port), file, profileConfig, s.sourceInterlaced(proto, host, port))
				return
			}
			http.Error(w, "ffmpeg transcoder not available", http.StatusServiceUnavailable)
			return
		}
		// Worker profiles are synced over the worker-initiated management channel.
		s.proxyFFmpegWorkerPath(w, r, proto, host, port, "/hls", file, requestedProfile, workerURL)
		return
	}
	if !isLocalWorker(s.cfg.FFmpegWorkerURL) {
		s.proxyFFmpegWorkerPath(w, r, proto, host, port, "/hls", file, "", "")
		return
	}
	if s.transcoder != nil && s.transcoder.Available() {
		defaultProfile, _ := s.profileForName("hls-h264-1080p-mpegts")
		if defaultProfile.Name == "" {
			defaultProfile = config.FFmpegProfile{Enabled: true, Name: "hls-h264-1080p-mpegts", HLSSegmentType: "mpegts", HLSSegmentExt: ".ts"}
		}
		sourceLabel := fmt.Sprintf("%s:%s:%d", proto, host, port)
		s.transcoder.ServeHLS(w, r, sourceLabel, s.localTSInputURL(proto, host, port), file, defaultProfile, s.sourceInterlaced(proto, host, port))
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

func (s *Server) writeM3U(w http.ResponseWriter, r *http.Request, pathPrefix string) {
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded == "http" || forwarded == "https" {
		scheme = forwarded
	}
	host := r.Host
	baseURL := fmt.Sprintf("%s://%s", scheme, host)

	w.Write([]byte(fmt.Sprintf("#EXTM3U x-tvg-url=\"%s/epg.xml\"\n", baseURL)))

	channels := s.configuredChannels()

	// Default /playlist.m3u uses direct /ts/ streams so Jellyfin & VLC never hit 302 redirects.
	streamPrefix := pathPrefix
	if streamPrefix == "" {
		streamPrefix = "/ts"
	}

	for _, ch := range channels {
		proto, addr, port, err := config.ParseStreamURL(ch.URL)
		if err != nil {
			continue
		}

		extInf := "#EXTINF:-1"
		if ch.ID != "" {
			extInf += fmt.Sprintf(" tvg-id=\"%s\"", ch.ID)
		}
		if ch.Number != "" {
			extInf += fmt.Sprintf(" tvg-chno=\"%s\"", ch.Number)
		}
		if ch.Name != "" {
			extInf += fmt.Sprintf(" tvg-name=\"%s\"", ch.Name)
		}
		if ch.Logo != "" {
			extInf += fmt.Sprintf(" tvg-logo=\"%s\"", absoluteURL(r, proxiedLogoURL(ch.Logo)))
		}
		if ch.HasCatchup && ch.ID != "" {
			catchupSource := fmt.Sprintf("%s/catchup/%s/${(b)yyyyMMddHHmmss}/${(e)yyyyMMddHHmmss}.m3u8", baseURL, ch.ID)
			extInf += fmt.Sprintf(" catchup=\"default\" catchup-days=\"7\" catchup-source=\"%s\"", catchupSource)
		}
		group := config.PrimaryCategory(ch.Category)
		extInf += fmt.Sprintf(" group-title=\"%s\",%s", group, ch.Name)

		streamURL := fmt.Sprintf("%s%s/%s/%s:%s", baseURL, streamPrefix, proto, addr, port)
		if pathPrefix == "/hls" || strings.HasPrefix(pathPrefix, "/hls-") {
			streamURL += "/index.m3u8"
		}

		w.Write([]byte(extInf + "\n"))
		w.Write([]byte(streamURL + "\n"))
	}
}

// handleChannelsJSON returns configured channel mappings in the new channels.json shape.
func (s *Server) handleChannelsJSON(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	channels := make([]provider.Channel, 0, len(s.configuredChannels()))
	for _, ch := range s.configuredChannels() {
		channels = append(channels, provider.Channel{ID: ch.ID, Name: ch.Name, Logo: ch.Logo, Group: ch.Category, URL: ch.URL})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodHead {
		return
	}
	if err := provider.WriteChannelsJSON(w, channels); err != nil {
		log.Printf("write channels json: %v", err)
	}
}

// handleEPG generates an XMLTV guide from external EPG JSON files with local timezone (+0800)
// and router-proxied channel icons for Jellyfin compatibility.
func (s *Server) handleEPG(w http.ResponseWriter, r *http.Request) {
	if s.cfg.PlaylistJSON == "" {
		http.Error(w, "playlist_json is not configured", http.StatusServiceUnavailable)
		return
	}
	includeAll := r.URL.Query().Get("all") == "1"
	iconResolver := func(raw string) string {
		return absoluteURL(r, proxiedLogoURL(raw))
	}
	xmltv, err := config.BuildXMLTVWithOptions(s.cfg.PlaylistJSON, s.cfg.EPGDir, iconResolver, includeAll)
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
	Category           string                `json:"category,omitempty"`
	ID                 string                `json:"id,omitempty"`
	Logo               string                `json:"logo,omitempty"`
	Name               string                `json:"name"`
	URL                string                `json:"url"`
	Codec              *codec.CodecInfo      `json:"codec,omitempty"`
	ScanStatus         string                `json:"scanStatus,omitempty"`
	ScanError          string                `json:"scanError,omitempty"`
	RecommendedProfile string                `json:"recommendedProfile,omitempty"`
	Programs           []config.GuideProgram `json:"programs,omitempty"`
}

type apiGuide struct {
	Date     string       `json:"date"`
	Start    string       `json:"start"`
	End      string       `json:"end"`
	Channels []apiChannel `json:"channels"`
}

type ffmpegProfileAPI struct {
	Name           string `json:"name"`
	Label          string `json:"label,omitempty"`
	Description    string `json:"description,omitempty"`
	Path           string `json:"path"`
	HLSSegmentType string `json:"hls_segment_type,omitempty"`
	HLSSegmentExt  string `json:"hls_segment_ext,omitempty"`
}

type workerProfilePayload struct {
	Enabled         bool   `json:"enabled"`
	Name            string `json:"name"`
	Label           string `json:"label,omitempty"`
	Description     string `json:"description,omitempty"`
	WorkerURL       string `json:"worker_url,omitempty"`
	FFmpegInputArgs string `json:"ffmpeg_input_args,omitempty"`
	FFmpegArgs      string `json:"ffmpeg_args,omitempty"`
	HLSSegmentType  string `json:"hls_segment_type,omitempty"`
	HLSSegmentExt   string `json:"hls_segment_ext,omitempty"`
}

func normalizeProfile(profile config.FFmpegProfile) config.FFmpegProfile {
	switch profile.Name {
	case "hls-h264-1080p-mpegts":
		if profile.HLSSegmentType == "" {
			profile.HLSSegmentType = "mpegts"
		}
	case "hls-remux-fmp4", "hls-hevc-4k-fmp4":
		if profile.HLSSegmentType == "" {
			profile.HLSSegmentType = "fmp4"
		}
	}
	if profile.HLSSegmentExt == "" {
		if profile.HLSSegmentType == "fmp4" {
			profile.HLSSegmentExt = ".m4s"
		} else if profile.HLSSegmentType == "mpegts" {
			profile.HLSSegmentExt = ".ts"
		}
	}
	return profile
}

func (s *Server) profileForName(name string) (config.FFmpegProfile, bool) {
	profile, ok := s.cfg.FFmpegProfileByName(name)
	if ok {
		return normalizeProfile(profile), true
	}
	for _, profile := range builtinFFmpegProfiles() {
		if profile.Name == name {
			return normalizeProfile(profile), true
		}
	}
	return config.FFmpegProfile{}, false
}

func (s *Server) ffmpegProfiles() []config.FFmpegProfile {
	profiles := s.cfg.EnabledFFmpegProfiles()
	out := make([]config.FFmpegProfile, 0, len(profiles)+3)
	seen := make(map[string]bool, len(profiles)+3)
	for _, profile := range profiles {
		profile = normalizeProfile(profile)
		if profile.Hidden || seen[profile.Name] {
			continue
		}
		seen[profile.Name] = true
		out = append(out, profile)
	}
	for _, profile := range builtinFFmpegProfiles() {
		profile = normalizeProfile(profile)
		if !seen[profile.Name] {
			seen[profile.Name] = true
			out = append(out, profile)
		}
	}
	return out
}

func builtinFFmpegProfiles() []config.FFmpegProfile {
	return []config.FFmpegProfile{
		{Enabled: true, Name: "hls-h264-1080p-mpegts", Label: "H.264 1080p VAAPI HLS", Description: "Native Intel VAAPI hardware decode+encode H.264/AAC 1080p MPEG-TS HLS", HLSSegmentType: "mpegts", HLSSegmentExt: ".ts"},
		{Enabled: true, Name: "hls-remux-fmp4", Label: "Remux fMP4 HLS (4K/HEVC)", Description: "Zero-CPU video stream-copy fMP4 HLS with AAC audio for 4K/HEVC clients", HLSSegmentType: "fmp4", HLSSegmentExt: ".m4s"},
		{Enabled: true, Name: "hls-remux-ts", Label: "Remux MPEG-TS HLS", Description: "Zero-CPU direct copy MPEG-TS HLS", HLSSegmentType: "mpegts", HLSSegmentExt: ".ts"},
	}
}

func (s *Server) workerURLForProfile(profile config.FFmpegProfile) string {
	if profile.WorkerURL != "" {
		return strings.TrimRight(profile.WorkerURL, "/")
	}
	return strings.TrimRight(s.cfg.FFmpegWorkerURL, "/")
}

func (s *Server) maybeHandleDynamicProfile(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	segment, _, _ := strings.Cut(path, "/")
	if segment == "" || !config.SafeProfileName(segment) {
		return false
	}
	profile, ok := s.profileForName(segment)
	if !ok {
		return false
	}
	workerURL := s.workerURLForProfile(profile)
	if isLocalWorker(workerURL) {
		if s.transcoder == nil || !s.transcoder.Available() {
			http.Error(w, "native ffmpeg transcoder not available", http.StatusServiceUnavailable)
			return true
		}
		s.handleProfileHLS(w, r, profile, "")
		return true
	}
	s.handleProfileHLS(w, r, profile, workerURL)
	return true
}

func (s *Server) handleProfileHLS(w http.ResponseWriter, r *http.Request, profile config.FFmpegProfile, workerURL string) {
	prefix := "/" + profile.Name + "/"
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
	if isLocalWorker(workerURL) && s.transcoder != nil && s.transcoder.Available() {
		sourceLabel := fmt.Sprintf("%s:%s:%d", proto, host, port)
		s.transcoder.ServeHLS(w, r, sourceLabel, s.localTSInputURL(proto, host, port), file, profile, s.sourceInterlaced(proto, host, port))
		return
	}
	s.proxyFFmpegWorkerPath(w, r, proto, host, port, "/hls", file, profile.Name, workerURL)
}

func (s *Server) syncProfilesToWorker(ctx context.Context, workerURL string) error {
	return s.syncProfilesToWorkerForce(ctx, workerURL, false)
}

func (s *Server) forceSyncProfilesToWorker(ctx context.Context, workerURL string) error {
	return s.syncProfilesToWorkerForce(ctx, workerURL, true)
}

func (s *Server) syncProfilesToWorkerForce(ctx context.Context, workerURL string, force bool) error {
	workerURL = strings.TrimRight(workerURL, "/")
	profiles, payload, hash, err := s.profilePayloadForWorker(workerURL)
	if err != nil {
		return err
	}
	if len(profiles) == 0 {
		return nil
	}

	key := workerURL + "\x00" + hash
	s.profileSyncMu.Lock()
	if !force && s.profileSyncHashes[workerURL] == hash {
		s.profileSyncMu.Unlock()
		return nil
	}
	if call := s.profileSyncInFlight[key]; call != nil {
		s.profileSyncMu.Unlock()
		select {
		case <-call.done:
			return call.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &profileSyncCall{done: make(chan struct{})}
	s.profileSyncInFlight[key] = call
	s.profileSyncMu.Unlock()

	call.err = s.putProfilesToWorker(ctx, workerURL, payload)

	s.profileSyncMu.Lock()
	if call.err == nil {
		s.profileSyncHashes[workerURL] = hash
	}
	delete(s.profileSyncInFlight, key)
	close(call.done)
	s.profileSyncMu.Unlock()
	return call.err
}

func (s *Server) putProfilesToWorker(ctx context.Context, workerURL string, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, workerURL+"/api/profiles", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("worker returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

func (s *Server) invalidateProfileSync(workerURL string) {
	workerURL = strings.TrimRight(workerURL, "/")
	if workerURL == "" {
		return
	}
	s.profileSyncMu.Lock()
	delete(s.profileSyncHashes, workerURL)
	s.profileSyncMu.Unlock()
}

func (s *Server) profilesForWorker(workerURL string) []workerProfilePayload {
	workerURL = strings.TrimRight(workerURL, "/")
	profiles := s.ffmpegProfiles()
	payload := make([]workerProfilePayload, 0, len(profiles))
	for _, profile := range profiles {
		profile = normalizeProfile(profile)
		if s.workerURLForProfile(profile) != workerURL {
			continue
		}
		payload = append(payload, workerProfilePayload{
			Enabled:         profile.Enabled,
			Name:            profile.Name,
			Label:           profile.Label,
			Description:     profile.Description,
			WorkerURL:       profile.WorkerURL,
			FFmpegInputArgs: profile.FFmpegInputArgs,
			FFmpegArgs:      profile.FFmpegArgs,
			HLSSegmentType:  profile.HLSSegmentType,
			HLSSegmentExt:   profile.HLSSegmentExt,
		})
	}
	sort.Slice(payload, func(i, j int) bool {
		return payload[i].Name < payload[j].Name
	})
	return payload
}

func (s *Server) profilePayloadForWorker(workerURL string) ([]workerProfilePayload, []byte, string, error) {
	profiles := s.profilesForWorker(workerURL)
	payload, err := json.Marshal(profiles)
	if err != nil {
		return nil, nil, "", err
	}
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	return profiles, payload, hash, nil
}

func (s *Server) handleAPIWorkerRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	workerID, baseURL := workerIdentityFromRequest(r)
	profiles, _, hash, err := s.profilePayloadForWorker(baseURL)
	if err != nil {
		http.Error(w, "profile payload failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", `"`+hash+`"`)
	log.Printf("worker registered id=%s base_url=%s remote=%s profiles=%d", workerID, baseURL, r.RemoteAddr, len(profiles))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]any{
		"worker_id": workerID,
		"base_url":  baseURL,
		"hash":      hash,
		"profiles":  profiles,
	}); err != nil {
		log.Printf("write worker register response: %v", err)
	}
}

func (s *Server) handleAPIWorkerEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	workerID, baseURL := workerIdentityFromRequest(r)
	client := &workerClient{
		id:          workerID,
		baseURL:     baseURL,
		remoteAddr:  r.RemoteAddr,
		connectedAt: time.Now(),
		send:        make(chan workerEvent, 4),
	}
	s.registerWorkerClient(client)
	defer s.unregisterWorkerClient(client)

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	log.Printf("worker management connected id=%s base_url=%s remote=%s", workerID, baseURL, r.RemoteAddr)
	fmt.Fprintf(w, ": connected\n\n")
	flusher.Flush()
	s.pushProfilesToWorkerClient(client, true)

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			log.Printf("worker management disconnected id=%s base_url=%s remote=%s", workerID, baseURL, r.RemoteAddr)
			return
		case event, ok := <-client.send:
			if !ok {
				return
			}
			if _, err := fmt.Fprintf(w, "event: %s\nid: %s\ndata: %s\n\n", event.event, event.hash, event.data); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := fmt.Fprintf(w, ": ping %d\n\n", time.Now().Unix()); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func workerIdentityFromRequest(r *http.Request) (string, string) {
	baseURL := strings.TrimRight(r.URL.Query().Get("base_url"), "/")
	workerID := strings.TrimSpace(r.URL.Query().Get("id"))
	if workerID == "" {
		workerID = baseURL
	}
	if workerID == "" {
		workerID = r.RemoteAddr
	}
	return workerID, baseURL
}

func (s *Server) registerWorkerClient(client *workerClient) {
	s.workerClientsMu.Lock()
	if old := s.workerClients[client.id]; old != nil {
		close(old.send)
	}
	s.workerClients[client.id] = client
	s.workerClientsMu.Unlock()
}

func (s *Server) unregisterWorkerClient(client *workerClient) {
	s.workerClientsMu.Lock()
	if s.workerClients[client.id] == client {
		delete(s.workerClients, client.id)
	}
	s.workerClientsMu.Unlock()
}

func (s *Server) pushProfilesToWorkerClient(client *workerClient, force bool) bool {
	_, payload, hash, err := s.profilePayloadForWorker(client.baseURL)
	if err != nil {
		log.Printf("worker profile payload id=%s base_url=%s: %v", client.id, client.baseURL, err)
		return false
	}
	if !force && client.lastHash == hash {
		return true
	}
	event := workerEvent{event: "profiles", data: payload, hash: hash}
	select {
	case client.send <- event:
		client.lastHash = hash
		return true
	default:
		log.Printf("worker management slow id=%s base_url=%s", client.id, client.baseURL)
		close(client.send)
		return false
	}
}

func (s *Server) pushProfilesToConnectedWorker(workerURL string, force bool) bool {
	workerURL = strings.TrimRight(workerURL, "/")
	pushed := false
	s.workerClientsMu.Lock()
	clients := make([]*workerClient, 0, len(s.workerClients))
	for _, client := range s.workerClients {
		if workerURL == "" || client.baseURL == workerURL {
			clients = append(clients, client)
		}
	}
	s.workerClientsMu.Unlock()
	for _, client := range clients {
		if s.pushProfilesToWorkerClient(client, force) {
			pushed = true
		}
	}
	return pushed
}

func (s *Server) broadcastProfilesToWorkers(force bool) {
	s.pushProfilesToConnectedWorker("", force)
}

// handleAPIFFmpegProfiles returns public profile choices for players.
func (s *Server) handleAPIFFmpegProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	profiles := s.ffmpegProfiles()
	out := make([]ffmpegProfileAPI, 0, len(profiles))
	for _, profile := range profiles {
		out = append(out, ffmpegProfileAPI{
			Name:           profile.Name,
			Label:          profile.Label,
			Description:    profile.Description,
			Path:           "/" + profile.Name,
			HLSSegmentType: profile.HLSSegmentType,
			HLSSegmentExt:  profile.HLSSegmentExt,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(out)
}

type workerJobStatus struct {
	ID        string    `json:"id"`
	Mode      string    `json:"mode"`
	Profile   string    `json:"profile,omitempty"`
	Source    string    `json:"source"`
	Input     string    `json:"input"`
	PID       int       `json:"pid,omitempty"`
	StartTime time.Time `json:"startTime"`
	Duration  string    `json:"duration"`
	Executor  string    `json:"executor,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func (s *Server) workerURLs() []string {
	seen := make(map[string]bool)
	var urls []string
	add := func(value string) {
		value = strings.TrimRight(value, "/")
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		urls = append(urls, value)
	}
	add(s.cfg.FFmpegWorkerURL)
	for _, profile := range s.cfg.EnabledFFmpegProfiles() {
		add(profile.WorkerURL)
	}
	return urls
}

func (s *Server) handleAPIFFmpegJobs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	jobs := make([]workerJobStatus, 0)
	if s.transcoder != nil {
		for _, j := range s.transcoder.Jobs() {
			jobs = append(jobs, workerJobStatus{
				ID:        j.ID,
				Mode:      j.Mode,
				Profile:   j.Profile,
				Source:    j.Source,
				Input:     j.Input,
				PID:       j.PID,
				StartTime: j.StartTime,
				Duration:  j.Duration,
				Executor:  j.Executor,
			})
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	for _, workerURL := range s.workerURLs() {
		if isLocalWorker(workerURL) {
			continue
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, workerURL+"/api/jobs", nil)
		if err != nil {
			jobs = append(jobs, workerJobStatus{Executor: workerURL, Error: err.Error()})
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			jobs = append(jobs, workerJobStatus{Executor: workerURL, Error: err.Error()})
			continue
		}
		var workerJobs []workerJobStatus
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&workerJobs)
		} else {
			err = fmt.Errorf("worker returned %s", resp.Status)
		}
		resp.Body.Close()
		if err != nil {
			jobs = append(jobs, workerJobStatus{Executor: workerURL, Error: err.Error()})
			continue
		}
		for _, job := range workerJobs {
			job.Executor = workerURL
			jobs = append(jobs, job)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(jobs)
}

func (s *Server) handleAPIFFmpegCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.transcoder == nil {
		writeJSON(w, transcode.Capabilities{RecommendedMode: "none"})
		return
	}
	writeJSON(w, s.transcoder.Capabilities())
}

func (s *Server) handleAPIIGMPStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.igmp == nil {
		writeJSON(w, igmpproxy.Status{})
		return
	}
	writeJSON(w, s.igmp.Status())
}

func (s *Server) handleAPIIGMPStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.igmp == nil {
		http.Error(w, "igmp proxy not initialized", http.StatusServiceUnavailable)
		return
	}
	if err := s.igmp.Start(context.Background()); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleAPIIGMPStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.igmp != nil {
		s.igmp.Stop()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAPIProvidersReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.providers.Reload(s.cfg.ProviderDir); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleAPISTRMSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.refresher == nil {
		http.Error(w, "refresher unavailable", http.StatusServiceUnavailable)
		return
	}
	count, err := s.refresher.SyncSTRMLibrary(s.configuredChannels())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"strmFiles": count, "strmDir": s.cfg.STRMDir})
}

func (s *Server) handleAPIJellyfinInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	base := absoluteURL(r, "")
	if base == "" {
		base = "http://" + r.Host
	}
	writeJSON(w, map[string]any{
		"liveM3U":          base + "/playlist.m3u",
		"ffmpegRemuxM3U":   base + "/playlist-ffmpeg.m3u",
		"vaapiTranscodeM3U": base + "/playlist-transcode.m3u",
		"hlsM3U":           base + "/playlist-hls.m3u",
		"replayM3U":        base + "/playlist-replay.m3u",
		"epgXML":           base + "/epg.xml",
		"strmEnabled":      s.cfg.STRMEnabled,
		"strmDir":          s.cfg.STRMDir,
	})
}

func (s *Server) handleAPISniffCredentials(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.sniffer.Credentials())
}

func (s *Server) handleAPISniffImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
			http.Error(w, "missing capture file path", http.StatusBadRequest)
			return
		}
		res, err := s.sniffer.ImportCaptureFile(req.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, res)
		return
	}
	res, err := s.sniffer.ImportCapture(io.LimitReader(r.Body, 32*1024*1024), "upload")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, res)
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
// Supports optional query parameters:
//   - date=YYYY-MM-DD
//   - channel=<channelId> (returns single channel)
//   - category=<name>
//   - q=<search>
//   - page=<1-based> & pageSize=<n> (keeps ubus/rpcd payload well below 1MB)
//   - compact=1 (omits verbose fields not needed by LuCI grid)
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

	channelFilter := strings.TrimSpace(r.URL.Query().Get("channel"))
	categoryFilter := strings.TrimSpace(r.URL.Query().Get("category"))
	searchQuery := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	compact := r.URL.Query().Get("compact") == "1"
	page := atoiDefault(r.URL.Query().Get("page"), 0)
	pageSize := atoiDefault(r.URL.Query().Get("pageSize"), 0)

	allChannels := s.apiChannels()
	filtered := make([]apiChannel, 0, len(allChannels))
	for _, ch := range allChannels {
		if channelFilter != "" && ch.ID != channelFilter {
			continue
		}
		if categoryFilter != "" && !strings.Contains(ch.Category, categoryFilter) {
			continue
		}
		if searchQuery != "" &&
			!strings.Contains(strings.ToLower(ch.Name), searchQuery) &&
			!strings.Contains(strings.ToLower(ch.ID), searchQuery) {
			continue
		}
		filtered = append(filtered, ch)
	}

	totalChannels := len(filtered)
	channels := filtered
	if page > 0 && pageSize > 0 {
		start := (page - 1) * pageSize
		if start > len(filtered) {
			start = len(filtered)
		}
		end := start + pageSize
		if end > len(filtered) {
			end = len(filtered)
		}
		channels = filtered[start:end]
	}

	if s.cfg.EPGDir != "" {
		for i := range channels {
			id := channels[i].ID
			if id == "" || strings.ContainsAny(id, `/\\`) {
				continue
			}
			var programs []config.GuideProgram
			if compact {
				programs, err = config.LoadGuideProgramsCompact(filepath.Join(s.cfg.EPGDir, id+"_epg.json"), id, day, dayEnd)
				channels[i].Codec = nil
				channels[i].ScanStatus = ""
				channels[i].ScanError = ""
				channels[i].RecommendedProfile = ""
			} else {
				programs, err = config.LoadGuidePrograms(filepath.Join(s.cfg.EPGDir, id+"_epg.json"), id, day, dayEnd)
			}
			if err != nil {
				continue
			}
			channels[i].Programs = programs
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(map[string]any{
		"date":          date,
		"start":         day.Format("2006-01-02"),
		"end":           dayEnd.Format("2006-01-02"),
		"totalChannels": totalChannels,
		"page":          page,
		"pageSize":      pageSize,
		"channels":      channels,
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

func (s *Server) StartCodecScan(ctx context.Context) {
	if s.scanner != nil {
		s.scanner.Start(ctx, s.configuredChannels())
	}
	go s.prewarmIcons(ctx)
}

func iconCacheDir() string {
	return filepath.Join(os.TempDir(), "multicast-relay", "icon-cache")
}

func ensureLuCIIconSymlink() {
	if info, err := os.Stat("/www/luci-static"); err != nil || !info.IsDir() {
		return
	}
	dir := iconCacheDir()
	_ = os.MkdirAll(dir, 0755)
	link := "/www/luci-static/multicast-relay-icons"
	if target, err := os.Readlink(link); err == nil && target == dir {
		return
	}
	_ = os.Remove(link)
	_ = os.Symlink(dir, link)
}

func (s *Server) prewarmIcons(ctx context.Context) {
	ensureLuCIIconSymlink()
	channels := s.configuredChannels()
	if len(channels) == 0 {
		return
	}
	type iconJob struct {
		key string
		url string
	}
	seen := make(map[string]bool)
	var jobs []iconJob
	for _, ch := range channels {
		if ch.Logo == "" || !proxyableLogoURL(ch.Logo) {
			continue
		}
		key := strings.TrimPrefix(proxiedLogoPath(ch.Logo), "/icon/")
		if seen[key] {
			continue
		}
		seen[key] = true
		jobs = append(jobs, iconJob{key: key, url: ch.Logo})
	}
	if len(jobs) == 0 {
		return
	}
	cacheDir := iconCacheDir()
	_ = os.MkdirAll(cacheDir, 0755)

	work := make(chan iconJob, len(jobs))
	for _, j := range jobs {
		work <- j
	}
	close(work)

	var wg sync.WaitGroup
	workers := 8
	if len(jobs) < workers {
		workers = len(jobs)
	}
	client := &http.Client{Timeout: iconFetchTimeout}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range work {
				if ctx.Err() != nil {
					return
				}
				cachePath := filepath.Join(cacheDir, j.key+".jpg")
				if info, err := os.Stat(cachePath); err == nil && info.Size() > 0 && time.Since(info.ModTime()) < iconCacheMaxAge {
					continue
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.url, nil)
				if err != nil {
					continue
				}
				resp, err := client.Do(req)
				if err != nil {
					continue
				}
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					data, err := io.ReadAll(io.LimitReader(resp.Body, iconMaxBytes+1))
					if err == nil && len(data) > 0 && len(data) <= iconMaxBytes {
						tmp := cachePath + ".tmp"
						if os.WriteFile(tmp, data, 0644) == nil {
							_ = os.Rename(tmp, cachePath)
						}
					}
				}
				resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	log.Printf("icon prewarm complete: %d unique channel icons checked", len(jobs))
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

	cachePath := filepath.Join(iconCacheDir(), key+".jpg")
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
		apiCh := apiChannel{
			Category: ch.Category,
			ID:       ch.ID,
			Logo:     proxiedLogoURL(ch.Logo),
			Name:     ch.Name,
			URL:      ch.URL,
		}
		if s.scanner != nil {
			if scan, ok := s.scanner.Lookup(ch.URL); ok {
				apiCh.Codec = scan.Codec
				apiCh.ScanStatus = scan.Status
				apiCh.ScanError = scan.Error
				apiCh.RecommendedProfile = s.recommendedProfile(scan)
			}
		}
		result = append(result, apiCh)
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

func (s *Server) recommendedProfile(scan codecscan.Result) string {
	if scan.Status != codecscan.StatusOK || scan.Codec == nil {
		return s.firstAvailableProfile("hls-h264-1080p-mpegts")
	}
	if scan.Codec.VideoCodec == "hevc" {
		return s.firstAvailableProfile("hls-hevc-4k-fmp4", "hls-remux-fmp4", "hls-h264-1080p-mpegts")
	}
	if scan.Codec.VideoCodec == "h264" && scan.Codec.AudioCodec == "aac" {
		return s.firstAvailableProfile("hls-h264-1080p-mpegts")
	}
	return s.firstAvailableProfile("hls-h264-1080p-mpegts")
}

func (s *Server) firstAvailableProfile(names ...string) string {
	for _, name := range names {
		if _, ok := s.profileForName(name); ok {
			return name
		}
	}
	return ""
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
	maxBody := atoiDefault(r.URL.Query().Get("maxBody"), 0)
	summary := r.URL.Query().Get("summary") == "1"
	limit := atoiDefault(r.URL.Query().Get("limit"), 0)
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
		if maxBody > 0 {
			record.Request.BodySample = truncateUTF8(record.Request.BodySample, maxBody)
			record.Response.BodySample = truncateUTF8(record.Response.BodySample, maxBody)
		}
		json.NewEncoder(w).Encode(record)
		return
	}
	candidates := s.sniffer.Candidates()
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}
	if summary || maxBody > 0 {
		trimmed := make([]sniff.HTTPRecord, len(candidates))
		for i, c := range candidates {
			if summary {
				c.Request.Headers = nil
				c.Request.BodySample = ""
				c.Response.Headers = nil
				c.Response.BodySample = ""
			} else if maxBody > 0 {
				c.Request.BodySample = truncateUTF8(c.Request.BodySample, maxBody)
				c.Response.BodySample = truncateUTF8(c.Response.BodySample, maxBody)
			}
			trimmed[i] = c
		}
		candidates = trimmed
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"candidates": candidates})
}

func truncateUTF8(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "\n... (truncated)"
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

	stats := map[string]interface{}{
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
		"activeProvider":      s.cfg.ActiveProvider,
		"strmEnabled":         s.cfg.STRMEnabled,
		"strmDir":             s.cfg.STRMDir,
	}
	if s.igmp != nil {
		stats["igmpProxy"] = s.igmp.Status()
	}
	if s.transcoder != nil {
		stats["transcoder"] = s.transcoder.Capabilities()
	}
	json.NewEncoder(w).Encode(stats)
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
