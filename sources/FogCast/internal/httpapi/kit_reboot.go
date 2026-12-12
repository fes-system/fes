package httpapi

import (
	"context"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// KitRebootController prepares an idle-kit reboot before flushing 202 Accepted
// and executes it once the response is committed.
type KitRebootController interface {
	PrepareKitReboot(context.Context) (func(context.Context) error, *protocol.APIError)
}

// WithKitReboot registers POST /v1/kit/reboot using controller.
func WithKitReboot(controller KitRebootController) Option {
	return func(options *serverOptions) { options.kitReboot = controller }
}

func registerKitRebootRoutes(mux *http.ServeMux, token string, controller KitRebootController) {
	mux.Handle("POST /v1/kit/reboot", authenticate(token, kitRebootHandler(controller)))
}

func kitRebootHandler(controller KitRebootController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1)
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 {
			writeBadRequest(w, r, "kit reboot request body must be empty")
			return
		}
		finish, apiErr := controller.PrepareKitReboot(r.Context())
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		finishUpdateResponse(w, r, finish)
	})
}
