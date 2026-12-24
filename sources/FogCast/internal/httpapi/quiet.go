package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// quietPollInterval is how often an open stream asks whether a performance
// test now has the kit.
const quietPollInterval = time.Second

// WithQuiet names the performance test that has the kit (kitquiet.Job).
func WithQuiet(job func() string) Option {
	return func(options *serverOptions) { options.quietJob = job }
}

// pausedWhenQuiet refuses a monitor stream while a performance test has the
// kit, and ends one that is already open when such a test starts. Single
// frames stay available: a test takes its own pictures with them.
func pausedWhenQuiet(job func() string, stream http.Handler) http.Handler {
	if job == nil {
		return stream
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := job(); name != "" {
			setRequestError(r, protocol.CodeKitQuiet)
			writeAPIError(w, statusForError(protocol.CodeKitQuiet), &protocol.APIError{
				Code:    protocol.CodeKitQuiet,
				Message: "streams are paused for a performance test: " + name,
			})
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			ticker := time.NewTicker(quietPollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if job() != "" {
						cancel()
						return
					}
				}
			}
		}()
		stream.ServeHTTP(w, r.WithContext(ctx))
	})
}
