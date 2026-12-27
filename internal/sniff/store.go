package sniff

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Store struct {
	cfg        Config
	mu         sync.RWMutex
	records    map[string]HTTPRecord
	lastSeenAt time.Time
}

func NewStore(cfg Config) *Store {
	return &Store{cfg: cfg, records: make(map[string]HTTPRecord)}
}

func (s *Store) Load() error {
	if err := os.MkdirAll(s.cfg.OutputDir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.cfg.SampleDir, 0700); err != nil {
		return err
	}
	path := filepath.Join(s.cfg.OutputDir, "candidates.jsonl")
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var record HTTPRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			continue
		}
		s.records[record.ID] = record
		if record.LastSeen.After(s.lastSeenAt) {
			s.lastSeenAt = record.LastSeen
		}
	}
	return scanner.Err()
}

func (s *Store) Add(record HTTPRecord) error {
	s.mu.Lock()
	s.records[record.ID] = record
	s.lastSeenAt = record.LastSeen
	s.mu.Unlock()

	if err := os.MkdirAll(s.cfg.OutputDir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.cfg.SampleDir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(s.cfg.OutputDir, "candidates.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.cfg.SampleDir, record.ID+".json"), data, 0600)
}

func (s *Store) List() []HTTPRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	records := make([]HTTPRecord, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record)
	}
	sort.SliceStable(records, func(i, j int) bool {
		return records[i].LastSeen.After(records[j].LastSeen)
	})
	return records
}

func (s *Store) Get(id string) (HTTPRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.records[id]
	return record, ok
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}

func (s *Store) LastSeenAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastSeenAt
}

func (s *Store) Confirm(req ConfirmRequest) error {
	if !safeName(req.ProviderName) || !safeName(req.Type) {
		return fmt.Errorf("invalid provider or type")
	}
	record, ok := s.Get(req.ID)
	if !ok {
		return fmt.Errorf("candidate not found")
	}
	providerDir := filepath.Join(filepath.Dir(s.cfg.OutputDir), "providers")
	privateDir := filepath.Join(filepath.Dir(s.cfg.OutputDir), "private")
	if err := os.MkdirAll(providerDir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(privateDir, 0700); err != nil {
		return err
	}

	provider := ProviderTemplate{
		Name:      req.ProviderName,
		UpdatedAt: time.Now(),
		Endpoints: map[string]Endpoint{
			req.Type: {
				Method:       record.Request.Method,
				URL:          record.Request.URL,
				Headers:      record.Request.Headers,
				BodyTemplate: record.Request.BodySample,
				Mapping:      req.FieldMapping,
			},
		},
	}
	data, err := json.MarshalIndent(provider, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(providerDir, req.ProviderName+".json"), data, 0600); err != nil {
		return err
	}
	if req.IncludePrivate {
		private := PrivateTemplate{Name: req.ProviderName, UpdatedAt: time.Now(), Values: req.TrustedPrivate}
		data, err := json.MarshalIndent(private, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(privateDir, req.ProviderName+".private.json"), data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Templates() []TemplateSummary {
	providerDir := filepath.Join(filepath.Dir(s.cfg.OutputDir), "providers")
	privateDir := filepath.Join(filepath.Dir(s.cfg.OutputDir), "private")
	files, _ := filepath.Glob(filepath.Join(providerDir, "*.json"))
	out := make([]TemplateSummary, 0, len(files))
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		_, privateErr := os.Stat(filepath.Join(privateDir, name+".private.json"))
		out = append(out, TemplateSummary{Name: name, UpdatedAt: info.ModTime(), HasPrivate: privateErr == nil})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) Generate(req GenerateRequest) (GenerateResult, error) {
	if !safeName(req.ProviderName) {
		return GenerateResult{}, fmt.Errorf("invalid provider name")
	}
	template, err := s.loadTemplate(req.ProviderName)
	if err != nil {
		return GenerateResult{}, err
	}
	providerJS := generateProviderJS(template)
	modelsJSON := generateModelsJSON(template)
	metadataJSON := generateMetadataJSON(template)
	snippets, snippetFiles := generateSnippets(template, s.recordsForTemplate(template))
	snippetsJSON, err := json.MarshalIndent(snippets, "", "  ")
	if err != nil {
		return GenerateResult{}, err
	}
	result := GenerateResult{
		ProviderName: req.ProviderName,
		Files:        map[string]string{},
		ProviderJS:   providerJS,
		ModelsJSON:   modelsJSON,
		MetadataJSON: metadataJSON,
		SnippetsJSON: string(snippetsJSON) + "\n",
	}
	if req.Preview {
		return result, nil
	}
	providerDir := filepath.Join(filepath.Dir(s.cfg.OutputDir), "providers", req.ProviderName)
	snippetDir := filepath.Join(providerDir, "snippets")
	if err := os.MkdirAll(snippetDir, 0700); err != nil {
		return GenerateResult{}, err
	}
	files := map[string]string{
		"provider": filepath.Join(providerDir, "provider.js"),
		"models":   filepath.Join(providerDir, "models.json"),
		"metadata": filepath.Join(providerDir, "metadata.json"),
		"snippets": filepath.Join(providerDir, "snippets.json"),
	}
	if err := os.WriteFile(files["provider"], []byte(providerJS), 0600); err != nil {
		return GenerateResult{}, err
	}
	if err := os.WriteFile(files["models"], []byte(modelsJSON), 0600); err != nil {
		return GenerateResult{}, err
	}
	if err := os.WriteFile(files["metadata"], []byte(metadataJSON), 0600); err != nil {
		return GenerateResult{}, err
	}
	if err := os.WriteFile(files["snippets"], snippetsJSON, 0600); err != nil {
		return GenerateResult{}, err
	}
	for name, source := range snippetFiles {
		path := filepath.Join(providerDir, name)
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			return GenerateResult{}, err
		}
		files[name] = path
	}
	result.Files = files
	return result, nil
}

func safeName(value string) bool {
	if value == "" || len(value) > 64 {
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
