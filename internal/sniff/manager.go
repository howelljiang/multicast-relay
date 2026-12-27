package sniff

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

type Manager struct {
	cfg       Config
	store     *Store
	creds     *CredentialTracker
	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	lastError string
	records   atomic.Uint64
}

func NewManager(cfg Config) *Manager {
	if cfg.ActiveProvider == "" {
		cfg.ActiveProvider = "default"
	}
	return &Manager{
		cfg:   cfg,
		store: NewStore(cfg),
		creds: NewCredentialTracker(cfg.OutputDir, cfg.ProviderDir, cfg.ActiveProvider, cfg.OnCredentialsUpdate),
	}
}

func (m *Manager) Load() error {
	if err := m.creds.Load(); err != nil {
		log.Printf("sniff: load credentials: %v", err)
	}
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
	credSummary := m.creds.Summary()
	return Status{
		Enabled:           m.cfg.Enabled,
		Running:           running,
		Interface:         m.cfg.Interface,
		OutputDir:         m.cfg.OutputDir,
		SampleDir:         m.cfg.SampleDir,
		AutoExtractCreds:  m.cfg.AutoExtractCreds,
		HTTPRecords:       m.records.Load(),
		CandidateCount:    m.store.Count(),
		CredentialUpdates: credSummary.UpdateCount,
		LastCandidateAt:   m.store.LastSeenAt(),
		LastCredentialAt:  credSummary.UpdatedAt,
		LastError:         lastError,
	}
}

func (m *Manager) Credentials() CredentialSummary {
	return m.creds.Summary()
}

func (m *Manager) CredentialsSnapshot() CredentialSnapshot {
	return m.creds.Snapshot()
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

// ImportResult summarizes an offline PCAP/PCAPNG import run.
type ImportResult struct {
	ExchangesParsed   int               `json:"exchangesParsed"`
	CandidatesAdded   int               `json:"candidatesAdded"`
	CredentialsDiff   map[string]string `json:"credentialsDiff,omitempty"`
	CredentialSummary CredentialSummary `json:"credentialSummary"`
}

// ImportCapture parses a PCAP or PCAPNG stream (e.g. uploaded from LuCI or on-disk file),
// records candidates, and automatically extracts updated STB credentials.
func (m *Manager) ImportCapture(r io.Reader, sourceLabel string) (ImportResult, error) {
	var res ImportResult
	diff := map[string]string{}
	assembler := NewStreamAssembler(m.cfg.MaxBodyBytes, func(ex CapturedExchange) {
		res.ExchangesParsed++
		added, changes := m.processExchange(ex, sourceLabel)
		if added {
			res.CandidatesAdded++
		}
		for k, v := range changes {
			diff[k] = maskSecret(v)
		}
	})
	if err := assembler.ParseCaptureStream(r); err != nil {
		return res, err
	}
	res.CredentialsDiff = diff
	res.CredentialSummary = m.creds.Summary()
	return res, nil
}

// ImportCaptureFile imports a PCAP/PCAPNG file from disk.
func (m *Manager) ImportCaptureFile(path string) (ImportResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return ImportResult{}, err
	}
	defer f.Close()
	return m.ImportCapture(f, path)
}

func (m *Manager) run(ctx context.Context) {
	defer func() {
		m.mu.Lock()
		m.running = false
		m.cancel = nil
		m.mu.Unlock()
	}()

	// Use binary PCAP output (-w -) with immediate packet flush (-U) so we perform
	// real TCP stream reassembly and gzip decompression instead of broken ASCII scraping.
	filter := "tcp and (port 80 or port 8080 or port 8000 or port 8088 or port 8089 or port 6060)"
	cmd := exec.CommandContext(ctx, "tcpdump", "-i", m.cfg.Interface, "-U", "-n", "-s", "0", "-w", "-", filter)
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

	assembler := NewStreamAssembler(m.cfg.MaxBodyBytes, func(ex CapturedExchange) {
		m.processExchange(ex, m.cfg.Interface)
	})
	if err := assembler.ParseCaptureStream(stdout); err != nil && ctx.Err() == nil {
		m.setError(err)
	}

	select {
	case err := <-done:
		if err != nil && ctx.Err() == nil {
			m.setError(err)
		}
	default:
	}
}

func (m *Manager) processExchange(ex CapturedExchange, source string) (bool, map[string]string) {
	if ex.Request.Method == "" && ex.Response.Status == 0 {
		return false, nil
	}
	var changes map[string]string
	if m.cfg.AutoExtractCreds && m.creds != nil {
		changes = m.creds.Observe(ex)
		if len(changes) > 0 {
			keys := make([]string, 0, len(changes))
			for k := range changes {
				keys = append(keys, k)
			}
			log.Printf("sniff: auto-extracted %d updated STB credential/endpoint fields from %s: %v", len(keys), source, keys)
		}
	}

	now := ex.Timestamp
	if now.IsZero() {
		now = time.Now()
	}
	id := HashBody([]byte(fmt.Sprintf("%s\n%s\n%s\n%d", ex.Request.Method, ex.Request.URL, ex.Response.BodyHash, now.UnixNano())))[:16]
	record := HTTPRecord{
		ID:              id,
		FirstSeen:       now,
		LastSeen:        now,
		SourceInterface: source,
		Request:         ex.Request,
		Response:        ex.Response,
	}
	record.Classification = Classify(record)
	RedactRecord(&record)
	if record.Classification.Type == "unknown" || record.Classification.Confidence < 0.25 {
		return false, changes
	}
	if err := m.store.Add(record); err != nil {
		m.setError(err)
		return false, changes
	}
	m.records.Add(1)
	return true, changes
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
