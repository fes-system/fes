package tenfoot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// setHost is a host library holding one C64 title, enough for choosing a
// set, adding a disk and reading the title back.
type setHost struct {
	mu    sync.Mutex
	entry hostclient.CoreEntry
	sets  []map[string]any
}

func (h *setHost) serve(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		base := "/api/v1/library/core-entries/" + h.entry.GameID
		switch {
		case r.URL.Path == "/api/v1/core-media":
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: hex.EncodeToString(sum[:]), Size: int64(len(body))})
		case r.URL.Path == base && r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(h.entry)
		case r.URL.Path == base+"/media":
			var req struct {
				Unit      uint8  `json:"unit"`
				MediaRole string `json:"media_role"`
				MediaID   string `json:"media_id"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			if req.MediaID == "" {
				h.entry.Media = nil
			} else {
				h.entry.Media = []hostclient.SlotMedia{{Unit: req.Unit, Role: req.MediaRole, MediaID: req.MediaID}}
			}
			json.NewEncoder(w).Encode(h.entry)
		case r.URL.Path == base+"/media-name":
			var req struct {
				Unit      uint8  `json:"unit"`
				MediaName string `json:"media_name"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			for i := range h.entry.Media {
				if h.entry.Media[i].Unit == req.Unit {
					h.entry.Media[i].Name = req.MediaName
				}
			}
			json.NewEncoder(w).Encode(h.entry)
		case r.URL.Path == base+"/media-set":
			var req struct {
				Unit     uint8                 `json:"unit"`
				Expected []string              `json:"expected_more_media"`
				More     []hostclient.SetMedia `json:"more_media"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			slot, _ := h.entry.Slot(req.Unit)
			if !reflect.DeepEqual(req.Expected, setIDs(slot.More)) {
				http.Error(w, `{"error":{"code":"STALE_REVISION"}}`, http.StatusConflict)
				return
			}
			h.sets = append(h.sets, map[string]any{"expected": req.Expected, "more": req.More})
			for i := range h.entry.Media {
				if h.entry.Media[i].Unit == req.Unit {
					h.entry.Media[i].More = req.More
					if len(h.entry.Media[i].More) == 0 {
						h.entry.Media[i].More = nil
					}
				}
			}
			json.NewEncoder(w).Encode(h.entry)
		case r.URL.Path == "/api/v1/games":
			io.WriteString(w, `{"games":[]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.Error(w, "unexpected", 500)
		}
	}))
}

func d64(t *testing.T, dir, name string, fill byte) (string, string) {
	t.Helper()
	data := make([]byte, protocol.C64DiskBytes)
	data[0] = fill
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return path, hex.EncodeToString(sum[:])
}

func TestChoosingOneDiskOfASetKeepsTheWholeSetThenAddDiskExtendsIt(t *testing.T) {
	pkg, prior := strings.Repeat("a", 64), strings.Repeat("b", 64)
	host := &setHost{entry: hostclient.CoreEntry{GameID: "copper", CoreID: "fes.c64", PackageID: pkg, Media: []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: prior}}}}
	server := host.serve(t)
	defer server.Close()
	dir := t.TempDir()
	p2, id2 := d64(t, dir, "Copper Canyon (Disk 2 of 2).d64", 2)
	_, id1 := d64(t, dir, "Copper Canyon (Disk 1 of 2).d64", 1)
	extra, id3 := d64(t, dir, "Copper Canyon Extras.d64", 3)
	capability := protocol.CoreMediaCapability{Role: "disk", MinBytes: protocol.C64DiskBytes, MaxBytes: protocol.C64DiskBytes, Extensions: []string{".d64"}}
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.coreLibrary = coreLibraryState{Open: true, Online: true, HardwareMode: "system-media", HardwareGameID: "copper", HardwarePackageID: pkg, ExpectedMediaID: prior, PickID: "media:disk",
		Setup: &hostclient.CoreSetup{Capabilities: protocol.CoreMediaCapabilities{Media: []protocol.CoreMediaCapability{capability}}}}
	a.coreLibraryDirLocked(dir)
	// Picking disk 2 still makes disk 1 the first disk.
	a.mu.Lock()
	a.importCoreLibraryFileLocked(p2)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	host.mu.Lock()
	got := host.entry
	host.mu.Unlock()
	want := []hostclient.SetMedia{{MediaID: id2, MediaName: "Copper Canyon (Disk 2 of 2).d64"}}
	slot, _ := got.Slot(0)
	if slot.MediaID != id1 || slot.Name != "Copper Canyon (Disk 1 of 2).d64" || !reflect.DeepEqual(slot.More, want) {
		t.Fatalf("set kept as %+v", got)
	}
	// Add disk puts a further file after the last disk. The picker is left
	// as opening it leaves it once the package read is done.
	a.mu.Lock()
	a.coreLibrary.AddDisk, a.coreLibrary.AddDiskRole, a.coreLibrary.ExpectedMediaID = true, "disk", id1
	a.coreLibrary.PickID = ""
	rows := a.coreLibraryRowsLocked()
	if len(rows) != 1 || rows[0].Kind != "media:0:disk" || a.coreLibrary.AddDiskRole != "disk" {
		a.mu.Unlock()
		t.Fatalf("add disk rows %+v status %q", rows, a.coreLibrary.Status)
	}
	a.coreLibrary.PickID = "media:disk"
	a.importCoreLibraryFileLocked(extra)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	host.mu.Lock()
	defer host.mu.Unlock()
	want = append(want, hostclient.SetMedia{MediaID: id3, MediaName: "Copper Canyon Extras.d64"})
	slot, _ = host.entry.Slot(0)
	if slot.MediaID != id1 || !reflect.DeepEqual(slot.More, want) {
		t.Fatalf("after add disk %+v (status %q)", host.entry, a.coreLibrary.Status)
	}
}

// Next disk sends the running machine the chosen set disk through the live
// media change, by its media ID and file name, and takes the reply.
func TestNextDiskPutsTheSetDiskInTheRunningMachine(t *testing.T) {
	h := newTapeHost(t)
	h.computerTape = true
	h.mediaName = "CANYON1.P"
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	launchTitle(app, h.zx81())
	waitFor(t, app, "running", func(s Snapshot) bool { return s.Session.State == "active" })
	disk2 := strings.Repeat("d", 64)
	app.mu.Lock()
	app.changeSessionDiskLocked(0, disk2, "CANYON2.P")
	app.mu.Unlock()
	waitFor(t, app, "disk changed", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return !app.diskChangeBusy && app.session.MediaName == "CANYON2.P"
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.replaces != 1 || h.lastMediaID != disk2 || h.lastName != "CANYON2.P" {
		t.Fatalf("live change replaces=%d id=%s name=%q", h.replaces, h.lastMediaID, h.lastName)
	}
}

// In the running machine's media picker, a set disk's row puts that disk in
// by its media ID and file name, as the kit's in-play route offers it.
func TestMediaPickerSetDiskRowPutsTheDiskIn(t *testing.T) {
	h := newTapeHost(t)
	h.computerTape = true
	h.mediaName = "CANYON1.P"
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	launchTitle(app, h.zx81())
	waitFor(t, app, "running", func(s Snapshot) bool { return s.Session.State == "active" })
	disk2 := strings.Repeat("d", 64)
	app.mu.Lock()
	app.tapePickerOpen, app.tapePickerSession = true, app.session
	app.startSetDiskArmLocked(TapePickerRow{Kind: tapePickerKindSetDisk, SetMediaID: disk2, SetMediaName: "CANYON2.P"})
	app.mu.Unlock()
	waitFor(t, app, "disk in", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return !app.tapePickerBusy && app.session.MediaName == "CANYON2.P"
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.replaces != 1 || h.lastMediaID != disk2 || h.lastName != "CANYON2.P" {
		t.Fatalf("live change replaces=%d id=%s name=%q", h.replaces, h.lastMediaID, h.lastName)
	}
}

// Opening the running machine's media picker on a Spectrum-style deck, which
// is removable media but not the ZX81 live tape, lists the game's set with
// the next tape focused (Kit B HIL R3, 21 Nov 2026).
func TestMediaPickerListsTheRunningSetOnASpectrumDeck(t *testing.T) {
	h := newTapeHost(t)
	h.spectrumTape = true
	h.mediaName = "Game (Tape 1 of 2).tap"
	h.setEntry = &hostclient.CoreEntry{GameID: "fpga-zx81", CoreID: "fes.spectrum", PackageID: h.pkg, Media: []hostclient.SlotMedia{{
		Unit: 0, Role: "cassette", MediaID: strings.Repeat("1", 64), Name: "Game (Tape 1 of 2).tap",
		More: []hostclient.SetMedia{{MediaID: strings.Repeat("2", 64), MediaName: "Game (Tape 2 of 2).tap"}},
	}}}
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	launchTitle(app, h.zx81())
	waitFor(t, app, "running", func(s Snapshot) bool { return s.Session.State == "active" })
	// The kit's in-play route ends here (openPlayingHardwareRoomLocked).
	app.mu.Lock()
	app.openTapePickerLocked()
	opened := app.tapePickerOpen
	app.mu.Unlock()
	if !opened {
		t.Fatalf("picker did not open: %q", app.Snapshot().Status)
	}
	snap := waitFor(t, app, "set rows", func(s Snapshot) bool {
		if !s.TapePicker.Open {
			return false
		}
		for _, row := range s.TapePicker.Rows {
			if strings.HasPrefix(row.Name, "Tape 2 of 2") {
				return true
			}
		}
		return false
	})
	if got := snap.TapePicker.Rows[snap.TapePicker.Index].Name; !strings.HasPrefix(got, "Tape 2 of 2 · Game (Tape 2 of 2).tap") {
		t.Fatalf("focus on %q, want the next tape; rows %+v", got, snap.TapePicker.Rows)
	}
	found := false
	for _, row := range snap.TapePicker.Rows {
		found = found || row.Name == "Tape 1 of 2 · Game (Tape 1 of 2).tap · In the drive"
	}
	if !found {
		t.Fatalf("tape 1 is not marked in the drive: %+v", snap.TapePicker.Rows)
	}
}

func startTapeSet(t *testing.T, more ...hostclient.SetMedia) (*tapeHost, *App) {
	t.Helper()
	h := newTapeHost(t)
	h.spectrumTape = true
	h.mediaName = "Game (Tape 1 of 2).tap"
	h.setEntry = &hostclient.CoreEntry{GameID: "fpga-zx81", CoreID: "fes.spectrum", PackageID: h.pkg, Media: []hostclient.SlotMedia{{
		Unit: 0, Role: "cassette", MediaID: strings.Repeat("1", 64), Name: "Game (Tape 1 of 2).tap", More: more,
	}}}
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	launchTitle(app, h.zx81())
	waitFor(t, app, "running", func(s Snapshot) bool { return s.Session.State == "active" })
	return h, app
}

func holdShift(app *App) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.playKeyHeld == nil {
		app.playKeyHeld = map[physicalPlayKey]bool{}
	}
	app.playKeyHeld[physicalPlayKey{source: -1, key: playHeldKey("", 0xe1)}] = true
}

// Shift+F12 steps through the title's set without opening the menu, and starts
// again after the last one.
func TestShiftF12PutsInTheNextDisk(t *testing.T) {
	h, app := startTapeSet(t, hostclient.SetMedia{MediaID: strings.Repeat("2", 64), MediaName: "Game (Tape 2 of 2).tap"})
	holdShift(app)
	for i, want := range []string{"Tape 2 of 2", "Tape 1 of 2", "Tape 2 of 2"} {
		if i < 2 {
			app.HandlePlayHIDScancode("f12", hidKeyboardF12, true, time.Now())
			app.HandlePlayHIDScancode("f12", hidKeyboardF12, false, time.Now())
		} else { // FesOS sends the command
			app.Press(CommandFromKey("shift-f12"), time.Now())
		}
		waitFor(t, app, want, func(Snapshot) bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			return !app.diskChangeBusy && app.diskNotice == want+" is in." && app.session.MediaName == "Game ("+want+").tap"
		})
		if s := app.Snapshot(); s.TapePicker.Open || s.Room.DuringPlay {
			t.Fatal("the menu opened")
		}
		h.mu.Lock()
		if h.replaces != i+1 {
			t.Fatalf("%d changes after press %d", h.replaces, i+1)
		}
		h.mu.Unlock()
	}
}

func TestShiftF12WithoutASetOpensTheMenu(t *testing.T) {
	dir := t.TempDir()
	app := startEmptyZX81Kit(t, dir)
	holdShift(app)
	app.HandlePlayHIDScancode("f12", hidKeyboardF12, true, time.Now())
	assertEmptyLibrarySelector(t, app, dir)
}
