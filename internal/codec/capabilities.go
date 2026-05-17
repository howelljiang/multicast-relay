package codec

import (
	"encoding/json"
	"fmt"
	"strings"
)

// HelloMessage is sent by the client on WebSocket connect.
type HelloMessage struct {
	Type      string   `json:"type"`
	Codecs    []string `json:"codecs"`
	UserAgent string   `json:"userAgent"`
}

// WelcomeMessage is sent by the server after codec negotiation.
type WelcomeMessage struct {
	Type        string `json:"type"`
	Stream      string `json:"stream"`
	Codec       string `json:"codec,omitempty"`
	MIMECodec   string `json:"mimeCodec,omitempty"`
	UseHLS      bool   `json:"useHls,omitempty"`
	InitSegment string `json:"initSegment,omitempty"` // base64
	Error       string `json:"error,omitempty"`
}

// Capabilities represents parsed client capabilities.
type Capabilities struct {
	SupportsH264 bool
	SupportsH265 bool
	SupportsAAC  bool
	IsSafari     bool
	IsFirefox    bool
	IsChrome     bool
	IsEdge       bool
}

// ParseCapabilities extracts codec support from a hello message.
func ParseCapabilities(hello *HelloMessage) *Capabilities {
	caps := &Capabilities{}
	caps.IsSafari = strings.Contains(hello.UserAgent, "Safari") && !strings.Contains(hello.UserAgent, "Chrome")
	caps.IsFirefox = strings.Contains(hello.UserAgent, "Firefox")
	caps.IsChrome = strings.Contains(hello.UserAgent, "Chrome") && !strings.Contains(hello.UserAgent, "Edge")
	caps.IsEdge = strings.Contains(hello.UserAgent, "Edge")

	for _, c := range hello.Codecs {
		switch {
		case strings.HasPrefix(c, "avc1"):
			caps.SupportsH264 = true
		case strings.HasPrefix(c, "hev1") || strings.HasPrefix(c, "hvc1"):
			caps.SupportsH265 = true
		case strings.HasPrefix(c, "mp4a"):
			caps.SupportsAAC = true
		}
	}

	return caps
}

// Negotiate determines the best playback path for a given stream/client combination.
func Negotiate(caps *Capabilities, streamCodec string) *WelcomeMessage {
	return NegotiateWithInitSegment(caps, streamCodec, nil)
}

// NegotiateWithInitSegment determines playback path and derives H.264 profile from avcC when available.
func NegotiateWithInitSegment(caps *Capabilities, streamCodec string, initSegment []byte) *WelcomeMessage {
	welcome := &WelcomeMessage{Type: "welcome"}

	switch streamCodec {
	case "h264":
		// H.264 works everywhere via MSE
		codec := h264CodecFromInitSegment(initSegment)
		if codec == "" {
			codec = "avc1.42c00b"
		}
		welcome.Codec = codec
		welcome.MIMECodec = fmt.Sprintf(`video/mp4; codecs="%s"`, codec)

	case "hevc":
		if caps.IsSafari {
			// Safari: native HLS handles H.265 well
			welcome.UseHLS = true
			return welcome
		}
		if caps.IsFirefox {
			// Firefox doesn't support H.265 in MSE
			welcome.UseHLS = true
			return welcome
		}
		if caps.SupportsH265 {
			welcome.Codec = "hev1.1.6.L120.90"
			welcome.MIMECodec = `video/mp4; codecs="hev1.1.6.L120.90, mp4a.40.2"`
		} else {
			welcome.UseHLS = true
		}

	case "unknown", "":
		// Unknown codec — fall back to HLS
		welcome.UseHLS = true
	}

	return welcome
}

func h264CodecFromInitSegment(initSegment []byte) string {
	idx := strings.Index(string(initSegment), "avcC")
	if idx < 0 || idx+8 > len(initSegment) {
		return ""
	}
	avccStart := idx + 4
	if avccStart+4 > len(initSegment) {
		return ""
	}
	return fmt.Sprintf("avc1.%02x%02x%02x", initSegment[avccStart+1], initSegment[avccStart+2], initSegment[avccStart+3])
}

// ParseHello parses a JSON hello message.
func ParseHello(data []byte) (*HelloMessage, error) {
	var hello HelloMessage
	if err := json.Unmarshal(data, &hello); err != nil {
		return nil, err
	}
	return &hello, nil
}

// BuildWelcomeJSON builds a welcome message as JSON bytes.
func BuildWelcomeJSON(w *WelcomeMessage) ([]byte, error) {
	return json.Marshal(w)
}
