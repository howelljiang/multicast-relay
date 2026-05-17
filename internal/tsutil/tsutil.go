package tsutil

import "fmt"

const RTPHeaderMinLen = 12

func LooksLikeTS(data []byte) bool {
	if len(data) < 188 || data[0] != 0x47 {
		return false
	}
	if len(data) >= 376 && data[188] != 0x47 {
		return false
	}
	return true
}

// StripRTP removes the RTP header from a datagram carrying MPEG-TS payload.
func StripRTP(data []byte) ([]byte, error) {
	if len(data) < RTPHeaderMinLen {
		return nil, fmt.Errorf("short rtp packet")
	}
	version := data[0] >> 6
	if version != 2 {
		return nil, fmt.Errorf("invalid rtp version %d", version)
	}
	cc := int(data[0] & 0x0f)
	headerLen := RTPHeaderMinLen + cc*4
	if len(data) < headerLen {
		return nil, fmt.Errorf("short rtp csrc header")
	}
	if data[0]&0x10 != 0 {
		if len(data) < headerLen+4 {
			return nil, fmt.Errorf("short rtp extension header")
		}
		extLen := int(data[headerLen+2])<<8 | int(data[headerLen+3])
		headerLen += 4 + extLen*4
		if len(data) < headerLen {
			return nil, fmt.Errorf("short rtp extension payload")
		}
	}
	return data[headerLen:], nil
}

type ContinuityStats struct {
	Packets       uint64 `json:"packets"`
	Discontinuity uint64 `json:"discontinuity"`
	SyncLoss      uint64 `json:"syncLoss"`
	Invalid       uint64 `json:"invalid"`
}

type ContinuityChecker struct {
	seen map[uint16]uint8
}

func NewContinuityChecker() *ContinuityChecker {
	return &ContinuityChecker{seen: make(map[uint16]uint8)}
}

func (c *ContinuityChecker) Check(data []byte) ContinuityStats {
	var stats ContinuityStats
	for len(data) >= 188 {
		packet := data[:188]
		data = data[188:]
		if packet[0] != 0x47 {
			stats.SyncLoss++
			continue
		}
		stats.Packets++
		pid := uint16(packet[1]&0x1f)<<8 | uint16(packet[2])
		adaptationFieldControl := (packet[3] >> 4) & 0x03
		if adaptationFieldControl == 0 {
			stats.Invalid++
			continue
		}
		if adaptationFieldControl == 2 || adaptationFieldControl == 3 {
			if int(packet[4]) > 183 {
				stats.Invalid++
				continue
			}
		}
		if adaptationFieldControl == 2 {
			continue
		}
		counter := packet[3] & 0x0f
		last, ok := c.seen[pid]
		if ok && counter != (last+1)&0x0f {
			stats.Discontinuity++
		}
		c.seen[pid] = counter
	}
	if len(data) > 0 {
		stats.Invalid++
	}
	return stats
}
