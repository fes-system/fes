package protocol

import (
	"encoding/binary"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

const (
	AudioSampleRate       = 48000
	AudioChannels         = 2
	AudioSampleFormat     = "s16le"
	AudioBytesPerFrame    = AudioChannels * 2
	MaxAudioChunkBytes    = AudioSampleRate * AudioBytesPerFrame // 1 s of stereo s16le
	AudioStreamFormatPCM  = "pcm"
	AudioStreamFormatRaw  = "raw"
	AudioStreamFormatWAV  = "wav"
	AudioStreamFormatFESA = "fesa"

	AudioStreamSourceHeader       = "X-FES-Audio-Source"
	AudioStreamSampleRateHeader   = "X-FES-Audio-Sample-Rate"
	AudioStreamChannelsHeader     = "X-FES-Audio-Channels"
	AudioStreamSampleFormatHeader = "X-FES-Audio-Sample-Format"
	AudioStreamSequenceHeader     = "X-FES-Audio-Sequence"

	// RawAudioStreamHeaderBytes is the fixed size of each FESA stream chunk header.
	RawAudioStreamHeaderBytes = 32
	rawAudioStreamMagic       = "FESA"
	rawAudioStreamVersion     = uint8(1)
	rawAudioStreamFormatS16LE = uint8(1)
)

// AudioStreamOptions selects the encoding for a live audio stream.
type AudioStreamOptions struct {
	Format string
}

// Normalize fills defaults for omitted fields.
func (o AudioStreamOptions) Normalize() AudioStreamOptions {
	if o.Format == "" {
		o.Format = AudioStreamFormatPCM
	}
	return o
}

// Validate checks normalized audio stream options.
func (o AudioStreamOptions) Validate() error {
	switch o.Format {
	case AudioStreamFormatPCM, AudioStreamFormatRaw, AudioStreamFormatWAV, AudioStreamFormatFESA:
		return nil
	default:
		return errors.New("audio stream format must be pcm, wav, raw, or fesa")
	}
}

// AudioChunkMetadata describes a captured PCM chunk without its sample bytes.
type AudioChunkMetadata struct {
	Source       string `json:"source"`
	SampleRate   uint32 `json:"sample_rate"`
	Channels     uint16 `json:"channels"`
	SampleFormat string `json:"sample_format"`
	Frames       uint32 `json:"frames"`
	ByteCount    uint32 `json:"byte_count"`
	Sequence     uint32 `json:"sequence"`
	MonotonicNS  uint64 `json:"monotonic_ns"`
	CoreID       string `json:"core_id,omitempty"`
	PackageID    string `json:"package_id,omitempty"`
	Generation   uint64 `json:"core_generation,omitempty"`
}

// CapturedAudio holds one PCM chunk along with its metadata.
type CapturedAudio struct {
	Meta AudioChunkMetadata
	Data []byte
}

// SetAudioStreamHeaders writes audio metadata headers onto h.
func SetAudioStreamHeaders(h http.Header, meta AudioChunkMetadata) {
	if meta.Source != "" {
		h.Set(AudioStreamSourceHeader, meta.Source)
	}
	if meta.SampleRate > 0 {
		h.Set(AudioStreamSampleRateHeader, strconv.FormatUint(uint64(meta.SampleRate), 10))
	}
	if meta.Channels > 0 {
		h.Set(AudioStreamChannelsHeader, strconv.FormatUint(uint64(meta.Channels), 10))
	}
	if meta.SampleFormat != "" {
		h.Set(AudioStreamSampleFormatHeader, meta.SampleFormat)
	}
	h.Set(AudioStreamSequenceHeader, strconv.FormatUint(uint64(meta.Sequence), 10))
	if meta.CoreID != "" {
		h.Set(DisplayFrameCoreIDHeader, meta.CoreID)
	}
	if meta.PackageID != "" {
		h.Set(DisplayFramePackageIDHeader, meta.PackageID)
	}
	if meta.Generation > 0 {
		h.Set(DisplayFrameGenerationHeader, strconv.FormatUint(meta.Generation, 10))
	}
}

// ParseAudioStreamHeaders reads audio metadata headers from h.
func ParseAudioStreamHeaders(h http.Header) AudioChunkMetadata {
	var meta AudioChunkMetadata
	meta.Source = strings.TrimSpace(h.Get(AudioStreamSourceHeader))
	meta.SampleFormat = strings.TrimSpace(h.Get(AudioStreamSampleFormatHeader))
	meta.CoreID = strings.TrimSpace(h.Get(DisplayFrameCoreIDHeader))
	meta.PackageID = strings.TrimSpace(h.Get(DisplayFramePackageIDHeader))
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(AudioStreamSampleRateHeader)), 10, 32); err == nil {
		meta.SampleRate = uint32(v)
	}
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(AudioStreamChannelsHeader)), 10, 16); err == nil {
		meta.Channels = uint16(v)
	}
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(AudioStreamSequenceHeader)), 10, 32); err == nil {
		meta.Sequence = uint32(v)
	}
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(DisplayFrameGenerationHeader)), 10, 64); err == nil {
		meta.Generation = v
	}
	return meta
}

// RawAudioStreamHeader describes the 32-byte little-endian FESA header
// preceding each PCM payload on framed audio streams.
type RawAudioStreamHeader struct {
	SampleRate   uint32
	Channels     uint8
	Format       uint8
	Sequence     uint32
	MonoNS       uint64
	PayloadBytes uint32
}

// EncodeRawAudioStreamHeader encodes h into a 32-byte little-endian FESA header.
func EncodeRawAudioStreamHeader(h RawAudioStreamHeader) ([RawAudioStreamHeaderBytes]byte, error) {
	var out [RawAudioStreamHeaderBytes]byte
	if h.SampleRate == 0 || h.Channels == 0 || h.PayloadBytes == 0 || h.PayloadBytes > MaxAudioChunkBytes {
		return out, errors.New("invalid raw audio stream geometry")
	}
	if h.PayloadBytes%uint32(h.Channels*2) != 0 {
		return out, errors.New("raw audio payload is not a whole number of frames")
	}
	copy(out[0:4], rawAudioStreamMagic)
	out[4] = rawAudioStreamVersion
	out[5] = rawAudioStreamFormatS16LE
	out[6] = h.Channels
	// out[7] reserved = 0
	binary.LittleEndian.PutUint32(out[8:12], h.SampleRate)
	binary.LittleEndian.PutUint32(out[12:16], h.Sequence)
	binary.LittleEndian.PutUint64(out[16:24], h.MonoNS)
	binary.LittleEndian.PutUint32(out[24:28], h.PayloadBytes)
	// out[28:32] reserved2 = 0
	return out, nil
}

// DecodeRawAudioStreamHeader decodes a 32-byte little-endian FESA header.
func DecodeRawAudioStreamHeader(buf [RawAudioStreamHeaderBytes]byte) (RawAudioStreamHeader, error) {
	var h RawAudioStreamHeader
	if string(buf[0:4]) != rawAudioStreamMagic {
		return h, errors.New("invalid raw audio stream magic")
	}
	if buf[4] != rawAudioStreamVersion {
		return h, errors.New("unsupported raw audio stream version")
	}
	if buf[5] != rawAudioStreamFormatS16LE {
		return h, errors.New("unsupported raw audio sample format")
	}
	h.Format = buf[5]
	h.Channels = buf[6]
	h.SampleRate = binary.LittleEndian.Uint32(buf[8:12])
	h.Sequence = binary.LittleEndian.Uint32(buf[12:16])
	h.MonoNS = binary.LittleEndian.Uint64(buf[16:24])
	h.PayloadBytes = binary.LittleEndian.Uint32(buf[24:28])
	if h.SampleRate == 0 || h.Channels == 0 || h.PayloadBytes == 0 || h.PayloadBytes > MaxAudioChunkBytes {
		return h, errors.New("invalid raw audio stream geometry")
	}
	if h.PayloadBytes%uint32(h.Channels*2) != 0 {
		return h, errors.New("raw audio payload size mismatch")
	}
	return h, nil
}

// EncodeWAVStreamHeader writes a 44-byte PCM WAV header for a live stream.
// The data chunk size is 0xffffffff so clients such as ffmpeg can consume
// audio until the HTTP body ends.
func EncodeWAVStreamHeader(sampleRate uint32, channels uint16) []byte {
	if sampleRate == 0 {
		sampleRate = AudioSampleRate
	}
	if channels == 0 {
		channels = AudioChannels
	}
	blockAlign := channels * 2
	byteRate := sampleRate * uint32(blockAlign)
	out := make([]byte, 44)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 0xffffffff)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:24], channels)
	binary.LittleEndian.PutUint32(out[24:28], sampleRate)
	binary.LittleEndian.PutUint32(out[28:32], byteRate)
	binary.LittleEndian.PutUint16(out[32:34], blockAlign)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], 0xffffffff)
	return out
}

// AudioStreamRequestError returns a standard 400 error for invalid audio stream options.
func AudioStreamRequestError(msg string) *APIError {
	return &APIError{Code: CodeBadRequest, Message: msg, Phase: "capture"}
}
