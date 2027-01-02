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

// KitShutdownController is KitRebootController for a shutdown.
type KitShutdownController interface {
	PrepareKitShutdown(context.Context) (func(context.Context) error, *protocol.APIError)
}

// WithKitReboot registers POST /v1/kit/reboot using controller.
func WithKitReboot(controller KitRebootController) Option {
	return func(options *serverOptions) { options.kitReboot = controller }
}

// WithKitShutdown registers POST /v1/kit/shutdown using controller.
func WithKitShutdown(controller KitShutdownController) Option {
	return func(options *serverOptions) { options.kitShutdown = controller }
}

func registerKitRebootRoutes(mux *http.ServeMux, token string, controller KitRebootController) {
	mux.Handle("POST /v1/kit/reboot", authenticate(token, kitPowerHandler("reboot", "rebooting", controller.PrepareKitReboot)))
}

func registerKitShutdownRoutes(mux *http.ServeMux, token string, controller KitShutdownController) {
	mux.Handle("POST /v1/kit/shutdown", authenticate(token, kitPowerHandler("shutdown", "shutting_down", controller.PrepareKitShutdown)))
}

func kitPowerHandler(action, accepted string, prepare func(context.Context) (func(context.Context) error, *protocol.APIError)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1)
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 {
			writeBadRequest(w, r, "kit "+action+" request body must be empty")
			return
		}
		finish, apiErr := prepare(r.Context())
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		finishAcceptedResponse(w, r, accepted, finish)
	})
}
