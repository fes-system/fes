package rooms

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// FolderScanServices lets a room inspect configured library roots, host
// folder suggestions, and asynchronous library scan progress.
type FolderScanServices interface {
	LibrarySettings(ctx context.Context) (hostclient.LibrarySettings, error)
	SaveLibraryRoots(ctx context.Context, roots []hostclient.LibraryRoot) (hostclient.LibrarySettings, error)
	LibrarySuggestions(ctx context.Context) ([]hostclient.LibraryFolderSuggestion, error)
	StartLibraryScan(ctx context.Context) (hostclient.LibraryScanStatus, error)
	LibraryScanStatus(ctx context.Context) (hostclient.LibraryScanStatus, error)
}

var errNoFolderServices = errors.New("library folder management is not available in this launcher")
var errFolderRootsWriteDenied = errors.New("saving library roots is only available in the built-in setup room")

const (
	setupFoldersRoomID = "example.setup-folders"
)

type foldersStatePayload struct {
	Settings    hostclient.LibrarySettings
	Suggestions []hostclient.LibraryFolderSuggestion
	Scan        hostclient.LibraryScanStatus
}

func (r *Instance) installFolderLibraryAPI(t *lua.LTable) {
	r.L.SetFuncs(t, map[string]lua.LGFunction{
		"folders_state": r.libraryFoldersState,
		"save_folders":  r.librarySaveFolders,
		"start_scan":    r.libraryStartScan,
		"scan_status":   r.libraryScanStatus,
	})
}

func (r *Instance) folderServices() (FolderScanServices, bool) {
	svc, ok := r.opts.Services.(FolderScanServices)
	return svc, ok && svc != nil
}

func isFolderOptionalEndpointMissing(err error) bool {
	var httpErr *hostclient.HTTPStatusError
	if !errors.As(err, &httpErr) {
		return false
	}
	switch httpErr.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	default:
		return false
	}
}

func folderScanResult(scan hostclient.LibraryScanStatus, err error) (hostclient.LibraryScanStatus, error) {
	if isFolderOptionalEndpointMissing(err) {
		return hostclient.LibraryScanStatus{}, nil
	}
	return scan, err
}

// library.folders_state(function(state, err) end) loads the host's configured
// library roots, folder suggestions, and active/recent scan status.
func (r *Instance) libraryFoldersState(L *lua.LState) int {
	cb := L.CheckFunction(1)
	svc, ok := r.folderServices()
	if !ok {
		r.deliver(asyncResult{api: "library.folders_state", cb: cb, err: errNoFolderServices})
		return 0
	}
	ctx := r.ctx
	go func() {
		settings, err := svc.LibrarySettings(ctx)
		if err != nil {
			r.deliver(asyncResult{api: "library.folders_state", cb: cb, err: err})
			return
		}
		suggestions, err := svc.LibrarySuggestions(ctx)
		if err != nil {
			if !isFolderOptionalEndpointMissing(err) {
				r.deliver(asyncResult{api: "library.folders_state", cb: cb, err: err})
				return
			}
			suggestions = nil
		}
		scan, err := svc.LibraryScanStatus(ctx)
		scan, err = folderScanResult(scan, err)
		if err != nil {
			r.deliver(asyncResult{api: "library.folders_state", cb: cb, err: err})
			return
		}
		state := foldersStatePayload{
			Settings:    settings,
			Suggestions: suggestions,
			Scan:        scan,
		}
		r.deliver(asyncResult{api: "library.folders_state", cb: cb, foldersState: &state})
	}()
	return 0
}

// library.save_folders(roots, function(result, err) end) replaces the host's
// configured library roots and returns the saved roots list.
func (r *Instance) librarySaveFolders(L *lua.LState) int {
	cb := L.CheckFunction(2)
	if !r.pack.embeddedExample || r.pack.ID != setupFoldersRoomID || r.pack.Revision != "" {
		r.deliver(asyncResult{api: "library.save_folders", cb: cb, err: errFolderRootsWriteDenied})
		return 0
	}
	rootsTable := L.CheckTable(1)
	svc, ok := r.folderServices()
	if !ok {
		r.deliver(asyncResult{api: "library.save_folders", cb: cb, err: errNoFolderServices})
		return 0
	}
	roots, err := parseLuaLibraryRoots(rootsTable)
	if err != nil {
		r.deliver(asyncResult{api: "library.save_folders", cb: cb, err: err})
		return 0
	}
	ctx := r.ctx
	go func() {
		saved, err := svc.SaveLibraryRoots(ctx, roots)
		var ptr *hostclient.LibrarySettings
		if err == nil {
			ptr = &saved
		}
		r.deliver(asyncResult{api: "library.save_folders", cb: cb, savedSettings: ptr, err: err})
	}()
	return 0
}

// library.start_scan(function(scan, err) end) starts or attaches to a library scan.
func (r *Instance) libraryStartScan(L *lua.LState) int {
	cb := L.CheckFunction(1)
	svc, ok := r.folderServices()
	if !ok {
		r.deliver(asyncResult{api: "library.start_scan", cb: cb, err: errNoFolderServices})
		return 0
	}
	ctx := r.ctx
	go func() {
		scan, err := svc.StartLibraryScan(ctx)
		scan, err = folderScanResult(scan, err)
		var ptr *hostclient.LibraryScanStatus
		if err == nil {
			ptr = &scan
		}
		r.deliver(asyncResult{api: "library.start_scan", cb: cb, scanStatus: ptr, err: err})
	}()
	return 0
}

// library.scan_status(function(scan, err) end) polls the active or latest scan.
func (r *Instance) libraryScanStatus(L *lua.LState) int {
	cb := L.CheckFunction(1)
	svc, ok := r.folderServices()
	if !ok {
		r.deliver(asyncResult{api: "library.scan_status", cb: cb, err: errNoFolderServices})
		return 0
	}
	ctx := r.ctx
	go func() {
		scan, err := svc.LibraryScanStatus(ctx)
		scan, err = folderScanResult(scan, err)
		var ptr *hostclient.LibraryScanStatus
		if err == nil {
			ptr = &scan
		}
		r.deliver(asyncResult{api: "library.scan_status", cb: cb, scanStatus: ptr, err: err})
	}()
	return 0
}

func parseLuaLibraryRoots(tbl *lua.LTable) ([]hostclient.LibraryRoot, error) {
	n := tbl.Len()
	out := make([]hostclient.LibraryRoot, 0, n)
	for i := 1; i <= n; i++ {
		entry, ok := tbl.RawGetInt(i).(*lua.LTable)
		if !ok {
			return nil, fmt.Errorf("folder entry %d must be a table", i)
		}
		system := optString(entry, "system")
		root := optString(entry, "root")
		if system == "" || root == "" {
			return nil, fmt.Errorf("folder entry %d requires system and root", i)
		}
		out = append(out, hostclient.LibraryRoot{
			ID:     optString(entry, "id"),
			System: system,
			Root:   root,
		})
	}
	return out, nil
}

func (r *Instance) libraryRootsTable(roots []hostclient.LibraryRoot) *lua.LTable {
	t := r.L.NewTable()
	for _, root := range roots {
		row := r.L.NewTable()
		row.RawSetString("id", lua.LString(root.ID))
		row.RawSetString("system", lua.LString(root.System))
		row.RawSetString("root", lua.LString(root.Root))
		t.Append(row)
	}
	return t
}

func (r *Instance) foldersStateTable(state foldersStatePayload) *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("libraries", r.libraryRootsTable(state.Settings.Libraries))

	sugs := L.NewTable()
	for _, s := range state.Suggestions {
		row := L.NewTable()
		row.RawSetString("system", lua.LString(s.System))
		row.RawSetString("label", lua.LString(s.Label))
		row.RawSetString("path", lua.LString(s.Path))
		row.RawSetString("rel_path", lua.LString(s.RelPath))
		row.RawSetString("game_count", lua.LNumber(s.GameCount))
		row.RawSetString("already_added", lua.LBool(s.AlreadyAdded))
		sugs.Append(row)
	}
	t.RawSetString("suggestions", sugs)
	t.RawSetString("scan", r.scanStatusTable(state.Scan))
	return t
}

func (r *Instance) savedFoldersTable(settings hostclient.LibrarySettings) *lua.LTable {
	t := r.L.NewTable()
	t.RawSetString("libraries", r.libraryRootsTable(settings.Libraries))
	return t
}

func (r *Instance) scanStatusTable(scan hostclient.LibraryScanStatus) *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("generation", lua.LNumber(scan.Generation))
	t.RawSetString("running", lua.LBool(scan.Running))
	t.RawSetString("started_at", lua.LString(scan.StartedAt))
	t.RawSetString("completed_at", lua.LString(scan.CompletedAt))
	t.RawSetString("error", lua.LString(scan.Error))
	t.RawSetString("library_revision", lua.LNumber(scan.LibraryRevision))
	t.RawSetString("listing", lua.LBool(scan.Listing))
	t.RawSetString("listing_files", lua.LNumber(scan.ListingFiles))

	rootsTbl := L.NewTable()
	type agg struct {
		state        string
		checked      int
		games        int
		unrecognised int
		offline      bool
		reason       string
		rootCount    int
	}
	bySysOrder := make([]string, 0, len(scan.Roots))
	bySysMap := make(map[string]*agg)

	for _, sr := range scan.Roots {
		row := L.NewTable()
		row.RawSetString("root_id", lua.LString(sr.RootID))
		row.RawSetString("system", lua.LString(sr.System))
		row.RawSetString("state", lua.LString(sr.State))
		row.RawSetString("checked", lua.LNumber(sr.Checked))
		row.RawSetString("games", lua.LNumber(sr.Games))
		row.RawSetString("added", lua.LNumber(sr.Added))
		row.RawSetString("updated", lua.LNumber(sr.Updated))
		row.RawSetString("unchanged", lua.LNumber(sr.Unchanged))
		row.RawSetString("invalid", lua.LNumber(sr.Invalid))
		row.RawSetString("missing", lua.LNumber(sr.Missing))
		row.RawSetString("unrecognised", lua.LNumber(sr.Unrecognised))
		row.RawSetString("offline", lua.LBool(sr.Offline))
		row.RawSetString("reason", lua.LString(sr.Reason))
		rootsTbl.Append(row)

		sys := strings.TrimSpace(sr.System)
		if sys == "" {
			continue
		}
		a, ok := bySysMap[sys]
		if !ok {
			a = &agg{offline: sr.Offline}
			bySysMap[sys] = a
			bySysOrder = append(bySysOrder, sys)
		}
		a.rootCount++
		a.checked += sr.Checked
		a.games += sr.Games
		a.unrecognised += sr.Unrecognised
		a.offline = a.offline || sr.Offline
		if sr.Reason != "" && a.reason == "" {
			a.reason = sr.Reason
		}
		state := sr.State
		if sr.Offline && (state == "" || state == "done") {
			state = "offline"
		}
		a.state = mergeScanRootState(a.state, state)
	}
	t.RawSetString("roots", rootsTbl)

	bySysTbl := L.NewTable()
	for _, sys := range bySysOrder {
		a := bySysMap[sys]
		row := L.NewTable()
		row.RawSetString("system", lua.LString(sys))
		row.RawSetString("state", lua.LString(a.state))
		row.RawSetString("checked", lua.LNumber(a.checked))
		row.RawSetString("games", lua.LNumber(a.games))
		row.RawSetString("unrecognised", lua.LNumber(a.unrecognised))
		row.RawSetString("offline", lua.LBool(a.offline))
		row.RawSetString("reason", lua.LString(a.reason))
		row.RawSetString("root_count", lua.LNumber(a.rootCount))
		bySysTbl.RawSetString(sys, row)
	}
	t.RawSetString("by_system", bySysTbl)
	return t
}

func mergeScanRootState(cur, next string) string {
	rank := func(s string) int {
		switch s {
		case "scanning":
			return 4
		case "waiting":
			return 3
		case "error", "offline":
			return 2
		case "done":
			return 1
		default:
			return 0
		}
	}
	if rank(next) >= rank(cur) {
		return next
	}
	return cur
}
