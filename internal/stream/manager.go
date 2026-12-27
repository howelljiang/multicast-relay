package stream

import (
	"context"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"multicast-relay/internal/config"
)

// RawHTTPClientInfo describes a raw HTTP streaming client to register.
type RawHTTPClientInfo struct {
	Proto      string
	Addr       string
	Port       int
	RemoteAddr string
	UserAgent  string
	Endpoint   string
}

// RawHTTPClientStatus is the API-safe view of one raw HTTP client.
type RawHTTPClientStatus struct {
	ID          string    `json:"id"`
	Proto       string    `json:"proto"`
	Addr        string    `json:"addr"`
	Port        int       `json:"port"`
	Stream      string    `json:"stream"`
	ChannelName string    `json:"channelName,omitempty"`
	RemoteAddr  string    `json:"remoteAddr"`
	UserAgent   string    `json:"userAgent"`
	StartTime   time.Time `json:"startTime"`
	LastActive  time.Time `json:"lastActive"`
	BytesSent   uint64    `json:"bytesSent"`
	Endpoint    string    `json:"endpoint"`
}

type rawHTTPClient struct {
	RawHTTPClientStatus
	lastActiveUnix int64
	cancel         context.CancelFunc
}

// Manager maintains the global registry of active streams.
type Manager struct {
	streams        map[string]*Stream
	rawClients     map[string]*rawHTTPClient
	mu             sync.RWMutex
	rawMu          sync.RWMutex
	cfg            *config.Config
	clientCount    int32
	rawHTTPClients int32
}

// NewManager creates a new stream manager.
func NewManager(cfg *config.Config) *Manager {
	return &Manager{
		streams:    make(map[string]*Stream),
		rawClients: make(map[string]*rawHTTPClient),
		cfg:        cfg,
	}
}

// RegisterRawHTTPClient reserves and records a raw HTTP streaming client.
func (m *Manager) RegisterRawHTTPClient(info RawHTTPClientInfo, cancel context.CancelFunc) (string, bool) {
	if !m.tryAcquireClient() {
		return "", false
	}

	id := generateRawClientID()
	now := time.Now()
	status := RawHTTPClientStatus{
		ID:         id,
		Proto:      info.Proto,
		Addr:       fmt.Sprintf("%s:%d", info.Addr, info.Port),
		Port:       info.Port,
		Stream:     config.StreamKey(info.Proto, info.Addr, fmt.Sprintf("%d", info.Port)),
		RemoteAddr: info.RemoteAddr,
		UserAgent:  info.UserAgent,
		StartTime:  now,
		LastActive: now,
		Endpoint:   info.Endpoint,
	}

	m.rawMu.Lock()
	m.rawClients[id] = &rawHTTPClient{RawHTTPClientStatus: status, lastActiveUnix: now.UnixNano(), cancel: cancel}
	m.rawMu.Unlock()
	atomic.AddInt32(&m.rawHTTPClients, 1)

	m.cancelSupersededRawHTTPClients(id, status)

	return id, true
}

func (m *Manager) cancelSupersededRawHTTPClients(newID string, status RawHTTPClientStatus) {
	newHost, _, err := net.SplitHostPort(status.RemoteAddr)
	if err != nil {
		newHost = status.RemoteAddr
	}
	// Never cancel loopback internal consumers (local FFmpeg/HLS/transcode jobs) or concurrent Jellyfin probes.
	if newHost == "127.0.0.1" || newHost == "::1" {
		return
	}
	var superseded []*rawHTTPClient

	m.rawMu.RLock()
	for id, client := range m.rawClients {
		if id == newID || client.Stream != status.Stream || client.Endpoint != status.Endpoint {
			continue
		}
		host, _, err := net.SplitHostPort(client.RemoteAddr)
		if err != nil {
			host = client.RemoteAddr
		}
		if host == newHost {
			superseded = append(superseded, client)
		}
	}
	m.rawMu.RUnlock()

	for _, client := range superseded {
		log.Printf("raw http client superseded, disconnecting: %s replaced by %s %s", client.ID, newID, client.Stream)
		client.cancel()
	}
}

// AddRawHTTPClientBytes adds transmitted bytes to a raw HTTP client.
func (m *Manager) AddRawHTTPClientBytes(id string, n int) {
	if n <= 0 {
		return
	}
	m.rawMu.RLock()
	client := m.rawClients[id]
	m.rawMu.RUnlock()
	if client == nil {
		return
	}
	now := time.Now()
	atomic.StoreInt64(&client.lastActiveUnix, now.UnixNano())
	client.LastActive = now
	atomic.AddUint64(&client.BytesSent, uint64(n))
}

// UnregisterRawHTTPClient removes a raw HTTP streaming client.
func (m *Manager) UnregisterRawHTTPClient(id string) {
	m.rawMu.Lock()
	_, ok := m.rawClients[id]
	if ok {
		delete(m.rawClients, id)
	}
	m.rawMu.Unlock()
	if ok {
		atomic.AddInt32(&m.rawHTTPClients, -1)
		atomic.AddInt32(&m.clientCount, -1)
	}
}

// RawHTTPClients returns all raw HTTP streaming clients.
func (m *Manager) RawHTTPClients() []RawHTTPClientStatus {
	m.rawMu.RLock()
	result := make([]RawHTTPClientStatus, 0, len(m.rawClients))
	for _, client := range m.rawClients {
		status := client.RawHTTPClientStatus
		status.BytesSent = atomic.LoadUint64(&client.BytesSent)
		status.LastActive = time.Unix(0, atomic.LoadInt64(&client.lastActiveUnix))
		result = append(result, status)
	}
	m.rawMu.RUnlock()

	m.fillChannelNames(result)
	return result
}

// CancelIdleRawHTTPClients disconnects raw HTTP clients that have not sent data recently.
func (m *Manager) CancelIdleRawHTTPClients(timeout time.Duration) {
	cutoff := time.Now().Add(-timeout).UnixNano()
	var stale []*rawHTTPClient

	m.rawMu.RLock()
	for _, client := range m.rawClients {
		if atomic.LoadInt64(&client.lastActiveUnix) < cutoff {
			stale = append(stale, client)
		}
	}
	m.rawMu.RUnlock()

	for _, client := range stale {
		log.Printf("raw http client idle for %s, disconnecting: %s %s", timeout, client.ID, client.Stream)
		client.cancel()
	}
}

func (m *Manager) fillChannelNames(clients []RawHTTPClientStatus) {
	if len(clients) == 0 || m.cfg.PlaylistJSON == "" {
		return
	}

	channels, err := config.LoadPlaylistJSON(m.cfg.PlaylistJSON)
	if err != nil {
		return
	}

	names := make(map[string]string, len(channels))
	for _, ch := range channels {
		proto, host, port, err := config.ParseStreamURL(ch.URL)
		if err != nil {
			continue
		}
		names[config.StreamKey(proto, host, port)] = ch.Name
	}

	for i := range clients {
		clients[i].ChannelName = names[clients[i].Stream]
	}
}

// KickRawHTTPClient disconnects a raw HTTP streaming client.
func (m *Manager) KickRawHTTPClient(id string) bool {
	m.rawMu.RLock()
	client := m.rawClients[id]
	m.rawMu.RUnlock()
	if client == nil {
		return false
	}
	client.cancel()
	return true
}

// TryAcquireRawHTTPClient reserves a raw HTTP streaming client slot.
func (m *Manager) TryAcquireRawHTTPClient() bool {
	if !m.tryAcquireClient() {
		return false
	}
	atomic.AddInt32(&m.rawHTTPClients, 1)
	return true
}

// ReleaseRawHTTPClient releases a raw HTTP streaming client slot.
func (m *Manager) ReleaseRawHTTPClient() {
	atomic.AddInt32(&m.rawHTTPClients, -1)
	atomic.AddInt32(&m.clientCount, -1)
}

func (m *Manager) tryAcquireClient() bool {
	max := m.cfg.MaxClients
	if max <= 0 {
		atomic.AddInt32(&m.clientCount, 1)
		return true
	}
	for {
		current := atomic.LoadInt32(&m.clientCount)
		if current >= int32(max) {
			return false
		}
		if atomic.CompareAndSwapInt32(&m.clientCount, current, current+1) {
			return true
		}
	}
}

// GetOrCreate returns an existing stream or creates and starts a new one.
func (m *Manager) GetOrCreate(proto, addr string, port int, iface string) (*Stream, error) {
	key := config.StreamKey(proto, addr, fmt.Sprintf("%d", port))

	m.mu.RLock()
	s, ok := m.streams[key]
	m.mu.RUnlock()

	if ok && s.IsRunning() {
		return s, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Double-check after acquiring write lock
	if s, ok = m.streams[key]; ok && s.IsRunning() {
		return s, nil
	}

	s, err := NewStream(m.cfg, proto, addr, port, iface)
	if err != nil {
		return nil, fmt.Errorf("create stream %s: %w", key, err)
	}

	if err := s.Start(); err != nil {
		return nil, fmt.Errorf("start stream %s: %w", key, err)
	}

	m.streams[key] = s
	log.Printf("stream started: %s", key)
	return s, nil
}

// Subscribe adds a client to a stream, creating it if needed.
func (m *Manager) Subscribe(proto, addr string, port int, iface, clientID string) (*Subscriber, *Stream, error) {
	if !m.tryAcquireClient() {
		return nil, nil, fmt.Errorf("too many clients")
	}

	s, err := m.GetOrCreate(proto, addr, port, iface)
	if err != nil {
		atomic.AddInt32(&m.clientCount, -1)
		return nil, nil, err
	}

	if m.cfg.MaxClientsPerStream > 0 && s.SubscriberCount() >= m.cfg.MaxClientsPerStream {
		atomic.AddInt32(&m.clientCount, -1)
		return nil, nil, fmt.Errorf("too many clients for stream")
	}

	sub := s.Subscribe(clientID)

	// Check if stream needs cleanup after unsubscription
	go m.maybeCleanup(s)

	return sub, s, nil
}

// Unsubscribe removes a client from a stream.
func (m *Manager) Unsubscribe(proto, addr string, port int, clientID string) {
	key := config.StreamKey(proto, addr, fmt.Sprintf("%d", port))
	m.mu.RLock()
	s, ok := m.streams[key]
	m.mu.RUnlock()
	if !ok {
		return
	}
	if s.Unsubscribe(clientID) {
		atomic.AddInt32(&m.clientCount, -1)
	}
	go m.maybeCleanup(s)
}

func (m *Manager) maybeCleanup(s *Stream) {
	// Wait a bit for any reconnection
	time.Sleep(30 * time.Second)

	s.subMu.RLock()
	count := len(s.subscribers)
	s.subMu.RUnlock()

	if count == 0 {
		m.mu.Lock()
		if s2, ok := m.streams[s.Key]; ok && s2 == s {
			s.subMu.RLock()
			stillZero := len(s.subscribers) == 0
			s.subMu.RUnlock()
			if stillZero {
				s.Stop()
				delete(m.streams, s.Key)
				log.Printf("stream stopped (no subscribers): %s", s.Key)
			}
		}
		m.mu.Unlock()
	}
}

// GetStream returns a stream by key without creating it.
func (m *Manager) GetStream(key string) *Stream {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.streams[key]
}

// RawHTTPClientCount returns the current raw HTTP streaming client count.
func (m *Manager) RawHTTPClientCount() int {
	return int(atomic.LoadInt32(&m.rawHTTPClients))
}

// ActiveStreams returns status for all active streams.
func (m *Manager) ActiveStreams() []StreamStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []StreamStatus
	for _, s := range m.streams {
		if s.IsRunning() {
			result = append(result, s.Status())
		}
	}
	return result
}

// Shutdown stops all streams gracefully.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for key, s := range m.streams {
		s.Stop()
		delete(m.streams, key)
	}
	log.Printf("all streams stopped")
}

// ReloadConfig applies new configuration.
func (m *Manager) ReloadConfig(cfg *config.Config) {
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
	log.Printf("config reloaded")
}

var rawClientCounter uint64

func generateRawClientID() string {
	n := atomic.AddUint64(&rawClientCounter, 1)
	return fmt.Sprintf("raw-%d-%d", time.Now().UnixNano(), n)
}
