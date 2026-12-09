package tenfoot

import (
	"context"
	"fmt"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// settingsStorageState is Settings → Storage: the host library's stored media
// and the space on the card, read each time the section opens.
type settingsStorageState struct {
	loading bool
	loaded  bool
	failed  bool
	busy    bool
	// gen discards a reply that arrives after the section was opened again.
	gen   int
	usage hostclient.LibraryStorage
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
			unused = fmt.Sprintf("%s  ·  A again to remove", formatStorageSize(u.UnusedBytes))
		default:
			unused = fmt.Sprintf("%s  ·  %s", storageItems(u.UnusedObjects), formatStorageSize(u.UnusedBytes))
		}
	}
	return []SettingsRow{
		{ID: "storage-space", Label: "Card space", Value: space},
		{ID: "storage-media", Label: "Library media", Value: media},
		{ID: "storage-unused", Label: "Unused media", Value: unused},
	}
}

func (a *App) refreshSettingsStorageLocked() {
	if !a.settingsStorageAvailableLocked() {
		return
	}
	st := &a.storage
	st.gen++
	st.loading, st.failed = true, false
	gen, client, ctx := st.gen, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		usage, err := client.LibraryStorage(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.storage.gen != gen {
			return
		}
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
	if st.busy || !st.loaded || st.usage.UnusedObjects == 0 || !a.settingsStorageAvailableLocked() {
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
