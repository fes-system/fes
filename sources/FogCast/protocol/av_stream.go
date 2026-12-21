package protocol

import (
	"errors"
	"strings"
)

const (
	AVStreamFormatMKV      = "mkv"
	AVStreamContentTypeMKV = "video/x-matroska"

	DefaultAVStreamFPS         = DefaultStreamRawFPS
	DefaultAVStreamJPEGQuality = DefaultStreamJPEGQuality
)

// AVStreamOptions selects source, container, rate, and JPEG quality for a
// multiplexed live A/V stream aligned on FESF/FESA mono_ns timestamps.
type AVStreamOptions struct {
	Source  string
	Format  string
	FPS     int
	Quality int
}

// Normalize fills defaults for omitted fields and canonicalizes aliases.
func (o AVStreamOptions) Normalize() AVStreamOptions {
	if o.Source == "" {
		o.Source = DisplayFrameSourceAuto
	}
	format := strings.ToLower(strings.TrimSpace(o.Format))
	if format == "" || format == "matroska" {
		o.Format = AVStreamFormatMKV
	} else {
		o.Format = format
	}
	if o.FPS == 0 {
		o.FPS = DefaultAVStreamFPS
	}
	if o.Quality == 0 {
		o.Quality = DefaultAVStreamJPEGQuality
	}
	return o
}

// Validate checks normalized multiplexed A/V stream options.
func (o AVStreamOptions) Validate() error {
	switch o.Source {
	case DisplayFrameSourceAuto, DisplayFrameSourceRaw, DisplayFrameSourceDisplay:
	default:
		return errors.New("av stream source must be auto, raw, or display")
	}
	if o.Format != AVStreamFormatMKV {
		return errors.New("av stream format must be mkv")
	}
	if o.FPS < 1 || o.FPS > MaxDisplayStreamFPS {
		return errors.New("av stream fps must be between 1 and 30")
	}
	if o.Quality < 1 || o.Quality > 100 {
		return errors.New("av stream jpeg quality must be between 1 and 100")
	}
	return nil
}
