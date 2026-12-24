package httpapi

import (
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// WithStarting tells whether the kit's software is still starting
// (kitstarting.Watch).
func WithStarting(starting func() bool) Option {
	return func(options *serverOptions) { options.kitStarting = starting }
}

// heldWhileStarting refuses a monitor stream until the kit's software has
// started. The monitor page asks again by itself. Single frames stay
// available, to see what a kit that does not start shows.
func heldWhileStarting(starting func() bool, stream http.Handler) http.Handler {
	if starting == nil {
		return stream
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if starting() {
			setRequestError(r, protocol.CodeKitStarting)
			writeAPIError(w, statusForError(protocol.CodeKitStarting), &protocol.APIError{
				Code:    protocol.CodeKitStarting,
				Message: "streams wait until the kit's software has started",
			})
			return
		}
		stream.ServeHTTP(w, r)
	})
}
