package hostapi

import (
	"context"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreFirmwareEntryService interface {
	CreateCoreEntryWithFirmware(context.Context, string, string, []catalog.SlotMedia, bool) (catalog.CoreEntry, error)
}

type bundledFirmwareService interface {
	BundledFirmware(context.Context) (protocol.BundledFirmwareList, error)
}

type catalogFirmwareService interface {
	InstallCatalogFirmware(context.Context, string, int64, io.Reader) error
}

func registerCoreFirmwareLibrary(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/library/firmware/bundled", func(w http.ResponseWriter, r *http.Request) {
		s, ok := service.(bundledFirmwareService)
		if !ok {
			writeError(w, 501, "UNSUPPORTED_OPERATION", "bundled firmware is unavailable")
			return
		}
		if rejectCoreLibraryBody(w, r) {
			return
		}
		value, err := s.BundledFirmware(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, value)
	})
	// A firmware object from the catalog (ADR 0014): the body is the
	// entry's archive, named by its id.
	mux.HandleFunc("PUT /api/v1/library/firmware/catalog/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := service.(catalogFirmwareService)
		if !ok {
			writeError(w, 501, "UNSUPPORTED_OPERATION", "catalog firmware is unavailable")
			return
		}
		types := r.Header.Values("Content-Type")
		if len(types) != 1 || types[0] != "application/x-tar" || len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > bundledfirmware.MaxArchiveBytes {
			writeError(w, 400, "BAD_REQUEST", "catalog firmware requires a bounded application/x-tar body")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, bundledfirmware.MaxArchiveBytes)
		if err := s.InstallCatalogFirmware(r.Context(), r.PathValue("id"), r.ContentLength, r.Body); err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
