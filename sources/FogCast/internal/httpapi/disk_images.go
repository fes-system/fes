package httpapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// diskImageUploadBudget allows at least mister-agent's default 6-minute
// request timeout and scales at 128 KiB/s plus one minute so staging up to
// many gigabytes onto kit SD storage is not cut off by Server.ReadTimeout.
func diskImageUploadBudget(size int64) time.Duration {
	budget := time.Minute + time.Duration(size/(128*1024))*time.Second
	if budget < 6*time.Minute {
		return 6 * time.Minute
	}
	return budget
}

// diskImageController stages hard-disk base images on the kit by digest.
type diskImageController interface {
	DiskImage(context.Context, string) (protocol.DiskImageStatus, *protocol.APIError)
	StageDiskImage(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, *protocol.APIError)
}

// discImageController stages game discs, which the kit names by digest and
// the host asks for by source.
type discImageController interface {
	DiscImage(context.Context, string) (protocol.DiskImageStatus, *protocol.APIError)
	StageDiscImage(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, *protocol.APIError)
}

// registerDiskImageRoutes adds the probe, which only reads, and the upload,
// which the kit lease guards. Hosts treat a 404 as an agent that predates
// hard-disk launches.
func registerDiskImageRoutes(mux *http.ServeMux, token string, controller DevelopmentController) {
	handle := func(path string, upload, disc bool) {
		header := protocol.DiskImageHeader
		if disc {
			header = protocol.DiscSourceHeader
		}
		mux.Handle(path, authenticate(token, exactMethod(http.MethodPost, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, ok := controller.(diskImageController)
			discs, discOK := controller.(discImageController)
			if !ok || (disc && !discOK) {
				writeAPIError(w, 400, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"})
				return
			}
			images := r.Header.Values(header)
			if r.URL.RawQuery != "" || len(images) != 1 || protocol.ValidateDigest(images[0]) != nil || len(r.TransferEncoding) != 0 {
				writeBadRequest(w, r, "disk image request requires one image digest")
				return
			}
			var result protocol.DiskImageStatus
			var apiErr *protocol.APIError
			if upload {
				validSize := protocol.AdmitStagedDiskImageSize(r.ContentLength)
				if roles := r.Header.Values(protocol.ImageRoleHeader); len(roles) != 0 {
					validSize = len(roles) == 1 && roles[0] == string(protocol.NDSPlatform) && protocol.AdmitNDSCardSize(r.ContentLength)
				}
				if disc {
					validSize = protocol.AdmitDiscImageSize(r.ContentLength)
				}
				if !exactContentType(r, "application/octet-stream") || !validSize {
					writeBadRequest(w, r, "invalid image size or role for upload")
					return
				}
				deadline := time.Now().Add(diskImageUploadBudget(r.ContentLength))
				controller := http.NewResponseController(w)
				if controller.SetReadDeadline(deadline) == nil {
					defer controller.SetReadDeadline(time.Time{})
				}
				if controller.SetWriteDeadline(deadline) == nil {
					defer controller.SetWriteDeadline(time.Time{})
				}
				r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
				if disc {
					result, apiErr = discs.StageDiscImage(r.Context(), images[0], r.ContentLength, r.Body)
				} else {
					result, apiErr = c.StageDiskImage(r.Context(), images[0], r.ContentLength, r.Body)
				}
			} else {
				if r.ContentLength > 0 {
					writeBadRequest(w, r, "disk image probe takes no body")
					return
				}
				if disc {
					result, apiErr = discs.DiscImage(r.Context(), images[0])
				} else {
					result, apiErr = c.DiskImage(r.Context(), images[0])
				}
			}
			if apiErr != nil {
				setRequestError(r, apiErr.Code)
				writeAPIError(w, statusForError(apiErr.Code), apiErr)
				return
			}
			writeJSON(w, 200, result)
		}))))
	}
	handle("/v1/library/disk-images/probe", false, false)
	handle("/v1/library/disk-images", true, false)
	handle("/v1/library/disc-images/probe", false, true)
	handle("/v1/library/disc-images", true, true)
}
