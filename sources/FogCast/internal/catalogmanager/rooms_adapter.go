package catalogmanager

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// RoomsAdapter bridges Manager and kit state to the rooms.CatalogService interface.
type RoomsAdapter struct {
	Manager          *Manager
	Capabilities     func(context.Context) (corecatalog.RuntimeCapabilities, error)
	InstalledCores   func(context.Context) (map[string]string, error)
	RemoveCoreByID   func(context.Context, string) error
	ActiveThemeName  func() string
	ApplyThemeByName func(string) error
	ActiveRoomID     func() string
	DetectFolders    func(ctx context.Context, system string, suggested []string, extensions []string) ([]rooms.CatalogFolderMatch, error)
	AddFolder        func(ctx context.Context, system, path string) error
}

var (
	_ rooms.CatalogService          = (*RoomsAdapter)(nil)
	_ rooms.CatalogFolderOnboarding = (*RoomsAdapter)(nil)
	_ rooms.CatalogStarterGames     = (*RoomsAdapter)(nil)
)

const SupportedUIAPI = 1

// RecordInstalledCores refreshes the catalog sources and records the entry
// of each core in installed (core id to package id) that they name, for the
// target platform (empty when unknown); see Manager.RecordInstalledCores.
func (a *RoomsAdapter) RecordInstalledCores(ctx context.Context, installed map[string]string, platform string) {
	if a == nil || a.Manager == nil || len(installed) == 0 {
		return
	}
	a.Manager.RefreshSources(ctx)
	_ = a.Manager.RecordInstalledCores(ctx, installed, platform)
}

func (a *RoomsAdapter) Snapshot(ctx context.Context, refresh bool) (rooms.CatalogSnapshot, error) {
	if a == nil || a.Manager == nil {
		return rooms.CatalogSnapshot{}, errors.New("catalog manager unavailable")
	}
	if !refresh {
		for _, st := range a.Manager.Sources() {
			if st.Source.Enabled && st.Index == nil && st.Error == "" {
				refresh = true
				break
			}
		}
	}
	if refresh {
		a.Manager.RefreshSources(ctx)
	}
	var caps corecatalog.RuntimeCapabilities
	capabilitiesAvailable := true
	if a.Capabilities != nil {
		c, err := a.Capabilities(ctx)
		if err != nil {
			capabilitiesAvailable = false
		} else {
			caps = c
		}
	}
	installedCores := map[string]string{}
	if a.InstalledCores != nil {
		if m, err := a.InstalledCores(ctx); err == nil && m != nil {
			installedCores = m
		}
	}
	if refresh && capabilitiesAvailable {
		_ = a.Manager.RecordInstalledCores(ctx, installedCores, caps.Platform)
	}
	// What the kit holds is asked of its host only on a refresh, after the
	// firmware it lacked was installed above; nil means not known.
	var heldFirmware map[string]string
	var firmwareCores map[string]bool
	if refresh && a.Manager.firmware != nil {
		if have, err := a.Manager.firmware.CatalogFirmware(ctx); err == nil {
			heldFirmware = have
		}
		if cores, err := a.Manager.firmware.FirmwareCores(ctx); err == nil {
			firmwareCores = cores
		}
	}
	installedRooms := map[string]rooms.Pack{}
	if a.Manager.roomsDir != "" {
		if packs, err := rooms.LoadDir(a.Manager.roomsDir); err == nil {
			for _, p := range packs {
				if p.Valid() {
					installedRooms[p.ID] = p
				}
			}
		}
	}
	roomDigests := loadInstalledRoomDigests(a.Manager.roomsDir)
	installedThemes := map[string]string{}
	if a.Manager.themesDir != "" {
		if ths, err := theme.ListInstalled(a.Manager.themesDir); err == nil {
			for _, th := range ths {
				installedThemes[th.ID] = th.SHA256
			}
		}
	}
	activeTheme := ""
	if a.ActiveThemeName != nil {
		activeTheme = a.ActiveThemeName()
	}
	activeRoom := ""
	if a.ActiveRoomID != nil {
		activeRoom = a.ActiveRoomID()
	}

	states := a.Manager.Sources()
	snap := rooms.CatalogSnapshot{
		CanRemoveCore:          a.RemoveCoreByID != nil,
		CanOnboardFolders:      a.DetectFolders != nil && a.AddFolder != nil,
		CanInstallStarterGames: a.Manager.starter != nil,
		Sources:                make([]rooms.CatalogSourceItem, 0, len(states)),
		Cores:                  make([]rooms.CatalogCoreItem, 0),
		Rooms:                  make([]rooms.CatalogPackItem, 0),
		Themes:                 make([]rooms.CatalogPackItem, 0),
	}

	compat := make([][]corecatalog.CoreCompatibility, len(states))
	listed := map[string][]listedPackage{}
	if capabilitiesAvailable {
		for i, st := range states {
			if st.Index == nil {
				continue
			}
			compat[i] = corecatalog.FilterCoresForRuntime(*st.Index, caps, false)
			for _, cc := range compat[i] {
				listed[cc.Core.CoreID] = append(listed[cc.Core.CoreID], listedPackage{st.Source.ID, cc.Core.Artifact.PackageID})
			}
		}
	}
	for i, st := range states {
		snap.Sources = append(snap.Sources, rooms.CatalogSourceItem{
			ID:        st.Source.ID,
			Label:     st.Source.Label,
			Channel:   st.Source.Channel,
			Official:  st.Source.Official,
			FromCache: st.FromCache,
			Error:     st.Error,
		})
		if st.Index == nil {
			continue
		}
		for _, cc := range compat[i] {
			c := cc.Core
			origin, standing := "", ""
			if st.Source.Official || st.Source.ID == corecatalog.ExperimentalSourceID {
				origin = string(c.Origin)
				standing = string(c.Standing)
			}
			pkgID, installed := installedCores[c.CoreID]
			updates := false
			if installed {
				var followed string
				followed, updates = a.Manager.followedSource(c.CoreID, pkgID, listed[c.CoreID])
				if followed != st.Source.ID {
					installed, pkgID = false, ""
				}
			}
			updateAvail := false
			if installed && updates && c.Artifact.Kind == corecatalog.ArtifactFCore && c.Artifact.PackageID != "" && pkgID != c.Artifact.PackageID {
				updateAvail = true
			}
			size := c.Artifact.Size
			if c.Artifact.Kind == corecatalog.ArtifactMiSTerRBFRecipe {
				size = c.Artifact.RBFSize
			}
			var source corecatalog.SourceV2
			if c.Source != nil {
				source = *c.Source
			}
			snap.Cores = append(snap.Cores, rooms.CatalogCoreItem{
				SourceID:           st.Source.ID,
				CoreID:             c.CoreID,
				System:             c.System,
				FamilyID:           c.FamilyID,
				FamilyLabel:        familyLabel(c),
				Label:              c.Label,
				Description:        c.Description,
				CoreClass:          string(c.CoreClass),
				SystemGroup:        c.SystemGroup,
				Origin:             origin,
				Standing:           standing,
				Version:            c.Version,
				License:            c.License,
				Homepage:           c.Homepage,
				SourceRepo:         source.Repo,
				SourceCommit:       source.Commit,
				UpstreamRepo:       source.UpstreamRepo,
				UpstreamCommit:     source.UpstreamCommit,
				Credits:            c.Credits,
				Size:               size,
				SupportsSaves:      c.MediaProfile.SupportsSaves,
				RequiresMedia:      c.MediaProfile.RequiresMedia,
				SystemMenuLabel:    c.MediaProfile.SystemMenuLabel,
				Status:             string(cc.Status),
				StatusReason:       cc.Reason,
				Installed:          installed,
				InstalledPackageID: pkgID,
				UpdateAvailable:    updateAvail,
				ArtifactKind:       string(c.Artifact.Kind),
				FirmwareFile:       c.MediaProfile.FirmwareFile,
				Firmware:           firmwareItems(*st.Index, c.CoreID, heldFirmware),
				FirmwareOnKit:      firmwareCores[c.CoreID],
			})
		}
		if a.Manager.starter != nil {
			for _, g := range st.Index.StarterGames {
				snap.StarterGames = append(snap.StarterGames, rooms.CatalogStarterGameItem{
					SourceID: st.Source.ID, ID: g.ID, Name: g.Name, Version: g.Version, System: g.System,
					Author: g.Author, Licence: g.Licence, LicenceName: g.LicenceName, Size: g.Size,
				})
			}
		}
		for _, rm := range st.Index.Rooms {
			if rm.MinUIAPI > SupportedUIAPI {
				continue
			}
			pack, installed := installedRooms[rm.ID]
			updateAvail := false
			// RoomV2.Version is published independently of room.toml's integer Manifest.Version
			// and IndexV2 does not carry unpacked revision hashes, so only compare when we have
			// a recorded archive SHA-256 for the installed revision.
			if installed && rm.SHA256 != "" && pack.Revision != "" {
				if installedSHA := roomDigests[rm.ID][pack.Revision]; installedSHA != "" {
					updateAvail = !strings.EqualFold(installedSHA, rm.SHA256)
				}
			}
			snap.Rooms = append(snap.Rooms, rooms.CatalogPackItem{
				SourceID:        st.Source.ID,
				ID:              rm.ID,
				Title:           rm.Title,
				Author:          rm.Author,
				Version:         rm.Version,
				Description:     rm.Description,
				Size:            rm.Size,
				Installed:       installed,
				Active:          activeRoom != "" && activeRoom == rm.ID,
				UpdateAvailable: updateAvail,
			})
		}
		for _, th := range st.Index.Themes {
			if th.MinUIAPI > SupportedUIAPI {
				continue
			}
			installedDigest, installed := installedThemes[th.ID]
			snap.Themes = append(snap.Themes, rooms.CatalogPackItem{
				SourceID:        st.Source.ID,
				ID:              th.ID,
				Title:           th.Title,
				Author:          th.Author,
				Version:         th.Version,
				Description:     th.Description,
				Size:            th.Size,
				Installed:       installed,
				Active:          activeTheme != "" && activeTheme == th.ID,
				UpdateAvailable: installed && !strings.EqualFold(installedDigest, th.SHA256),
			})
		}
	}

	jobs := a.Manager.Jobs()
	snap.Jobs = make([]rooms.CatalogJobItem, 0, len(jobs))
	for _, j := range jobs {
		snap.Jobs = append(snap.Jobs, jobToRoomItem(j))
	}
	return snap, nil
}

// installCapabilityWaits spaces the capability reads an install retries.
// Just after the launcher or host starts, the target answers 503 for some
// seconds (seen on a DE25 kit during first-run setup, where every pick
// failed once and Try again then worked).
var installCapabilityWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// installCapabilities reads the target's capabilities for an install,
// reading again after each wait in installCapabilityWaits while it fails.
func (a *RoomsAdapter) installCapabilities(ctx context.Context) (corecatalog.RuntimeCapabilities, error) {
	caps, err := a.Capabilities(ctx)
	for _, wait := range installCapabilityWaits {
		if err == nil {
			break
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return caps, err
		case <-timer.C:
		}
		caps, err = a.Capabilities(ctx)
	}
	return caps, err
}

func (a *RoomsAdapter) InstallCore(ctx context.Context, sourceID, coreID string) (rooms.CatalogJobItem, error) {
	return a.enqueueCore(ctx, sourceID, coreID, true)
}

func (a *RoomsAdapter) UpdateCore(ctx context.Context, sourceID, coreID string) (rooms.CatalogJobItem, error) {
	return a.enqueueCore(ctx, sourceID, coreID, false)
}

func (a *RoomsAdapter) enqueueCore(ctx context.Context, sourceID, coreID string, chosen bool) (rooms.CatalogJobItem, error) {
	if a == nil || a.Manager == nil {
		return rooms.CatalogJobItem{}, errors.New("catalog manager unavailable")
	}
	idx, ok := a.Manager.IndexFor(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	if a.Capabilities != nil {
		caps, err := a.installCapabilities(ctx)
		if err != nil {
			return rooms.CatalogJobItem{}, fmt.Errorf("read target capabilities: %w", err)
		}
		for _, cc := range corecatalog.FilterCoresForRuntime(idx, caps, false) {
			if cc.Core.CoreID != coreID {
				continue
			}
			if cc.Status != corecatalog.CompatReady {
				return rooms.CatalogJobItem{}, fmt.Errorf("core %q is not ready for platform %q (%s): %s", coreID, caps.Platform, cc.Status, cc.Reason)
			}
			j, err := a.Manager.EnqueueCore(sourceID, cc.Core, chosen)
			if err != nil {
				return rooms.CatalogJobItem{}, err
			}
			return jobToRoomItem(j), nil
		}
		return rooms.CatalogJobItem{}, fmt.Errorf("core %q is not available for platform %q in %q", coreID, caps.Platform, sourceID)
	}
	var matches []corecatalog.CoreV2
	for _, c := range idx.Cores {
		if c.CoreID == coreID {
			matches = append(matches, c)
		}
	}
	if len(matches) == 0 {
		return rooms.CatalogJobItem{}, fmt.Errorf("core %q not found in %q", coreID, sourceID)
	}
	if len(matches) > 1 {
		return rooms.CatalogJobItem{}, fmt.Errorf("target capabilities are required to select platform for core %q in %q", coreID, sourceID)
	}
	j, err := a.Manager.EnqueueCore(sourceID, matches[0], chosen)
	if err != nil {
		return rooms.CatalogJobItem{}, err
	}
	return jobToRoomItem(j), nil
}

// firmwareItems is idx's firmware for coreID. held maps what the kit holds to
// its version, or is nil when that isn't known.
func firmwareItems(idx corecatalog.IndexV2, coreID string, held map[string]string) []rooms.CatalogFirmwareItem {
	var out []rooms.CatalogFirmwareItem
	for _, fw := range coreFirmware(idx, coreID) {
		state := ""
		if held != nil {
			state = rooms.CatalogFirmwareMissing
			if _, ok := held[fw.ID]; ok {
				state = rooms.CatalogFirmwareHeld
			}
		}
		out = append(out, rooms.CatalogFirmwareItem{State: state, ID: fw.ID, Kind: fw.Kind, Name: fw.Name, Version: fw.Version, Licence: fw.Licence, LicenceName: fw.LicenceName})
	}
	return out
}

// InstallStarterGame queues one of sourceID's starter games.
func (a *RoomsAdapter) InstallStarterGame(_ context.Context, sourceID, gameID string) (rooms.CatalogJobItem, error) {
	if a == nil || a.Manager == nil {
		return rooms.CatalogJobItem{}, errors.New("catalog manager unavailable")
	}
	idx, ok := a.Manager.IndexFor(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	for _, g := range idx.StarterGames {
		if g.ID == gameID {
			j, err := a.Manager.EnqueueStarterGame(sourceID, g)
			if err != nil {
				return rooms.CatalogJobItem{}, err
			}
			return jobToRoomItem(j), nil
		}
	}
	return rooms.CatalogJobItem{}, fmt.Errorf("starter game %q not found in %q", gameID, sourceID)
}

func (a *RoomsAdapter) RemoveCore(ctx context.Context, coreID string) error {
	if a == nil || a.RemoveCoreByID == nil {
		return errors.New("core removal is not available")
	}
	return a.RemoveCoreByID(ctx, coreID)
}

func (a *RoomsAdapter) InstallRoom(_ context.Context, sourceID, roomID string) (rooms.CatalogJobItem, error) {
	if a == nil || a.Manager == nil {
		return rooms.CatalogJobItem{}, errors.New("catalog manager unavailable")
	}
	idx, ok := a.Manager.IndexFor(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	for _, rm := range idx.Rooms {
		if rm.ID == roomID {
			if rm.MinUIAPI > SupportedUIAPI {
				return rooms.CatalogJobItem{}, fmt.Errorf("room %q requires UI API %d; supported API is %d", roomID, rm.MinUIAPI, SupportedUIAPI)
			}
			j, err := a.Manager.EnqueueRoom(sourceID, rm)
			if err != nil {
				return rooms.CatalogJobItem{}, err
			}
			return jobToRoomItem(j), nil
		}
	}
	return rooms.CatalogJobItem{}, fmt.Errorf("room %q not found in %q", roomID, sourceID)
}

func (a *RoomsAdapter) InstallTheme(_ context.Context, sourceID, themeID string) (rooms.CatalogJobItem, error) {
	if a == nil || a.Manager == nil {
		return rooms.CatalogJobItem{}, errors.New("catalog manager unavailable")
	}
	idx, ok := a.Manager.IndexFor(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	for _, th := range idx.Themes {
		if th.ID == themeID {
			if th.MinUIAPI > SupportedUIAPI {
				return rooms.CatalogJobItem{}, fmt.Errorf("theme %q requires UI API %d; supported API is %d", themeID, th.MinUIAPI, SupportedUIAPI)
			}
			j, err := a.Manager.EnqueueTheme(sourceID, th)
			if err != nil {
				return rooms.CatalogJobItem{}, err
			}
			return jobToRoomItem(j), nil
		}
	}
	return rooms.CatalogJobItem{}, fmt.Errorf("theme %q not found in %q", themeID, sourceID)
}

func (a *RoomsAdapter) ApplyTheme(_ context.Context, themeID string) error {
	if a == nil || a.ApplyThemeByName == nil {
		return errors.New("theme switching is not available")
	}
	return a.ApplyThemeByName(themeID)
}

func (a *RoomsAdapter) CancelJob(_ context.Context, jobID string) bool {
	if a == nil || a.Manager == nil {
		return false
	}
	return a.Manager.Cancel(jobID)
}

func (a *RoomsAdapter) DetectCoreFolders(ctx context.Context, sourceID, coreID string) ([]rooms.CatalogFolderMatch, error) {
	if a == nil || a.Manager == nil || a.DetectFolders == nil {
		return nil, nil
	}
	sourceID = strings.TrimSpace(sourceID)
	coreID = strings.TrimSpace(coreID)
	if coreID == "" {
		return nil, nil
	}
	var caps corecatalog.RuntimeCapabilities
	haveCaps := false
	if a.Capabilities != nil {
		if c, err := a.Capabilities(ctx); err == nil {
			caps = c
			haveCaps = true
		}
	}
	system, suggested, extensions := a.lookupCoreMediaHints(sourceID, coreID, caps, haveCaps)
	if system == "" {
		return nil, nil
	}
	return a.DetectFolders(ctx, system, suggested, extensions)
}

func (a *RoomsAdapter) AddCoreFolder(ctx context.Context, system, path string) error {
	if a == nil || a.Manager == nil || a.DetectFolders == nil || a.AddFolder == nil {
		return errors.New("folder onboarding is not available")
	}
	system = strings.TrimSpace(system)
	path = strings.TrimSpace(path)
	if system == "" || path == "" {
		return errors.New("system and path are required")
	}
	row, ok := systems.Lookup(protocol.System(system))
	if !ok || row.Capability != systems.CapabilityCatalog {
		return fmt.Errorf("unsupported catalog system %q", system)
	}
	if strings.ContainsRune(path, '\x00') || hasFolderPathTraversal(path) {
		return errors.New("folder path must not contain traversal")
	}
	requestedPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve folder path: %w", err)
	}
	requestedPath = filepath.Clean(requestedPath)

	suggested, extensions := a.folderHintsForSystem(string(row.PlatformID))
	matches, err := a.DetectFolders(ctx, string(row.PlatformID), suggested, extensions)
	if err != nil {
		return fmt.Errorf("verify detected folder: %w", err)
	}
	detected := false
	for _, match := range matches {
		if match.GameCount <= 0 || strings.TrimSpace(match.System) != string(row.PlatformID) || strings.TrimSpace(match.Path) == "" {
			continue
		}
		matchPath, err := filepath.Abs(match.Path)
		if err != nil {
			continue
		}
		if filepath.Clean(matchPath) == requestedPath {
			detected = true
			break
		}
	}
	if !detected {
		return fmt.Errorf("folder %q was not detected for system %q", path, string(row.PlatformID))
	}
	return a.AddFolder(ctx, string(row.PlatformID), requestedPath)
}

func (a *RoomsAdapter) folderHintsForSystem(system string) ([]string, []string) {
	var suggested, extensions []string
	seenSuggested := make(map[string]struct{})
	seenExtensions := make(map[string]struct{})
	for _, source := range a.Manager.Sources() {
		if source.Index == nil {
			continue
		}
		for _, core := range source.Index.Cores {
			if strings.TrimSpace(core.System) != system {
				continue
			}
			for _, folder := range core.MediaProfile.SuggestedFolders {
				folder = strings.TrimSpace(folder)
				key := strings.ToLower(folder)
				if folder == "" {
					continue
				}
				if _, ok := seenSuggested[key]; ok {
					continue
				}
				seenSuggested[key] = struct{}{}
				suggested = append(suggested, folder)
			}
			for _, extension := range core.MediaProfile.Extensions {
				extension = strings.TrimSpace(extension)
				key := strings.ToLower(extension)
				if extension == "" {
					continue
				}
				if _, ok := seenExtensions[key]; ok {
					continue
				}
				seenExtensions[key] = struct{}{}
				extensions = append(extensions, extension)
			}
		}
	}
	return suggested, extensions
}

func hasFolderPathTraversal(path string) bool {
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == ".." {
			return true
		}
	}
	return false
}

func (a *RoomsAdapter) lookupCoreMediaHints(sourceID, coreID string, caps corecatalog.RuntimeCapabilities, haveCaps bool) (string, []string, []string) {
	var system string
	var suggested, extensions []string
	seenSuggested := make(map[string]struct{})
	seenExt := make(map[string]struct{})
	collect := func(c corecatalog.CoreV2) {
		if system == "" {
			system = strings.TrimSpace(c.System)
		}
		for _, f := range c.MediaProfile.SuggestedFolders {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			key := strings.ToLower(f)
			if _, ok := seenSuggested[key]; !ok {
				seenSuggested[key] = struct{}{}
				suggested = append(suggested, f)
			}
		}
		for _, ext := range c.MediaProfile.Extensions {
			ext = strings.TrimSpace(ext)
			if ext == "" {
				continue
			}
			key := strings.ToLower(ext)
			if _, ok := seenExt[key]; !ok {
				seenExt[key] = struct{}{}
				extensions = append(extensions, ext)
			}
		}
	}

	states := a.Manager.Sources()
	if haveCaps {
		for _, st := range states {
			if st.Index == nil || (sourceID != "" && st.Source.ID != sourceID) {
				continue
			}
			matched := false
			for _, cc := range corecatalog.FilterCoresForRuntime(*st.Index, caps, false) {
				if cc.Core.CoreID == coreID {
					collect(cc.Core)
					matched = true
				}
			}
			if matched && system != "" {
				return system, suggested, extensions
			}
		}
	}
	for _, st := range states {
		if st.Index == nil || (sourceID != "" && st.Source.ID != sourceID) {
			continue
		}
		matched := false
		for _, c := range st.Index.Cores {
			if c.CoreID == coreID {
				collect(c)
				matched = true
			}
		}
		if matched && system != "" {
			return system, suggested, extensions
		}
	}
	return system, suggested, extensions
}

// CatalogJobs are the manager's jobs alone, without the catalog.
func (a *RoomsAdapter) CatalogJobs() []rooms.CatalogJobItem {
	if a == nil || a.Manager == nil {
		return nil
	}
	var out []rooms.CatalogJobItem
	for _, job := range a.Manager.Jobs() {
		out = append(out, jobToRoomItem(job))
	}
	return out
}

func jobToRoomItem(j JobSnapshot) rooms.CatalogJobItem {
	return rooms.CatalogJobItem{
		ID:         j.ID,
		Kind:       string(j.Kind),
		SourceID:   j.SourceID,
		TargetID:   j.TargetID,
		Label:      j.Label,
		Phase:      string(j.Phase),
		Downloaded: j.Downloaded,
		Total:      j.Total,
		Error:      j.Error,
		PackageID:  j.PackageID,
	}
}

// familyLabel is the catalog's name for the core's family, or "".
func familyLabel(c corecatalog.CoreV2) string {
	if c.Presentation == nil {
		return ""
	}
	return c.Presentation.FamilyLabel
}
