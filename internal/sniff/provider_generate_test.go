package sniff

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"multicast-relay/internal/provider"
)

func TestGenerateProviderArtifactsExecute(t *testing.T) {
	tmp := t.TempDir()
	store := NewStore(Config{OutputDir: filepath.Join(tmp, "sniff"), SampleDir: filepath.Join(tmp, "samples")})
	record := HTTPRecord{
		ID:        "channels",
		FirstSeen: time.Now(),
		LastSeen:  time.Now(),
		Request: HTTPMessage{
			Method: "GET",
			URL:    "http://iptv.example.test/IPTV_EPG/Channel/GetChannelsList?userId=100&stbId=200&ttid=1",
			Headers: map[string]string{
				"user-agent": "STB",
			},
		},
		Response: HTTPResponse{BodySample: `{"channelList":[{"channelId":"cctv1","channelName":"CCTV1","playUrl":"rtp://239.1.1.1:5000"}]}`},
	}
	if err := store.Add(record); err != nil {
		t.Fatalf("add record: %v", err)
	}
	if err := store.Confirm(ConfirmRequest{ID: record.ID, ProviderName: "sample", Type: "playlist", FieldMapping: map[string]string{"id": "channelId", "name": "channelName", "url": "playUrl"}}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	result, err := store.Generate(GenerateRequest{ProviderName: "sample"})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if result.ProviderJS == "" || result.SnippetsJSON == "" {
		t.Fatalf("missing generated artifacts: %+v", result)
	}
	providerPath := result.Files["provider"]
	if _, err := os.Stat(providerPath); err != nil {
		t.Fatalf("provider file missing: %v", err)
	}
	var snippets []Snippet
	if err := json.Unmarshal([]byte(result.SnippetsJSON), &snippets); err != nil {
		t.Fatalf("snippets json: %v", err)
	}
	if len(snippets) != 1 || snippets[0].SnippetFile == "" {
		t.Fatalf("unexpected snippets: %+v", snippets)
	}

	script := provider.Script{Name: "sample", Source: result.ProviderJS}
	runtime := provider.NewScriptRuntime([]provider.Script{script})
	meta, err := runtime.Metadata(context.Background(), "sample")
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if meta.Provider != "sample" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
}
