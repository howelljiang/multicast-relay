package provider

import (
	"context"
	"testing"
)

func TestScriptRuntimeChannels(t *testing.T) {
	runtime := NewScriptRuntime([]Script{{
		Name: "test",
		Source: `export default {
			metadata: { provider: "test", name: "Test IPTV" },
			models: {},
			async channels(ctx, input) {
				return [{ id: "cctv1", name: "CCTV1", logo: "", group: "央视", url: "rtp://239.1.1.1:5000" }]
			},
			async live(ctx, input) {
				return { url: "rtp://239.1.1.1:5000", headers: {}, transcode: false }
			}
		}`,
	}})
	meta, err := runtime.Metadata(context.Background(), "test")
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if meta.Provider != "test" || meta.Name != "Test IPTV" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	channels, err := runtime.Channels(context.Background(), "test")
	if err != nil {
		t.Fatalf("channels: %v", err)
	}
	if len(channels) != 1 || channels[0].ID != "cctv1" || channels[0].URL == "" {
		t.Fatalf("unexpected channels: %+v", channels)
	}
	stream, err := runtime.Live(context.Background(), "test", LiveInput{ChannelID: "cctv1"})
	if err != nil {
		t.Fatalf("live: %v", err)
	}
	if stream.URL != "rtp://239.1.1.1:5000" {
		t.Fatalf("unexpected stream: %+v", stream)
	}
}
