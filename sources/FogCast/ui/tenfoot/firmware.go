package tenfoot

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

const (
	firmwarePickerKindOSK    = "osk"
	firmwarePickerKindRoot   = "root"
	firmwarePickerKindParent = "parent"
	firmwarePickerKindDir    = "dir"
	firmwarePickerKindFile   = "file"
	// firmwarePickerKindBuiltIn is the firmware the host supplies.
	firmwarePickerKindBuiltIn = "built-in"

	firmwarePickerOSKLabel = "Type a path…"
	firmwarePickerTitle    = "Import package firmware"
)

// FirmwarePickerRow is one pad-selectable line in the firmware overlay.
type FirmwarePickerRow struct {
	Name       string
	Path       string
	Kind       string
	Size       int64
	Selectable bool
	// Core binds a Systems row to its catalog entry independently of focus position.
	Core *hostclient.AvailableCore
}

// FirmwarePickerSnapshot is renderer-facing overlay state for BIOS import.
type FirmwarePickerSnapshot struct {
	Open   bool
	Title  string
	Path   string
	Index  int
	Rows   []FirmwarePickerRow
	Status string
	Busy   bool
	Hint   string
}

func firmwarePickerHint(kind InputKind) string {
	return selectWord(kind) + " import  " + detailsWord(kind) + " info  " + backWord(kind) + " back"
}

// firmwarePickerRowHint names what the buttons do on the focused row: on a
// folder both A and the details button open it, so "info" would be wrong.
func firmwarePickerRowHint(kind InputKind, rowKind string) string {
	switch rowKind {
	case firmwarePickerKindDir, firmwarePickerKindRoot:
		return selectWord(kind) + " open  " + backWord(kind) + " back"
	case firmwarePickerKindParent:
		return selectWord(kind) + " up a folder  " + backWord(kind) + " back"
	case firmwarePickerKindOSK:
		return selectWord(kind) + " type a path  " + backWord(kind) + " back"
	}
	return firmwarePickerHint(kind)
}

func firmwarePickerRoots(home string, libraries []hostclient.LibraryRoot) []FirmwarePickerRow {
	rows := []FirmwarePickerRow{{
		Name: firmwarePickerOSKLabel,
		Kind: firmwarePickerKindOSK,
	}}
	seen := map[string]bool{}
	addRoot := func(name, path string) {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "" || path == "." || seen[path] || pickerSkipsPath(path) {
			return
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return
		}
		seen[path] = true
		if strings.TrimSpace(name) == "" {
			name = filepath.Base(path)
		}
		rows = append(rows, FirmwarePickerRow{
			Name: name,
			Path: path,
			Kind: firmwarePickerKindRoot,
		})
	}
	addRoot("Home", home)
	// One folder can hold the games of several systems (a parent folder
	// sorted by system): it is listed once, named for all of them rather
	// than for whichever system came first.
	systemsAt := map[string][]string{}
	for _, lib := range libraries {
		path := filepath.Clean(strings.TrimSpace(lib.Root))
		if system := strings.TrimSpace(lib.System); system != "" && !slices.Contains(systemsAt[path], system) {
			systemsAt[path] = append(systemsAt[path], system)
		}
	}
	for _, lib := range libraries {
		label := "Library"
		switch at := systemsAt[filepath.Clean(strings.TrimSpace(lib.Root))]; len(at) {
		case 0:
		case 1:
			label = "Library · " + systemLabel(at[0])
		default:
			label = "Library · Games folder"
		}
		addRoot(label, lib.Root)
	}
	for _, extra := range []string{"/Volumes", "/media", "/run/media"} {
		addRoot(filepath.Base(extra), extra)
	}
	return rows
}

func listFirmwarePickerDir(path string) ([]FirmwarePickerRow, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return nil, fmt.Errorf("folder path is empty")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	return firmwarePickerRows(path, entries, pickerSkipsPath), nil
}

func firmwarePickerRows(path string, entries []fs.DirEntry, skip func(string) bool) []FirmwarePickerRow {
	parent := filepath.Dir(path)
	if parent == path {
		parent = "" // above the top folder is the list of places
	}
	rows := []FirmwarePickerRow{{
		Name: "..",
		Path: parent,
		Kind: firmwarePickerKindParent,
	}}
	var dirs, files []FirmwarePickerRow
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(path, name)
		if skip != nil && skip(full) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.IsDir() {
			dirs = append(dirs, FirmwarePickerRow{Name: name + "/", Path: full, Kind: firmwarePickerKindDir})
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, FirmwarePickerRow{
			Name: name,
			Path: full,
			Kind: firmwarePickerKindFile,
			Size: info.Size(),
		})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
	sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name) })
	return append(append(rows, dirs...), files...)
}

func firmwarePickerRowLabel(row FirmwarePickerRow) string {
	switch row.Kind {
	case firmwarePickerKindFile:
		label := row.Name + "  ·  " + formatByteSize(row.Size)
		if row.Selectable {
			return label + "  ·  Firmware"
		}
		return label
	case firmwarePickerKindDir, firmwarePickerKindRoot, firmwarePickerKindParent:
		return row.Name
	default:
		return row.Name
	}
}

func formatByteSize(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%d bytes", size)
	}
	if size%(1024*1024) == 0 {
		return fmt.Sprintf("%d MiB", size/(1024*1024))
	}
	if size%1024 == 0 {
		return fmt.Sprintf("%d KiB", size/1024)
	}
	return fmt.Sprintf("%d bytes", size)
}

func (a *App) firmwarePickerSnapshotLocked() FirmwarePickerSnapshot {
	if !a.firmwarePickerOpen {
		return FirmwarePickerSnapshot{}
	}
	return FirmwarePickerSnapshot{
		Open:   true,
		Title:  a.firmwarePickerTitleLocked(),
		Path:   a.pickerDisplayPathLocked(a.firmwarePickerPath),
		Index:  a.firmwarePickerIndex,
		Rows:   append([]FirmwarePickerRow(nil), a.firmwarePickerRows...),
		Status: a.firmwarePickerStatus,
		Busy:   a.firmwarePickerBusy,
		Hint:   a.firmwarePickerFocusHintLocked(),
	}
}

func (a *App) firmwarePickerFocusHintLocked() string {
	row, _ := a.firmwarePickerRowLocked()
	return firmwarePickerRowHint(a.affinity.current.Kind, row.Kind)
}

func (a *App) closeFirmwarePickerLocked() {
	a.firmwarePickerOpen = false
	a.firmwarePickerBusy = false
	a.firmwarePickerStatus = ""
	a.firmwarePickerRows = nil
	a.firmwarePickerIndex = 0
	a.firmwarePickerPath = ""
	a.firmwarePickerAtRoots = false
	if a.settingsOSKKind == settingsOSKFirmwarePath {
		a.closeSettingsOSKLocked()
	}
}

func (a *App) openFirmwarePickerLocked(game hostclient.Game) {
	a.nativePadFenceMappingLocked()
	a.closeDetailLocked()
	a.roomChoiceOpen = false
	a.roomChoice = nil
	a.roomDetail = hostclient.Game{}
	a.firmwarePickerGame = game
	a.firmwarePickerOpen = true
	a.firmwarePickerBusy = false
	a.firmwarePickerGen++
	a.showFirmwarePickerRootsLocked(a.firmwarePickerPromptLocked())
	a.refreshStorageRootsLocked()
}

func (a *App) entryFirmwarePickerLocked() bool {
	return a.firmwarePickerGame.ROMRole == protocol.FirmwareRole && a.firmwarePickerGame.ROMID != "" && a.firmwarePickerGame.ROMSourceSize > 0
}

func (a *App) firmwarePickerRequiredSizeLocked() int64 {
	if a.entryFirmwarePickerLocked() {
		return a.firmwarePickerGame.ROMSourceSize
	}
	return 0
}

func (a *App) firmwarePickerSizeTextLocked() string {
	return protocol.ROMFileSizeText(a.firmwarePickerGame.ROMID, a.firmwarePickerRequiredSizeLocked())
}

func (a *App) firmwarePickerTitleLocked() string {
	if a.entryFirmwarePickerLocked() {
		return "Firmware for the " + a.coreInfo.Name(a.firmwarePickerGame.CoreID, "machine")
	}
	return firmwarePickerTitle
}

func (a *App) firmwarePickerPromptLocked() string {
	if a.entryFirmwarePickerLocked() {
		file := a.coreInfo.FirmwareFile(a.firmwarePickerGame.CoreID)
		if file == "" {
			file = "a firmware file"
		}
		prompt := fmt.Sprintf("Choose %s (%s bytes).", file, a.firmwarePickerSizeTextLocked())
		if a.kitHost {
			prompt = "Not in your BIOS folders. " + prompt
		}
		return prompt
	}
	return "Firmware requirement is unavailable. Refresh the library."
}

func (a *App) markFirmwarePickerRowsLocked(rows []FirmwarePickerRow) {
	want := a.firmwarePickerRequiredSizeLocked()
	for i := range rows {
		rows[i].Selectable = want > 0 && rows[i].Kind == firmwarePickerKindFile && protocol.AdmitROMFileSize(a.firmwarePickerGame.ROMID, want, rows[i].Size)
	}
}

func (a *App) showFirmwarePickerRootsLocked(status string) {
	a.firmwarePickerAtRoots = true
	a.firmwarePickerPath = ""
	a.firmwarePickerRows = a.storagePickerRootsLocked("bios")
	a.firmwarePickerIndex = 0
	a.firmwarePickerStatus = status
	a.status = status
}

func (a *App) showFirmwarePickerDirLocked(path, status string) {
	if path == "" {
		a.showFirmwarePickerRootsLocked("")
		return
	}
	if _, _, _, ok := splitDrivePath(path); ok {
		a.loadDrivePickerDirLocked(path, "firmware")
		return
	}
	rows, err := listFirmwarePickerDir(path)
	if err != nil {
		a.firmwarePickerStatus = err.Error()
		a.status = a.firmwarePickerStatus
		return
	}
	a.markFirmwarePickerRowsLocked(rows)
	a.firmwarePickerAtRoots = false
	a.firmwarePickerPath = filepath.Clean(path)
	a.firmwarePickerRows = rows
	a.firmwarePickerIndex = 0
	a.firmwarePickerStatus = status
	if status != "" {
		a.status = status
	}
}

func (a *App) handleFirmwarePickerLocked(cmd Command) {
	if !a.firmwarePickerOpen {
		return
	}
	if a.firmwarePickerBusy {
		if cmd == CmdBack {
			a.firmwarePickerStatus = "Firmware import in progress"
			a.status = a.firmwarePickerStatus
		}
		return
	}
	n := len(a.firmwarePickerRows)
	if n == 0 {
		if cmd == CmdBack {
			if a.firmwarePickerAtRoots {
				a.closeFirmwarePickerLocked()
				return
			}
			a.showFirmwarePickerRootsLocked(a.firmwarePickerPromptLocked())
		}
		return
	}
	if a.firmwarePickerIndex < 0 {
		a.firmwarePickerIndex = 0
	}
	if a.firmwarePickerIndex >= n {
		a.firmwarePickerIndex = n - 1
	}
	switch cmd {
	case CmdUp, CmdLeft, CmdTabPrev:
		a.firmwarePickerIndex = (a.firmwarePickerIndex - 1 + n) % n
	case CmdDown, CmdRight, CmdTab:
		a.firmwarePickerIndex = (a.firmwarePickerIndex + 1) % n
	case CmdBack:
		a.firmwarePickerBackLocked()
	case CmdDetails, CmdSearch:
		a.firmwarePickerDetailsLocked()
	case CmdSelect:
		a.firmwarePickerConfirmLocked()
	}
}

func (a *App) firmwarePickerBackLocked() {
	if a.firmwarePickerAtRoots {
		a.closeFirmwarePickerLocked()
		return
	}
	path := a.firmwarePickerPath
	parent := filepath.Dir(path)
	if parent == path || parent == "." {
		a.showFirmwarePickerRootsLocked(a.firmwarePickerPromptLocked())
		return
	}
	for _, row := range a.firmwarePickerRows {
		if row.Kind == firmwarePickerKindParent {
			a.showFirmwarePickerDirLocked(row.Path, "")
			return
		}
	}
	a.showFirmwarePickerDirLocked(parent, "")
}

func (a *App) firmwarePickerDetailsLocked() {
	row, ok := a.firmwarePickerRowLocked()
	if !ok {
		return
	}
	switch row.Kind {
	case firmwarePickerKindFile:
		if row.Selectable {
			a.firmwarePickerStatus = fmt.Sprintf("%s is a %d-byte firmware ROM. Confirm to import.", row.Name, row.Size)
		} else {
			a.firmwarePickerStatus = fmt.Sprintf("%s is %d bytes. Firmware must be exactly %s bytes.", row.Name, row.Size, a.firmwarePickerSizeTextLocked())
		}
		a.status = a.firmwarePickerStatus
	case firmwarePickerKindDir, firmwarePickerKindRoot:
		a.showFirmwarePickerDirLocked(row.Path, "")
	case firmwarePickerKindParent:
		a.firmwarePickerBackLocked()
	case firmwarePickerKindOSK:
		a.openFirmwarePathOSKLocked()
	}
}

func (a *App) firmwarePickerConfirmLocked() {
	row, ok := a.firmwarePickerRowLocked()
	if !ok {
		return
	}
	switch row.Kind {
	case firmwarePickerKindOSK:
		a.openFirmwarePathOSKLocked()
	case firmwarePickerKindRoot, firmwarePickerKindDir:
		a.showFirmwarePickerDirLocked(row.Path, "")
	case firmwarePickerKindParent:
		a.firmwarePickerBackLocked()
	case firmwarePickerKindFile:
		if a.firmwarePickerRequiredSizeLocked() < 1 {
			a.firmwarePickerStatus = "Firmware requirement is unavailable. Refresh the library."
			a.status = a.firmwarePickerStatus
			return
		}
		if !row.Selectable {
			a.firmwarePickerStatus = fmt.Sprintf("Firmware must be exactly %s bytes (this file is %d).", a.firmwarePickerSizeTextLocked(), row.Size)
			a.status = a.firmwarePickerStatus
			return
		}
		a.startFirmwareImportLocked(row.Path)
	}
}

func (a *App) firmwarePickerRowLocked() (FirmwarePickerRow, bool) {
	if a.firmwarePickerIndex < 0 || a.firmwarePickerIndex >= len(a.firmwarePickerRows) {
		return FirmwarePickerRow{}, false
	}
	return a.firmwarePickerRows[a.firmwarePickerIndex], true
}

func (a *App) openFirmwarePathOSKLocked() {
	a.settingsOSKKind = settingsOSKFirmwarePath
	a.settingsOSKIndex = 0
	a.settingsOSKIsAdd = false
	a.settingsOSKField = shared.TextField{Buffer: a.firmwarePickerPath}
	a.settingsOSKField.OSK.Reset()
	a.settingsOSKField.OSK.CyclePage(1)
}

func (a *App) submitFirmwarePathOSKLocked() {
	if a.settingsOSKKind != settingsOSKFirmwarePath {
		a.closeSettingsOSKLocked()
		return
	}
	path := strings.TrimSpace(a.settingsOSKField.Buffer)
	a.closeSettingsOSKLocked()
	if path == "" {
		a.firmwarePickerStatus = "Firmware path is empty"
		a.status = a.firmwarePickerStatus
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		a.firmwarePickerStatus = err.Error()
		a.status = a.firmwarePickerStatus
		return
	}
	if info.IsDir() {
		a.showFirmwarePickerDirLocked(path, "")
		return
	}
	a.startFirmwareImportLocked(path)
}

func (a *App) startFirmwareImportLocked(path string) {
	if a.kitMutationBlockedLocked() {
		a.firmwarePickerStatus = a.status
		return
	}
	if a.firmwarePickerBusy {
		return
	}
	if a.client == nil {
		a.firmwarePickerStatus = "host API is unavailable"
		a.status = a.firmwarePickerStatus
		return
	}
	a.firmwarePickerBusy = true
	a.firmwarePickerGen++
	gen := a.firmwarePickerGen
	game := a.firmwarePickerGame
	a.firmwarePickerStatus = "Importing package firmware…"
	a.status = a.firmwarePickerStatus
	gameID := strings.TrimSpace(a.firmwarePickerGame.ID)
	ids := a.firmwareRefreshIDsLocked(gameID)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.doFirmwareImport(ctx, gen, path, ids, a.driveManagerLocked(), game)
}

func (a *App) firmwareRefreshIDsLocked(gameID string) []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	add(gameID)
	if a.room != nil {
		addDestinationGameIDs(add, a.roomDestinationLocked())
	}
	return ids
}

func (a *App) doFirmwareImport(ctx context.Context, gen int, path string, refreshIDs []string, manager *storage.Manager, game hostclient.Game) {
	err := importAndSelectCoreFirmwareROM(ctx, a.client, game, path, manager)
	var games []hostclient.Game
	if err == nil {
		games = a.fetchFirmwareGames(ctx, refreshIDs)
		if len(refreshIDs) > 0 && !firmwareGamesContain(games, refreshIDs[0]) {
			err = fmt.Errorf("library did not refresh after firmware import")
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.firmwarePickerGen == gen
	if err == nil {
		// The picker may have been dismissed while the host operation was in
		// flight. The refreshed library rows are still valid for the app and
		// room cache, but an older operation must not change a newer picker's
		// busy/error state.
		a.applyFirmwareGamesLocked(games)
	}
	if !current {
		return
	}
	a.firmwarePickerBusy = false
	if err != nil {
		a.firmwarePickerStatus = err.Error()
		a.status = a.firmwarePickerStatus
		return
	}
	a.closeFirmwarePickerLocked()
	a.status = "Package firmware imported. Ready titles can Play."
}

func importAndSelectCoreFirmwareROM(ctx context.Context, client *Client, game hostclient.Game, path string, manager *storage.Manager) error {
	if client == nil || game.ID == "" || game.ROMRole != protocol.FirmwareRole || game.ROMID == "" || game.ROMSourceSize < 1 {
		return fmt.Errorf("firmware ROM requirement is unavailable")
	}
	file, size, _, err := openPickerFile(ctx, manager, client, path, storage.MaxFileBytes)
	if err != nil {
		return err
	}
	defer file.Close()
	if !protocol.AdmitROMFileSize(game.ROMID, game.ROMSourceSize, size) {
		return fmt.Errorf("firmware ROM must be exactly %s bytes", protocol.ROMFileSizeText(game.ROMID, game.ROMSourceSize))
	}
	media, err := client.ImportCoreMedia(ctx, size, io.LimitReader(file, size))
	if err != nil {
		return err
	}
	if media.Size != size {
		return fmt.Errorf("imported firmware ROM size differs")
	}
	entry, err := client.CoreEntry(ctx, game.ID)
	if err != nil {
		return err
	}
	selection, err := client.SelectCoreEntryROM(ctx, game.ID, entry.PackageID, game.ROMID, game.ROMMediaID, media.MediaID)
	if err != nil {
		return err
	}
	if selection.GameID != game.ID || selection.PackageID != entry.PackageID || selection.ROMID != game.ROMID || selection.MediaID == "" {
		return fmt.Errorf("selected firmware ROM identity mismatch")
	}
	return nil
}

func (a *App) fetchFirmwareGames(ctx context.Context, ids []string) []hostclient.Game {
	if a.client == nil {
		return nil
	}
	out := make([]hostclient.Game, 0, len(ids))
	for _, id := range ids {
		game, err := a.client.Game(ctx, id)
		if err != nil {
			continue
		}
		out = append(out, game)
	}
	return out
}

func (a *App) applyFirmwareGamesLocked(games []hostclient.Game) {
	if len(games) == 0 {
		return
	}
	byID := map[string]hostclient.Game{}
	for _, g := range games {
		if strings.TrimSpace(g.ID) == "" {
			continue
		}
		byID[g.ID] = g
	}
	if a.room != nil {
		a.room.RefreshCachedGames(games)
	}
	if game, ok := byID[strings.TrimSpace(a.firmwarePickerGame.ID)]; ok {
		a.firmwarePickerGame = game
	}
}

func addDestinationGameIDs(add func(string), dest rooms.Destination) {
	add(dest.GameID)
	for _, g := range dest.Matches {
		add(g.ID)
	}
	for _, g := range dest.Candidates {
		add(g.ID)
	}
}

func missingFirmwareGame(game hostclient.Game) bool {
	return game.LaunchBlock() == hostclient.LaunchMissingFirmware
}

func firmwareGamesContain(games []hostclient.Game, id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return true
	}
	for _, g := range games {
		if g.ID == id {
			return true
		}
	}
	return false
}
