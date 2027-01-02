// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// ProgramDevModeState matches sources/FogCast/internal/kitdev.State JSON.
type ProgramDevModeState struct {
	Enabled bool   `json:"enabled"`
	Hold    bool   `json:"hold"`
	User    string `json:"user,omitempty"`
}

// MaxProgramEntries bounds the combined core + shared user library catalog
// loaded into native Tenfoot RAM at startup.
const MaxProgramEntries = 256

// ProgramEntry binds a UI identifier to a platform-selected retained request.
// Display names grant no compatibility, display, input or media capability.
type ProgramEntry struct {
	ID, Title string
	System    string
	Request   packagestore.Request
}

type programPlay struct {
	ID         string `json:"id"`
	Game       string `json:"game_id"`
	Target     string `json:"target"`
	TargetID   string `json:"target_id"`
	PackageID  string `json:"package_id"`
	Generation uint64 `json:"generation"`
	Flight     string `json:"flight_id"`
}

// A PR persona runs while the ordinary program service stays Ready. Its
// package identifies the shell and its generation distinguishes each switch.
func prShellPlay(owner uint64, packageID string, generation uint64) programPlay {
	return programPlay{
		ID:     fmt.Sprintf("nano-pr-%016x-%d", owner, generation),
		Target: "de25-nano", TargetID: fmt.Sprintf("%016x", owner),
		PackageID: packageID, Generation: generation,
	}
}

func (b *ProgramBackend) activePlay(v ProgramServiceStatus) programPlay {
	if v.State == ProgramRunning {
		return b.play
	}
	if v.State == ProgramReady {
		if _, pkgID, _, gen, ok := b.service.prShellCoreStatus(); ok {
			return prShellPlay(v.Owner, pkgID, gen)
		}
	}
	return programPlay{}
}

// ProgramBackend is an in-process Tenfoot HTTP transport over the actual native
// ProgramService. The caller transfers exclusive frontend ownership of a Ready
// service and keeps it rooted until reboot. It is not a network listener or a
// normal package-admission profile. The service still preflights every load.
// No filesystem access is needed to read the cached catalog while SD is held.
type ProgramBackend struct {
	operation       sync.Mutex
	pollMu          sync.Mutex
	pollDone        chan struct{}
	pollWaiters     int
	viewMu          sync.RWMutex
	wire            map[string]any
	service         *ProgramService
	entries         []ProgramEntry
	recents         []string
	librarySettings hostclient.LibrarySettings
	session         ProgramSession
	play            programPlay
	romLink         *hostclient.SessionROMLink
	keyboard        *programKeyboard
	inputAttached   bool
	inputFault      error
	inputPolling    programInputPolling
	inputBoundary   uint64
	catalog         []*ProgramInstall
	catalogBytes    int
	stagedError     error
	c64Disks          *ProgramC64DiskSet
	amigaDisks        map[uint8]amigaInsertedDisk
	amigaDiskSHACache map[string]string
	storage         ProgramStorageHandler
	contentPage     ProgramContentPageProvider
	networkShares   NetworkShareProvider
	gamesPlaces     GamesPlacesProvider
	biosFolders     BIOSFoldersProvider
	smbPlaces       []string
	smbPlaceStates  []hostclient.GamesPlace
	hiddenSaveMu    sync.Mutex
	hiddenGames     map[string]map[string]bool
	hiddenGamesSave func(context.Context, []byte) error
	hiddenCRCCache  map[string]uint32
	biosSizes       map[string][]int64
	missingBIOS     []string
	coreInventory
	gameCovers      map[string]string
	artwork         map[string]ProgramArtworkAsset
	pendingMu       sync.Mutex
	pendingLaunch   *pendingMenuLaunch
	devModeMu       sync.RWMutex
	getDevMode      func(context.Context) (ProgramDevModeState, error)
	setDevMode      func(context.Context, bool, bool) (ProgramDevModeState, error)
}

// SetBIOSSizes stores the latest scanned BIOS file sizes per system for
// GET /api/v1/library/hardware.
func (b *ProgramBackend) SetBIOSSizes(sizes map[string][]int64) {
	if b == nil {
		return
	}
	cloned := make(map[string][]int64, len(sizes))
	for k, v := range sizes {
		if len(v) > 0 {
			cloned[k] = slices.Clone(v)
		}
	}
	b.viewMu.Lock()
	if len(cloned) == 0 {
		b.biosSizes = nil
	} else {
		b.biosSizes = cloned
	}
	b.viewMu.Unlock()
}

// SetMissingBIOS stores the core IDs whose required system BIOS is missing for
// GET /api/v1/library/hardware.
func (b *ProgramBackend) SetMissingBIOS(cores []string) {
	if b == nil {
		return
	}
	var cloned []string
	if len(cores) > 0 {
		cloned = slices.Clone(cores)
	}
	b.viewMu.Lock()
	b.missingBIOS = cloned
	b.viewMu.Unlock()
}

// RefreshCoreDescriptors reads the selection and manifest snapshot under
// the caller's storage lease. The picker and local inventory change together.
func (b *ProgramBackend) RefreshCoreDescriptors(ctx context.Context, store *packagestore.Store) error {
	if b == nil || ctx == nil || store == nil {
		return ErrProgramSession
	}
	inv, err := inspectCoreInventory(ctx, store, b.MachineEntries())
	if err != nil {
		return err
	}
	b.viewMu.Lock()
	b.coreInventory = inv
	b.viewMu.Unlock()
	return nil
}

// CoreDescriptors returns a copy of the cached core package descriptors.
func (b *ProgramBackend) CoreDescriptors() []corepackage.Descriptor {
	if b == nil {
		return nil
	}
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	return slices.Clone(b.descriptors)
}

// MachineEntries returns a copy of the backend's machine catalog entries.
func (b *ProgramBackend) MachineEntries() []ProgramEntry {
	if b == nil {
		return nil
	}
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	var out []ProgramEntry
	for _, e := range b.entries {
		if programEntryKind(e) == "machine" {
			e.Request.Sources = append([]packagestore.Source(nil), e.Request.Sources...)
			e.Request.Parts = append([]packagestore.Part(nil), e.Request.Parts...)
			out = append(out, e)
		}
	}
	return out
}

// SetDevModeHandlers wires GET/PUT /api/v1/kit/dev-mode for Tenfoot Settings.
func (b *ProgramBackend) SetDevModeHandlers(
	getFn func(context.Context) (ProgramDevModeState, error),
	setFn func(context.Context, bool, bool) (ProgramDevModeState, error),
) {
	if b == nil {
		return
	}
	b.devModeMu.Lock()
	b.getDevMode = getFn
	b.setDevMode = setFn
	b.devModeMu.Unlock()
}

func (b *ProgramBackend) handleDevMode(r *http.Request) (*http.Response, error) {
	b.devModeMu.RLock()
	getFn, setFn := b.getDevMode, b.setDevMode
	b.devModeMu.RUnlock()
	switch r.Method {
	case http.MethodGet:
		if getFn == nil {
			return programError(r, http.StatusNotFound, "UNSUPPORTED", "developer mode unavailable")
		}
		if r.URL.RawQuery != "" {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "developer mode status takes no query or body")
		}
		if r.Body != nil {
			extra, err := io.ReadAll(io.LimitReader(r.Body, 1))
			if err != nil || len(extra) != 0 {
				return programError(r, http.StatusBadRequest, "BAD_REQUEST", "developer mode status takes no query or body")
			}
		}
		st, err := getFn(r.Context())
		if err != nil {
			return programError(r, http.StatusInternalServerError, "DEV_MODE_UNREADABLE", "the saved developer mode could not be read")
		}
		return programResponse(r, http.StatusOK, st)
	case http.MethodPut:
		if setFn == nil {
			return programError(r, http.StatusNotFound, "UNSUPPORTED", "developer mode unavailable")
		}
		if r.URL.RawQuery != "" {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "developer mode takes no query")
		}
		var body []byte
		if r.Body != nil {
			var err error
			body, err = io.ReadAll(io.LimitReader(r.Body, storagepolicy.MaxDevModeBytes+1))
			if err != nil || len(body) > storagepolicy.MaxDevModeBytes {
				return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid developer mode payload")
			}
		}
		s, err := storagepolicy.ParseDevMode(body)
		if err != nil {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid developer mode payload")
		}
		st, err := setFn(r.Context(), s.Enabled, s.Hold)
		if errors.Is(err, storagepolicy.ErrDevModeOff) {
			return programError(r, http.StatusConflict, "DEV_MODE_OFF", err.Error())
		}
		if err != nil {
			return programError(r, http.StatusInternalServerError, "DEV_MODE_SAVE_FAILED", "developer mode could not be saved")
		}
		return programResponse(r, http.StatusOK, st)
	default:
		return programError(r, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (b *ProgramBackend) hasPendingLaunch() bool {
	if b == nil {
		return false
	}
	b.pendingMu.Lock()
	defer b.pendingMu.Unlock()
	return b.pendingLaunch != nil
}

func (b *ProgramBackend) hasQueuedLaunch() bool {
	if b == nil {
		return false
	}
	b.pendingMu.Lock()
	defer b.pendingMu.Unlock()
	return b.pendingLaunch != nil && !b.pendingLaunch.started
}

func NewProgramBackend(service *ProgramService, entries []ProgramEntry) (*ProgramBackend, error) {
	if service == nil || service.state == nil || len(entries) > MaxProgramEntries {
		return nil, errors.New("native program backend: ready service and bounded catalog required")
	}
	b := &ProgramBackend{
		service:         service,
		librarySettings: defaultProgramLibrarySettings(),
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !validProgramEntry(entry) || seen[entry.ID] {
			return nil, errors.New("native program backend: invalid catalog entry")
		}
		seen[entry.ID] = true
		entry.Request.Sources = append([]packagestore.Source(nil), entry.Request.Sources...)
		entry.Request.Parts = append([]packagestore.Part(nil), entry.Request.Parts...)
		b.entries = append(b.entries, entry)
	}
	p := service.state
	p.operation.Lock()
	defer p.operation.Unlock()
	if service.Status().State != ProgramReady || p.backendClaimed {
		return nil, errors.New("native program backend: lifecycle already owned or unavailable")
	}
	p.backendClaimed = true
	b.publish()
	return b, nil
}

func programResponse(r *http.Request, status int, value any) (*http.Response, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return &http.Response{Request: r, StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
}
func programError(r *http.Request, status int, code, message string) (*http.Response, error) {
	return programResponse(r, status, map[string]any{"error": map[string]any{"code": code, "message": message}})
}

func httpBusyOrLockError(r *http.Request, err error) (*http.Response, error) {
	if errors.Is(err, ErrProgramBusy) {
		return programError(r, http.StatusConflict, "BUSY", "another native operation is active")
	}
	return nil, err
}

func (b *ProgramBackend) tryLockPoll() (func(), bool) {
	b.pollMu.Lock()
	if b.pollWaiters > 0 || !b.operation.TryLock() {
		waiters := b.pollWaiters > 0
		b.pollMu.Unlock()
		if waiters {
			runtime.Gosched()
		}
		return nil, false
	}
	done := make(chan struct{})
	b.pollDone = done
	b.pollMu.Unlock()
	return func() {
		b.pollMu.Lock()
		b.pollDone = nil
		b.operation.Unlock()
		waiters := b.pollWaiters > 0
		b.pollMu.Unlock()
		close(done)
		if waiters {
			runtime.Gosched()
		}
	}, true
}

func (b *ProgramBackend) lockOperation(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	waiting := false
	defer func() {
		if waiting {
			b.pollMu.Lock()
			b.pollWaiters--
			b.pollMu.Unlock()
		}
	}()
	for {
		b.pollMu.Lock()
		if b.operation.TryLock() {
			if waiting {
				b.pollWaiters--
				waiting = false
			}
			b.pollMu.Unlock()
			return nil
		}
		done := b.pollDone
		if done == nil {
			if waiting {
				b.pollWaiters--
				waiting = false
			}
			b.pollMu.Unlock()
			return ErrProgramBusy
		}
		if !waiting {
			b.pollWaiters++
			waiting = true
		}
		b.pollMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
}
func (b *ProgramBackend) snapshot() map[string]any {
	v := b.service.Status()
	state := "failed"
	switch v.State {
	case ProgramReady:
		state = "idle"
	case ProgramLoading:
		state = "launching"
	case ProgramReturning:
		state = "stopping"
	case ProgramRunning:
		state = "active"
	}
	wire := map[string]any{"state": state, "execution": "fpga_native", "media": "stopped"}
	if v.State == ProgramRunning {
		p := b.play
		// A caller violating exclusive ownership cannot publish a foreign play.
		if p.Generation != v.Generation || p.PackageID != v.Identity.PackageID {
			wire["state"] = "failed"
			return wire
		}
		wire["id"], wire["game_id"], wire["target"], wire["target_id"], wire["flight_id"] = p.ID, p.Game, p.Target, p.TargetID, p.Flight
		wire["system"], wire["media"] = "native", "active"
		pkg := &hostclient.SessionCorePackage{CoreID: v.Identity.CoreID, PackageID: v.Identity.PackageID, Generation: v.Generation, ROMLink: b.romLink, ABI: hostclient.SessionCoreABI{ID: v.Identity.ABI, Major: v.Identity.Major, Minor: v.Identity.Minor}}
		if cps := buildCorePackageStatus(b.service, v); cps != nil {
			pkg.PadActions = cps.PadActions
			pkg.Gamepad = cps.Gamepad
			for _, iface := range cps.ActiveInterfaces {
				pkg.ActiveInterfaces = append(pkg.ActiveInterfaces, hostclient.SessionCoreInterface{
					ID:    iface.ID,
					Major: iface.Major,
					Minor: iface.Minor,
				})
			}
			if len(cps.MediaUnits) > 0 {
				pkg.MediaUnits = append([]protocol.MediaUnitStatus(nil), cps.MediaUnits...)
			}
			pkg.PersistenceMode = cps.PersistenceMode
		}
		wire["core_package"] = pkg
		if sys := b.service.MisterDirectSystem(); sys != "" {
			wire["media_system"] = sys
		}
		b.describeC64Disk(v, pkg, wire)
		b.describeStandardMedia(v, wire)
		b.describeAmigaDisk(v, pkg, wire)
	}
	if v.State == ProgramReady {
		if desc, pkgID, _, gen, ok := b.service.prShellCoreStatus(); ok {
			play := prShellPlay(v.Owner, pkgID, gen)
			wire["id"], wire["target"], wire["target_id"] = play.ID, play.Target, play.TargetID
			pkg := &hostclient.SessionCorePackage{
				CoreID:     desc.Core.ID,
				PackageID:  pkgID,
				Generation: gen,
				ABI:        hostclient.SessionCoreABI{ID: desc.ABI.ID, Major: uint16(desc.ABI.Major), Minor: uint16(desc.ABI.Minor)},
			}
			hasCapture := prshell.DescriptorHasRawCapture(desc)
			for _, it := range desc.Interfaces {
				if it.ID == "fes.video.session-display" && !hasCapture {
					continue
				}
				pkg.ActiveInterfaces = append(pkg.ActiveInterfaces, hostclient.SessionCoreInterface{
					ID:    it.ID,
					Major: uint16(it.Major),
					Minor: uint16(it.Minor),
				})
			}
			wire["state"] = "active"
			wire["system"] = desc.Core.System
			wire["media"] = "active"
			wire["core_package"] = pkg
		}
	}
	return wire
}

// Cached reads never contend with a long-running native mutation. The complete
// previous observation remains visible until the owned operation finishes.
func (b *ProgramBackend) publish() {
	wire := b.snapshot()
	b.viewMu.Lock()
	b.wire = wire
	b.viewMu.Unlock()
}

// unlockAndPublish snapshots state while b.operation is held, releases
// b.operation, and only then makes the new cached wire view visible so
// concurrent callers reacting to the published state cannot observe
// ErrProgramBusy from the completing operation.
func (b *ProgramBackend) unlockAndPublish() {
	wire := b.snapshot()
	b.viewMu.Lock()
	b.operation.Unlock()
	b.wire = wire
	b.viewMu.Unlock()
}
func (b *ProgramBackend) cached() map[string]any {
	b.viewMu.RLock()
	wire := b.wire
	b.viewMu.RUnlock()
	if wire == nil || wire["state"] == "idle" {
		if _, _, _, _, ok := b.service.prShellCoreStatus(); ok {
			return b.snapshot()
		}
	} else if wire["core_package"] != nil {
		// A direct persona switch can replace one active play with another
		// without an intervening idle observation by Tenfoot.
		if v := b.service.Status(); v.State == ProgramReady && wire["id"] != b.activePlay(v).ID {
			return b.snapshot()
		}
	}
	return wire
}

// RoundTrip accepts catalog IDs only. Paths, package identities and generations
// used for programming come from the private catalog and ProgramService.
func (b *ProgramBackend) RoundTrip(r *http.Request) (*http.Response, error) {
	if r == nil || r.URL == nil {
		return nil, errors.New("native program backend: request required")
	}
	if r.Body != nil {
		defer r.Body.Close()
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	path := r.URL.Path
	if response, handled, err := b.mediaRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.c64DiskRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.amigaDiskRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.sessionRouteRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.stagedCatalogRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.storageRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.networkSharesRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.gamesPlacesRequest(r); handled {
		return response, err
	}
	if response, handled, err := b.biosFoldersRequest(r); handled {
		return response, err
	}
	if r.Method == "GET" {
		switch path {
		case "/api/v1/session":
			return programResponse(r, 200, b.cached())
		case "/api/v1/games":
			return b.handleGamesList(r)
		case "/api/v1/games/window":
			return b.handleGamesWindow(r)
		case "/api/v1/platforms":
			b.viewMu.RLock()
			counts := map[string]int{}
			for _, e := range b.entries {
				if e.System != "" {
					counts[e.System]++
				}
			}
			b.viewMu.RUnlock()
			if len(counts) == 0 {
				return programResponse(r, 200, map[string]any{"platforms": []any{}})
			}
			ids := make([]string, 0, len(counts))
			for id := range counts {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			platforms := make([]hostclient.Platform, 0, len(ids))
			for _, id := range ids {
				platforms = append(platforms, hostclient.Platform{
					ID:         id,
					Label:      coreDisplayTitle("fes."+id, id),
					GameCount:  counts[id],
					Online:     true,
					Launchable: true,
				})
			}
			return programResponse(r, 200, map[string]any{"platforms": platforms})
		case "/api/v1/library/collections":
			return programResponse(r, 200, map[string]any{"collections": []any{}})
		case "/api/v1/library/edition-preferences":
			return programResponse(r, 200, map[string]any{"preferences": []any{}})
		case "/api/v1/library/facets":
			return programResponse(r, 200, map[string]any{"genres": []any{}, "years": []any{}})
		case "/api/v1/library/releases":
			return b.handleGameReleases(r)
		case "/api/v1/library/hardware":
			return b.handleHardware(r)
		case "/api/v1/library/settings":
			return b.handleLibrarySettings(r)
		case "/api/v1/kit/local-cores":
			return b.handleKitLocalCores(r)
		case "/api/v1/kit/dev-mode":
			return b.handleDevMode(r)
		}
		if strings.HasPrefix(path, "/api/v1/presentation/games/") {
			return b.handlePresentationGame(r)
		}
		if strings.HasPrefix(path, "/api/v1/presentation/artwork/") {
			return b.handlePresentationArtwork(r)
		}
		if strings.HasPrefix(path, "/api/v1/games/") {
			return b.handleGameByID(r)
		}
	}
	if r.Method == http.MethodPut && strings.HasPrefix(path, "/api/v1/library/hidden-games/") {
		return b.handleHiddenGame(r)
	}
	if r.Method == http.MethodPut && path == "/api/v1/kit/dev-mode" {
		return b.handleDevMode(r)
	}
	if (r.Method == http.MethodPatch || r.Method == http.MethodPut) && path == "/api/v1/library/settings" {
		return b.handleLibrarySettings(r)
	}
	if r.Method != "POST" || (path != "/api/v1/session/launch" && path != "/api/v1/session/stop" && path != "/api/v1/session/cpu-hdmi" && path != "/api/v1/session/display") {
		return programError(r, 404, "UNSUPPORTED", "native operation unavailable")
	}
	if path == "/api/v1/session/display" {
		return b.handleSessionDisplay(r)
	}
	if path == "/api/v1/session/cpu-hdmi" {
		var data []byte
		var err error
		if r.Body != nil {
			data, err = io.ReadAll(io.LimitReader(r.Body, 4097))
		}
		if err != nil {
			return nil, err
		}
		if len(data) > 4096 {
			return programError(r, 400, string(protocol.CodeBadRequest), "request too large")
		}
		var req protocol.CpuHdmiRequest
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || !req.Valid() {
			return programError(r, 400, string(protocol.CodeBadRequest), protocol.CpuHdmiRequestError().Message)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return programError(r, 400, string(protocol.CodeBadRequest), protocol.CpuHdmiRequestError().Message)
		}
		binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
		if !valid || binding.Stream {
			return programError(r, 400, string(protocol.CodeBadRequest), protocol.CpuHdmiRequestError().Message)
		}
		if req.Action != "status" {
			if err := b.lockOperation(r.Context()); err != nil {
				return httpBusyOrLockError(r, err)
			}
			defer b.operation.Unlock()
		}
		status, apiErr := b.service.CpuHdmi(r.Context(), req, binding)
		if apiErr != nil {
			code := 503
			switch apiErr.Code {
			case protocol.CodeBadRequest:
				code = 400
			case protocol.CodeBusy:
				code = 409
			}
			return programError(r, code, string(apiErr.Code), apiErr.Message)
		}
		return programResponse(r, 200, status)
	}
	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()
	var data []byte
	var err error
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, 4097))
	}
	if err != nil {
		return nil, err
	}
	if len(data) > 4096 {
		return programError(r, 400, "INVALID_REQUEST", "request too large")
	}
	var body struct {
		Game        string       `json:"game_id"`
		Expected    *programPlay `json:"expected_session"`
		Retain      bool         `json:"retain_lease"`
		ReleaseIdle bool         `json:"release_idle"`
		// Load asks the host to type a computer's load command. FesOS doesn't
		// type it yet (issue 1667), so the player does.
		Load bool `json:"load"`
	}
	// Token validation rejects duplicate keys, including nested play identity.
	if len(bytes.TrimSpace(data)) > 0 {
		if !uniqueProgramJSON(data) {
			return programError(r, 400, "INVALID_REQUEST", "invalid request object")
		}
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		if d.Decode(&body) != nil {
			return programError(r, 400, "INVALID_REQUEST", "unknown or invalid request fields")
		}
	}
	v := b.service.Status()
	if path == "/api/v1/session/launch" {
		if b.hasQueuedLaunch() {
			return programError(r, 409, "BUSY", "a deferred launch is already pending")
		}
		if b.inputFault != nil {
			return programError(r, 409, "INPUT_UNAVAILABLE", b.inputFault.Error())
		}
		if body.Expected != nil || body.Retain || body.ReleaseIdle || body.Game == "" {
			return programError(r, 400, "INVALID_REQUEST", "launch requires only a catalog ID")
		}
		if v.State != ProgramReady {
			return programError(r, 409, "NOT_READY", "native service is not ready")
		}
		var selected *ProgramEntry
		b.viewMu.RLock()
		for i := range b.entries {
			if b.entries[i].ID == body.Game {
				copyEntry := b.entries[i]
				selected = &copyEntry
				break
			}
		}
		b.viewMu.RUnlock()
		if selected == nil {
			return programError(r, 404, "UNKNOWN_GAME", "catalog ID is unavailable")
		}
		err := b.withInputPaused(r.Context(), func() error {
			session, err := b.service.launchEntry(r.Context(), v.Generation, *selected)
			if err != nil {
				return err
			}
			b.session = session
			b.romLink = nil
			if b.service.Status().Identity.ActivationReceiptSHA256 != "" {
				// Launch retained this private immutable receipt. Do not rebuild
				// running ROM metadata from the mutable catalog or filesystem.
				link := b.service.state.plan.state.selection.Linked().Receipt().ROMLink
				b.romLink = &hostclient.SessionROMLink{ROMID: link.ROMID, Role: link.Role, SourceSHA256: link.SourceSHA256, SourceSize: link.SourceSize}
			}
			b.play = programPlay{ID: fmt.Sprintf("nano-%016x-%d", v.Owner, session.Generation()), Game: selected.ID, Target: "de25-nano", TargetID: fmt.Sprintf("%016x", v.Owner), PackageID: selected.Request.PackageID, Generation: session.Generation(), Flight: r.Header.Get("X-FogCast-Flight-Id")}
			return nil
		})
		if err != nil {
			return programError(r, 409, "NATIVE_LAUNCH_FAILED", err.Error())
		}
		b.recordRecent(selected.ID)
	} else {
		if body.Game != "" {
			return programError(r, 400, "INVALID_REQUEST", "stop does not select a game")
		}
		play := b.activePlay(v)
		expected := play
		if v.State == ProgramReady && play.ID == "" {
			// A failed save can leave the ordinary play awaiting a flush.
			expected = b.play
		}
		if body.Expected != nil && (expected.ID == "" || *body.Expected != expected) {
			return programError(r, 409, "SESSION_CHANGED", "displayed play has changed")
		}
		if body.ReleaseIdle {
			if v.State != ProgramReady || play.ID != "" || body.Expected != nil {
				return programError(r, 409, "NOT_IDLE", "native service is not idle")
			}
		} else if v.State == ProgramRunning {
			err := b.withInputPaused(r.Context(), func() error {
				if _, err := b.service.Return(r.Context(), b.session); err != nil {
					return err
				}
				b.session, b.play = ProgramSession{}, programPlay{}
				return nil
			})
			if err != nil {
				code := "NATIVE_RETURN_FAILED"
				if b.service.Status().State == ProgramReady {
					code = string(protocol.CodeSaveFailed)
				}
				return programError(r, 409, code, err.Error())
			}
		} else if v.State == ProgramReady {
			if play.ID != "" {
				err := b.withInputPaused(r.Context(), func() error {
					return b.service.stopPRShellPlay(r.Context(), play)
				})
				if errors.Is(err, ErrProgramSession) {
					return programError(r, 409, "SESSION_CHANGED", "displayed play has changed")
				}
				if err != nil {
					return programError(r, 409, "NATIVE_RETURN_FAILED", err.Error())
				}
				b.session, b.play = ProgramSession{}, programPlay{}
				b.publish()
			} else {
				if err := b.service.FlushPendingPersistence(r.Context()); err != nil {
					return programError(r, 409, string(protocol.CodeSaveFailed), err.Error())
				}
				b.session, b.play = ProgramSession{}, programPlay{}
			}
		} else {
			return programError(r, 409, "NOT_READY", "native service is not ready")
		}
	}
	return programResponse(r, 200, b.snapshot())
}

// StopSession stops any active core session through the same serialized path
// used by Tenfoot so UI state and pending persistence stay consistent.
func (b *ProgramBackend) StopSession(ctx context.Context) error {
	if b == nil {
		return errors.New("backend unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("stop session: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func uniqueProgramJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var object func() bool
	object = func() bool {
		token, err := d.Token()
		if err != nil || token != json.Delim('{') {
			return false
		}
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			// Nested objects are only permitted for expected_session.
			if name == "expected_session" {
				if !object() {
					return false
				}
			} else {
				value, err := d.Token()
				if err != nil {
					return false
				}
				if _, compound := value.(json.Delim); compound {
					return false
				}
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	}
	if !object() {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func (b *ProgramBackend) handleSessionDisplay(r *http.Request) (*http.Response, error) {
	sessionIDs := r.Header.Values(protocol.HostSessionIDHeader)
	contentTypes := r.Header.Values("Content-Type")
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	if !valid || binding.Stream || len(sessionIDs) != 1 || strings.TrimSpace(sessionIDs[0]) == "" ||
		len(contentTypes) != 1 || strings.ToLower(strings.TrimSpace(strings.Split(contentTypes[0], ";")[0])) != "application/json" {
		return programError(r, 400, string(protocol.CodeBadRequest), protocol.SessionDisplayRequestError().Message)
	}
	var data []byte
	var err error
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, 129))
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > 128 {
		return programError(r, 400, string(protocol.CodeBadRequest), protocol.SessionDisplayRequestError().Message)
	}
	var req protocol.SessionDisplayRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return programError(r, 400, string(protocol.CodeBadRequest), protocol.SessionDisplayRequestError().Message)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return programError(r, 400, string(protocol.CodeBadRequest), protocol.SessionDisplayRequestError().Message)
	}
	display, ok := req.Display()
	if !ok {
		return programError(r, 400, string(protocol.CodeBadRequest), protocol.SessionDisplayRequestError().Message)
	}

	if err := b.lockOperation(r.Context()); err != nil {
		return httpBusyOrLockError(r, err)
	}
	defer b.unlockAndPublish()

	play := b.activePlay(b.service.Status())
	if sessionIDs[0] != play.ID || binding.Target != play.Target || binding.TargetID != play.TargetID {
		return programError(r, 409, string(protocol.CodeBusy), protocol.SessionDisplayIdentityError().Message)
	}
	if apiErr := b.service.SetSessionDisplay(r.Context(), display, binding); apiErr != nil {
		code := 503
		switch apiErr.Code {
		case protocol.CodeBadRequest:
			code = 400
		case protocol.CodeBusy:
			code = 409
		}
		return programError(r, code, string(apiErr.Code), apiErr.Message)
	}
	return programResponse(r, 200, b.snapshot())
}
