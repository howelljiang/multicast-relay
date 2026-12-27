package config

import (
	"testing"
	"time"
)

func TestParsePOSIXTZ(t *testing.T) {
	loc, ok := parsePOSIXTZ("CST-8")
	if !ok {
		t.Fatal("failed to parse CST-8")
	}
	if loc.String() != "CST" {
		t.Fatalf("name = %q, want CST", loc.String())
	}
	ref := time.Date(2026, 12, 27, 22, 0, 0, 0, loc)
	_, off := ref.Zone()
	if off != 8*3600 {
		t.Fatalf("offset = %d, want %d", off, 8*3600)
	}
	if got := xmltvTime(ref); got != "20261227220000 +0800" {
		t.Fatalf("xmltvTime = %q, want 20261227220000 +0800", got)
	}
}
