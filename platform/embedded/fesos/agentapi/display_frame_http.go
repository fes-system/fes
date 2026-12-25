// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/monoclock"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	maxConcurrentDisplayStreams = 4
	displayStreamWriteTimeout   = 10 * time.Second
	displayStreamRetryBudget    = 10 * time.Second
	displayStreamRetryBackoff   = 150 * time.Millisecond
)

// DisplayFrameController serves read-only GET /v1/display/frame and
// GET /v1/display/stream snapshots without requiring a kit lease.
type DisplayFrameController interface {
	CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, *protocol.APIError)
}

// MenuFrameCapturer supplies idle MENU RGBA snapshots with a monotonically
// increasing sequence number (implemented by *shell.FrameCapture).
type MenuFrameCapturer interface {
	CaptureWithSequence(ctx context.Context) (*image.RGBA, string, uint32, error)
}

type menuDisplayFrameController struct {
	capturer MenuFrameCapturer
}

// NewMenuDisplayFrameController adapts a MenuFrameCapturer into a read-only
// DisplayFrameController serving idle MENU frames (rejecting source="raw").
func NewMenuDisplayFrameController(capturer MenuFrameCapturer) DisplayFrameController {
	if capturer == nil {
		return nil
	}
	return menuDisplayFrameController{capturer: capturer}
}

// MonotonicDisplayFrameController extends DisplayFrameController with a
// capture-time monotonic nanosecond timestamp for FESF A/V alignment.
type MonotonicDisplayFrameController interface {
	DisplayFrameController
	CaptureFrameMonotonic(ctx context.Context, source string) (protocol.CapturedFrame, uint64, *protocol.APIError)
}

type menuFrameMetaCapturer interface {
	CaptureWithMeta(ctx context.Context) (*image.RGBA, string, uint32, uint64, error)
}

func (m menuDisplayFrameController) CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, *protocol.APIError) {
	frame, _, apiErr := m.CaptureFrameMonotonic(ctx, source)
	return frame, apiErr
}

func (m menuDisplayFrameController) CaptureFrameMonotonic(ctx context.Context, source string) (protocol.CapturedFrame, uint64, *protocol.APIError) {
	if source == "" {
		source = protocol.DisplayFrameSourceAuto
	}
	switch source {
	case protocol.DisplayFrameSourceAuto, protocol.DisplayFrameSourceDisplay:
	case protocol.DisplayFrameSourceRaw:
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeUnsupportedOperation,
			Message: "raw frame capture requires an active CPU-HDMI core",
			Phase:   "capture",
		}
	default:
		return protocol.CapturedFrame{}, 0, protocol.DisplayFrameRequestError("frame source must be auto, raw, or display")
	}
	var (
		img    *image.RGBA
		seq    uint32
		monoNS uint64
		err    error
	)
	if metaCap, ok := m.capturer.(menuFrameMetaCapturer); ok {
		img, _, seq, monoNS, err = metaCap.CaptureWithMeta(ctx)
	} else {
		img, _, seq, err = m.capturer.CaptureWithSequence(ctx)
		monoNS = monoclock.NowNS()
	}
	if err != nil {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeUnavailable,
			Message: err.Error(),
			Phase:   "capture",
		}
	}
	if monoNS == 0 {
		monoNS = monoclock.NowNS()
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || uint64(w)*uint64(h)*3 > protocol.MaxDisplayFrameBytes {
		return protocol.CapturedFrame{}, 0, &protocol.APIError{
			Code:    protocol.CodeUnavailable,
			Message: "menu framebuffer dimensions out of range",
			Phase:   "capture",
		}
	}
	rgb := make([]byte, w*h*3)
	for y := 0; y < h; y++ {
		src := img.Pix[img.PixOffset(b.Min.X, b.Min.Y+y):]
		dst := rgb[y*w*3 : (y+1)*w*3]
		for x := 0; x < w; x++ {
			dst[x*3+0] = src[x*4+0]
			dst[x*3+1] = src[x*4+1]
			dst[x*3+2] = src[x*4+2]
		}
	}
	return protocol.CapturedFrame{
		Meta: protocol.DisplayFrameMetadata{
			Source:        protocol.DisplayFrameSourceMenu,
			CaptureFormat: "rgba8888",
			PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
			Width:         uint32(w),
			Height:        uint32(h),
			Stride:        uint32(w * 3),
			Sequence:      seq,
		},
		Data:        rgb,
		ContentType: "application/octet-stream",
	}, monoNS, nil
}

func parseDisplayFrameOptions(r *http.Request) (protocol.DisplayFrameOptions, error) {
	q := r.URL.Query()
	opts := protocol.DisplayFrameOptions{
		Source: q.Get("source"),
		Format: q.Get("format"),
	}
	if rawQ := q.Get("quality"); rawQ != "" {
		parsed, err := strconv.Atoi(rawQ)
		if err != nil {
			return opts, err
		}
		opts.Quality = parsed
	}
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return opts, err
	}
	return opts, nil
}

func parseDisplayStreamOptions(r *http.Request) (protocol.DisplayStreamOptions, error) {
	q := r.URL.Query()
	opts := protocol.DisplayStreamOptions{
		Source: q.Get("source"),
		Format: q.Get("format"),
	}
	if rawFPS := q.Get("fps"); rawFPS != "" {
		parsed, err := strconv.Atoi(rawFPS)
		if err != nil {
			return opts, err
		}
		opts.FPS = parsed
	}
	if rawQ := q.Get("quality"); rawQ != "" {
		parsed, err := strconv.Atoi(rawQ)
		if err != nil {
			return opts, err
		}
		opts.Quality = parsed
	}
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return opts, err
	}
	return opts, nil
}

func rgb24ToRGBA(frame protocol.CapturedFrame) (*image.RGBA, error) {
	w, h := int(frame.Meta.Width), int(frame.Meta.Height)
	if w <= 0 || h <= 0 || len(frame.Data) != w*h*3 {
		return nil, fmt.Errorf("invalid rgb24 frame geometry")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	src := frame.Data
	for y := 0; y < h; y++ {
		dst := img.Pix[y*img.Stride:]
		row := src[y*w*3 : (y+1)*w*3]
		for x := 0; x < w; x++ {
			dst[x*4+0] = row[x*3+0]
			dst[x*4+1] = row[x*3+1]
			dst[x*4+2] = row[x*3+2]
			dst[x*4+3] = 0xFF
		}
	}
	return img, nil
}

func encodeDisplayFrame(frame protocol.CapturedFrame, format string, quality int) ([]byte, string, error) {
	if format == protocol.DisplayFrameFormatRaw {
		return frame.Data, "application/octet-stream", nil
	}
	img, err := rgb24ToRGBA(frame)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	switch format {
	case protocol.DisplayFrameFormatPNG:
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/png", nil
	case protocol.DisplayFrameFormatJPEG:
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	default:
		return nil, "", fmt.Errorf("unsupported format %q", format)
	}
}

func newDisplayFrameMux(
	fallback http.Handler,
	ctrl DisplayFrameController,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	if ctrl == nil {
		return fallback
	}
	auth := newBearerAuth(token, allowUnauthenticated)
	slots := make(chan struct{}, maxConcurrentDisplayStreams)
	mux := http.NewServeMux()
	mux.Handle("GET /v1/display/frame", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opts, err := parseDisplayFrameOptions(r)
		if err != nil {
			writeProtocolError(w, http.StatusBadRequest, protocol.DisplayFrameRequestError(err.Error()))
			return
		}
		frame, apiErr := ctrl.CaptureFrame(r.Context(), opts.Source)
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		payload, contentType, err := encodeDisplayFrame(frame, opts.Format, opts.Quality)
		if err != nil {
			writeProtocolError(w, http.StatusInternalServerError, &protocol.APIError{
				Code:    protocol.CodeInternal,
				Message: "failed to encode display frame",
			})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		protocol.SetDisplayFrameHeaders(w.Header(), frame.Meta)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	})))

	mux.Handle("GET /v1/display/stream", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opts, err := parseDisplayStreamOptions(r)
		if err != nil {
			writeProtocolError(w, http.StatusBadRequest, protocol.DisplayFrameRequestError(err.Error()))
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeProtocolError(w, http.StatusServiceUnavailable, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: "too many concurrent display streams",
			})
			return
		}

		captureOne := func(ctx context.Context, source string) (protocol.CapturedFrame, uint64, *protocol.APIError) {
			if monoCtrl, ok := ctrl.(MonotonicDisplayFrameController); ok {
				f, ts, apiErr := monoCtrl.CaptureFrameMonotonic(ctx, source)
				if apiErr == nil && ts == 0 {
					ts = monoclock.NowNS()
				}
				return f, ts, apiErr
			}
			f, apiErr := ctrl.CaptureFrame(ctx, source)
			if apiErr != nil {
				return f, 0, apiErr
			}
			return f, monoclock.NowNS(), nil
		}

		// Grab the first frame before committing streaming headers so initial
		// failures return a clean JSON HTTP error code.
		frame, monoNS, apiErr := captureOne(r.Context(), opts.Source)
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if opts.Format == protocol.DisplayStreamFormatMJPEG {
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=fes-frame")
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		flusher, _ := w.(http.Flusher)

		writeOne := func(f protocol.CapturedFrame, ts uint64) error {
			// Override HTTPServer.WriteTimeout per frame so monitoring streams stay open.
			_ = rc.SetWriteDeadline(time.Now().Add(displayStreamWriteTimeout))
			if opts.Format == protocol.DisplayStreamFormatMJPEG {
				jpegBytes, _, err := encodeDisplayFrame(f, protocol.DisplayFrameFormatJPEG, opts.Quality)
				if err != nil {
					return err
				}
				partHeader := fmt.Sprintf(
					"--fes-frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n%s: %s\r\n%s: %d\r\n%s: %d\r\n%s: %d\r\n\r\n",
					len(jpegBytes),
					protocol.DisplayFrameSourceHeader, f.Meta.Source,
					protocol.DisplayFrameWidthHeader, f.Meta.Width,
					protocol.DisplayFrameHeightHeader, f.Meta.Height,
					protocol.DisplayFrameSequenceHeader, f.Meta.Sequence,
				)
				if _, err := w.Write([]byte(partHeader)); err != nil {
					return err
				}
				if _, err := w.Write(jpegBytes); err != nil {
					return err
				}
				if _, err := w.Write([]byte("\r\n")); err != nil {
					return err
				}
			} else {
				if ts == 0 {
					ts = monoclock.NowNS()
				}
				hdr, err := protocol.EncodeRawStreamFrameHeader(protocol.RawStreamFrameHeader{
					Width:        uint16(f.Meta.Width),
					Height:       uint16(f.Meta.Height),
					PixelFormat:  protocol.DisplayFramePixelFormatRGB24,
					Source:       f.Meta.Source,
					Sequence:     f.Meta.Sequence,
					MonoNS:       ts,
					PayloadBytes: uint32(len(f.Data)),
				})
				if err != nil {
					return err
				}
				if _, err := w.Write(hdr[:]); err != nil {
					return err
				}
				if _, err := w.Write(f.Data); err != nil {
					return err
				}
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		}

		if err := writeOne(frame, monoNS); err != nil {
			return
		}
		interval := time.Second / time.Duration(opts.FPS)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		var firstFailure time.Time
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				next, nextTS, capErr := captureOne(r.Context(), opts.Source)
				if capErr != nil {
					if r.Context().Err() != nil {
						return
					}
					if firstFailure.IsZero() {
						firstFailure = time.Now()
					} else if time.Since(firstFailure) > displayStreamRetryBudget {
						return
					}
					timer := time.NewTimer(displayStreamRetryBackoff)
					select {
					case <-r.Context().Done():
						timer.Stop()
						return
					case <-timer.C:
					}
					continue
				}
				firstFailure = time.Time{}
				if err := writeOne(next, nextTS); err != nil {
					return
				}
			}
		}
	})))

	mux.Handle("/", fallback)
	return protocol.WrapMonitorCORSPaths(mux, "/v1/display/frame", "/v1/display/stream")
}
