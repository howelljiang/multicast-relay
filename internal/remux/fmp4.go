package remux

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/yapingcat/gomedia/go-mp4"
)

// FragmentCallback is called when a new fMP4 fragment (moof+mdat) is ready.
type FragmentCallback func(data []byte)

// writeSeeker implements io.WriteSeeker backed by a bytes.Buffer.
type writeSeeker struct {
	buf    bytes.Buffer
	offset int64
}

func (ws *writeSeeker) Write(p []byte) (n int, err error) {
	n, err = ws.buf.Write(p)
	ws.offset += int64(n)
	return
}

func (ws *writeSeeker) Seek(offset int64, whence int) (int64, error) {
	var newOffset int64
	switch whence {
	case io.SeekStart:
		newOffset = offset
	case io.SeekCurrent:
		newOffset = ws.offset + offset
	default:
		return 0, fmt.Errorf("seek: unsupported whence %d", whence)
	}
	if newOffset < 0 || newOffset > int64(ws.buf.Len()) {
		return 0, fmt.Errorf("seek out of range: offset=%d len=%d", newOffset, ws.buf.Len())
	}
	ws.offset = newOffset
	return newOffset, nil
}

func (ws *writeSeeker) Bytes() []byte {
	return ws.buf.Bytes()
}

func (ws *writeSeeker) Reset() {
	ws.buf.Reset()
	ws.offset = 0
}

// FMP4Muxer converts PES packets into fragmented MP4 segments using gomedia's Movmuxer.
type FMP4Muxer struct {
	mu          sync.Mutex
	initSegment []byte
	onFragment  FragmentCallback
	muxer       *mp4.Movmuxer
	writer      *writeSeeker
	videoTrack  uint32
	audioTrack  uint32
	muxReady    bool
	initReady   chan struct{}
	initClosed  bool
	firstFrag   bool
	ptsBaseSet  bool
	ptsBase     uint64
	vidFrames   int // video frame count for lazy init trigger
}

// NewFMP4Muxer creates a new fMP4 muxer. The muxer is lazily initialized
// on the first call to Initialize(). The init segment is generated on the
// first fragment flush, after SPS/PPS have been collected from sample data.
func NewFMP4Muxer(onFragment FragmentCallback) *FMP4Muxer {
	return &FMP4Muxer{
		onFragment: onFragment,
		initReady:  make(chan struct{}),
	}
}

// InitSegment returns the cached init segment. May return nil if the init
// segment has not been generated yet. Call InitReady() to wait for it.
func (m *FMP4Muxer) InitSegment() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.initSegment
}

// InitReady returns a channel that is closed when the init segment is available.
func (m *FMP4Muxer) InitReady() <-chan struct{} {
	return m.initReady
}

// SetInitSegment sets the init segment externally.
func (m *FMP4Muxer) SetInitSegment(data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.initSegment == nil {
		m.initSegment = data
		if !m.initClosed {
			close(m.initReady)
			m.initClosed = true
		}
	}
}

// Initialize sets up the gomedia muxer with the given codecs. Must be called
// before writing samples. The init segment is generated lazily on the first
// fragment flush after samples have been written (so SPS/PPS can be collected).
func (m *FMP4Muxer) Initialize(videoCodec, audioCodec string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.muxReady {
		return nil
	}

	m.writer = &writeSeeker{}
	var err error
	m.muxer, err = mp4.CreateMp4Muxer(m.writer, mp4.WithMp4Flag(mp4.MP4_FLAG_FRAGMENT))
	if err != nil {
		return fmt.Errorf("create muxer: %w", err)
	}

	if videoCodec != "" {
		cid, ok := codecStrToMP4(videoCodec)
		if ok {
			m.videoTrack = m.muxer.AddVideoTrack(cid)
		}
	}
	if audioCodec != "" {
		cid, ok := codecStrToMP4(audioCodec)
		if ok {
			m.audioTrack = m.muxer.AddAudioTrack(cid)
		}
	}

	// Init segment is deferred to first flushFragmentLocked() call,
	// so that SPS/PPS (avcC/hvcC) are collected from sample data first.
	m.firstFrag = true
	m.muxReady = true

	return nil
}

// WriteVideo writes a video PES packet. If keyFrame is true, a fragment is flushed
// after writing. The init segment is generated on the first keyframe flush.
func (m *FMP4Muxer) WriteVideo(pts, dts uint64, data []byte, keyFrame bool, codec string) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("write video panic: %v", r)
		}
	}()

	if !m.muxReady {
		return errors.New("muxer not initialized")
	}
	if m.videoTrack == 0 {
		return nil
	}

	m.normalizeTS(&pts, &dts)

	// Pre-process H.264 Annex B data to remove false start codes that
	// would cause gomedia's GetPPSId/GetSPSId to panic on short segments.
	clean := cleanAnnexB(data)

	if err := m.muxer.Write(m.videoTrack, clean, pts, dts); err != nil {
		return fmt.Errorf("write video: %w", err)
	}

	m.vidFrames++

	if keyFrame {
		m.flushFragmentLocked(true)
	}

	return nil
}

// WriteAudio writes an audio PES packet.
func (m *FMP4Muxer) WriteAudio(pts uint64, data []byte, codec string) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("write audio panic: %v", r)
		}
	}()

	if !m.muxReady {
		return errors.New("muxer not initialized")
	}
	if m.audioTrack == 0 {
		return nil
	}

	dts := pts
	m.normalizeTS(&pts, &dts)

	if err := m.muxer.Write(m.audioTrack, data, pts, dts); err != nil {
		return fmt.Errorf("write audio: %w", err)
	}

	return nil
}

// Flush forces a fragment flush for periodic audio-only flushing.
// Does not generate the init segment — only keyframe flushes do that.
func (m *FMP4Muxer) Flush() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.muxReady {
		return
	}
	if m.firstFrag {
		if m.vidFrames >= 30 {
			m.flushFragmentLocked(true)
		}
		return
	}
	if m.writer.buf.Len() > 0 {
		m.flushFragmentLocked(false)
	}
}

// Close flushes remaining data and finalizes the muxer.
func (m *FMP4Muxer) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.muxReady {
		return nil
	}

	m.muxer.FlushFragment()
	if !m.firstFrag {
		data := m.writer.Bytes()
		if len(data) > 0 && m.onFragment != nil {
			m.onFragment(data)
		}
	}

	return m.muxer.WriteTrailer()
}

func (m *FMP4Muxer) flushFragmentLocked(fromKeyframe bool) {
	m.writer.Reset()

	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("flush fragment panic: %v", r)
			}
		}()
		err = m.muxer.FlushFragment()
	}()

	if err != nil {
		return
	}

	data := m.writer.Bytes()
	if len(data) == 0 {
		return
	}

	if m.firstFrag && fromKeyframe {
		moofIdx := bytes.Index(data, []byte("moof"))
		if moofIdx < 4 {
			return
		}
		m.initSegment = stripInitStss(data[:moofIdx-4])
		if !m.initClosed {
			close(m.initReady)
			m.initClosed = true
		}

		// moof box starts at size field (4 bytes before "moof")
		data = data[moofIdx-4:]
		m.firstFrag = false
	}

	if len(data) > 0 && m.onFragment != nil {
		m.onFragment(data)
	}
}

func (m *FMP4Muxer) normalizeTS(pts, dts *uint64) {
	if !m.ptsBaseSet {
		m.ptsBase = *pts
		m.ptsBaseSet = true
	}
	// Convert from 90kHz MPEG-TS ticks to milliseconds (gomedia uses timescale=1000)
	*pts = (*pts - m.ptsBase) / 90
	*dts = (*dts - m.ptsBase) / 90
	if *dts > *pts {
		*dts = *pts
	}
}

// codecStrToMP4 maps our codec strings to gomedia MP4_CODEC_TYPE constants.
func codecStrToMP4(codec string) (mp4.MP4_CODEC_TYPE, bool) {
	switch codec {
	case "h264", "avc1":
		return mp4.MP4_CODEC_H264, true
	case "hevc", "hev1", "h265":
		return mp4.MP4_CODEC_H265, true
	case "aac", "mp4a":
		return mp4.MP4_CODEC_AAC, true
	case "mp2":
		return mp4.MP4_CODEC_MP2, true
	case "mp3":
		return mp4.MP4_CODEC_MP3, true
	default:
		return 0, false
	}
}

var _ = fmt.Sprintf

// cleanAnnexB removes false start-code patterns from H.264 Annex B data
// that would cause gomedia's NAL parsers to panic. It scans for genuine
// start codes (checking that what follows looks like a valid NAL header)
// and discards segments that are too short to contain a valid NAL unit.
func stripInitStss(data []byte) []byte {
	idx := bytes.Index(data, []byte("stss"))
	if idx < 4 {
		return data
	}
	start := idx - 4
	if start+4 > len(data) {
		return data
	}
	size := int(uint32(data[start])<<24 | uint32(data[start+1])<<16 | uint32(data[start+2])<<8 | uint32(data[start+3]))
	if size < 8 || start+size > len(data) {
		return data
	}

	out := make([]byte, 0, len(data)-size)
	out = append(out, data[:start]...)
	out = append(out, data[start+size:]...)
	for _, box := range []string{"moov", "trak", "mdia", "minf", "stbl"} {
		adjustBoxSize(out, box, -size)
	}
	return out
}

func adjustBoxSize(data []byte, box string, delta int) {
	idx := bytes.Index(data, []byte(box))
	if idx < 4 {
		return
	}
	pos := idx - 4
	size := int(uint32(data[pos])<<24 | uint32(data[pos+1])<<16 | uint32(data[pos+2])<<8 | uint32(data[pos+3]))
	size += delta
	data[pos] = byte(size >> 24)
	data[pos+1] = byte(size >> 16)
	data[pos+2] = byte(size >> 8)
	data[pos+3] = byte(size)
}

func cleanAnnexB(data []byte) []byte {
	if len(data) < 4 {
		return data
	}

	starts := make([]int, 0, 8)
	for i := 0; i <= len(data)-4; i++ {
		if data[i] != 0 || data[i+1] != 0 {
			continue
		}
		if data[i+2] == 0 && data[i+3] == 1 {
			starts = append(starts, i)
			i += 3
			continue
		}
		if data[i+2] == 1 {
			starts = append(starts, i)
			i += 2
		}
	}

	if len(starts) == 0 {
		return data
	}

	out := make([]byte, 0, len(data))
	for idx, start := range starts {
		scLen := 3
		if start+3 < len(data) && data[start+2] == 0 && data[start+3] == 1 {
			scLen = 4
		}
		nalStart := start + scLen
		if nalStart >= len(data) {
			continue
		}

		end := len(data)
		if idx+1 < len(starts) {
			end = starts[idx+1]
		}
		if end <= nalStart {
			continue
		}

		nalType := data[nalStart] & 0x1f
		if nalType == 0 || nalType > 12 {
			continue
		}
		out = append(out, data[start:end]...)
	}

	if len(out) == 0 {
		return data
	}
	return out
}
