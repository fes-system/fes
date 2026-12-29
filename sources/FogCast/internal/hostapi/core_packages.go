package hostapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreLibraryService interface {
	ImportCorePackage(context.Context, int64, io.Reader) (corepackage.Inspection, bool, error)
	CorePackages(context.Context) ([]fogcast.InstalledCorePackage, error)
	CorePackage(context.Context, string) (corepackage.Inspection, error)
	CorePackageCompatibility(context.Context, string) (fogcast.CoreCompatibility, error)
	CoreEntries(context.Context) ([]catalog.CoreEntry, error)
	CoreEntry(context.Context, string) (catalog.CoreEntry, error)
	CreateCoreEntry(context.Context, string, string) (catalog.CoreEntry, error)
	SelectCoreEntry(context.Context, string, string, string) (catalog.CoreEntry, error)
}

var (
	corePackageIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	kitCoreIDRE     = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,95}$`)
)

func registerCoreLibrary(mux *http.ServeMux, service Service) {
	registerKitHostEntry(mux, service)
	registerCoreCatalog(mux, service)
	registerCoreMediaLibrary(mux, service)
	registerHardDiskMedia(mux, service)
	registerAtariStDisks(mux, service)
	registerDiskShelf(mux, service)
	registerCoreFirmwareLibrary(mux, service)
	registerCoreExpansions(mux, service)
	registerCoreVideo(mux, service)
	registerCoreROMs(mux, service)
	withService := func(fn func(http.ResponseWriter, *http.Request, coreLibraryService)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s, ok := service.(coreLibraryService)
			if !ok {
				writeError(w, 501, "UNSUPPORTED_OPERATION", "core package library is unavailable")
				return
			}
			fn(w, r, s)
		}
	}
	mux.HandleFunc("POST /api/v1/core-packages", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		types := r.Header.Values("Content-Type")
		if len(types) != 1 || types[0] != "application/octet-stream" || len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > corepackage.MaxArchiveSize {
			writeError(w, 400, "BAD_REQUEST", "package import requires a bounded application/octet-stream body")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, corepackage.MaxArchiveSize)
		value, created, err := s.ImportCorePackage(r.Context(), r.ContentLength, r.Body)
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		code := http.StatusOK
		if created {
			code = http.StatusCreated
		}
		writeJSON(w, code, value)
	}))
	mux.HandleFunc("GET /api/v1/core-packages", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		values, err := s.CorePackages(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 200, struct {
			Packages []fogcast.InstalledCorePackage `json:"packages"`
		}{values})
	}))
	mux.HandleFunc("GET /api/v1/core-packages/{package_id}", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		if rejectCoreLibraryBody(w, r) || !validPackagePath(w, r) {
			return
		}
		value, err := s.CorePackage(r.Context(), r.PathValue("package_id"))
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 200, value)
	}))
	mux.HandleFunc("POST /api/v1/core-packages/{package_id}/compatibility", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		if rejectCoreLibraryBody(w, r) || !validPackagePath(w, r) {
			return
		}
		value, err := s.CorePackageCompatibility(r.Context(), r.PathValue("package_id"))
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 200, value)
	}))
	mux.HandleFunc("GET /api/v1/library/core-entries", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		values, err := s.CoreEntries(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 200, struct {
			Entries []catalog.CoreEntry `json:"entries"`
		}{values})
	}))
	mux.HandleFunc("POST /api/v1/library/core-entries", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		var request struct {
			Title            string              `json:"title"`
			PackageID        string              `json:"package_id"`
			Media            []catalog.SlotMedia `json:"media"`
			CartridgeMediaID string              `json:"cartridge_media_id"`
			FirmwareRequired bool                `json:"firmware_required"`
		}
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if !corePackageIDRE.MatchString(request.PackageID) {
			writeError(w, 400, "BAD_REQUEST", "package ID is invalid")
			return
		}
		if request.CartridgeMediaID != "" && (len(request.Media) > 0 || !corePackageIDRE.MatchString(request.CartridgeMediaID)) {
			writeError(w, 400, "BAD_REQUEST", "cartridge media selection is invalid")
			return
		}
		seenUnits := map[uint8]bool{}
		for _, slot := range request.Media {
			if catalog.ValidateSlotMedia(slot) != nil || seenUnits[slot.Unit] {
				writeError(w, 400, "BAD_REQUEST", "media slot selection is invalid")
				return
			}
			seenUnits[slot.Unit] = true
		}
		var value catalog.CoreEntry
		var err error
		if request.CartridgeMediaID != "" {
			cart, ok := service.(interface {
				CreateCoreCartridgeEntry(context.Context, string, string, string, bool) (catalog.CoreEntry, error)
			})
			if !ok {
				writeError(w, 501, "UNSUPPORTED_OPERATION", "core cartridge entry creation is unavailable")
				return
			}
			value, err = cart.CreateCoreCartridgeEntry(r.Context(), request.Title, request.PackageID, request.CartridgeMediaID, request.FirmwareRequired)
		} else if request.FirmwareRequired {
			firmware, ok := service.(coreFirmwareEntryService)
			if !ok {
				writeError(w, 501, "UNSUPPORTED_OPERATION", "core firmware setup is unavailable")
				return
			}
			value, err = firmware.CreateCoreEntryWithFirmware(r.Context(), request.Title, request.PackageID, request.Media, true)
		} else if len(request.Media) > 0 {
			media, ok := service.(coreMediaLibraryService)
			if !ok {
				writeError(w, 501, "UNSUPPORTED_OPERATION", "core media library is unavailable")
				return
			}
			value, err = media.CreateCoreMediaEntry(r.Context(), request.Title, request.PackageID, request.Media)
		} else {
			value, err = s.CreateCoreEntry(r.Context(), request.Title, request.PackageID)
		}
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 201, value)
	}))
	mux.HandleFunc("GET /api/v1/library/core-entries/{game_id}", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		value, err := s.CoreEntry(r.Context(), r.PathValue("game_id"))
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 200, value)
	}))
	mux.HandleFunc("DELETE /api/v1/library/core-entries/{game_id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil && (r.ContentLength > 0 || len(r.TransferEncoding) != 0) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "package library request body must be empty")
			return
		}
		if r.Body != nil && rejectCoreLibraryBody(w, r) {
			return
		}
		gameID := r.PathValue("game_id")
		if protocol.ValidateGameID(gameID) != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
			return
		}
		s, ok := service.(interface {
			RemoveCoreEntry(context.Context, string) error
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "core entry removal is unavailable")
			return
		}
		if err := s.RemoveCoreEntry(r.Context(), gameID); err != nil {
			var apiErr *protocol.APIError
			if errors.As(err, &apiErr) {
				switch apiErr.Code {
				case protocol.CodeBusy:
					writeJSON(w, http.StatusConflict, map[string]any{"error": apiError{Code: string(apiErr.Code), Phase: "core-entry-remove", Message: "A kit may be using this title. Stop the active session or finish recovery, then retry."}})
					return
				case protocol.CodeMiSTerUnavailable:
					writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": apiError{Code: string(apiErr.Code), Phase: "core-entry-remove", Message: "Cannot check every configured FES. Connect them and retry."}})
					return
				}
			}
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"game_id": gameID})
	})
	mux.HandleFunc("PUT /api/v1/library/core-entries/{game_id}", withService(func(w http.ResponseWriter, r *http.Request, s coreLibraryService) {
		var request struct {
			PackageID string `json:"package_id"`
			Expected  string `json:"expected_package_id"`
		}
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if !corePackageIDRE.MatchString(request.PackageID) || !corePackageIDRE.MatchString(request.Expected) {
			writeError(w, 400, "BAD_REQUEST", "package ID is invalid")
			return
		}
		value, err := s.SelectCoreEntry(r.Context(), r.PathValue("game_id"), request.Expected, request.PackageID)
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, 200, value)
	}))
	mux.HandleFunc("POST /api/v1/core-packages/with-video-parts", func(w http.ResponseWriter, r *http.Request) {
		importer, ok := service.(interface {
			ImportCorePackageWithVideoParts(context.Context, []byte, []fogcast.CoreVideoPartUpload) (corepackage.Inspection, bool, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "core package video-part import is unavailable")
			return
		}
		mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "video-part package import requires multipart/form-data")
			return
		}
		const maxMultipartBody = corepackage.MaxArchiveSize + 2*corepackage.MaxFactoryVideoArchiveSize + (1 << 20)
		if r.ContentLength < 1 || r.ContentLength > maxMultipartBody {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "multipart package import size out of range")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBody)
		mr := multipart.NewReader(r.Body, params["boundary"])
		var coreArchive []byte
		var videoParts []fogcast.CoreVideoPartUpload
		seenProfiles := map[string]bool{}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid multipart package payload")
				return
			}
			name := part.FormName()
			switch name {
			case "core":
				if coreArchive != nil {
					_ = part.Close()
					writeError(w, http.StatusBadRequest, "BAD_REQUEST", "duplicate core part")
					return
				}
				coreArchive, err = io.ReadAll(io.LimitReader(part, corepackage.MaxArchiveSize+1))
				_ = part.Close()
				if err != nil || len(coreArchive) < 1 || int64(len(coreArchive)) > corepackage.MaxArchiveSize {
					writeError(w, http.StatusBadRequest, "BAD_REQUEST", "core archive part size out of range")
					return
				}
			default:
				profile, ok := strings.CutPrefix(name, "video_part:")
				if !ok || (profile != "direct" && profile != "scanlines") || seenProfiles[profile] {
					_ = part.Close()
					writeError(w, http.StatusBadRequest, "BAD_REQUEST", "unexpected or duplicate multipart field")
					return
				}
				seenProfiles[profile] = true
				partBytes, err := io.ReadAll(io.LimitReader(part, corepackage.MaxFactoryVideoArchiveSize+1))
				_ = part.Close()
				if err != nil || len(partBytes) < 1 || int64(len(partBytes)) > corepackage.MaxFactoryVideoArchiveSize {
					writeError(w, http.StatusBadRequest, "BAD_REQUEST", "video part archive size out of range")
					return
				}
				videoParts = append(videoParts, fogcast.CoreVideoPartUpload{Profile: profile, Archive: partBytes})
			}
		}
		if len(coreArchive) == 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "missing core part")
			return
		}
		value, created, err := importer.ImportCorePackageWithVideoParts(r.Context(), coreArchive, videoParts)
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		code := http.StatusOK
		if created {
			code = http.StatusCreated
		}
		writeJSON(w, code, value)
	})
	mux.HandleFunc("GET /api/v1/target/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		provider, ok := service.(interface {
			TargetCapabilities(context.Context) (protocol.TargetCapabilities, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target capabilities are unavailable")
			return
		}
		caps, err := provider.TargetCapabilities(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, caps)
	})
	mux.HandleFunc("GET /api/v1/target/core-packages", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		provider, ok := service.(interface {
			TargetCorePackages(context.Context) (protocol.KitCorePackages, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target core packages are unavailable")
			return
		}
		packages, err := provider.TargetCorePackages(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		if packages.Packages == nil {
			packages.Packages = []corepackage.Inspection{}
		}
		if packages.Selections == nil {
			packages.Selections = []protocol.KitCoreSelection{}
		}
		writeJSON(w, http.StatusOK, packages)
	})
	mux.HandleFunc("GET /api/v1/target/core-selections", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		provider, ok := service.(interface {
			TargetCoreSelections(context.Context) ([]protocol.KitCoreSelection, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target core selections are unavailable")
			return
		}
		selections, err := provider.TargetCoreSelections(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		if selections == nil {
			selections = []protocol.KitCoreSelection{}
		}
		writeJSON(w, http.StatusOK, struct {
			Selections []protocol.KitCoreSelection `json:"selections"`
		}{Selections: selections})
	})
	mux.HandleFunc("PUT /api/v1/target/core-selections/{core_id}", func(w http.ResponseWriter, r *http.Request) {
		coreID := r.PathValue("core_id")
		if !kitCoreIDRE.MatchString(coreID) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "core ID is invalid")
			return
		}
		var request struct {
			PackageID string `json:"package_id"`
		}
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if !corePackageIDRE.MatchString(request.PackageID) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "package ID is invalid")
			return
		}
		selector, ok := service.(interface {
			SelectTargetCorePackage(context.Context, string, string) (protocol.KitCoreSelection, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target core selection is unavailable")
			return
		}
		selected, err := selector.SelectTargetCorePackage(r.Context(), coreID, request.PackageID)
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, selected)
	})
	mux.HandleFunc("DELETE /api/v1/target/core-selections/{core_id}", func(w http.ResponseWriter, r *http.Request) {
		coreID := r.PathValue("core_id")
		if !kitCoreIDRE.MatchString(coreID) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "core ID is invalid")
			return
		}
		var request protocol.KitCoreDeselectRequest
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if request.ExpectedPackageID != "" && !corePackageIDRE.MatchString(request.ExpectedPackageID) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "expected package ID is invalid")
			return
		}
		deselector, ok := service.(interface {
			DeselectTargetCorePackage(context.Context, string, string) (protocol.KitCoreDeselectResult, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target core deselection is unavailable")
			return
		}
		res, err := deselector.DeselectTargetCorePackage(r.Context(), coreID, request.ExpectedPackageID)
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("DELETE /api/v1/target/core-packages/{package_id}", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) || !validPackagePath(w, r) {
			return
		}
		remover, ok := service.(interface {
			RemoveTargetCorePackage(context.Context, string) error
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target core package removal is unavailable")
			return
		}
		if err := remover.RemoveTargetCorePackage(r.Context(), r.PathValue("package_id")); err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/v1/target/core-packages/prune", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		pruner, ok := service.(interface {
			PruneTargetCorePackages(context.Context) (protocol.KitCorePruneResult, error)
		})
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "target core package pruning is unavailable")
			return
		}
		res, err := pruner.PruneTargetCorePackages(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		if res.RemovedPackageIDs == nil {
			res.RemovedPackageIDs = []string{}
		}
		writeJSON(w, http.StatusOK, res)
	})
}

func rejectCoreLibraryBody(w http.ResponseWriter, r *http.Request) bool {
	if rejectBody(w, r) == nil {
		return false
	}
	writeError(w, http.StatusBadRequest, "BAD_REQUEST", "package library request body must be empty")
	return true
}

func validPackagePath(w http.ResponseWriter, r *http.Request) bool {
	if !corePackageIDRE.MatchString(r.PathValue("package_id")) {
		writeError(w, 400, "BAD_REQUEST", "package ID is invalid")
		return false
	}
	return true
}

func writeCoreLibraryError(w http.ResponseWriter, err error) {
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) {
		code := http.StatusInternalServerError
		switch apiErr.Code {
		case protocol.CodeBadRequest, protocol.CodeInvalidArchive, protocol.CodeUnsupportedOperation, protocol.CodeUnsupportedSystem:
			code = http.StatusBadRequest
		case protocol.CodeROMNotFound, protocol.CodeCorePackageNotFound:
			code = http.StatusNotFound
		case protocol.CodeBusy, protocol.CodeKitLeaseBusy, protocol.CodeCorruptData, protocol.CodeIncompatibleData, protocol.CodeStaleRevision,
			protocol.CodeCoreSelectionConflict, protocol.CodeCorePackageSelected, protocol.CodeCorePackageInUse:
			code = http.StatusConflict
		case protocol.CodeKitLeaseDenied:
			code = http.StatusForbidden
		case protocol.CodeMiSTerUnavailable, protocol.CodeCorePackageStoreUnavailable:
			code = http.StatusServiceUnavailable
		case protocol.CodeCoreTimeout:
			code = http.StatusGatewayTimeout
		}
		message := publicErrorMessage(apiErr.Code)
		if apiErr.ForUser {
			message = apiErr.Message
		}
		writeJSON(w, code, map[string]any{"error": apiError{Code: string(apiErr.Code), Message: message, Phase: apiErr.Phase, Expected: apiErr.Expected, Observed: apiErr.Observed}})
		return
	}
	writeError(w, http.StatusInternalServerError, "INTERNAL", "package library operation failed")
}
