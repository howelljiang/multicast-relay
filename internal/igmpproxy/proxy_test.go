package igmpproxy

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

func TestStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(vifctl{}); got != 16 {
		t.Fatalf("vifctl size = %d, want 16", got)
	}
	if got := unsafe.Sizeof(mfcctl{}); got != 60 {
		t.Fatalf("mfcctl size = %d, want 60", got)
	}
}

func TestParseIGMPv2ReportAndLeave(t *testing.T) {
	pkt := make([]byte, 28)
	pkt[0] = 0x45
	pkt[9] = 2
	// IGMPv2 Report for 239.76.253.151
	pkt[20] = igmpTypeV2Report
	pkt[24], pkt[25], pkt[26], pkt[27] = 239, 76, 253, 151

	events := parseIGMPPacket(pkt)
	if len(events) != 1 || events[0].Leave || events[0].Group != [4]byte{239, 76, 253, 151} {
		t.Fatalf("unexpected v2 report events: %+v", events)
	}

	pkt[20] = igmpTypeV2Leave
	events = parseIGMPPacket(pkt)
	if len(events) != 1 || !events[0].Leave || events[0].Group != [4]byte{239, 76, 253, 151} {
		t.Fatalf("unexpected v2 leave events: %+v", events)
	}
}

func TestParseIGMPv3Report(t *testing.T) {
	// IP header (20) + IGMPv3 header (8) + 2 group records (8 + 8)
	pkt := make([]byte, 20+8+16)
	pkt[0] = 0x45
	pkt[9] = 2
	igmp := pkt[20:]
	igmp[0] = igmpTypeV3Report
	binary.BigEndian.PutUint16(igmp[6:8], 2)

	// Record 1: CHANGE_TO_EXCLUDE_MODE 239.76.253.151 (join)
	rec1 := igmp[8:16]
	rec1[0] = v3ChangeToExcludeMode
	rec1[4], rec1[5], rec1[6], rec1[7] = 239, 76, 253, 151

	// Record 2: CHANGE_TO_INCLUDE_MODE 239.76.253.152 with 0 sources (leave)
	rec2 := igmp[16:24]
	rec2[0] = v3ChangeToIncludeMode
	rec2[4], rec2[5], rec2[6], rec2[7] = 239, 76, 253, 152

	events := parseIGMPPacket(pkt)
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	if events[0].Leave || events[0].Group != [4]byte{239, 76, 253, 151} {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if !events[1].Leave || events[1].Group != [4]byte{239, 76, 253, 152} {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
}

func TestForwardableMulticastFilter(t *testing.T) {
	if !isForwardableMulticast([4]byte{239, 76, 253, 151}) {
		t.Fatal("expected 239.76.253.151 to be forwardable")
	}
	if isForwardableMulticast([4]byte{224, 0, 0, 251}) {
		t.Fatal("expected mDNS 224.0.0.251 not to be forwardable")
	}
	if isForwardableMulticast([4]byte{239, 255, 255, 250}) {
		t.Fatal("expected SSDP 239.255.255.250 not to be forwardable")
	}
	if isForwardableMulticast([4]byte{192, 168, 1, 1}) {
		t.Fatal("expected unicast not to be forwardable")
	}
}

func TestBuildIGMPv2QueryPacket(t *testing.T) {
	pkt := buildIGMPv2QueryPacket([4]byte{192, 168, 100, 1}, [4]byte{224, 0, 0, 1}, [4]byte{0, 0, 0, 0}, 100)
	if len(pkt) != 32 {
		t.Fatalf("packet len = %d, want 32", len(pkt))
	}
	if internetChecksum(pkt[:24]) != 0 {
		t.Fatal("invalid IP header checksum")
	}
	if internetChecksum(pkt[24:32]) != 0 {
		t.Fatal("invalid IGMP checksum")
	}
}
