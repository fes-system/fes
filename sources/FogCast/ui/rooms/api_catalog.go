package rooms

import (
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/corecatalog"
	lua "github.com/yuin/gopher-lua"
)

var errNoCatalog = errors.New("catalog is not available in this launcher")

type CatalogSourceItem struct {
	ID        string
	Label     string
	Channel   string
	Official  bool
	FromCache bool
	Error     string
}

type CatalogCoreItem struct {
	SourceID string
	CoreID   string
	System   string
	FamilyID string
	// FamilyLabel names the family of models the core belongs to ("Sinclair
	// ZX81" for the TS1000 too); empty when the catalog names none.
	FamilyLabel string
	Label       string
	Description string
	CoreClass   string
	SystemGroup string
	Origin      string
	Standing    string
	Version     string
	License     string
	Homepage    string
	// Source names where the core was built from and, for a port, its
	// upstream; zero when the entry names none. Credits list its authors.
	SourceRepo         string
	SourceCommit       string
	UpstreamRepo       string
	UpstreamCommit     string
	Credits            []string
	Size               int64
	SupportsSaves      bool
	RequiresMedia      bool
	SystemMenuLabel    string
	Status             string
	StatusReason       string
	Installed          bool
	InstalledPackageID string
	UpdateAvailable    bool
	ArtifactKind       string
	// FirmwareFile says, in words, the system file a person brings when the
	// catalog has none for this core. Firmware is what the catalog serves
	// for it, installed with the core.
	FirmwareFile string
	Firmware     []CatalogFirmwareItem
	// FirmwareOnKit says the kit already holds a system file for this core
	// (from its kit software or the catalog), so the person brings none.
	FirmwareOnKit bool
}

// CatalogFirmwareItem is one firmware image or disk the catalog serves for
// a core (ADR 0014).
type CatalogFirmwareItem struct {
	ID          string
	Kind        string
	Name        string
	Version     string
	Licence     string
	LicenceName string
	// State is CatalogFirmwareHeld or CatalogFirmwareMissing after a refresh,
	// or "" when what this FES holds isn't known.
	State string
}

// States of a CatalogFirmwareItem.
const (
	CatalogFirmwareHeld    = "held"
	CatalogFirmwareMissing = "missing"
)

// CatalogStarterGameItem is one free game the catalog offers for a system.
type CatalogStarterGameItem struct {
	SourceID    string
	ID          string
	Name        string
	Version     string
	System      string
	Author      string
	Licence     string
	LicenceName string
	Size        int64
}

type CatalogPackItem struct {
	SourceID        string
	ID              string
	Title           string
	Author          string
	Version         string
	Description     string
	Size            int64
	Installed       bool
	Active          bool
	UpdateAvailable bool
}

type CatalogJobItem struct {
	ID         string
	Kind       string
	SourceID   string
	TargetID   string
	Label      string
	Phase      string
	Downloaded int64
	Total      int64
	Error      string
	PackageID  string
}

type CatalogFolderMatch struct {
	Path         string
	Label        string
	System       string
	GameCount    int
	AlreadyAdded bool
}

type CatalogSnapshot struct {
	CanRemoveCore     bool
	CanOnboardFolders bool
	// CanInstallStarterGames is true where the kit puts starter games in
	// its own games folders.
	CanInstallStarterGames bool
	Sources                []CatalogSourceItem
	Cores                  []CatalogCoreItem
	Rooms                  []CatalogPackItem
	Themes                 []CatalogPackItem
	Jobs                   []CatalogJobItem
	StarterGames           []CatalogStarterGameItem
}

type CatalogService interface {
	Snapshot(ctx context.Context, refresh bool) (CatalogSnapshot, error)
	// InstallCore installs a core the player picked, which the launcher then
	// lists even when it is held back.
	InstallCore(ctx context.Context, sourceID, coreID string) (CatalogJobItem, error)
	// UpdateCore updates an installed core and leaves whether it is listed.
	UpdateCore(ctx context.Context, sourceID, coreID string) (CatalogJobItem, error)
	RemoveCore(ctx context.Context, coreID string) error
	InstallRoom(ctx context.Context, sourceID, roomID string) (CatalogJobItem, error)
	InstallTheme(ctx context.Context, sourceID, themeID string) (CatalogJobItem, error)
	ApplyTheme(ctx context.Context, themeID string) error
	CancelJob(ctx context.Context, jobID string) bool
}

// CatalogStarterGames is an optional extension of CatalogService for kits
// that install starter games.
type CatalogStarterGames interface {
	InstallStarterGame(ctx context.Context, sourceID, gameID string) (CatalogJobItem, error)
}

// CatalogFolderOnboarding is an optional extension of CatalogService for
// discovering and registering local game folders after core installation.
type CatalogFolderOnboarding interface {
	DetectCoreFolders(ctx context.Context, sourceID, coreID string) ([]CatalogFolderMatch, error)
	AddCoreFolder(ctx context.Context, system, path string) error
}

func (r *Instance) installCatalog() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"snapshot":             r.catalogSnapshot,
		"install_core":         r.catalogInstallCore,
		"remove_core":          r.catalogRemoveCore,
		"install_room":         r.catalogInstallRoom,
		"install_theme":        r.catalogInstallTheme,
		"apply_theme":          r.catalogApplyTheme,
		"cancel":               r.catalogCancel,
		"detect_folders":       r.catalogDetectFolders,
		"add_folder":           r.catalogAddFolder,
		"install_starter_game": r.catalogInstallStarterGame,
	})
	return t
}

func (r *Instance) catalogSnapshot(L *lua.LState) int {
	refresh := false
	var cb *lua.LFunction
	if L.GetTop() >= 2 {
		refresh = L.ToBool(1)
		cb = L.CheckFunction(2)
	} else {
		cb = L.CheckFunction(1)
	}
	svc := r.opts.Catalog
	if svc == nil {
		r.deliver(asyncResult{api: "catalog.snapshot", cb: cb, err: errNoCatalog})
		return 0
	}
	go func() {
		snap, err := svc.Snapshot(r.ctx, refresh)
		var ptr *CatalogSnapshot
		if err == nil {
			ptr = &snap
		}
		r.deliver(asyncResult{api: "catalog.snapshot", cb: cb, catalogSnap: ptr, err: err})
	}()
	return 0
}

func (r *Instance) catalogInstallCore(L *lua.LState) int {
	sourceID := L.CheckString(1)
	coreID := L.CheckString(2)
	cb := L.CheckFunction(3)
	return r.runCatalogJobAsync("catalog.install_core", cb, func(svc CatalogService) (CatalogJobItem, error) {
		return svc.InstallCore(r.ctx, sourceID, coreID)
	})
}

func (r *Instance) catalogInstallRoom(L *lua.LState) int {
	sourceID := L.CheckString(1)
	roomID := L.CheckString(2)
	cb := L.CheckFunction(3)
	return r.runCatalogJobAsync("catalog.install_room", cb, func(svc CatalogService) (CatalogJobItem, error) {
		return svc.InstallRoom(r.ctx, sourceID, roomID)
	})
}

func (r *Instance) catalogInstallTheme(L *lua.LState) int {
	sourceID := L.CheckString(1)
	themeID := L.CheckString(2)
	cb := L.CheckFunction(3)
	return r.runCatalogJobAsync("catalog.install_theme", cb, func(svc CatalogService) (CatalogJobItem, error) {
		return svc.InstallTheme(r.ctx, sourceID, themeID)
	})
}

func (r *Instance) catalogInstallStarterGame(L *lua.LState) int {
	sourceID := L.CheckString(1)
	gameID := L.CheckString(2)
	cb := L.CheckFunction(3)
	return r.runCatalogJobAsync("catalog.install_starter_game", cb, func(svc CatalogService) (CatalogJobItem, error) {
		starter, ok := svc.(CatalogStarterGames)
		if !ok {
			return CatalogJobItem{}, errors.New("starter games are not available")
		}
		return starter.InstallStarterGame(r.ctx, sourceID, gameID)
	})
}

func (r *Instance) catalogRemoveCore(L *lua.LState) int {
	coreID := L.CheckString(1)
	cb := L.CheckFunction(2)
	svc := r.opts.Catalog
	if svc == nil {
		r.deliver(asyncResult{api: "catalog.remove_core", cb: cb, err: errNoCatalog})
		return 0
	}
	go func() {
		err := svc.RemoveCore(r.ctx, coreID)
		r.deliver(asyncResult{api: "catalog.remove_core", cb: cb, catalogAck: err == nil, err: err})
	}()
	return 0
}

func (r *Instance) catalogApplyTheme(L *lua.LState) int {
	themeID := L.CheckString(1)
	cb := L.CheckFunction(2)
	svc := r.opts.Catalog
	if svc == nil {
		r.deliver(asyncResult{api: "catalog.apply_theme", cb: cb, err: errNoCatalog})
		return 0
	}
	go func() {
		err := svc.ApplyTheme(r.ctx, themeID)
		r.deliver(asyncResult{api: "catalog.apply_theme", cb: cb, catalogAck: err == nil, err: err})
	}()
	return 0
}

func (r *Instance) catalogCancel(L *lua.LState) int {
	jobID := L.CheckString(1)
	if r.opts.Catalog == nil {
		L.Push(lua.LFalse)
		return 1
	}
	L.Push(lua.LBool(r.opts.Catalog.CancelJob(r.ctx, jobID)))
	return 1
}

func (r *Instance) catalogDetectFolders(L *lua.LState) int {
	var sourceID, coreID string
	var cb *lua.LFunction
	if L.GetTop() >= 3 {
		sourceID = L.CheckString(1)
		coreID = L.CheckString(2)
		cb = L.CheckFunction(3)
	} else {
		coreID = L.CheckString(1)
		cb = L.CheckFunction(2)
	}
	svc := r.opts.Catalog
	if svc == nil {
		r.deliver(asyncResult{api: "catalog.detect_folders", cb: cb, err: errNoCatalog})
		return 0
	}
	onboarding, ok := svc.(CatalogFolderOnboarding)
	if !ok {
		empty := []CatalogFolderMatch{}
		r.deliver(asyncResult{api: "catalog.detect_folders", cb: cb, catalogFolders: &empty})
		return 0
	}
	go func() {
		folders, err := onboarding.DetectCoreFolders(r.ctx, sourceID, coreID)
		var ptr *[]CatalogFolderMatch
		if err == nil {
			if folders == nil {
				folders = []CatalogFolderMatch{}
			}
			ptr = &folders
		}
		r.deliver(asyncResult{api: "catalog.detect_folders", cb: cb, catalogFolders: ptr, err: err})
	}()
	return 0
}

func (r *Instance) catalogAddFolder(L *lua.LState) int {
	system := L.CheckString(1)
	path := L.CheckString(2)
	cb := L.CheckFunction(3)
	svc := r.opts.Catalog
	if svc == nil {
		r.deliver(asyncResult{api: "catalog.add_folder", cb: cb, err: errNoCatalog})
		return 0
	}
	onboarding, ok := svc.(CatalogFolderOnboarding)
	if !ok {
		r.deliver(asyncResult{api: "catalog.add_folder", cb: cb, err: errors.New("folder onboarding is not available")})
		return 0
	}
	go func() {
		err := onboarding.AddCoreFolder(r.ctx, system, path)
		r.deliver(asyncResult{api: "catalog.add_folder", cb: cb, catalogAck: err == nil, err: err})
	}()
	return 0
}

func (r *Instance) runCatalogJobAsync(api string, cb *lua.LFunction, fn func(CatalogService) (CatalogJobItem, error)) int {
	svc := r.opts.Catalog
	if svc == nil {
		r.deliver(asyncResult{api: api, cb: cb, err: errNoCatalog})
		return 0
	}
	go func() {
		job, err := fn(svc)
		var ptr *CatalogJobItem
		if err == nil {
			ptr = &job
		}
		r.deliver(asyncResult{api: api, cb: cb, catalogJob: ptr, err: err})
	}()
	return 0
}

func (r *Instance) catalogSnapshotTable(snap CatalogSnapshot) *lua.LTable {
	L := r.L
	t := L.NewTable()
	t.RawSetString("can_remove_core", lua.LBool(snap.CanRemoveCore))
	t.RawSetString("can_onboard_folders", lua.LBool(snap.CanOnboardFolders))
	t.RawSetString("can_install_starter_games", lua.LBool(snap.CanInstallStarterGames))

	sources := L.NewTable()
	for _, s := range snap.Sources {
		row := L.NewTable()
		row.RawSetString("id", lua.LString(s.ID))
		row.RawSetString("label", lua.LString(s.Label))
		row.RawSetString("channel", lua.LString(s.Channel))
		row.RawSetString("official", lua.LBool(s.Official))
		row.RawSetString("from_cache", lua.LBool(s.FromCache))
		row.RawSetString("error", lua.LString(s.Error))
		sources.Append(row)
	}
	t.RawSetString("sources", sources)

	cores := L.NewTable()
	for _, c := range snap.Cores {
		row := L.NewTable()
		row.RawSetString("source_id", lua.LString(c.SourceID))
		row.RawSetString("core_id", lua.LString(c.CoreID))
		row.RawSetString("system", lua.LString(c.System))
		row.RawSetString("family_id", lua.LString(c.FamilyID))
		if c.FamilyLabel != "" {
			row.RawSetString("family_label", lua.LString(c.FamilyLabel))
		}
		row.RawSetString("label", lua.LString(c.Label))
		row.RawSetString("description", lua.LString(c.Description))
		row.RawSetString("core_class", lua.LString(c.CoreClass))
		row.RawSetString("system_group", lua.LString(c.SystemGroup))
		row.RawSetString("origin", lua.LString(c.Origin))
		row.RawSetString("origin_name", lua.LString(corecatalog.OriginName(corecatalog.CoreOrigin(c.Origin), c.UpstreamRepo, c.SourceRepo)))
		row.RawSetString("standing", lua.LString(c.Standing))
		row.RawSetString("version", lua.LString(c.Version))
		row.RawSetString("license", lua.LString(c.License))
		row.RawSetString("homepage", lua.LString(c.Homepage))
		row.RawSetString("source_repo", lua.LString(c.SourceRepo))
		row.RawSetString("source_commit", lua.LString(c.SourceCommit))
		row.RawSetString("upstream_repo", lua.LString(c.UpstreamRepo))
		row.RawSetString("upstream_commit", lua.LString(c.UpstreamCommit))
		credits := L.NewTable()
		for _, credit := range c.Credits {
			credits.Append(lua.LString(credit))
		}
		row.RawSetString("credits", credits)
		row.RawSetString("size", lua.LNumber(c.Size))
		row.RawSetString("supports_saves", lua.LBool(c.SupportsSaves))
		row.RawSetString("requires_media", lua.LBool(c.RequiresMedia))
		row.RawSetString("system_menu_label", lua.LString(c.SystemMenuLabel))
		row.RawSetString("status", lua.LString(c.Status))
		row.RawSetString("status_reason", lua.LString(c.StatusReason))
		row.RawSetString("installed", lua.LBool(c.Installed))
		row.RawSetString("installed_package_id", lua.LString(c.InstalledPackageID))
		row.RawSetString("update_available", lua.LBool(c.UpdateAvailable))
		row.RawSetString("artifact_kind", lua.LString(c.ArtifactKind))
		row.RawSetString("firmware_file", lua.LString(c.FirmwareFile))
		row.RawSetString("firmware_on_kit", lua.LBool(c.FirmwareOnKit))
		firmware := L.NewTable()
		for _, fw := range c.Firmware {
			item := L.NewTable()
			item.RawSetString("id", lua.LString(fw.ID))
			item.RawSetString("kind", lua.LString(fw.Kind))
			item.RawSetString("name", lua.LString(fw.Name))
			item.RawSetString("version", lua.LString(fw.Version))
			item.RawSetString("licence", lua.LString(fw.Licence))
			item.RawSetString("licence_name", lua.LString(fw.LicenceName))
			item.RawSetString("state", lua.LString(fw.State))
			firmware.Append(item)
		}
		row.RawSetString("firmware", firmware)
		cores.Append(row)
	}
	t.RawSetString("cores", cores)

	t.RawSetString("rooms", r.catalogPacksTable(snap.Rooms))
	t.RawSetString("themes", r.catalogPacksTable(snap.Themes))

	jobs := L.NewTable()
	for _, j := range snap.Jobs {
		jobs.Append(r.catalogJobTable(j))
	}
	t.RawSetString("jobs", jobs)

	starter := L.NewTable()
	for _, g := range snap.StarterGames {
		row := L.NewTable()
		row.RawSetString("source_id", lua.LString(g.SourceID))
		row.RawSetString("id", lua.LString(g.ID))
		row.RawSetString("name", lua.LString(g.Name))
		row.RawSetString("version", lua.LString(g.Version))
		row.RawSetString("system", lua.LString(g.System))
		row.RawSetString("author", lua.LString(g.Author))
		row.RawSetString("licence", lua.LString(g.Licence))
		row.RawSetString("licence_name", lua.LString(g.LicenceName))
		row.RawSetString("size", lua.LNumber(g.Size))
		starter.Append(row)
	}
	t.RawSetString("starter_games", starter)
	return t
}

func (r *Instance) catalogPacksTable(items []CatalogPackItem) *lua.LTable {
	L := r.L
	t := L.NewTable()
	for _, p := range items {
		row := L.NewTable()
		row.RawSetString("source_id", lua.LString(p.SourceID))
		row.RawSetString("id", lua.LString(p.ID))
		row.RawSetString("title", lua.LString(p.Title))
		row.RawSetString("author", lua.LString(p.Author))
		row.RawSetString("version", lua.LString(p.Version))
		row.RawSetString("description", lua.LString(p.Description))
		row.RawSetString("size", lua.LNumber(p.Size))
		row.RawSetString("installed", lua.LBool(p.Installed))
		row.RawSetString("active", lua.LBool(p.Active))
		row.RawSetString("update_available", lua.LBool(p.UpdateAvailable))
		t.Append(row)
	}
	return t
}

func (r *Instance) catalogJobTable(j CatalogJobItem) *lua.LTable {
	L := r.L
	row := L.NewTable()
	row.RawSetString("id", lua.LString(j.ID))
	row.RawSetString("kind", lua.LString(j.Kind))
	row.RawSetString("source_id", lua.LString(j.SourceID))
	row.RawSetString("target_id", lua.LString(j.TargetID))
	row.RawSetString("label", lua.LString(j.Label))
	row.RawSetString("phase", lua.LString(j.Phase))
	row.RawSetString("downloaded", lua.LNumber(j.Downloaded))
	row.RawSetString("total", lua.LNumber(j.Total))
	row.RawSetString("error", lua.LString(j.Error))
	row.RawSetString("package_id", lua.LString(j.PackageID))
	return row
}

func (r *Instance) catalogFoldersTable(items []CatalogFolderMatch) *lua.LTable {
	L := r.L
	t := L.NewTable()
	for _, f := range items {
		row := L.NewTable()
		row.RawSetString("path", lua.LString(f.Path))
		row.RawSetString("label", lua.LString(f.Label))
		row.RawSetString("system", lua.LString(f.System))
		row.RawSetString("game_count", lua.LNumber(f.GameCount))
		row.RawSetString("already_added", lua.LBool(f.AlreadyAdded))
		t.Append(row)
	}
	return t
}
