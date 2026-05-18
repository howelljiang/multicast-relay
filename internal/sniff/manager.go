package sniff

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Manager struct {
	cfg       Config
	store     *Store
	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	lastError string
	records   atomic.Uint64
}

func NewManager(cfg Config) *Manager {
	return &Manager{cfg: cfg, store: NewStore(cfg)}
}

func (m *Manager) Load() error {
	return m.store.Load()
}

func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return nil
	}
	if m.cfg.Interface == "" {
		return fmt.Errorf("sniff interface is empty")
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.running = true
	m.lastError = ""
	go m.run(runCtx)
	return nil
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
	m.running = false
	m.cancel = nil
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	running := m.running
	lastError := m.lastError
	m.mu.Unlock()
	return Status{
		Enabled:         m.cfg.Enabled,
		Running:         running,
		Interface:       m.cfg.Interface,
		OutputDir:       m.cfg.OutputDir,
		SampleDir:       m.cfg.SampleDir,
		HTTPRecords:     m.records.Load(),
		CandidateCount:  m.store.Count(),
		LastCandidateAt: m.store.LastSeenAt(),
		LastError:       lastError,
	}
}

func (m *Manager) Candidates() []HTTPRecord {
	return m.store.List()
}

func (m *Manager) Candidate(id string) (HTTPRecord, bool) {
	return m.store.Get(id)
}

func (m *Manager) Confirm(req ConfirmRequest) error {
	return m.store.Confirm(req)
}

func (m *Manager) Templates() []TemplateSummary {
	return m.store.Templates()
}

func (m *Manager) Generate(req GenerateRequest) (GenerateResult, error) {
	return m.store.Generate(req)
}

func (m *Manager) run(ctx context.Context) {
	defer func() {
		m.mu.Lock()
		m.running = false
		m.cancel = nil
		m.mu.Unlock()
	}()
	cmd := exec.CommandContext(ctx, "tcpdump", "-i", m.cfg.Interface, "-A", "-s", "0", "-l", "tcp and (port 80 or port 8080 or port 8000 or port 8088)")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.setError(err)
		return
	}
	cmd.Stderr = log.Writer()
	if err := cmd.Start(); err != nil {
		m.setError(err)
		return
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	m.scanASCII(ctx, stdout)
	select {
	case err := <-done:
		if err != nil && ctx.Err() == nil {
			m.setError(err)
		}
	default:
	}
}

func (m *Manager) scanASCII(ctx context.Context, r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var requestLines []string
	var responseLines []string
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
		}
		line := scanner.Text()
		if isHTTPRequestLine(line) {
			if len(requestLines) > 0 || len(responseLines) > 0 {
				m.emit(requestLines, responseLines)
			}
			requestLines = []string{line}
			responseLines = nil
			continue
		}
		if strings.HasPrefix(line, "HTTP/1.") {
			responseLines = []string{line}
			continue
		}
		if len(responseLines) > 0 {
			responseLines = append(responseLines, line)
			continue
		}
		if len(requestLines) > 0 {
			requestLines = append(requestLines, line)
		}
	}
	if len(requestLines) > 0 || len(responseLines) > 0 {
		m.emit(requestLines, responseLines)
	}
	if err := scanner.Err(); err != nil {
		m.setError(err)
	}
}

func (m *Manager) emit(requestLines, responseLines []string) {
	req := parseRequest(requestLines, m.cfg.MaxBodyBytes)
	resp := parseResponse(responseLines, m.cfg.MaxBodyBytes)
	if req.Method == "" && resp.Status == 0 {
		return
	}
	now := time.Now()
	id := HashBody([]byte(fmt.Sprintf("%s\n%s\n%s\n%d", req.Method, req.URL, resp.BodyHash, now.UnixNano())))[:16]
	record := HTTPRecord{ID: id, FirstSeen: now, LastSeen: now, SourceInterface: m.cfg.Interface, Request: req, Response: resp}
	record.Classification = Classify(record)
	RedactRecord(&record)
	if record.Classification.Type == "unknown" || record.Classification.Confidence < 0.25 {
		return
	}
	if err := m.store.Add(record); err != nil {
		m.setError(err)
		return
	}
	m.records.Add(1)
}

func parseRequest(lines []string, maxBody int) HTTPMessage {
	if len(lines) == 0 {
		return HTTPMessage{}
	}
	parts := strings.Fields(lines[0])
	if len(parts) < 2 {
		return HTTPMessage{}
	}
	headers, body := splitHeadersBody(lines[1:])
	host := headers["Host"]
	path := parts[1]
	url := path
	if host != "" && strings.HasPrefix(path, "/") {
		url = "http://" + host + path
	}
	query := ""
	if idx := strings.Index(path, "?"); idx >= 0 {
		query = path[idx+1:]
	}
	body = limitString(body, maxBody)
	return HTTPMessage{Method: parts[0], URL: url, Host: host, Path: path, Query: query, Headers: headers, BodySample: body, BodyHash: HashBody([]byte(body)), BodyBytes: len(body)}
}

func parseResponse(lines []string, maxBody int) HTTPResponse {
	if len(lines) == 0 {
		return HTTPResponse{}
	}
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewBufferString(strings.Join(lines, "\r\n")+"\r\n")), nil)
	if err != nil {
		return parseLooseResponse(lines, maxBody)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, int64(maxBody)))
	headers := map[string]string{}
	for key, values := range resp.Header {
		headers[key] = strings.Join(values, ", ")
	}
	return HTTPResponse{Status: resp.StatusCode, Headers: headers, ContentType: headers["Content-Type"], BodySample: string(body), BodyHash: HashBody(body), BodyBytes: len(body)}
}

func parseLooseResponse(lines []string, maxBody int) HTTPResponse {
	headers, body := splitHeadersBody(lines[1:])
	status := 0
	parts := strings.Fields(lines[0])
	if len(parts) >= 2 {
		fmt.Sscanf(parts[1], "%d", &status)
	}
	body = limitString(body, maxBody)
	return HTTPResponse{Status: status, Headers: headers, ContentType: headers["Content-Type"], BodySample: body, BodyHash: HashBody([]byte(body)), BodyBytes: len(body)}
}

func splitHeadersBody(lines []string) (map[string]string, string) {
	headers := map[string]string{}
	bodyStart := len(lines)
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			bodyStart = i + 1
			break
		}
		if idx := strings.Index(line, ":"); idx > 0 {
			headers[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	if bodyStart >= len(lines) {
		return headers, ""
	}
	return headers, strings.Join(lines[bodyStart:], "\n")
}

func isHTTPRequestLine(line string) bool {
	for _, method := range []string{"GET ", "POST ", "PUT ", "DELETE ", "PATCH "} {
		if strings.HasPrefix(line, method) && strings.Contains(line, " HTTP/1.") {
			return true
		}
	}
	return false
}

func limitString(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	return value[:max]
}

func (m *Manager) setError(err error) {
	m.mu.Lock()
	m.lastError = err.Error()
	m.mu.Unlock()
}
