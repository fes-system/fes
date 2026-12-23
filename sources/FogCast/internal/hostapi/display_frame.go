package hostapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const displayStreamWriteTimeout = 10 * time.Second

type displayFrameHostService interface {
	CaptureFrame(context.Context, string, protocol.DisplayFrameOptions) (protocol.CapturedFrame, error)
	OpenDisplayStream(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error)
}

func registerDisplayFrameRoutes(mux *http.ServeMux, service Service, hub *StreamHub) {
	if hub == nil {
		hub = NewStreamHub()
	}
	mux.HandleFunc("GET /api/v1/session/frame", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		q := r.URL.Query()
		opts := protocol.DisplayFrameOptions{
			Source: q.Get("source"),
			Format: q.Get("format"),
		}
		if rawQ := q.Get("quality"); rawQ != "" {
			parsed, err := strconv.Atoi(rawQ)
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "quality must be an integer")
				return
			}
			opts.Quality = parsed
		}
		opts = opts.Normalize()
		if err := opts.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		svc, ok := service.(displayFrameHostService)
		if !ok {
			writeError(w, http.StatusNotImplemented, string(protocol.CodeUnsupportedOperation), "display frame capture is unsupported")
			return
		}
		frame, err := svc.CaptureFrame(r.Context(), target, opts)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		contentType := frame.ContentType
		if contentType == "" {
			switch opts.Format {
			case protocol.DisplayFrameFormatPNG:
				contentType = "image/png"
			case protocol.DisplayFrameFormatJPEG:
				contentType = "image/jpeg"
			default:
				contentType = "application/octet-stream"
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(frame.Data)))
		protocol.SetDisplayFrameHeaders(w.Header(), frame.Meta)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(frame.Data)
	})

	mux.HandleFunc("GET /api/v1/session/stream", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		q := r.URL.Query()
		opts := protocol.DisplayStreamOptions{
			Source: q.Get("source"),
			Format: q.Get("format"),
		}
		if rawFPS := q.Get("fps"); rawFPS != "" {
			parsed, err := strconv.Atoi(rawFPS)
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "fps must be an integer")
				return
			}
			opts.FPS = parsed
		}
		if rawQ := q.Get("quality"); rawQ != "" {
			parsed, err := strconv.Atoi(rawQ)
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "quality must be an integer")
				return
			}
			opts.Quality = parsed
		}
		opts = opts.Normalize()
		if err := opts.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		svc, ok := service.(displayFrameHostService)
		if !ok {
			writeError(w, http.StatusNotImplemented, string(protocol.CodeUnsupportedOperation), "display frame capture is unsupported")
			return
		}
		sub, headers, err := hub.SubscribeDisplay(r.Context(), svc, target, opts)
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			writeSessionError(w, err)
			return
		}
		defer sub.Close()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if ct := headers.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		flusher, _ := w.(http.Flusher)
		for {
			select {
			case <-r.Context().Done():
				return
			case chunk, ok := <-sub.Ch():
				if !ok {
					return
				}
				_ = rc.SetWriteDeadline(time.Now().Add(displayStreamWriteTimeout))
				if _, writeErr := w.Write(chunk); writeErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
	})
}
