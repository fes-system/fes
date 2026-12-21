package avmux

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"

	"github.com/fes-system/fes/sources/software/protocol"
)

// ReadFESFFrame reads and validates one 32-byte FESF header followed by its
// exact RGB24 frame payload from r.
func ReadFESFFrame(r io.Reader) (protocol.RawStreamFrameHeader, []byte, error) {
	var raw [protocol.RawStreamFrameHeaderBytes]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return protocol.RawStreamFrameHeader{}, nil, err
	}
	hdr, err := protocol.DecodeRawStreamFrameHeader(raw)
	if err != nil {
		return protocol.RawStreamFrameHeader{}, nil, err
	}
	payload := make([]byte, hdr.PayloadBytes)
	if _, err := io.ReadFull(r, payload); err != nil {
		return protocol.RawStreamFrameHeader{}, nil, err
	}
	return hdr, payload, nil
}

// ReadFESAChunk reads and validates one 32-byte FESA header followed by its
// exact PCM s16le audio payload from r.
func ReadFESAChunk(r io.Reader) (protocol.RawAudioStreamHeader, []byte, error) {
	var raw [protocol.RawAudioStreamHeaderBytes]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return protocol.RawAudioStreamHeader{}, nil, err
	}
	hdr, err := protocol.DecodeRawAudioStreamHeader(raw)
	if err != nil {
		return protocol.RawAudioStreamHeader{}, nil, err
	}
	payload := make([]byte, hdr.PayloadBytes)
	if _, err := io.ReadFull(r, payload); err != nil {
		return protocol.RawAudioStreamHeader{}, nil, err
	}
	return hdr, payload, nil
}

// EncodeRGB24JPEG converts tightly packed RGB24 pixels into a JPEG image,
// reusing scratch when its bounds already match width x height.
func EncodeRGB24JPEG(rgb []byte, width, height, quality int, scratch *image.RGBA) ([]byte, *image.RGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, scratch, errors.New("avmux: invalid RGB24 frame dimensions")
	}
	if len(rgb) != width*height*3 {
		return nil, scratch, errors.New("avmux: RGB24 payload size mismatch")
	}
	if scratch == nil || scratch.Bounds().Dx() != width || scratch.Bounds().Dy() != height {
		scratch = image.NewRGBA(image.Rect(0, 0, width, height))
	}
	for y := 0; y < height; y++ {
		dst := scratch.Pix[y*scratch.Stride:]
		src := rgb[y*width*3 : (y+1)*width*3]
		for x := 0; x < width; x++ {
			dst[x*4+0] = src[x*3+0]
			dst[x*4+1] = src[x*3+1]
			dst[x*4+2] = src[x*3+2]
			dst[x*4+3] = 0xFF
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scratch, &jpeg.Options{Quality: quality}); err != nil {
		return nil, scratch, err
	}
	return buf.Bytes(), scratch, nil
}

// AlignTimestampMS maps a monotonic nanosecond timestamp relative to
// baseMonoNS onto non-negative rounded millisecond ticks without underflow.
func AlignTimestampMS(monoNS, baseMonoNS uint64) int64 {
	if monoNS <= baseMonoNS {
		return 0
	}
	return int64((monoNS - baseMonoNS + 500_000) / 1_000_000)
}
