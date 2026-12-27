package codec

import "multicast-relay/internal/demux"

// CodecInfo describes the codec configuration of a stream.
type CodecInfo struct {
	VideoCodec string `json:"videoCodec,omitempty"`
	AudioCodec string `json:"audioCodec,omitempty"`
	HasVideo   bool   `json:"hasVideo"`
	HasAudio   bool   `json:"hasAudio"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Interlaced bool   `json:"interlaced,omitempty"`
}

// DetectFromPMT extracts codec information from PMT info.
func DetectFromPMT(pmt *demux.PMTInfo) *CodecInfo {
	if pmt == nil {
		return &CodecInfo{}
	}
	return &CodecInfo{
		VideoCodec: pmt.VideoCodec,
		AudioCodec: pmt.AudioCodec,
		HasVideo:   pmt.HasVideo,
		HasAudio:   pmt.HasAudio,
		Width:      pmt.Width,
		Height:     pmt.Height,
		Interlaced: pmt.Interlaced,
	}
}

// MIMECodec returns the MIME codec string for MSE SourceBuffer.
func (c *CodecInfo) MIMECodec() string {
	videoMIME := videoCodecToMIME(c.VideoCodec)
	audioMIME := audioCodecToMIME(c.AudioCodec)

	if videoMIME != "" && audioMIME != "" {
		return `video/mp4; codecs="` + videoMIME + `, ` + audioMIME + `"`
	}
	if videoMIME != "" {
		return `video/mp4; codecs="` + videoMIME + `"`
	}
	if audioMIME != "" {
		return `audio/mp4; codecs="` + audioMIME + `"`
	}
	return "video/mp4"
}

func videoCodecToMIME(codec string) string {
	switch codec {
	case "h264":
		return "avc1.640028"
	case "hevc":
		return "hev1.1.6.L120.90"
	}
	return ""
}

func audioCodecToMIME(codec string) string {
	switch codec {
	case "aac":
		return "mp4a.40.2"
	case "mp2":
		return "mp4a.40.33"
	case "ac3":
		return "ac-3"
	}
	return ""
}
