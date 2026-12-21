package protocol

import (
	"encoding/binary"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

const (
	// MaxDisplayFrameBytes bounds a single raw RGB24 frame (1280x720x3).
	MaxDisplayFrameBytes = 1280 * 720 * 3

	DisplayFrameSourceAuto    = "auto"
	DisplayFrameSourceRaw     = "raw"
	DisplayFrameSourceDisplay = "display"
	DisplayFrameSourceMenu    = "menu"

	DisplayFrameFormatPNG  = "png"
	DisplayFrameFormatJPEG = "jpeg"
	DisplayFrameFormatRaw  = "raw"

	DisplayStreamFormatMJPEG = "mjpeg"
	DisplayStreamFormatRaw   = "raw"

	DisplayFramePixelFormatRGB24 = "rgb24"

	DefaultFrameJPEGQuality  = 80
	DefaultStreamJPEGQuality = 75
	DefaultStreamMJPEGFPS    = 10
	DefaultStreamRawFPS      = 15
	MaxDisplayStreamFPS      = 30

	DisplayFrameSourceHeader        = "X-FES-Frame-Source"
	DisplayFrameWidthHeader         = "X-FES-Frame-Width"
	DisplayFrameHeightHeader        = "X-FES-Frame-Height"
	DisplayFramePixelFormatHeader   = "X-FES-Frame-Pixel-Format"
	DisplayFrameSequenceHeader      = "X-FES-Frame-Sequence"
	DisplayFrameCaptureFormatHeader = "X-FES-Frame-Capture-Format"
	DisplayFrameCoreIDHeader        = "X-FES-Core-ID"
	DisplayFramePackageIDHeader     = "X-FES-Package-ID"
	DisplayFrameGenerationHeader    = "X-FES-Core-Generation"

	// RawStreamFrameHeaderBytes is the fixed size of each FESF stream frame header.
	RawStreamFrameHeaderBytes = 32
	rawStreamMagic            = "FESF"
	rawStreamPixelRGB24       = uint8(1)
	rawStreamSourceRaw        = uint8(1)
	rawStreamSourceDisplay    = uint8(2)
	rawStreamSourceMenu       = uint8(3)
)

// DisplayFrameOptions selects the source and encoding for a single frame capture.
type DisplayFrameOptions struct {
	Source  string
	Format  string
	Quality int
}

// Normalize fills defaults for omitted fields.
func (o DisplayFrameOptions) Normalize() DisplayFrameOptions {
	if o.Source == "" {
		o.Source = DisplayFrameSourceAuto
	}
	if o.Format == "" {
		o.Format = DisplayFrameFormatPNG
	}
	if o.Format == DisplayFrameFormatJPEG && o.Quality == 0 {
		o.Quality = DefaultFrameJPEGQuality
	}
	return o
}

// Validate checks normalized single-frame capture options.
func (o DisplayFrameOptions) Validate() error {
	switch o.Source {
	case DisplayFrameSourceAuto, DisplayFrameSourceRaw, DisplayFrameSourceDisplay:
	default:
		return errors.New("frame source must be auto, raw, or display")
	}
	switch o.Format {
	case DisplayFrameFormatPNG, DisplayFrameFormatRaw:
		if o.Quality != 0 {
			return errors.New("quality is only valid for jpeg format")
		}
	case DisplayFrameFormatJPEG:
		if o.Quality < 1 || o.Quality > 100 {
			return errors.New("jpeg quality must be between 1 and 100")
		}
	default:
		return errors.New("frame format must be png, jpeg, or raw")
	}
	return nil
}

// DisplayStreamOptions selects the source, encoding, and rate for a frame stream.
type DisplayStreamOptions struct {
	Source  string
	Format  string
	FPS     int
	Quality int
}

// Normalize fills defaults for omitted fields.
func (o DisplayStreamOptions) Normalize() DisplayStreamOptions {
	if o.Source == "" {
		o.Source = DisplayFrameSourceAuto
	}
	if o.Format == "" {
		o.Format = DisplayStreamFormatMJPEG
	}
	if o.FPS == 0 {
		if o.Format == DisplayStreamFormatRaw {
			o.FPS = DefaultStreamRawFPS
		} else {
			o.FPS = DefaultStreamMJPEGFPS
		}
	}
	if o.Format == DisplayStreamFormatMJPEG && o.Quality == 0 {
		o.Quality = DefaultStreamJPEGQuality
	}
	return o
}

// Validate checks normalized stream capture options.
func (o DisplayStreamOptions) Validate() error {
	switch o.Source {
	case DisplayFrameSourceAuto, DisplayFrameSourceRaw, DisplayFrameSourceDisplay:
	default:
		return errors.New("stream source must be auto, raw, or display")
	}
	switch o.Format {
	case DisplayStreamFormatMJPEG:
		if o.Quality < 1 || o.Quality > 100 {
			return errors.New("stream jpeg quality must be between 1 and 100")
		}
	case DisplayStreamFormatRaw:
		if o.Quality != 0 {
			return errors.New("quality is only valid for mjpeg stream format")
		}
	default:
		return errors.New("stream format must be mjpeg or raw")
	}
	if o.FPS < 1 || o.FPS > MaxDisplayStreamFPS {
		return errors.New("stream fps must be between 1 and 30")
	}
	return nil
}

// DisplayFrameMetadata describes a captured frame without its pixel bytes.
type DisplayFrameMetadata struct {
	Source        string `json:"source"`
	CaptureFormat string `json:"capture_format,omitempty"`
	PixelFormat   string `json:"pixel_format"`
	Width         uint32 `json:"width"`
	Height        uint32 `json:"height"`
	Stride        uint32 `json:"stride"`
	Sequence      uint32 `json:"sequence"`
	MonotonicNS   uint64 `json:"monotonic_ns,omitempty"`
	CoreID        string `json:"core_id,omitempty"`
	PackageID     string `json:"package_id,omitempty"`
	Generation    uint64 `json:"core_generation,omitempty"`
}

// CapturedFrame holds an encoded or raw RGB24 frame along with its metadata.
type CapturedFrame struct {
	Meta        DisplayFrameMetadata
	Data        []byte
	ContentType string
}

// SetDisplayFrameHeaders writes frame metadata headers onto h.
func SetDisplayFrameHeaders(h http.Header, meta DisplayFrameMetadata) {
	if meta.Source != "" {
		h.Set(DisplayFrameSourceHeader, meta.Source)
	}
	if meta.Width > 0 {
		h.Set(DisplayFrameWidthHeader, strconv.FormatUint(uint64(meta.Width), 10))
	}
	if meta.Height > 0 {
		h.Set(DisplayFrameHeightHeader, strconv.FormatUint(uint64(meta.Height), 10))
	}
	if meta.PixelFormat != "" {
		h.Set(DisplayFramePixelFormatHeader, meta.PixelFormat)
	}
	h.Set(DisplayFrameSequenceHeader, strconv.FormatUint(uint64(meta.Sequence), 10))
	if meta.CaptureFormat != "" {
		h.Set(DisplayFrameCaptureFormatHeader, meta.CaptureFormat)
	}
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

// ParseDisplayFrameHeaders reads frame metadata headers from h.
func ParseDisplayFrameHeaders(h http.Header) DisplayFrameMetadata {
	var meta DisplayFrameMetadata
	meta.Source = strings.TrimSpace(h.Get(DisplayFrameSourceHeader))
	meta.PixelFormat = strings.TrimSpace(h.Get(DisplayFramePixelFormatHeader))
	meta.CaptureFormat = strings.TrimSpace(h.Get(DisplayFrameCaptureFormatHeader))
	meta.CoreID = strings.TrimSpace(h.Get(DisplayFrameCoreIDHeader))
	meta.PackageID = strings.TrimSpace(h.Get(DisplayFramePackageIDHeader))
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(DisplayFrameWidthHeader)), 10, 32); err == nil {
		meta.Width = uint32(v)
	}
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(DisplayFrameHeightHeader)), 10, 32); err == nil {
		meta.Height = uint32(v)
	}
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(DisplayFrameSequenceHeader)), 10, 32); err == nil {
		meta.Sequence = uint32(v)
	}
	if v, err := strconv.ParseUint(strings.TrimSpace(h.Get(DisplayFrameGenerationHeader)), 10, 64); err == nil {
		meta.Generation = v
	}
	if meta.PixelFormat == DisplayFramePixelFormatRGB24 && meta.Width > 0 {
		meta.Stride = meta.Width * 3
	}
	return meta
}

// RawStreamFrameHeader describes the 32-byte little-endian FESF header
// preceding each frame payload on raw binary display streams.
type RawStreamFrameHeader struct {
	Width        uint16
	Height       uint16
	PixelFormat  string
	Source       string
	Sequence     uint32
	MonoNS       uint64
	PayloadBytes uint32
}

// EncodeRawStreamFrameHeader encodes h into a 32-byte little-endian FESF header.
func EncodeRawStreamFrameHeader(h RawStreamFrameHeader) ([RawStreamFrameHeaderBytes]byte, error) {
	var out [RawStreamFrameHeaderBytes]byte
	if h.Width == 0 || h.Height == 0 || h.PayloadBytes == 0 || h.PayloadBytes > MaxDisplayFrameBytes {
		return out, errors.New("invalid raw stream frame geometry")
	}
	var srcCode uint8
	switch h.Source {
	case DisplayFrameSourceRaw:
		srcCode = rawStreamSourceRaw
	case DisplayFrameSourceDisplay:
		srcCode = rawStreamSourceDisplay
	case DisplayFrameSourceMenu:
		srcCode = rawStreamSourceMenu
	default:
		return out, errors.New("invalid raw stream frame source")
	}
	copy(out[0:4], rawStreamMagic)
	binary.LittleEndian.PutUint16(out[4:6], h.Width)
	binary.LittleEndian.PutUint16(out[6:8], h.Height)
	out[8] = rawStreamPixelRGB24
	out[9] = srcCode
	// out[10:12] reserved = 0
	binary.LittleEndian.PutUint32(out[12:16], h.Sequence)
	binary.LittleEndian.PutUint64(out[16:24], h.MonoNS)
	binary.LittleEndian.PutUint32(out[24:28], h.PayloadBytes)
	// out[28:32] reserved2 = 0
	return out, nil
}

// DecodeRawStreamFrameHeader decodes a 32-byte little-endian FESF header.
func DecodeRawStreamFrameHeader(buf [RawStreamFrameHeaderBytes]byte) (RawStreamFrameHeader, error) {
	var h RawStreamFrameHeader
	if string(buf[0:4]) != rawStreamMagic {
		return h, errors.New("invalid raw stream frame magic")
	}
	h.Width = binary.LittleEndian.Uint16(buf[4:6])
	h.Height = binary.LittleEndian.Uint16(buf[6:8])
	if h.Width == 0 || h.Height == 0 {
		return h, errors.New("invalid raw stream frame dimensions")
	}
	if buf[8] != rawStreamPixelRGB24 {
		return h, errors.New("unsupported raw stream pixel format")
	}
	h.PixelFormat = DisplayFramePixelFormatRGB24
	switch buf[9] {
	case rawStreamSourceRaw:
		h.Source = DisplayFrameSourceRaw
	case rawStreamSourceDisplay:
		h.Source = DisplayFrameSourceDisplay
	case rawStreamSourceMenu:
		h.Source = DisplayFrameSourceMenu
	default:
		return h, errors.New("unsupported raw stream frame source")
	}
	h.Sequence = binary.LittleEndian.Uint32(buf[12:16])
	h.MonoNS = binary.LittleEndian.Uint64(buf[16:24])
	h.PayloadBytes = binary.LittleEndian.Uint32(buf[24:28])
	expected := uint64(h.Width) * uint64(h.Height) * 3
	if expected > MaxDisplayFrameBytes || uint64(h.PayloadBytes) != expected {
		return h, errors.New("raw stream payload size mismatch")
	}
	return h, nil
}

// DisplayFrameRequestError returns a standard 400 error for invalid frame/stream options.
func DisplayFrameRequestError(msg string) *APIError {
	return &APIError{Code: CodeBadRequest, Message: msg, Phase: "display"}
}
