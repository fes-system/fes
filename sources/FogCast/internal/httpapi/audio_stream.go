package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	maxConcurrentAudioStreams = 4
	audioStreamWriteTimeout   = 10 * time.Second
	audioStreamRetryBudget    = 10 * time.Second
	audioStreamRetryBackoff   = 20 * time.Millisecond
)

type audioStreamController interface {
	CaptureAudio(context.Context, uint32) (protocol.CapturedAudio, *protocol.APIError)
}

func parseAudioStreamOptions(r *http.Request) (protocol.AudioStreamOptions, error) {
	opts := protocol.AudioStreamOptions{Format: r.URL.Query().Get("format")}
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return opts, err
	}
	return opts, nil
}

func audioStreamHandler(controller Controller) http.Handler {
	audioStreamSlots := make(chan struct{}, maxConcurrentAudioStreams)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		opts, err := parseAudioStreamOptions(r)
		if err != nil {
			writeBadRequest(w, r, err.Error())
			return
		}
		capturer, ok := controller.(audioStreamController)
		if !ok {
			writeAPIError(w, http.StatusUnprocessableEntity, &protocol.APIError{
				Code:    protocol.CodeUnsupportedOperation,
				Message: "audio capture is unsupported",
			})
			return
		}
		select {
		case audioStreamSlots <- struct{}{}:
			defer func() { <-audioStreamSlots }()
		default:
			writeAPIError(w, http.StatusServiceUnavailable, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: "too many concurrent audio streams",
			})
			return
		}

		chunk, apiErr := capturer.CaptureAudio(r.Context(), 0)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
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
			_ = rc.SetWriteDeadline(time.Now().Add(audioStreamWriteTimeout))
			switch opts.Format {
			case protocol.AudioStreamFormatFESA:
				monoNS := c.Meta.MonotonicNS
				if monoNS == 0 {
					monoNS = monotonicNowNS()
				}
				hdr, err := protocol.EncodeRawAudioStreamHeader(protocol.RawAudioStreamHeader{
					SampleRate:    c.Meta.SampleRate,
					Channels:      uint8(c.Meta.Channels),
					Sequence:      c.Meta.Sequence,
					MonoNS:        monoNS,
					PayloadBytes:  uint32(len(c.Data)),
					FirstSequence: c.Meta.FirstSequence,
				})
				if err != nil {
					return err
				}
				if _, err := w.Write(hdr[:]); err != nil {
					return err
				}
			case protocol.AudioStreamFormatWAV:
				// WAV header is written once before the first payload.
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
			next, capErr := capturer.CaptureAudio(r.Context(), after)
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
			after = next.Meta.Sequence
			if err := writeOne(next); err != nil {
				return
			}
		}
	})
}
