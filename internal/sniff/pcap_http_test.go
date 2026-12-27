package sniff

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func buildTestPCAPPacket(srcIP, dstIP [4]byte, srcPort, dstPort uint16, seq uint32, flags byte, payload []byte) []byte {
	// Ethernet (14) + IPv4 (20) + TCP (20) + payload
	eth := make([]byte, 14)
	binary.BigEndian.PutUint16(eth[12:14], 0x0800)

	ipLen := 20 + 20 + len(payload)
	ip := make([]byte, 20)
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
	ip[9] = 6 // TCP
	copy(ip[12:16], srcIP[:])
	copy(ip[16:20], dstIP[:])

	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp[0:2], srcPort)
	binary.BigEndian.PutUint16(tcp[2:4], dstPort)
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	tcp[12] = 0x50 // 20-byte header
	tcp[13] = flags

	frame := append(eth, ip...)
	frame = append(frame, tcp...)
	frame = append(frame, payload...)
	return frame
}

func wrapPCAP(frames [][]byte) []byte {
	var buf bytes.Buffer
	// Global header (little-endian, DLT_EN10MB=1)
	var ghdr [24]byte
	binary.LittleEndian.PutUint32(ghdr[0:4], 0xa1b2c3d4)
	binary.LittleEndian.PutUint16(ghdr[4:6], 2)
	binary.LittleEndian.PutUint16(ghdr[6:8], 4)
	binary.LittleEndian.PutUint32(ghdr[16:20], 65535)
	binary.LittleEndian.PutUint32(ghdr[20:24], 1)
	buf.Write(ghdr[:])

	for i, frame := range frames {
		var phdr [16]byte
		binary.LittleEndian.PutUint32(phdr[0:4], uint32(1778000000+i))
		binary.LittleEndian.PutUint32(phdr[8:12], uint32(len(frame)))
		binary.LittleEndian.PutUint32(phdr[12:16], uint32(len(frame)))
		buf.Write(phdr[:])
		buf.Write(frame)
	}
	return buf.Bytes()
}

func TestStreamAssemblerGzipAndCredentialExtraction(t *testing.T) {
	var gzBody bytes.Buffer
	zw := gzip.NewWriter(&gzBody)
	_, _ = zw.Write([]byte(`{"status":"0000","msg":{"license":"abc123license456","ability":"2a000213"}}`))
	_ = zw.Close()

	reqBytes := []byte("POST /aaa/apk/license?userId=TESTUSER001%40VOD&stbId=00100000000011112222AABBCCDDEEFF&userToken=NEWTOKEN9988776655 HTTP/1.1\r\n" +
		"Host: 10.255.9.221\r\n" +
		"User-Agent: Dalvik/2.1.0 (Linux; U; Android 9; SY910 Build/PI)\r\n" +
		"Content-Length: 0\r\n\r\n")
	respHeader := []byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Encoding: gzip\r\nContent-Length: " +
		itoa(gzBody.Len()) + "\r\n\r\n")
	respBytes := append(respHeader, gzBody.Bytes()...)

	// Split request across 2 TCP segments out of order to test reassembly.
	split := len(reqBytes) / 2
	stbIP := [4]byte{192, 168, 100, 101}
	srvIP := [4]byte{10, 255, 9, 221}
	pcap := wrapPCAP([][]byte{
		buildTestPCAPPacket(stbIP, srvIP, 54321, 80, 999, 0x02, nil), // SYN
		buildTestPCAPPacket(stbIP, srvIP, 54321, 80, uint32(1000+split), 0x18, reqBytes[split:]),
		buildTestPCAPPacket(stbIP, srvIP, 54321, 80, 1000, 0x18, reqBytes[:split]),
		buildTestPCAPPacket(srvIP, stbIP, 80, 54321, 5000, 0x18, respBytes),
		buildTestPCAPPacket(srvIP, stbIP, 80, 54321, uint32(5000+len(respBytes)), 0x11, nil),
	})

	dir := t.TempDir()
	provDir := filepath.Join(dir, "providers")
	var updatedKeys []string
	mgr := NewManager(Config{
		OutputDir:        filepath.Join(dir, "sniff"),
		SampleDir:        filepath.Join(dir, "samples"),
		ProviderDir:      provDir,
		ActiveProvider:   "default",
		MaxBodyBytes:     1024 * 1024,
		AutoExtractCreds: true,
		OnCredentialsUpdate: func(changes map[string]string) {
			for k := range changes {
				updatedKeys = append(updatedKeys, k)
			}
		},
	})

	res, err := mgr.ImportCapture(bytes.NewReader(pcap), "test.pcap")
	if err != nil {
		t.Fatalf("ImportCapture failed: %v", err)
	}
	if res.ExchangesParsed != 1 {
		t.Fatalf("ExchangesParsed = %d, want 1", res.ExchangesParsed)
	}
	snap := mgr.CredentialsSnapshot()
	if snap.User["userToken"] != "NEWTOKEN9988776655" {
		t.Fatalf("userToken = %q, want NEWTOKEN9988776655", snap.User["userToken"])
	}
	if snap.Auth["license"] != "abc123license456" {
		t.Fatalf("license = %q, want abc123license456", snap.Auth["license"])
	}
	if snap.Endpoints["aaaBaseUrl"] != "http://10.255.9.221" {
		t.Fatalf("aaaBaseUrl = %q, want http://10.255.9.221", snap.Endpoints["aaaBaseUrl"])
	}
	if len(updatedKeys) == 0 {
		t.Fatal("expected OnCredentialsUpdate callback to fire")
	}

	// Verify synced models.json on disk.
	data, err := os.ReadFile(filepath.Join(provDir, "default", "models.json"))
	if err != nil {
		t.Fatalf("read synced models.json: %v", err)
	}
	var models map[string]map[string]any
	if err := json.Unmarshal(data, &models); err != nil {
		t.Fatalf("parse models.json: %v", err)
	}
	if models["user"]["userToken"] != "NEWTOKEN9988776655" {
		t.Fatalf("synced models.json userToken = %v", models["user"]["userToken"])
	}
}

func TestRealPCAPNGCaptureIfPresent(t *testing.T) {
	pcapPath := os.Getenv("IPTV_TEST_PCAP")
	if pcapPath == "" {
		t.Skip("IPTV_TEST_PCAP not set")
	}
	if _, err := os.Stat(pcapPath); err != nil {
		t.Skip("real pcapng capture not present")
	}

	dir := t.TempDir()
	mgr := NewManager(Config{
		OutputDir:        filepath.Join(dir, "sniff"),
		SampleDir:        filepath.Join(dir, "samples"),
		ProviderDir:      filepath.Join(dir, "providers"),
		ActiveProvider:   "default",
		MaxBodyBytes:     1024 * 1024,
		AutoExtractCreds: true,
	})
	res, err := mgr.ImportCaptureFile(pcapPath)
	if err != nil {
		t.Fatalf("ImportCaptureFile failed: %v", err)
	}
	t.Logf("Parsed %d exchanges, %d candidates, endpoints=%v", res.ExchangesParsed, res.CandidatesAdded, res.CredentialSummary.Endpoints)
	if res.ExchangesParsed == 0 {
		t.Fatal("expected >0 HTTP exchanges from itv4.pcapng")
	}
	snap := mgr.CredentialsSnapshot()
	if snap.User["userToken"] == "" || snap.STB["stbId"] == "" || snap.User["userId"] == "" {
		t.Fatalf("expected userToken/stbId/userId extracted from itv4.pcapng, got user=%v stb=%v", snap.User, snap.STB)
	}
}

func itoa(n int) string {
	return string(bytes.TrimSpace([]byte(fmtInt(n))))
}

func fmtInt(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
