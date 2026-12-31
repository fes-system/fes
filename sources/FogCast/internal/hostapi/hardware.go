package hostapi

import (
	"context"
	"github.com/fes-system/fes/sources/software/protocol"
	"net/http"
	"sort"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
)

type hardwareService interface {
	Hardware(context.Context) ([]fogcast.HardwareMachine, error)
}

// shelfComputerService is optional. A computers failure must not hide the
// ZX81 workshop, which only reads machines.
type shelfComputerService interface {
	ShelfComputers(context.Context) ([]fogcast.ShelfComputer, []fogcast.ComputerPackage, error)
}

type coreExpansionPresentationService interface {
	CoreExpansionPresentation(context.Context, string) (catalog.CoreExpansionPresentation, error)
	SetCoreExpansionPresentation(context.Context, string, string, string) (catalog.CoreExpansionPresentation, error)
}

func registerHardware(mux *http.ServeMux, service Service, session *sessionCoordinator) {
	registerZX81Tapes(mux, service)
	mux.HandleFunc("GET /api/v1/library/hardware", func(w http.ResponseWriter, r *http.Request) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		reader, ok := service.(hardwareService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "hardware setups are unavailable")
			return
		}
		machines, err := reader.Hardware(r.Context())
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		_, selectable := service.(coreExpansionService)
		var computers []fogcast.ShelfComputer
		var packages []fogcast.ComputerPackage
		if shelf, ok := service.(shelfComputerService); ok {
			listed, pkgs, shelfErr := shelf.ShelfComputers(r.Context())
			if shelfErr == nil {
				computers, packages = listed, pkgs
			}
		}
		result := struct {
			Machines           []fogcast.HardwareMachine   `json:"machines"`
			Computers          []fogcast.ShelfComputer     `json:"computers,omitempty"`
			Packages           []fogcast.ComputerPackage   `json:"packages,omitempty"`
			BuiltInFirmware    []string                    `json:"built_in_firmware,omitempty"`
			BIOSSizes          map[protocol.System][]int64 `json:"bios_sizes,omitempty"`
			MissingBIOS        []string                    `json:"missing_bios,omitempty"`
			Session            *sessionResult              `json:"session,omitempty"`
			SessionError       string                      `json:"session_error,omitempty"`
			ExpansionSelection bool                        `json:"expansion_selection"`
		}{Machines: machines, Computers: computers, Packages: packages, BuiltInFirmware: builtInFirmwareCores(r.Context(), service), ExpansionSelection: selectable}
		if bios, ok := service.(systemBIOSService); ok {
			result.BIOSSizes = bios.SystemBIOSFileSizes()
			result.MissingBIOS = bios.CoresMissingBIOS()
		}
		if result.Machines == nil {
			result.Machines = []fogcast.HardwareMachine{}
		}
		active, err := requestSessionCoordinator(session, service, r, "").status(r.Context())
		if err != nil {
			result.SessionError = "The running machine is unavailable. Reconnect before changing live media or stopping."
		} else {
			result.Session = &active
		}
		writeJSON(w, http.StatusOK, result)
	})
	withPresentation := func(fn func(http.ResponseWriter, *http.Request, coreExpansionPresentationService)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !corePackageIDRE.MatchString(r.PathValue("expansion_id")) {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "expansion identity is invalid")
				return
			}
			s, ok := service.(coreExpansionPresentationService)
			if !ok {
				writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "expansion descriptions are unavailable")
				return
			}
			fn(w, r, s)
		}
	}
	mux.HandleFunc("GET /api/v1/core-expansions/{expansion_id}/presentation", withPresentation(func(w http.ResponseWriter, r *http.Request, s coreExpansionPresentationService) {
		if rejectCoreLibraryBody(w, r) {
			return
		}
		value, err := s.CoreExpansionPresentation(r.Context(), r.PathValue("expansion_id"))
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, value)
	}))
	mux.HandleFunc("PUT /api/v1/core-expansions/{expansion_id}/presentation", withPresentation(func(w http.ResponseWriter, r *http.Request, s coreExpansionPresentationService) {
		var request struct {
			Label       *string `json:"label"`
			Description *string `json:"description"`
			InProgress  *bool   `json:"in_progress"`
		}
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if request.Label == nil || request.Description == nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "label and description are required; use empty text to clear them")
			return
		}
		var value catalog.CoreExpansionPresentation
		var err error
		if request.InProgress != nil {
			writer, ok := service.(interface {
				SetCoreExpansionPresentationWithProgress(context.Context, string, string, string, bool) (catalog.CoreExpansionPresentation, error)
			})
			if !ok {
				writeError(w, 501, "UNSUPPORTED_OPERATION", "expansion progress labels are unavailable")
				return
			}
			value, err = writer.SetCoreExpansionPresentationWithProgress(r.Context(), r.PathValue("expansion_id"), *request.Label, *request.Description, *request.InProgress)
		} else {
			value, err = s.SetCoreExpansionPresentation(r.Context(), r.PathValue("expansion_id"), *request.Label, *request.Description)
		}
		if err != nil {
			writeCoreLibraryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, value)
	}))
}

// builtInFirmwareCores lists the cores whose installed package's firmware ROM
// the host fills by default (bundled or catalog firmware that fits it), so a
// kit can call such a core ready before any library entry exists for it. A
// failed read lists none: the kit then falls back to the package's needs.
// systemBIOSService reports the sizes of the files in each system's BIOS
// folders, which the host takes a package's firmware from at launch, and the
// cores whose games lack a BIOS the host reads itself.
type systemBIOSService interface {
	SystemBIOSFileSizes() map[protocol.System][]int64
	CoresMissingBIOS() []string
}

func builtInFirmwareCores(ctx context.Context, service Service) []string {
	s, ok := service.(bundledFirmwareService)
	if !ok {
		return nil
	}
	list, err := s.BundledFirmware(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, fw := range list.Firmware {
		if fw.FitsInstalled && fw.CoreID != "" && !seen[fw.CoreID] {
			seen[fw.CoreID] = true
			out = append(out, fw.CoreID)
		}
	}
	sort.Strings(out)
	return out
}
