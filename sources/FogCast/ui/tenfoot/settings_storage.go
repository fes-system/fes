package tenfoot

import (
	"context"
	"fmt"
	"math"
	"net"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// settingsStorageState is Settings → Storage: the host library's stored media
// and the space on the card, read each time the section opens.
type settingsStorageState struct {
	loading   bool
	loaded    bool
	failed    bool
	busy      bool
	expanding bool
	// restart is set when the last expand made a partition the kit only
	// uses after a restart.
	restart bool
	// gen discards a reply that arrives after the section was opened again.
	gen   int
	usage hostclient.LibraryStorage
	// page is the kit's LAN games page, when this host serves one.
	page hostclient.ContentPage
	// copies are the favourites kept on the card, nil on a host without
	// network shares.
	copies *hostclient.FavoriteCopies
	// programs are the ZX81 programs SAVE kept, newest first.
	programs []hostclient.SavedProgram
	// deleting is the saved program being deleted, "" when none.
	deleting string
}

// storageSavedRowPrefix starts a saved program's row ID; the rest is
// "<game id>/<media id>".
const storageSavedRowPrefix = "storage-saved-"

func storageSavedRowID(program hostclient.SavedProgram) string {
	return storageSavedRowPrefix + program.GameID + "/" + program.MediaID
}

// settingsStorageAvailableLocked lists Storage only where this launcher edits
// the host's library. A paired kit's listener serves no storage routes.
func (a *App) settingsStorageAvailableLocked() bool {
	return a.client != nil && a.client.Client != nil && a.settingsHostRowsLocked()
}

func (a *App) settingsStorageRowsLocked() []SettingsRow {
	st := &a.storage
	space, media, unused := "—", "—", "—"
	switch {
	case st.loading && !st.loaded:
		space, media, unused = "reading…", "reading…", "reading…"
	case st.failed && !st.loaded:
		space, media, unused = "unavailable", "unavailable", "unavailable"
	case st.loaded:
		u := st.usage
		if u.DiskTotalBytes > 0 {
			space = fmt.Sprintf("%s free of %s", formatStorageSize(u.DiskFreeBytes), formatStorageSize(u.DiskTotalBytes))
		} else if u.DataPartition != nil && u.DataPartition.Action == "create" {
			space = "no data partition"
		} else {
			space = "unknown"
		}
		media = fmt.Sprintf("%s  ·  %s", storageItems(u.MediaObjects), formatStorageSize(u.MediaBytes))
		switch {
		case st.busy:
			unused = "removing…"
		case u.UnusedObjects == 0:
			unused = "nothing to remove"
		case a.settingsConfirm == "storage-unused":
			unused = a.padHintLocked(fmt.Sprintf("%s  ·  A again to remove", formatStorageSize(u.UnusedBytes)))
		default:
			unused = fmt.Sprintf("%s  ·  %s", storageItems(u.UnusedObjects), formatStorageSize(u.UnusedBytes))
		}
	}
	rows := []SettingsRow{
		{ID: "storage-space", Label: "Card space", Value: space,
			Description: "How much room is left on the SD card for games, saves and downloads."},
		{ID: "storage-media", Label: "Files FES keeps", Value: media,
			Description: "Copies FES keeps itself: ROMs and disks you chose in a system's Set up, and saved programs. Games in your games folders are not counted here."},
		{ID: "storage-unused", Label: "Files nothing uses", Value: unused,
			Description: "Copies FES keeps that no game or system uses any more. " + a.padHintLocked("A removes them; your games folders are not touched.")},
	}
	for _, program := range st.programs {
		id := storageSavedRowID(program)
		value := fmt.Sprintf("%s  ·  %s", program.Machine, formatStorageSize(program.Size))
		switch {
		case st.deleting == id:
			value = "deleting…"
		case a.settingsConfirm == id:
			value = a.padHintLocked("A again to delete it")
		}
		rows = append(rows, SettingsRow{ID: id, Label: program.Name, Value: value,
			Description: "A program you saved on the " + program.Machine + " with SAVE. " + a.padHintLocked("A deletes it, after you press ") + a.padHintLocked("A once more to confirm; the cassette list no longer offers it.")})
	}
	if st.loaded && st.usage.DataPartition != nil && (st.usage.DataPartition.CanExpand || st.usage.DataPartition.BlockedReason != "") {
		dp := st.usage.DataPartition
		var expandVal string
		switch {
		case st.expanding:
			if dp.Action == "create" {
				expandVal = "creating…"
			} else {
				expandVal = "expanding…"
			}
		case !dp.CanExpand:
			expandVal = "blocked (" + dp.BlockedReason + ")"
		case a.settingsConfirm == "storage-expand":
			if dp.Action == "create" {
				expandVal = a.padHintLocked(fmt.Sprintf("create %s  ·  A again to confirm", formatStorageUint64(dp.TargetBytes)))
			} else {
				expandVal = a.padHintLocked(fmt.Sprintf("expand to %s  ·  A again to confirm", formatStorageUint64(dp.TargetBytes)))
			}
		default:
			if dp.Action == "create" {
				expandVal = fmt.Sprintf("create %s", formatStorageUint64(dp.TargetBytes))
			} else {
				expandVal = fmt.Sprintf("%s -> %s", formatStorageUint64(dp.CurrentBytes), formatStorageUint64(dp.TargetBytes))
			}
		}
		rows = append(rows, SettingsRow{ID: "storage-expand", Label: "Data partition", Value: expandVal,
			Description: "The part of the card where FES keeps saves and downloads. A grows it into empty space on the card."})
	}
	if st.copies != nil {
		rows = append(rows, SettingsRow{ID: "storage-favorite-copies", Label: "Copy favourites", Value: favoriteCopiesValue(*st.copies),
			Description: "Keeps a copy on the card of every favourite that is on a network share, so it starts fast and with the share off. A copy goes when the game is no longer a favourite."})
	}
	if st.page.Port != 0 {
		rows = append(rows, SettingsRow{ID: "storage-page", Label: "Games page", Value: a.contentPageValueLocked(),
			Description: "Open this address in a browser on your phone or computer to add or remove games and BIOS files."})
		if st.page.PINRequired != nil {
			pin := "On"
			if !*st.page.PINRequired {
				pin = "Off · anyone on your network can open it"
			}
			rows = append(rows, SettingsRow{ID: "storage-page-pin", Label: "Games page PIN", Value: pin,
				Description: "Whether the games page asks for its PIN before it lets anyone add or remove files."})
		}
	}
	return rows
}

func favoriteCopiesValue(copies hostclient.FavoriteCopies) string {
	value := "Off"
	if copies.Enabled {
		value = "On"
	}
	switch copies.Games {
	case 0:
	case 1:
		value += "  ·  1 game, " + formatStorageSize(copies.Bytes)
	default:
		value += fmt.Sprintf("  ·  %d games, %s", copies.Games, formatStorageSize(copies.Bytes))
	}
	if c := copies.Copying; c != nil {
		value += "  ·  copying"
		if c.TotalBytes > 0 {
			value += fmt.Sprintf(" %d%%", c.DoneBytes*100/c.TotalBytes)
		}
	}
	noSpace, failed := 0, 0
	for _, problem := range copies.Problems {
		if problem.Reason == "no_space" {
			noSpace++
		} else {
			failed++
		}
	}
	if noSpace > 0 {
		value += fmt.Sprintf("  ·  no room for %d", noSpace)
	}
	if failed > 0 {
		value += fmt.Sprintf("  ·  %d not copied yet", failed)
	}
	return value
}

// toggleFavoriteCopiesLocked turns the copying of favourites on or off.
func (a *App) toggleFavoriteCopiesLocked() {
	st := &a.storage
	if st.busy || st.copies == nil || !a.settingsStorageAvailableLocked() {
		return
	}
	enabled := !st.copies.Enabled
	st.busy = true
	st.gen++
	gen, client, ctx := st.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		copies, err := client.SetFavoriteCopies(ctx, enabled)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.storage.busy = false
		if a.storage.gen != gen {
			return
		}
		if err != nil {
			a.settingsStatus = "Couldn't change whether favourites are copied."
			a.status = a.settingsStatus
			return
		}
		a.storage.copies = &copies
	}()
}

// contentPageValueLocked is the address to open in a browser on the same
// network and the PIN that page asks for.
func (a *App) contentPageValueLocked() string {
	page := a.storage.page
	pin := "PIN " + page.PIN
	if !contentPagePINRequired(page) {
		pin = "no PIN"
	}
	address := contentPageURL(page, kitWiredAddressFrom(a.kitWiredStatusLocked()))
	if address == "" {
		return "no network  ·  " + pin
	}
	return address + "  ·  " + pin
}

func contentPagePINRequired(page hostclient.ContentPage) bool {
	return page.PINRequired == nil || *page.PINRequired
}

// contentPageURL is the page's address for a browser on the same network, or
// "" without a page or an address.
func contentPageURL(page hostclient.ContentPage, address string) string {
	if page.Port == 0 || address == "" {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", address, page.Port)
}

// toggleContentPagePINLocked turns the games page PIN off or back on.
func (a *App) toggleContentPagePINLocked() {
	st := &a.storage
	if st.busy || st.page.PINRequired == nil || !a.settingsStorageAvailableLocked() {
		return
	}
	required := !*st.page.PINRequired
	st.busy = true
	st.gen++
	gen, client, ctx := st.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		page, err := client.SetContentPagePIN(ctx, required)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.storage.busy = false
		if a.storage.gen != gen {
			return
		}
		if err != nil {
			a.settingsStatus = "Couldn't change the games page PIN."
			a.status = a.settingsStatus
			return
		}
		a.storage.page = page
		a.publishSetupStatusLocked(a.clockNowLocked())
	}()
}

// kitWiredAddressFrom parses the kit's IPv4 address from a wired-link status string.
func kitWiredAddressFrom(status string) string {
	_, address, ok := strings.Cut(status, "·")
	if !ok {
		return ""
	}
	address = strings.TrimSpace(address)
	if ip := net.ParseIP(address); ip == nil || ip.To4() == nil {
		return ""
	}
	return address
}

func (a *App) refreshSettingsStorageLocked() {
	if !a.settingsStorageAvailableLocked() {
		return
	}
	st := &a.storage
	st.gen++
	st.loading, st.failed = true, false
	gen, client, ctx, kit := st.gen, a.client, a.ctx, a.kitDisplay
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		usage, err := client.LibraryStorage(ctx)
		var page hostclient.ContentPage
		if kit {
			// Only the kit's own screen shows the PIN; a host without the
			// page answers 404 and the row stays hidden.
			page, _ = client.ContentPage(ctx)
		}
		var copies *hostclient.FavoriteCopies
		if got, err := client.FavoriteCopies(ctx); err == nil {
			copies = &got
		}
		// A host without saved programs answers 404: no rows.
		programs, _ := client.SavedPrograms(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.storage.gen != gen {
			return
		}
		a.storage.page, a.storage.copies, a.storage.programs = page, copies, programs
		a.storage.loading = false
		if err != nil {
			a.storage.failed = true
			return
		}
		a.storage.loaded, a.storage.usage = true, usage
	}()
}

// removeUnusedMediaLocked asks once, then removes every stored object that no
// title, ROM choice, expansion, disk set or saved program uses.
func (a *App) removeUnusedMediaLocked() {
	st := &a.storage
	if st.busy || st.expanding || !st.loaded || st.usage.UnusedObjects == 0 || !a.settingsStorageAvailableLocked() {
		return
	}
	if a.settingsConfirm != "storage-unused" {
		a.settingsConfirm = "storage-unused"
		return
	}
	a.settingsConfirm = ""
	st.busy = true
	st.gen++
	gen, client, ctx := st.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result, err := client.RemoveUnusedMedia(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.storage.busy = false
		if a.storage.gen != gen {
			return
		}
		if err != nil {
			a.settingsStatus = "Couldn't remove unused media. Stop play and retry."
			a.status = a.settingsStatus
			return
		}
		a.storage.loaded, a.storage.failed, a.storage.usage = true, false, result.Storage
		a.settingsStatus = fmt.Sprintf("Removed %s (%s). New imports reuse the space.", storageItems(result.DeletedObjects), formatStorageSize(result.DeletedBytes))
		a.status = a.settingsStatus
	}()
}

// deleteSavedProgramLocked asks once, then deletes the saved program on the
// row: its cassette-list entry, and its file when nothing else uses it.
func (a *App) deleteSavedProgramLocked(id string) {
	st := &a.storage
	if st.busy || st.expanding || st.deleting != "" || !a.settingsStorageAvailableLocked() {
		return
	}
	var program hostclient.SavedProgram
	found := false
	for _, p := range st.programs {
		if storageSavedRowID(p) == id {
			program, found = p, true
			break
		}
	}
	if !found {
		return
	}
	if a.settingsConfirm != id {
		a.settingsConfirm = id
		return
	}
	a.settingsConfirm = ""
	st.deleting = id
	st.gen++
	gen, client, ctx := st.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result, err := client.DeleteSavedProgram(ctx, program)
		var programs []hostclient.SavedProgram
		if err == nil {
			programs, _ = client.SavedPrograms(ctx)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.storage.deleting = ""
		if a.storage.gen != gen {
			return
		}
		if err != nil {
			a.settingsStatus = "Couldn't delete " + program.Name + ". Stop play and retry."
			a.status = a.settingsStatus
			return
		}
		a.storage.loaded, a.storage.failed, a.storage.usage = true, false, result.Storage
		a.storage.programs = programs
		a.settingsStatus = "Deleted " + program.Name + "."
		a.status = a.settingsStatus
	}()
}

// expandDataPartitionLocked asks once, then expands or creates the FESDATA3
// data partition on the kit SD card to fill the remaining disk space.
func (a *App) expandDataPartitionLocked() {
	st := &a.storage
	if st.busy || st.expanding || !st.loaded || st.usage.DataPartition == nil || !st.usage.DataPartition.CanExpand || !a.settingsStorageAvailableLocked() {
		return
	}
	if a.settingsConfirm != "storage-expand" {
		a.settingsConfirm = "storage-expand"
		return
	}
	a.settingsConfirm = ""
	a.startDataPartitionExpandLocked()
}

// startDataPartitionExpandLocked runs the expand Settings confirmed, or the
// one first-run setup starts on its own.
func (a *App) startDataPartitionExpandLocked() {
	st := &a.storage
	st.expanding = true
	st.gen++
	gen, client, ctx := st.gen, a.client, a.ctx
	targetBytes := st.usage.DataPartition.TargetBytes
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		result, err := client.ExpandDataPartition(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.storage.expanding = false
		if a.storage.gen != gen {
			return
		}
		if err != nil {
			a.settingsStatus = "Couldn't expand data partition. Stop play and retry."
			a.status = a.settingsStatus
			return
		}
		a.storage.loaded, a.storage.failed, a.storage.usage = true, false, result.Storage
		a.storage.restart = result.RebootRequired
		sizeBytes := targetBytes
		if result.Storage.DiskTotalBytes > 0 {
			sizeBytes = uint64(result.Storage.DiskTotalBytes)
		}
		switch {
		case result.RebootRequired:
			a.settingsStatus = "Data partition created. Reboot to use it for library storage."
		case result.Action == "create":
			a.settingsStatus = fmt.Sprintf("Data partition created (%s).", formatStorageUint64(sizeBytes))
		default:
			a.settingsStatus = fmt.Sprintf("Data partition expanded to %s.", formatStorageUint64(sizeBytes))
		}
		a.status = a.settingsStatus
	}()
}

func formatStorageUint64(n uint64) string {
	if n > math.MaxInt64 {
		return formatStorageSize(math.MaxInt64)
	}
	return formatStorageSize(int64(n))
}

func storageItems(n int64) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// formatStorageSize rounds a byte count to one decimal in binary units.
func formatStorageSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d bytes", size)
	}
	value, suffix := float64(size)/unit, "KiB"
	for _, next := range []string{"MiB", "GiB", "TiB"} {
		if value < unit {
			break
		}
		value, suffix = value/unit, next
	}
	if value >= 100 {
		return fmt.Sprintf("%.0f %s", value, suffix)
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}
