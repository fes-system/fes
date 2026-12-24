// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"net/http"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/monoclock"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	maxConcurrentAudioStreams = 4
	audioStreamWriteTimeout   = 10 * time.Second
	audioStreamRetryBudget    = 10 * time.Second
	audioStreamRetryBackoff   = 20 * time.Millisecond
)

// AudioStreamController serves read-only GET /v1/audio/stream live audio
// streams without requiring a kit lease.
type AudioStreamController interface {
	CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError)
}

func parseAudioStreamOptions(r *http.Request) (protocol.AudioStreamOptions, error) {
	opts := protocol.AudioStreamOptions{Format: r.URL.Query().Get("format")}
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return opts, err
	}
	return opts, nil
}

// newAudioStreamMux wraps next with read-only, bearer-authenticated
// GET /v1/audio/stream?format=pcm|wav|raw|fesa. It intentionally does NOT
// require a kit lease or ReadOnly=false so monitoring clients can observe
// live audio alongside an active test session.
func newAudioStreamMux(next http.Handler, ctrl AudioStreamController, token string, allowUnauth bool) http.Handler {
	mux := http.NewServeMux()
	auth := newBearerAuth(token, allowUnauth)
	slots := make(chan struct{}, maxConcurrentAudioStreams)

	mux.Handle("GET /v1/audio/stream", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opts, err := parseAudioStreamOptions(r)
		if err != nil {
			writeProtocolError(w, http.StatusBadRequest, protocol.AudioStreamRequestError(err.Error()))
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeProtocolError(w, http.StatusServiceUnavailable, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: "too many concurrent audio streams",
			})
			return
		}

		chunk, apiErr := ctrl.CaptureAudio(r.Context(), 0)
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		protocol.SetAudioStreamHeaders(w.Header(), chunk.Meta)
		switch opts.Format {
		case protocol.AudioStreamFormatWAV:
			w.Header().Set("Content-Type", "audio/wav")
		case protocol.AudioStreamFormatFESA:
			w.Header().Set("Content-Type", "application/octet-stream")
		default:
			w.Header().Set("Content-Type", "audio/L16; rate=48000; channels=2")
		}
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		flusher, _ := w.(http.Flusher)

		writeOne := func(c protocol.CapturedAudio) error {
			// Override HTTPServer.WriteTimeout per chunk so monitoring streams stay open.
			_ = rc.SetWriteDeadline(time.Now().Add(audioStreamWriteTimeout))
			if opts.Format == protocol.AudioStreamFormatFESA {
				monoNS := c.Meta.MonotonicNS
				if monoNS == 0 {
					monoNS = monoclock.NowNS()
				}
				hdr, err := protocol.EncodeRawAudioStreamHeader(protocol.RawAudioStreamHeader{
					SampleRate:    c.Meta.SampleRate,
					Channels:      uint8(c.Meta.Channels),
					FirstSequence: c.Meta.FirstSequence,
					Sequence:      c.Meta.Sequence,
					MonoNS:        monoNS,
					PayloadBytes:  uint32(len(c.Data)),
				})
				if err != nil {
					return err
				}
				if _, err := w.Write(hdr[:]); err != nil {
					return err
				}
			}
			if _, err := w.Write(c.Data); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		}

		if opts.Format == protocol.AudioStreamFormatWAV {
			_ = rc.SetWriteDeadline(time.Now().Add(audioStreamWriteTimeout))
			if _, err := w.Write(protocol.EncodeWAVStreamHeader(chunk.Meta.SampleRate, chunk.Meta.Channels)); err != nil {
				return
			}
		}
		if err := writeOne(chunk); err != nil {
			return
		}

		after := chunk.Meta.Sequence
		var firstFailure time.Time
		for {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			nextChunk, capErr := ctrl.CaptureAudio(r.Context(), after)
			if capErr != nil {
				if r.Context().Err() != nil {
					return
				}
				if firstFailure.IsZero() {
					firstFailure = time.Now()
				} else if time.Since(firstFailure) > audioStreamRetryBudget {
					return
				}
				timer := time.NewTimer(audioStreamRetryBackoff)
				select {
				case <-r.Context().Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				continue
			}
			firstFailure = time.Time{}
			after = nextChunk.Meta.Sequence
			if err := writeOne(nextChunk); err != nil {
				return
			}
		}
	})))

	return protocol.WrapMonitorCORSPaths(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/stream" {
			mux.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	}), "/v1/audio/stream")
}
