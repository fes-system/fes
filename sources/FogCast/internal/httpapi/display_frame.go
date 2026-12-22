package httpapi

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

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	maxConcurrentDisplayStreams = 4
	displayStreamWriteTimeout   = 10 * time.Second
	displayStreamRetryBudget    = 10 * time.Second
	displayStreamRetryBackoff   = 150 * time.Millisecond
)

type displayFrameController interface {
	CaptureFrame(context.Context, string) (protocol.CapturedFrame, *protocol.APIError)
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

func displayFrameHandler(controller Controller) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		opts, err := parseDisplayFrameOptions(r)
		if err != nil {
			writeBadRequest(w, r, err.Error())
			return
		}
		capturer, ok := controller.(displayFrameController)
		if !ok {
			writeAPIError(w, http.StatusUnprocessableEntity, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "display frame capture is unsupported",
			})
			return
		}
		frame, apiErr := capturer.CaptureFrame(r.Context(), opts.Source)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		payload, contentType, err := encodeDisplayFrame(frame, opts.Format, opts.Quality)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, &protocol.APIError{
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
	})
}

func displayStreamHandler(controller Controller) http.Handler {
	displayStreamSlots := make(chan struct{}, maxConcurrentDisplayStreams)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		opts, err := parseDisplayStreamOptions(r)
		if err != nil {
			writeBadRequest(w, r, err.Error())
			return
		}
		capturer, ok := controller.(displayFrameController)
		if !ok {
			writeAPIError(w, http.StatusUnprocessableEntity, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "display frame capture is unsupported",
			})
			return
		}
		select {
		case displayStreamSlots <- struct{}{}:
			defer func() { <-displayStreamSlots }()
		default:
			writeAPIError(w, http.StatusServiceUnavailable, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: "too many concurrent display streams",
			})
			return
		}

		// Grab the first frame before committing streaming headers so initial
		// failures return a clean JSON HTTP error code.
		frame, apiErr := capturer.CaptureFrame(r.Context(), opts.Source)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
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

		writeOne := func(f protocol.CapturedFrame) error {
			// Override mister-agent's global http.Server.WriteTimeout per frame.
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
				monoNS := f.Meta.MonotonicNS
				if monoNS == 0 {
					monoNS = monotonicNowNS()
				}
				hdr, err := protocol.EncodeRawStreamFrameHeader(protocol.RawStreamFrameHeader{
					Width:        uint16(f.Meta.Width),
					Height:       uint16(f.Meta.Height),
					PixelFormat:  protocol.DisplayFramePixelFormatRGB24,
					Source:       f.Meta.Source,
					Sequence:     f.Meta.Sequence,
					MonoNS:       monoNS,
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

		if err := writeOne(frame); err != nil {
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
				next, capErr := capturer.CaptureFrame(r.Context(), opts.Source)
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
				if err := writeOne(next); err != nil {
					return
				}
			}
		}
	})
}
