package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"multicast-relay/internal/config"
)

func TestReplaySigningAndM3U8Rewrite(t *testing.T) {
	s := &Server{replayKey: newReplaySigningKey()}
	m3u8 := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:6.0,\nseg001.ts?token=abc\n"
	rewritten := string(s.rewriteM3U8("http://124.232.232.145:6060/000000002000/201500000063/1000.m3u8", []byte(m3u8)))

	if !strings.Contains(rewritten, `/replay/seg?u=`) {
		t.Fatalf("expected rewritten segment URL, got:\n%s", rewritten)
	}
	if strings.Contains(rewritten, "seg001.ts") {
		t.Fatalf("raw relative segment leaked into rewritten playlist:\n%s", rewritten)
	}

	// Verify signed link round-trips cleanly and tampering is rejected.
	signed := s.signReplayURL("http://124.232.232.145:6060/seg001.ts")
	uParam := strings.TrimPrefix(strings.Split(signed, "&s=")[0], "/replay/seg?u=")
	sParam := strings.Split(signed, "&s=")[1]
	got, ok := s.verifyReplayURL(uParam, sParam)
	if !ok || got != "http://124.232.232.145:6060/seg001.ts" {
		t.Fatalf("verifyReplayURL failed: ok=%v got=%q", ok, got)
	}
	if _, ok := s.verifyReplayURL(uParam, "deadbeef"); ok {
		t.Fatal("expected tampered signature to be rejected")
	}
}

func TestParseFlexibleTime(t *testing.T) {
	cases := []string{
		"20261226200000",
		"2026-12-26 20:00:00",
		"2026-12-26T20:00:00",
		"1766750400",
	}
	for _, tc := range cases {
		got, err := normalizeCompactTime(tc)
		if err != nil || len(got) != 14 {
			t.Fatalf("normalizeCompactTime(%q) = (%q, %v)", tc, got, err)
		}
	}
}

func TestWriteM3UIncludesCatchupAndGroup(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Channels = []config.ChannelMapping{
		{
			ID:         "d0b53f671be04b3fad12fae4f5f2d69b",
			Number:     "1",
			Name:       "CCTV1高清",
			URL:        "rtp://239.76.253.151:9000",
			Category:   "央视 / 高清",
			HasCatchup: true,
		},
	}
	s := &Server{cfg: cfg}
	req := httptest.NewRequest(http.MethodGet, "http://192.168.1.1:8088/playlist.m3u", nil)
	rec := httptest.NewRecorder()
	s.writeM3U(rec, req, "")
	body := rec.Body.String()

	for _, want := range []string{
		`x-tvg-url="http://192.168.1.1:8088/epg.xml"`,
		`tvg-id="d0b53f671be04b3fad12fae4f5f2d69b"`,
		`tvg-chno="1"`,
		`group-title="央视"`,
		`catchup="default" catchup-days="7"`,
		`http://192.168.1.1:8088/catchup/d0b53f671be04b3fad12fae4f5f2d69b/`,
		`http://192.168.1.1:8088/ts/rtp/239.76.253.151:9000`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("playlist.m3u missing %q:\n%s", want, body)
		}
	}
}
