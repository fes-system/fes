// Package avmux multiplexes FogCast's framed FESF video and FESA audio streams
// into a live-streaming Matroska (MKV) container aligned on mono_ns timestamps.
package avmux

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	ebmlIDHeader            uint32 = 0x1A45DFA3
	ebmlIDVersion           uint32 = 0x4286
	ebmlIDReadVersion       uint32 = 0x42F7
	ebmlIDMaxIDLength       uint32 = 0x42F2
	ebmlIDMaxSizeLength     uint32 = 0x42F3
	ebmlIDDocType           uint32 = 0x4282
	ebmlIDDocTypeVersion    uint32 = 0x4287
	ebmlIDDocTypeReadVer    uint32 = 0x4285
	mkvIDSegment            uint32 = 0x18538067
	mkvIDInfo               uint32 = 0x1549A966
	mkvIDTimestampScale     uint32 = 0x2AD7B1
	mkvIDMuxingApp          uint32 = 0x4D80
	mkvIDWritingApp         uint32 = 0x5741
	mkvIDTracks             uint32 = 0x1654AE6B
	mkvIDTrackEntry         uint32 = 0xAE
	mkvIDTrackNumber        uint32 = 0xD7
	mkvIDTrackUID           uint32 = 0x73C5
	mkvIDTrackType          uint32 = 0x83
	mkvIDFlagLacing         uint32 = 0x9C
	mkvIDCodecID            uint32 = 0x86
	mkvIDVideo              uint32 = 0xE0
	mkvIDPixelWidth         uint32 = 0xB0
	mkvIDPixelHeight        uint32 = 0xBA
	mkvIDAudio              uint32 = 0xE1
	mkvIDSamplingFrequency  uint32 = 0xB5
	mkvIDChannels           uint32 = 0x9F
	mkvIDBitDepth           uint32 = 0x6264
	mkvIDCluster            uint32 = 0x1F43B675
	mkvIDClusterTimestamp   uint32 = 0xE7
	mkvIDSimpleBlock        uint32 = 0xA3
	mkvTrackVideo           uint8  = 1
	mkvTrackAudio           uint8  = 2
	mkvClusterRotateVideoMS int64  = 1000
	mkvMinRelativePTSMS     int64  = -32768
	mkvMaxRelativePTSMS     int64  = 32767
)

var ebmlUnknownSize = [8]byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

// MKVConfig describes the video and PCM audio tracks emitted by MKVWriter.
type MKVConfig struct {
	Width      uint16
	Height     uint16
	SampleRate uint32
	Channels   uint8
	BitDepth   uint8
}

// MKVWriter writes a live-streaming Matroska stream (V_MJPEG + A_PCM/INT/LIT)
// with millisecond TimestampScale and unknown-size Segment/Clusters.
type MKVWriter struct {
	w             io.Writer
	headerWritten bool
	hasCluster    bool
	clusterBaseMS int64
	scratch       []byte
}

// NewMKVWriter validates cfg and constructs an MKVWriter over w.
func NewMKVWriter(w io.Writer, cfg MKVConfig) (*MKVWriter, error) {
	if w == nil {
		return nil, errors.New("avmux: nil writer")
	}
	if cfg.Width == 0 || cfg.Height == 0 {
		return nil, errors.New("avmux: invalid video dimensions")
	}
	if cfg.SampleRate == 0 || cfg.Channels == 0 || cfg.BitDepth != 16 {
		return nil, errors.New("avmux: invalid audio format")
	}
	return &MKVWriter{w: w, scratch: make([]byte, 0, 256)}, nil
}

// WriteHeader emits the EBML header, unknown-size Segment, Info, and Tracks.
func (m *MKVWriter) WriteHeader(cfg MKVConfig) error {
	if m.headerWritten {
		return errors.New("avmux: header already written")
	}
	if cfg.Width == 0 || cfg.Height == 0 {
		return errors.New("avmux: invalid video dimensions")
	}
	if cfg.SampleRate == 0 || cfg.Channels == 0 || cfg.BitDepth != 16 {
		return errors.New("avmux: invalid audio format")
	}

	var ebmlBody bytes.Buffer
	appendUIntElement(&ebmlBody, ebmlIDVersion, 1)
	appendUIntElement(&ebmlBody, ebmlIDReadVersion, 1)
	appendUIntElement(&ebmlBody, ebmlIDMaxIDLength, 4)
	appendUIntElement(&ebmlBody, ebmlIDMaxSizeLength, 8)
	appendStringElement(&ebmlBody, ebmlIDDocType, "matroska")
	appendUIntElement(&ebmlBody, ebmlIDDocTypeVersion, 2)
	appendUIntElement(&ebmlBody, ebmlIDDocTypeReadVer, 2)

	var infoBody bytes.Buffer
	appendUIntElement(&infoBody, mkvIDTimestampScale, 1_000_000) // 1 ms ticks
	appendStringElement(&infoBody, mkvIDMuxingApp, "FogCast")
	appendStringElement(&infoBody, mkvIDWritingApp, "FogCast")

	var videoSettings bytes.Buffer
	appendUIntElement(&videoSettings, mkvIDPixelWidth, uint64(cfg.Width))
	appendUIntElement(&videoSettings, mkvIDPixelHeight, uint64(cfg.Height))

	var videoTrack bytes.Buffer
	appendUIntElement(&videoTrack, mkvIDTrackNumber, uint64(mkvTrackVideo))
	appendUIntElement(&videoTrack, mkvIDTrackUID, uint64(mkvTrackVideo))
	appendUIntElement(&videoTrack, mkvIDTrackType, 1)
	appendUIntElement(&videoTrack, mkvIDFlagLacing, 0)
	appendStringElement(&videoTrack, mkvIDCodecID, "V_MJPEG")
	appendMasterElement(&videoTrack, mkvIDVideo, videoSettings.Bytes())

	var audioSettings bytes.Buffer
	appendFloat64Element(&audioSettings, mkvIDSamplingFrequency, float64(cfg.SampleRate))
	appendUIntElement(&audioSettings, mkvIDChannels, uint64(cfg.Channels))
	appendUIntElement(&audioSettings, mkvIDBitDepth, uint64(cfg.BitDepth))

	var audioTrack bytes.Buffer
	appendUIntElement(&audioTrack, mkvIDTrackNumber, uint64(mkvTrackAudio))
	appendUIntElement(&audioTrack, mkvIDTrackUID, uint64(mkvTrackAudio))
	appendUIntElement(&audioTrack, mkvIDTrackType, 2)
	appendUIntElement(&audioTrack, mkvIDFlagLacing, 0)
	appendStringElement(&audioTrack, mkvIDCodecID, "A_PCM/INT/LIT")
	appendMasterElement(&audioTrack, mkvIDAudio, audioSettings.Bytes())

	var tracksBody bytes.Buffer
	appendMasterElement(&tracksBody, mkvIDTrackEntry, videoTrack.Bytes())
	appendMasterElement(&tracksBody, mkvIDTrackEntry, audioTrack.Bytes())

	var out bytes.Buffer
	appendMasterElement(&out, ebmlIDHeader, ebmlBody.Bytes())
	appendID(&out, mkvIDSegment)
	out.Write(ebmlUnknownSize[:])
	appendMasterElement(&out, mkvIDInfo, infoBody.Bytes())
	appendMasterElement(&out, mkvIDTracks, tracksBody.Bytes())

	if _, err := m.w.Write(out.Bytes()); err != nil {
		return err
	}
	m.headerWritten = true
	return nil
}

// WriteVideo writes one MJPEG keyframe SimpleBlock at ptsMS.
func (m *MKVWriter) WriteVideo(ptsMS int64, jpegData []byte) error {
	return m.writeBlock(mkvTrackVideo, ptsMS, jpegData, true)
}

// WriteAudio writes one PCM s16le audio chunk SimpleBlock at ptsMS.
func (m *MKVWriter) WriteAudio(ptsMS int64, pcmData []byte) error {
	return m.writeBlock(mkvTrackAudio, ptsMS, pcmData, false)
}

func (m *MKVWriter) writeBlock(track uint8, ptsMS int64, payload []byte, isVideo bool) error {
	if !m.headerWritten {
		return errors.New("avmux: header not written")
	}
	if len(payload) == 0 {
		return errors.New("avmux: empty block payload")
	}
	if ptsMS < 0 {
		ptsMS = 0
	}
	if !m.hasCluster {
		if err := m.openCluster(ptsMS); err != nil {
			return err
		}
	} else {
		rel := ptsMS - m.clusterBaseMS
		if rel < mkvMinRelativePTSMS || rel > mkvMaxRelativePTSMS || (isVideo && rel >= mkvClusterRotateVideoMS) {
			if err := m.openCluster(ptsMS); err != nil {
				return err
			}
		}
	}
	rel := ptsMS - m.clusterBaseMS
	if rel < mkvMinRelativePTSMS || rel > mkvMaxRelativePTSMS {
		return fmt.Errorf("avmux: relative timestamp %d out of int16 range", rel)
	}

	var idBuf [4]byte
	idLen := putID(idBuf[:], mkvIDSimpleBlock)
	blockSize := uint64(4 + len(payload))
	sizeBytes, err := encodeVINTSize(blockSize)
	if err != nil {
		return err
	}

	total := idLen + len(sizeBytes) + 4 + len(payload)
	if cap(m.scratch) < total {
		m.scratch = make([]byte, total)
	} else {
		m.scratch = m.scratch[:total]
	}
	off := 0
	off += copy(m.scratch[off:], idBuf[:idLen])
	off += copy(m.scratch[off:], sizeBytes)
	m.scratch[off] = 0x80 | track // 1-byte track VINT
	off++
	binary.BigEndian.PutUint16(m.scratch[off:off+2], uint16(int16(rel)))
	off += 2
	m.scratch[off] = 0x80 // keyframe, no lacing
	off++
	copy(m.scratch[off:], payload)

	_, err = m.w.Write(m.scratch)
	return err
}

func (m *MKVWriter) openCluster(baseMS int64) error {
	var buf bytes.Buffer
	appendID(&buf, mkvIDCluster)
	buf.Write(ebmlUnknownSize[:])
	appendUIntElement(&buf, mkvIDClusterTimestamp, uint64(baseMS))
	if _, err := m.w.Write(buf.Bytes()); err != nil {
		return err
	}
	m.clusterBaseMS = baseMS
	m.hasCluster = true
	return nil
}

func putID(dst []byte, id uint32) int {
	switch {
	case id <= 0xFF:
		dst[0] = byte(id)
		return 1
	case id <= 0xFFFF:
		dst[0] = byte(id >> 8)
		dst[1] = byte(id)
		return 2
	case id <= 0xFFFFFF:
		dst[0] = byte(id >> 16)
		dst[1] = byte(id >> 8)
		dst[2] = byte(id)
		return 3
	default:
		dst[0] = byte(id >> 24)
		dst[1] = byte(id >> 16)
		dst[2] = byte(id >> 8)
		dst[3] = byte(id)
		return 4
	}
}

func appendID(b *bytes.Buffer, id uint32) {
	var tmp [4]byte
	n := putID(tmp[:], id)
	b.Write(tmp[:n])
}

// encodeVINTSize encodes a known EBML element data size using the smallest
// 1..8-byte VINT whose value is strictly less than the all-1s unknown marker.
func encodeVINTSize(n uint64) ([]byte, error) {
	for width := uint(1); width <= 8; width++ {
		// All-1s value bits ((1 << (7*width)) - 1) are reserved for unknown size.
		var maxKnown uint64
		if width == 8 {
			maxKnown = (uint64(1) << 56) - 2
		} else {
			maxKnown = (uint64(1) << (7 * width)) - 2
		}
		if n <= maxKnown {
			out := make([]byte, width)
			for i := int(width) - 1; i >= 0; i-- {
				out[i] = byte(n & 0xFF)
				n >>= 8
			}
			out[0] |= byte(1) << (8 - width)
			return out, nil
		}
	}
	return nil, fmt.Errorf("avmux: EBML size %d exceeds 8-byte VINT range", n)
}

func appendMasterElement(b *bytes.Buffer, id uint32, body []byte) {
	appendID(b, id)
	sizeBytes, err := encodeVINTSize(uint64(len(body)))
	if err != nil {
		panic(err)
	}
	b.Write(sizeBytes)
	b.Write(body)
}

func appendUIntElement(b *bytes.Buffer, id uint32, value uint64) {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], value)
	start := 0
	for start < 7 && raw[start] == 0 {
		start++
	}
	appendMasterElement(b, id, raw[start:])
}

func appendStringElement(b *bytes.Buffer, id uint32, value string) {
	appendMasterElement(b, id, []byte(value))
}

func appendFloat64Element(b *bytes.Buffer, id uint32, value float64) {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], math.Float64bits(value))
	appendMasterElement(b, id, raw[:])
}
