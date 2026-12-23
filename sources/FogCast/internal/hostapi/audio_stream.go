package hostapi

import (
	"context"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const audioStreamWriteTimeout = 10 * time.Second

type audioStreamHostService interface {
	OpenAudioStream(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error)
}

func registerAudioStreamRoutes(mux *http.ServeMux, service Service, hub *StreamHub) {
	if hub == nil {
		hub = NewStreamHub()
	}
	mux.HandleFunc("GET /api/v1/session/audio/stream", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		opts := protocol.AudioStreamOptions{Format: r.URL.Query().Get("format")}
		opts = opts.Normalize()
		if err := opts.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		svc, ok := service.(audioStreamHostService)
		if !ok {
			writeError(w, http.StatusNotImplemented, string(protocol.CodeUnsupportedOperation), "audio capture is unsupported")
			return
		}
		sub, headers, err := hub.SubscribeAudio(r.Context(), svc, target, opts)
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
		for name, values := range headers {
			for _, v := range values {
				w.Header().Add(name, v)
			}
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
				_ = rc.SetWriteDeadline(time.Now().Add(audioStreamWriteTimeout))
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
