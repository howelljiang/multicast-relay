package remux

import (
	"testing"
	"time"
)

func TestInitGenerationAndFragment(t *testing.T) {
	var fragments [][]byte
	var initSegData []byte

	onFrag := func(data []byte) {
		buf := make([]byte, len(data))
		copy(buf, data)
		fragments = append(fragments, buf)
	}

	muxer := NewFMP4Muxer(onFrag)

	if err := muxer.Initialize("h264", "aac"); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	// Simulated non-IDR frames with SPS/PPS (mimics x264 baseline output)
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1e, 0xac, 0xd9, 0x40, 0x78, 0x05, 0x6f, 0xfc, 0x80, 0x00, 0x01, 0xf4, 0x00, 0x00, 0x3d, 0x09, 0x00, 0x1e, 0xff, 0x1b, 0x01}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xeb, 0xcc, 0xb2, 0x2c}
	frame := []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9a, 0x02, 0x6d, 0x17, 0x03, 0xfc, 0xbd, 0x50, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x10}
	sample := append(append(sps, pps...), frame...)

	for i := 0; i < 35; i++ {
		pts := uint64(i * 3000)
		if err := muxer.WriteVideo(pts, pts, sample, false, "h264"); err != nil {
			t.Fatalf("WriteVideo %d: %v", i, err)
		}
	}

	muxer.Flush()

	select {
	case <-muxer.InitReady():
		initSegData = muxer.InitSegment()
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for init segment")
	}

	if len(initSegData) == 0 {
		t.Fatal("init segment is empty")
	}

	// Init segment box check
	if len(initSegData) < 8 || string(initSegData[4:8]) != "ftyp" {
		t.Errorf("init segment missing ftyp box")
	}

	if len(fragments) == 0 {
		t.Fatal("expected at least one fragment")
	}

	frag := fragments[0]
	if len(frag) < 8 {
		t.Fatal("fragment too small")
	}

	// Fragment must start with moof, not ftyp
	fragType := string(frag[4:8])
	if fragType == "ftyp" {
		t.Error("fragment still contains init segment prefix")
	}
	if fragType != "moof" {
		t.Errorf("fragment should start with moof, got %s", fragType)
	}

	t.Logf("Init: %d bytes, Fragment: %d bytes, type: %s", len(initSegData), len(frag), fragType)

	// Verify avcC box is present in init segment
	if !bytesContains(initSegData, []byte("avcC")) {
		t.Error("init segment missing avcC box")
	}
}

func bytesContains(data, pattern []byte) bool {
	for i := 0; i <= len(data)-len(pattern); i++ {
		if string(data[i:i+len(pattern)]) == string(pattern) {
			return true
		}
	}
	return false
}
