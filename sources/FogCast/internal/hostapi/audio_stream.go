package hostapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const audioStreamWriteTimeout = 10 * time.Second

type audioStreamHostService interface {
	OpenAudioStream(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error)
}

func registerAudioStreamRoutes(mux *http.ServeMux, service Service) {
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
		upstream, err := svc.OpenAudioStream(r.Context(), target, opts)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		defer upstream.Body.Close()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if ct := upstream.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		for _, name := range []string{
			protocol.AudioStreamSourceHeader,
			protocol.AudioStreamSampleRateHeader,
			protocol.AudioStreamChannelsHeader,
			protocol.AudioStreamSampleFormatHeader,
			protocol.AudioStreamSequenceHeader,
			protocol.DisplayFrameCoreIDHeader,
			protocol.DisplayFramePackageIDHeader,
			protocol.DisplayFrameGenerationHeader,
		} {
			if v := upstream.Header.Get(name); v != "" {
				w.Header().Set(name, v)
			}
		}
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		flusher, _ := w.(http.Flusher)
		buf := make([]byte, 32*1024)
		for {
			n, readErr := upstream.Body.Read(buf)
			if n > 0 {
				_ = rc.SetWriteDeadline(time.Now().Add(audioStreamWriteTimeout))
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
			if readErr != nil {
				if readErr != io.EOF {
					return
				}
				return
			}
		}
	})
}
