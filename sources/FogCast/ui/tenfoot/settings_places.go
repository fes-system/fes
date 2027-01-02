package tenfoot

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// Settings › Games folders: the places FES looks through for games by itself,
// the folders there it could not sort, and per system whether FES picks its
// folders or the player does.

const (
	settingsPlacesBusyPoll = time.Second     // while FES lists a place
	settingsPlacesPoll     = 5 * time.Second // otherwise, with the page open
	settingsLeftShown      = 8               // folders FES could not sort
)

type settingsPlacesState struct {
	known    bool // The host keeps games places and has answered.
	list     hostclient.GamesPlaces
	open     string            // The row whose choices show under it.
	system   map[string]string // The system picked for a folder FES could not sort.
	pollAt   time.Time
	inFlight bool
}

// The rows of this page that are no games folder: "<row>:<argument>".
const (
	placeRow       = "place"      // a place, by path
	placeScanRow   = "place-scan" // its choices
	placeRemoveRow = "place-remove"
	placeOfferRow  = "place-offer" // a folder worth making a place
	leftRow        = "left"        // a folder FES could not sort, by path
	leftSystemRow  = "left-system" // its choices
	leftIgnoreRow  = "left-ignore"
	folderAutoRow  = "folders-auto" // who picks a system's folders, by system
	folderAddRow   = "folders-add"  // one more folder for a system
	folderFoundRow = "folder-found" // a folder found for a system but not used, "<system>:<path>"
)

func parseSettingsPlaceRowID(id string) (row, arg string, ok bool) {
	row, arg, ok = strings.Cut(id, ":")
	if !ok {
		return "", "", false
	}
	switch row {
	case placeRow, placeScanRow, placeRemoveRow, placeOfferRow, leftRow, leftSystemRow, leftIgnoreRow, folderAutoRow, folderAddRow, folderFoundRow:
		return row, arg, true
	}
	return "", "", false
}

// settingsFolderPageLocked reports whether Games folders shows only the
// systems a room asked for. The host may keep folders for none of them.
func (a *App) settingsFolderPageLocked() bool {
	return a.settingsHostRowsLocked() && len(a.settingsFolderPageSystemsLocked()) > 0
}

func (a *App) settingsFolderPageSystemsLocked() []string {
	if len(a.settingsFolderSystems) == 0 {
		return nil
	}
	var out []string
	known := a.settingsSystemIDsLocked()
	for _, id := range a.settingsFolderSystems {
		if slices.Contains(known, id) {
			out = append(out, id)
		}
	}
	return out
}

// settingsPlaceRowsLocked are the places, the folders worth making one, and
// the folders FES could not sort.
func (a *App) settingsPlaceRowsLocked() []SettingsRow {
	s := &a.settingsPlaces
	if !s.known {
		return nil
	}
	var rows []SettingsRow
	for _, place := range s.list.Places {
		id := placeRow + ":" + place.Path
		rows = append(rows, SettingsRow{ID: id, Label: settingsFolderPlace(place.Path), Value: settingsPlaceValue(place),
			Description: "FES looks through this folder for games, sorts them by system and keeps up with changes. It never moves or changes your files."})
		if s.open != id {
			continue
		}
		rows = append(rows, SettingsRow{ID: placeScanRow + ":" + place.Path, Label: "› Rescan", Value: "Look for games added or removed here"})
		if !place.Fixed {
			rows = append(rows, SettingsRow{ID: placeRemoveRow + ":" + place.Path, Label: "› Remove", Value: "FES stops looking here; your files stay"})
		}
	}
	for _, offer := range s.list.Offers {
		rows = append(rows, SettingsRow{ID: placeOfferRow + ":" + offer, Label: "Use all of " + path.Base(offer), Value: settingsFolderPlace(offer),
			Description: "You added several folders in here one by one. FES can look through all of it and add the other systems by itself."})
	}
	return append(rows, a.settingsLeftRowsLocked(func(system string) bool { return true })...)
}

func settingsPlaceValue(place hostclient.GamesPlace) string {
	files := pluralCount(place.Files, "file", "files")
	systems := map[string]bool{}
	for _, match := range place.Systems {
		if match.RootID != "" {
			systems[match.System] = true
		}
	}
	found := pluralCount(len(systems), "system", "systems") + " · " + files
	switch place.State {
	case "waiting":
		return "Waiting"
	case "listing":
		return "Looking: " + files + " so far"
	case "offline":
		return "Offline · " + found
	}
	return found
}

type settingsLeftFolder struct {
	hostclient.GamesPlaceLeft
	path string
}

// settingsLeftLocked are the folders FES could not sort, most files first.
func (a *App) settingsLeftLocked() []settingsLeftFolder {
	var out []settingsLeftFolder
	for _, place := range a.settingsPlaces.list.Places {
		for _, left := range place.Left {
			out = append(out, settingsLeftFolder{left, path.Join(place.Path, left.Path)})
		}
	}
	slices.SortStableFunc(out, func(x, y settingsLeftFolder) int { return y.Files - x.Files })
	return out
}

func (a *App) settingsLeftRowsLocked(wanted func(system string) bool) []SettingsRow {
	var rows []SettingsRow
	shown := 0
	for _, left := range a.settingsLeftLocked() {
		if !wanted(left.System) || shown == settingsLeftShown {
			continue
		}
		shown++
		id := leftRow + ":" + left.path
		what := pluralCount(left.Files, "file", "files")
		if len(left.Types) > 0 {
			what += " (" + strings.Join(left.Types[:min(3, len(left.Types))], ", ") + ")"
		}
		row := SettingsRow{ID: id, Label: path.Base(left.path), Value: "Not sorted · " + what,
			Description: "In " + settingsFolderPlace(left.path) + ". FES can't tell which system these files are for. Pick the system, or ignore the folder."}
		if left.System != "" {
			label := a.settingsSystemLabelLocked(left.System)
			row.Value = "Can't be read · " + what
			row.Description = "In " + settingsFolderPlace(left.path) + ". The folder is named for " + label + ", but FES can't use these files with it."
		}
		rows = append(rows, row)
		if a.settingsPlaces.open == id {
			rows = append(rows,
				SettingsRow{ID: leftSystemRow + ":" + left.path, Label: "› System", Value: "‹ " + a.settingsLeftSystemLabelLocked(left) + " ›"},
				SettingsRow{ID: leftIgnoreRow + ":" + left.path, Label: "› Ignore", Value: "Don't list this folder again"})
		}
	}
	return rows
}

func (a *App) settingsLeftSystemLabelLocked(left settingsLeftFolder) string {
	system := a.settingsPlaces.system[left.path]
	if system == "" {
		return "Pick one"
	}
	return a.settingsSystemLabelLocked(system)
}

// settingsSystemFolderRowsLocked is the page of the systems a room asked for:
// who picks the folders, the folders, and the ones found but not used.
func (a *App) settingsSystemFolderRowsLocked() []SettingsRow {
	var rows []SettingsRow
	for _, system := range a.settingsFolderPageSystemsLocked() {
		label := a.settingsSystemLabelLocked(system)
		if a.settingsPlaces.known {
			who := "Automatic"
			if slices.Contains(a.settingsPlaces.list.Chosen, system) {
				who = "Only the ones I pick"
			}
			rows = append(rows, SettingsRow{ID: folderAutoRow + ":" + system, Label: label + " folders", Value: "‹ " + who + " ›",
				Description: "Automatic: FES adds every " + label + " folder it finds in your games folders. Only the ones I pick: FES leaves the list below to you."})
		}
		for i, library := range a.settingsDraftLibraries {
			if library.System == system {
				rows = append(rows, a.settingsLibraryRowsLocked(i)...)
			}
		}
		for _, place := range a.settingsPlaces.list.Places {
			for _, match := range place.Systems {
				if match.System == system && match.RootID == "" {
					found := path.Join(place.Path, match.Path)
					rows = append(rows, SettingsRow{ID: folderFoundRow + ":" + system + ":" + found, Label: path.Base(found),
						Value: "Not used · " + pluralCount(match.Files, "file", "files"), Description: "In " + settingsFolderPlace(found) + ". FES found " + label + " games here. Select to use the folder."})
				}
			}
		}
		rows = append(rows, a.settingsLeftRowsLocked(func(named string) bool { return named == system })...)
		rows = append(rows, SettingsRow{ID: folderAddRow + ":" + system, Label: "Add a folder", Value: "Card, USB drive or network share",
			Description: "Pick one more folder for " + label + ". FES takes every file there it can, whatever the folder is called."})
	}
	return rows
}

func (a *App) settingsPlaceHintLocked(kind InputKind, id, row, arg, leave string) string {
	switch row {
	case placeRow, leftRow:
		if a.settingsPlaces.open == id {
			return settingsActionHint(kind, "hide choices", "", leave)
		}
		return settingsActionHint(kind, "change", "", leave)
	case placeScanRow:
		return settingsActionHint(kind, "rescan this folder", "", leave)
	case placeRemoveRow:
		return settingsActionHint(kind, "remove", "", leave)
	case leftSystemRow:
		if a.settingsPlaces.system[arg] != "" {
			return settingsActionHint(kind, "save", "Left/Right system", leave)
		}
		return "Left/Right system  " + backWord(kind) + " " + leave
	case leftIgnoreRow:
		return settingsActionHint(kind, "ignore this folder", "", leave)
	case folderAutoRow:
		return settingsActionHint(kind, "change", "", leave)
	case folderAddRow:
		return settingsActionHint(kind, "pick a folder", "", leave)
	default:
		return settingsActionHint(kind, "use this folder", "", leave)
	}
}

func (a *App) handleSettingsPlaceRowLocked(cmd Command, id, row, arg string) {
	s := &a.settingsPlaces
	if !a.settingsHydrated || a.settingsLibrariesDirty {
		return
	}
	side := cmd == CmdLeft || cmd == CmdRight
	if side && row == leftSystemRow {
		a.cycleSettingsLeftSystemLocked(arg, cmd == CmdLeft)
		return
	}
	if cmd != CmdSelect && !(side && row == folderAutoRow) {
		return
	}
	switch row {
	case placeRow, leftRow:
		if s.open == id {
			s.open = ""
			return
		}
		s.open = id
		a.focusSettingsRowLocked(id)
		a.settingsIndex++ // Its first choice.
	case placeScanRow:
		s.open = ""
		a.focusSettingsRowLocked(placeRow + ":" + arg)
		a.changeSettingsPlacesLocked(func(ctx context.Context) (hostclient.GamesPlaces, error) { return a.client.ScanGamesPlace(ctx, arg) })
	case placeRemoveRow:
		s.open = ""
		a.changeSettingsPlacesLocked(func(ctx context.Context) (hostclient.GamesPlaces, error) {
			if err := a.client.RemoveGamesPlace(ctx, arg); err != nil {
				return hostclient.GamesPlaces{}, err
			}
			return a.client.GamesPlaces(ctx)
		})
	case placeOfferRow:
		a.changeSettingsPlacesLocked(func(ctx context.Context) (hostclient.GamesPlaces, error) { return a.client.AddGamesPlace(ctx, arg) })
	case leftSystemRow:
		if system := s.system[arg]; system != "" {
			a.addSettingsFolderLocked(system, arg)
		}
	case leftIgnoreRow:
		s.open = ""
		a.changeSettingsPlacesLocked(func(ctx context.Context) (hostclient.GamesPlaces, error) { return a.client.IgnoreGamesFolder(ctx, arg) })
	case folderAutoRow:
		automatic := slices.Contains(s.list.Chosen, arg)
		a.changeSettingsPlacesLocked(func(ctx context.Context) (hostclient.GamesPlaces, error) {
			return a.client.SetGamesFoldersAutomatic(ctx, arg, automatic)
		})
	case folderAddRow:
		a.gamesPlacesReplace, a.gamesPlacesPick = &hostclient.LibraryRoot{System: arg}, ""
		a.openGamesPlacesRoomLocked()
	case folderFoundRow:
		if system, found, ok := strings.Cut(arg, ":"); ok {
			a.addSettingsFolderLocked(system, found)
		}
	}
}

func (a *App) cycleSettingsLeftSystemLocked(folder string, back bool) {
	ids := a.settingsSystemIDsLocked()
	if len(ids) == 0 {
		return
	}
	at := slices.Index(ids, a.settingsPlaces.system[folder])
	switch {
	case back && at <= 0:
		at = len(ids) - 1
	case back:
		at--
	default:
		at = (at + 1) % len(ids)
	}
	if a.settingsPlaces.system == nil {
		a.settingsPlaces.system = map[string]string{}
	}
	a.settingsPlaces.system[folder] = ids[at]
}

// addSettingsFolderLocked makes a folder one of system's games folders.
func (a *App) addSettingsFolderLocked(system, folder string) {
	if a.settingsBusy {
		return
	}
	a.settingsPlaces.open = ""
	a.settingsDraftLibraries = append(a.settingsDraftLibraries, hostclient.LibraryRoot{System: system, Root: folder})
	a.settingsLibrariesDirty = true
	a.saveSettingsLibrariesLocked()
	a.focusSettingsRowLocked(settingsFolderRowID(len(a.settingsDraftLibraries) - 1))
	a.settingsPlaces.pollAt = time.Time{}
}

// changeSettingsPlacesLocked makes one change on the host and shows the
// places as they are then.
func (a *App) changeSettingsPlacesLocked(change func(context.Context) (hostclient.GamesPlaces, error)) {
	if a.settingsBusy || a.client == nil || a.client.Client == nil {
		return
	}
	a.settingsBusy = true
	a.settingsStatus = "saving"
	a.status = a.settingsStatus
	gen, ctx := a.settingsGen, a.settingsContextLocked()
	go func() {
		list, err := change(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if gen != a.settingsGen {
			return
		}
		a.settingsBusy = false
		a.settingsStatus, a.status = "", ""
		if err != nil {
			a.settingsStatus = settingsStatusError(err)
			a.status = a.settingsStatus
			return
		}
		a.settingsFoldersChanged = true
		a.applySettingsPlacesLocked(list, true)
		a.fetchSettingsFoldersExtrasLocked()
	}()
}

func (a *App) settingsContextLocked() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}

func (a *App) pollSettingsPlacesLocked(now time.Time) {
	s := &a.settingsPlaces
	if !a.settingsOpen || a.settingsSection != settingsSectionFolders || !a.settingsHostRowsLocked() || s.inFlight || a.settingsBusy ||
		now.Before(s.pollAt) || a.client == nil || a.client.Client == nil {
		return
	}
	s.inFlight = true
	gen, ctx := a.settingsGen, a.settingsContextLocked()
	client := a.client
	go func() {
		list, err := client.GamesPlaces(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		s.inFlight = false
		s.pollAt = time.Now().Add(settingsPlacesPoll)
		if gen != a.settingsGen || a.settingsBusy {
			return
		}
		if err != nil {
			if isFolderOptionalHTTPMissing(err) {
				s.known, s.list = false, hostclient.GamesPlaces{}
			}
			return
		}
		a.applySettingsPlacesLocked(list, false)
	}()
}

// applySettingsPlacesLocked shows the host's places. FES adds and drops games
// folders by itself, so a change there reads the folders again too.
func (a *App) applySettingsPlacesLocked(list hostclient.GamesPlaces, changed bool) {
	s := &a.settingsPlaces
	focused := a.focusedSettingsRowIDLocked()
	listing := func(list hostclient.GamesPlaces) bool {
		return slices.ContainsFunc(list.Places, func(p hostclient.GamesPlace) bool { return p.State == "waiting" || p.State == "listing" })
	}
	busy := listing(list)
	// A whole look can fall between two polls, so a games folder that is no
	// longer in the places counts too.
	changed = changed || listing(s.list) && !busy || slices.ContainsFunc(placedRootIDs(s.list), func(id string) bool { return !slices.Contains(placedRootIDs(list), id) })
	s.known, s.list = true, list
	s.pollAt = time.Now().Add(settingsPlacesPoll)
	if busy {
		s.pollAt = time.Now().Add(settingsPlacesBusyPoll)
	}
	if focused != "" {
		a.focusSettingsRowLocked(focused)
	}
	a.clampSettingsIndexLocked()
	for _, id := range placedRootIDs(list) {
		if !slices.ContainsFunc(a.hostSettings.Libraries, func(root hostclient.LibraryRoot) bool { return root.ID == id }) {
			changed = true
		}
	}
	if changed && !a.settingsBusy && !a.settingsLibrariesDirty {
		a.refetchSettingsFoldersLocked()
		a.fetchSettingsFoldersExtrasLocked()
	}
}

// placedRootIDs are the library's games folders in list's places.
func placedRootIDs(list hostclient.GamesPlaces) []string {
	var ids []string
	for _, place := range list.Places {
		for _, match := range place.Systems {
			if match.RootID != "" {
				ids = append(ids, match.RootID)
			}
		}
	}
	return ids
}

// refetchSettingsFoldersLocked reads the games folders again, behind the
// page. One the player changes meanwhile comes with the answer to that.
func (a *App) refetchSettingsFoldersLocked() {
	gen, writeGen, ctx, client := a.settingsGen, a.settingsWriteGen, a.settingsContextLocked(), a.client
	go func() {
		settings, err := client.LibrarySettings(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil || gen != a.settingsGen || writeGen != a.settingsWriteGen || a.settingsBusy || a.settingsLibrariesDirty {
			return
		}
		a.applyHostSettingsLocked(settings)
	}()
}
