package demux

import (
	"io"
	"sync"

	gomediacodec "github.com/yapingcat/gomedia/go-codec"
	"github.com/yapingcat/gomedia/go-mpeg2"
)

// PESPacket represents a demuxed elementary stream packet.
type PESPacket struct {
	CID      mpeg2.TS_STREAM_TYPE
	PTS      uint64
	DTS      uint64
	Data     []byte
	KeyFrame bool
}

// PMTInfo holds detected codec information.
type PMTInfo struct {
	HasVideo        bool
	HasAudio        bool
	VideoCodec      string
	AudioCodec      string
	VideoStreamType mpeg2.TS_STREAM_TYPE
	AudioStreamType mpeg2.TS_STREAM_TYPE
	Width           int
	Height          int
	Interlaced      bool
}

// Demuxer wraps gomedia's TS demuxer.
type Demuxer struct {
	inner    *mpeg2.TSDemuxer
	videoCh  chan *PESPacket
	audioCh  chan *PESPacket
	pmtMu    sync.RWMutex
	pmtInfo  *PMTInfo
	pmtReady chan struct{}
	pmtOnce  sync.Once

	pr *io.PipeReader
	pw *io.PipeWriter

	done chan struct{}
}

// NewDemuxer creates a new TS demuxer.
func NewDemuxer() *Demuxer {
	pr, pw := io.Pipe()

	d := &Demuxer{
		inner:    mpeg2.NewTSDemuxer(),
		videoCh:  make(chan *PESPacket, 128),
		audioCh:  make(chan *PESPacket, 128),
		pmtReady: make(chan struct{}),
		pr:       pr,
		pw:       pw,
		done:     make(chan struct{}),
	}

	d.inner.OnFrame = d.onFrame

	go func() {
		defer func() {
			if r := recover(); r != nil {
				// gomedia's TS demuxer panics on malformed data;
				// close the pipe so feeders don't block forever.
				pw.Close()
			}
		}()
		d.inner.Input(pr)
	}()

	return d
}

func (d *Demuxer) onFrame(cid mpeg2.TS_STREAM_TYPE, frame []byte, pts uint64, dts uint64) {
	// Build PMT info incrementally as stream types are discovered
	d.pmtMu.Lock()
	if d.pmtInfo == nil {
		d.pmtInfo = &PMTInfo{}
	}
	switch cid {
	case mpeg2.TS_STREAM_H264:
		if !d.pmtInfo.HasVideo {
			d.pmtInfo.VideoCodec = "h264"
			d.pmtInfo.VideoStreamType = cid
			d.pmtInfo.HasVideo = true
		}
	case mpeg2.TS_STREAM_H265:
		if !d.pmtInfo.HasVideo {
			d.pmtInfo.VideoCodec = "hevc"
			d.pmtInfo.VideoStreamType = cid
			d.pmtInfo.HasVideo = true
		}
	case mpeg2.TS_STREAM_AAC:
		if !d.pmtInfo.HasAudio {
			d.pmtInfo.AudioCodec = "aac"
			d.pmtInfo.AudioStreamType = cid
			d.pmtInfo.HasAudio = true
		}
	case mpeg2.TS_STREAM_AUDIO_MPEG1, mpeg2.TS_STREAM_AUDIO_MPEG2:
		if !d.pmtInfo.HasAudio {
			d.pmtInfo.AudioCodec = "mp2"
			d.pmtInfo.AudioStreamType = cid
			d.pmtInfo.HasAudio = true
		}
	}
	data := make([]byte, len(frame))
	copy(data, frame)
	d.updateVideoDetailsLocked(cid, data)
	ready := d.pmtInfo.HasVideo
	d.pmtMu.Unlock()

	// Signal PMT ready once we have at least video
	if ready {
		d.pmtOnce.Do(func() {
			close(d.pmtReady)
		})
	}

	pkt := &PESPacket{
		CID:      cid,
		PTS:      pts,
		DTS:      dts,
		Data:     data,
		KeyFrame: isKeyFrame(cid, frame),
	}

	if isVideoCID(cid) {
		select {
		case d.videoCh <- pkt:
		case <-d.done:
		default:
		}
	} else if isAudioCID(cid) {
		select {
		case d.audioCh <- pkt:
		case <-d.done:
		default:
		}
	}
}

func (d *Demuxer) updateVideoDetailsLocked(cid mpeg2.TS_STREAM_TYPE, frame []byte) {
	if d.pmtInfo == nil || d.pmtInfo.Width > 0 || !isVideoCID(cid) {
		return
	}
	gomediacodec.SplitFrameWithStartCode(frame, func(nalu []byte) bool {
		if len(nalu) == 0 {
			return true
		}
		switch cid {
		case mpeg2.TS_STREAM_H264:
			if gomediacodec.H264NaluType(nalu) == gomediacodec.H264_NAL_SPS {
				width, height := gomediacodec.GetH264Resolution(nalu)
				d.pmtInfo.Width = int(width)
				d.pmtInfo.Height = int(height)
				return false
			}
		case mpeg2.TS_STREAM_H265:
			if gomediacodec.H265NaluType(nalu) == gomediacodec.H265_NAL_SPS {
				width, height := gomediacodec.GetH265Resolution(nalu)
				d.pmtInfo.Width = int(width)
				d.pmtInfo.Height = int(height)
				return false
			}
		}
		return true
	})
}

// Feed sends raw TS packet data to the demuxer.
func (d *Demuxer) Feed(data []byte) error {
	_, err := d.pw.Write(data)
	return err
}

// VideoPES returns the video PES channel.
func (d *Demuxer) VideoPES() <-chan *PESPacket {
	return d.videoCh
}

// AudioPES returns the audio PES channel.
func (d *Demuxer) AudioPES() <-chan *PESPacket {
	return d.audioCh
}

// PMT returns the detected PMT info. Blocks until available.
func (d *Demuxer) PMT() *PMTInfo {
	<-d.pmtReady
	return d.PMTSnapshot()
}

func (d *Demuxer) PMTSnapshot() *PMTInfo {
	d.pmtMu.RLock()
	defer d.pmtMu.RUnlock()
	if d.pmtInfo == nil {
		return nil
	}
	snapshot := *d.pmtInfo
	return &snapshot
}

// PMTReady returns a channel that closes when PMT info is ready.
func (d *Demuxer) PMTReady() <-chan struct{} {
	return d.pmtReady
}

// Close stops the demuxer.
func (d *Demuxer) Close() {
	select {
	case <-d.done:
	default:
		close(d.done)
	}
	d.pw.Close()
}

func isVideoCID(cid mpeg2.TS_STREAM_TYPE) bool {
	return cid == mpeg2.TS_STREAM_H264 || cid == mpeg2.TS_STREAM_H265
}

func isAudioCID(cid mpeg2.TS_STREAM_TYPE) bool {
	return cid == mpeg2.TS_STREAM_AAC ||
		cid == mpeg2.TS_STREAM_AUDIO_MPEG1 ||
		cid == mpeg2.TS_STREAM_AUDIO_MPEG2
}

func isKeyFrame(cid mpeg2.TS_STREAM_TYPE, data []byte) bool {
	switch cid {
	case mpeg2.TS_STREAM_H264:
		return detectH264KeyFrame(data)
	case mpeg2.TS_STREAM_H265:
		return detectH265KeyFrame(data)
	}
	return false
}

func detectH264KeyFrame(data []byte) bool {
	for i := 0; i < len(data)-4; i++ {
		if data[i] == 0 && data[i+1] == 0 {
			var nalType uint8
			if data[i+2] == 1 {
				nalType = data[i+3] & 0x1f
			} else if data[i+2] == 0 && i+4 < len(data) && data[i+3] == 1 {
				nalType = data[i+4] & 0x1f
			} else {
				continue
			}
			if nalType == 5 {
				return true
			}
		}
	}
	return false
}

func detectH265KeyFrame(data []byte) bool {
	for i := 0; i < len(data)-5; i++ {
		if data[i] == 0 && data[i+1] == 0 {
			var nalType uint8
			if data[i+2] == 1 {
				nalType = (data[i+3] >> 1) & 0x3f
			} else if data[i+2] == 0 && data[i+3] == 1 {
				nalType = (data[i+4] >> 1) & 0x3f
			} else {
				continue
			}
			if nalType >= 16 && nalType <= 21 {
				return true
			}
		}
	}
	return false
}
