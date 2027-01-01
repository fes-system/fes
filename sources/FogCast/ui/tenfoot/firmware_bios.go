package tenfoot

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/systems"
)

// Settings › Firmware shows which BIOS files FES has for each installed
// system, and adds one from a file the player picks. The host keeps the
// file in the system's BIOS folder on the card, where a launch finds it.

const (
	firmwareAddFile = "Add a file"
	// biosFileMode is coreLibraryState.HardwareMode while a BIOS file is
	// being picked, over the firmware card.
	biosFileMode = "bios-file"
	// biosPollEvery is how often the list is read again while the host still
	// reads network folders, which can take minutes on a busy server.
	biosPollEvery = 3 * time.Second
)

// NativeBIOSStore lets a FesOS launcher use the card without a host or LAN
// connection. Folder and file names are relative to the data partition.
type NativeBIOSStore interface {
	BIOSFiles(context.Context) (hostclient.BIOSFiles, error)
	BIOSDirectory(context.Context, string) ([]fs.DirEntry, error)
	AddBIOSFromCard(context.Context, []string, string) ([]string, error)
}

// SetNativeBIOSStore attaches the local BIOS picker before Tenfoot starts.
func (a *App) SetNativeBIOSStore(store NativeBIOSStore) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nativeBIOS = store
}

func (a *App) hasBIOSPickerLocked() bool {
	if a.nativeLocalOnly {
		return a.nativeBIOS != nil
	}
	return a.kitHost
}

// biosFilesState holds the kit's latest BIOS inventory.
type biosFilesState struct {
	Known, Err bool
	List       hostclient.BIOSFiles
	Folders    []hostclient.BIOSFolder // nil while they are not known
	Gen        int
}

// refreshBIOSFilesLocked reads the list, and again while the host is still
// reading network folders and the list is on screen.
func (a *App) refreshBIOSFilesLocked() {
	var read func(context.Context) (hostclient.BIOSFiles, error)
	var host *Client // where the BIOS folders are listed
	switch {
	case a.nativeBIOS != nil:
		read = a.nativeBIOS.BIOSFiles
	case a.kitHost && !a.nativeLocalOnly && a.client != nil:
		read = a.client.BIOSFiles
		host = a.client
	default:
		return
	}
	a.biosFiles.Gen++
	gen, parent := a.biosFiles.Gen, a.ctx
	if parent == nil {
		parent = context.Background()
	}
	go func() {
		for {
			ctx, cancel := context.WithTimeout(parent, 30*time.Second)
			list, err := read(ctx)
			var shared hostclient.BIOSFolders
			var mounts map[string]string
			if host != nil {
				if shared, _ = host.SharedBIOSFolders(ctx, false); len(shared.Folders) > 0 {
					mounts = gamesMountNames(ctx, host)
				}
			}
			cancel()
			a.mu.Lock()
			if a.biosFiles.Gen != gen {
				a.mu.Unlock()
				return
			}
			a.biosFiles.Known, a.biosFiles.Err, a.biosFiles.Folders = true, err != nil, shared.Folders
			if mounts != nil {
				a.gamesMounts = mounts
			}
			if err == nil {
				a.biosFiles.List = list
			}
			if spec, ok := protocol.SystemBIOSFor(a.firmwareCard.System); ok && a.firmwareCard.Open {
				before := a.firmwareCard.Content
				a.firmwareCard.Content = a.systemBIOSCardLocked(spec)
				if len(before.buttons()) != len(a.firmwareCard.Content.buttons()) || before.AddFirst != a.firmwareCard.Content.AddFirst {
					a.firmwareCard.Focus = a.firmwareCard.Content.firstFocus()
				}
			}
			reading := err == nil && list.Reading || slices.ContainsFunc(shared.Folders, func(f hostclient.BIOSFolder) bool { return f.State == "reading" })
			again := reading && (a.settingsOpen || a.firmwareCard.Open)
			a.mu.Unlock()
			if !again {
				return
			}
			select {
			case <-parent.Done():
				return
			case <-time.After(biosPollEvery):
			}
		}
	}()
}

// systemBIOSFilesLocked are spec's parts as the host lists them.
func (a *App) systemBIOSFilesLocked(spec protocol.SystemBIOS) []hostclient.BIOSFile {
	var out []hostclient.BIOSFile
	for _, file := range a.biosFiles.List.Files {
		if file.Auto && file.System == spec.System && slices.Contains(spec.Cores, file.CoreID) {
			out = append(out, file)
		}
	}
	return out
}

func missingBIOSFiles(files []hostclient.BIOSFile) bool {
	return len(files) == 0 || slices.ContainsFunc(files, func(f hostclient.BIOSFile) bool { return !f.Optional && len(f.Files) == 0 })
}

// systemBIOSValueLocked is the short state on a system's Firmware row.
func (a *App) systemBIOSValueLocked(spec protocol.SystemBIOS) string {
	switch {
	case a.nativeLocalOnly && a.nativeBIOS == nil:
		return "Card unavailable"
	case !a.hasBIOSPickerLocked():
		return "Your own BIOS"
	case !a.biosFiles.Known:
		return "Checking…"
	case a.biosFiles.Err:
		return "Unavailable"
	case !missingBIOSFiles(a.systemBIOSFilesLocked(spec)):
		return "Ready  ·  your own BIOS"
	case a.biosFiles.List.Reading:
		return "Looking in your folders…"
	}
	return "Needs your files"
}

// ownFirmwareLocked reports whether FES has the player's own file for core.
func (a *App) ownFirmwareLocked(core string) bool {
	return slices.ContainsFunc(a.biosFiles.List.Files, func(f hostclient.BIOSFile) bool {
		return f.CoreID == core && !f.Auto && len(f.Files) > 0
	})
}

// lacksFirmwareLocked reports whether core is installed and FES has no file
// of the player's for it.
func (a *App) lacksFirmwareLocked(core string) bool {
	return !a.ownFirmwareLocked(core) && slices.ContainsFunc(a.biosFiles.List.Files, func(f hostclient.BIOSFile) bool {
		return f.CoreID == core && !f.Auto
	})
}

// systemBIOSCardLocked is the card of a system whose BIOS the host reads
// from the BIOS folder: each file, and whether FES has it.
func (a *App) systemBIOSCardLocked(spec protocol.SystemBIOS) firmwareCardContent {
	c := firmwareCardContent{Kicker: spec.Name + " BIOS", Primary: "Close"}
	files := a.systemBIOSFilesLocked(spec)
	switch {
	case a.nativeLocalOnly && a.nativeBIOS == nil:
		c.Title = "The BIOS folder is unavailable"
		c.Body = []string{a.unavailableBIOSCardLocked()}
		return c
	case !a.hasBIOSPickerLocked():
		c.Title = "The " + spec.Name + " needs your BIOS"
		c.Body = []string{a.systemBIOSDescriptionLocked(spec)}
		return c
	case a.biosFiles.Err:
		c.Title = "FES can't check the " + spec.Name + " BIOS right now"
		c.Body = []string{"You can still choose a file. FES checks it before copying."}
		c.Secondary, c.AddFirst = firmwareAddFile, true
		return c
	case !a.biosFiles.Known:
		c.Title = "Looking for your " + spec.Name + " BIOS…"
		// Looking on a share can take several seconds. A second press
		// should open the picker, not close the card during that read.
		c.Secondary, c.AddFirst = firmwareAddFile, true
		return c
	case !missingBIOSFiles(files):
		c.Title = "The " + spec.Name + " BIOS is ready"
	case a.biosFiles.List.Reading:
		c.Title = "Looking for your " + spec.Name + " BIOS…"
		c.Body = append(c.Body, "FES is still reading your network folders.")
	default:
		c.Title = "The " + spec.Name + " needs your BIOS"
	}
	c.Secondary = firmwareAddFile
	c.AddFirst = missingBIOSFiles(files)
	for _, file := range files {
		if len(file.Files) > 0 {
			c.Body = append(c.Body, "•  "+file.Label+": "+file.Files[0])
			continue
		}
		wanted := strings.Join(file.Names, " or ")
		if wanted == "" {
			wanted = "a file of " + biosSizesText(file.Sizes)
		}
		state := "missing"
		if file.Optional {
			state = "not there, optional"
		}
		c.Body = append(c.Body, "•  "+file.Label+": "+state+" ("+wanted+")")
	}
	c.Footnote = append(c.Footnote, "FES copies the file to the BIOS folder on your card.")
	if c.AddFirst && a.hasBIOSFoldersLocked() {
		c.Footnote = append(c.Footnote, "For a whole folder of BIOS files, use Settings › Firmware › BIOS folders.")
	}
	if spec.Hint != "" && c.AddFirst {
		c.Footnote = append(c.Footnote, "Tip: "+spec.Hint+".")
	}
	return c
}

func biosSizesText(sizes []int64) string {
	parts := make([]string, len(sizes))
	for i, size := range sizes {
		parts[i] = formatByteSize(size)
	}
	return strings.Join(parts, " or ")
}

// openSystemBIOSCardLocked opens the card over Settings, a system's menu
// or a failed launch. The underlying selection stays available for retry.
func (a *App) openSystemBIOSCardLocked(system string) {
	spec, ok := protocol.SystemBIOSFor(protocol.System(system))
	if !ok || a.firmwareCard.Open || a.firmwareCard.Loading {
		return
	}
	content := a.systemBIOSCardLocked(spec)
	a.firmwareCard = firmwareCardState{Open: true, Gen: a.firmwareCard.Gen + 1, System: spec.System, FamilyLabel: spec.Name,
		CoreIDs: spec.Cores, Content: content, Focus: content.firstFocus()}
	a.refreshBIOSFilesLocked()
}

// openBIOSFilePickerLocked lists the places a BIOS file can be picked from,
// over the open card.
func (a *App) openBIOSFilePickerLocked() {
	if a.coreLibrary.Cancel != nil {
		a.coreLibrary.Cancel()
	}
	card := a.firmwareCard
	a.coreLibrary = coreLibraryState{Open: true, Gen: a.coreLibrary.Gen + 1, HardwareMode: biosFileMode, PickID: biosFileMode,
		Label: card.FamilyLabel, BIOSCores: slices.Clone(card.CoreIDs), Status: "Pick the file, zipped or not. FES copies it to its card."}
	a.coreLibrary.Files = a.corePickerRootsLocked()
	if a.nativeBIOS != nil {
		a.coreLibrary.Status = "Choose a file or ZIP in games, BIOS or firmware on the SD card."
	} else {
		a.refreshStorageRootsLocked()
	}
}

// biosPlaceRowsLocked are the network shares and USB drives the games
// folders are on, from their top, where a BIOS folder usually is.
func (a *App) biosPlaceRowsLocked() []FirmwarePickerRow {
	var rows []FirmwarePickerRow
	for _, library := range a.hostSettings.Libraries {
		mount, _, ok := gamesMountOf(library.Root)
		if ok && !slices.ContainsFunc(rows, func(r FirmwarePickerRow) bool { return r.Path == mount }) {
			rows = append(rows, FirmwarePickerRow{Name: a.gamesMountNameLocked(mount), Path: mount, Kind: firmwarePickerKindRoot, Selectable: true})
		}
	}
	return rows
}

// openBIOSFolderLocked lists a folder in the background: it may be on a
// share that takes a while.
func (a *App) openBIOSFolderLocked(path string) {
	s := &a.coreLibrary
	s.Status = "Reading the folder…"
	var rows []FirmwarePickerRow
	native := a.nativeBIOS
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		if native != nil {
			entries, err := native.BIOSDirectory(ctx, filepath.Clean(strings.TrimPrefix(path, "/")))
			if err != nil {
				return err
			}
			rows = firmwarePickerRows(path, entries, nil)
			if path == "/" {
				rows[0].Path = ""
			}
			return nil
		}
		var err error
		rows, err = listFirmwarePickerDir(path)
		return err
	}, func() {
		at := min(1, len(rows)-1) // past the way up
		for i := range rows {
			rows[i].Selectable = true
			// The BIOS folder is what the player is after.
			if rows[i].Kind == firmwarePickerKindDir && systems.IsBIOSFolderName(strings.TrimSuffix(rows[i].Name, "/")) {
				at = i
			}
		}
		if parent := filepath.Dir(path); parent == kitShareMountDir || parent == kitUSBGamesDir {
			rows[0].Path = "" // back to the list of places
		}
		s.Files, s.Path, s.Index = rows, filepath.Clean(path), at
		s.Status = "Pick the file, zipped or not. FES copies it to its card."
		if native != nil && len(rows) == 1 {
			s.Status = "No files here. Put your BIOS in games or BIOS on the data partition."
		}
	})
}

// addBIOSFileLocked asks the kit to save the selected file. The BIOS
// card stays under the picker and refreshes after a successful import.
func (a *App) addBIOSFileLocked(path string) {
	s := &a.coreLibrary
	if a.client == nil && a.nativeBIOS == nil {
		s.Status = "FES can't add files right now."
		return
	}
	client, native, cores := a.client, a.nativeBIOS, s.BIOSCores
	manager := a.driveManager
	if native == nil {
		manager = a.driveManagerLocked()
	}
	s.Status = "Copying " + filepath.Base(path) + "…"
	var names []string
	a.coreLibraryAsyncLocked(func(ctx context.Context) error {
		if native != nil {
			var err error
			names, err = native.AddBIOSFromCard(ctx, cores, strings.TrimPrefix(path, "/"))
			return err
		}
		file, size, name, err := openPickerFile(ctx, manager, client, path, hostclient.MaxBIOSFileBytes)
		if err != nil {
			return err
		}
		defer file.Close()
		names, err = client.AddBIOSFile(ctx, cores, name, size, file)
		return err
	}, func() {
		s.Open = false
		s.Gen++
		a.status = fmt.Sprintf("Added %s.", strings.Join(names, ", "))
		a.settingsStatus = a.status
		a.refreshBIOSFilesLocked()
		if card := a.firmwareCard; card.Open && card.System == "" {
			action := card.Action
			action.FirstUse = false
			a.closeFirmwareCardLocked()
			a.openFirmwareCardLocked(action)
		}
		if a.room != nil && !a.settingsOpen {
			a.room.Resume()
		}
	})
}
