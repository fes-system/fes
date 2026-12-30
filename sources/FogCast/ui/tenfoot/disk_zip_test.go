package tenfoot

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// zipOf writes a zip whose members each hold their own name.
func zipOf(t *testing.T, name string, members ...string) string {
	t.Helper()
	files := map[string]string{}
	for _, m := range members {
		files[m] = m
	}
	return writeZip(t, name, files)
}

func writeZip(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for m, content := range files {
		f, err := w.Create(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func mediaIDOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestDiskNamesPutTheStartingDiskFirst(t *testing.T) {
	for _, want := range [][]string{
		{"Game (Europe) (Disk 1).ipf", "Game (Europe) (Disk 2).ipf", "Game (Europe) (Disk 10).ipf"},
		{"Game (Disk 1 of 2).adf", "Game (Disk 2 of 2).adf"},
		{"Game (Germany) (AGA) (Disk A).ipf", "Game (Germany) (AGA) (Disk B).ipf"},
		{"Game (Europe) (Program Disk).ipf", "Game (Europe) (Data Disk).ipf"},
		{"Game (Program Disk).ipf", "Game (Data Disk 1).ipf", "Game (Data Disk 2).ipf"},
		{"Game (Boot Disk).ipf", "Game (Disk 00).ipf", "Game (Disk 01).ipf"},
		{"Game (Main Disk).ipf", "Game (Disk 1).ipf", "Game (Disk 2).ipf"},
		{"Game (Startup, Dual Play).ipf", "Game (Disk 2).ipf", "Game (Save Disk).ipf"},
		{"Game (Start-Up Disk).ipf", "Game (Animations Disk).ipf"},
		// "Game" in a title says nothing about the disk.
		{"Board Game 2.adf", "Board Game 10.adf"},
	} {
		got := slices.Clone(want)
		for range 5 {
			rand.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
			slices.SortStableFunc(got, compareDiskNames)
			if !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		}
	}
}

// amigaDrive is DF0: of a package that plays raw tracks.
func amigaDrive() protocol.CoreMediaCapability {
	unit := protocol.PcFloppyUnitA
	return protocol.CoreMediaCapability{Role: protocol.FloppyRole, Unit: &unit, MinBytes: protocol.AdfBytes, MaxBytes: protocol.TrackImageBytes,
		Extensions: protocol.PcFloppyExtensions(protocol.AmigaDisks)}
}

func zipSetupApp(t *testing.T, more ...hostclient.SetMedia) (*App, *setHost) {
	t.Helper()
	pkg, prior := strings.Repeat("a", 64), strings.Repeat("b", 64)
	host := &setHost{entry: hostclient.CoreEntry{GameID: "frontier", CoreID: "fes.amiga", PackageID: pkg,
		Media: []hostclient.SlotMedia{{Unit: protocol.PcFloppyUnitA, Role: protocol.FloppyRole, MediaID: prior, More: more}}}}
	server := host.serve(t)
	t.Cleanup(server.Close)
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	capability := amigaDrive()
	a.coreLibrary = coreLibraryState{Open: true, Online: true, HardwareMode: "system-media", HardwareGameID: "frontier", HardwarePackageID: pkg,
		ExpectedMediaID: prior, ExpectedMediaUnit: protocol.PcFloppyUnitA, PickID: slotPickID(protocol.PcFloppyUnitA, protocol.FloppyRole),
		Setup: &hostclient.CoreSetup{Capabilities: protocol.CoreMediaCapabilities{Media: []protocol.CoreMediaCapability{capability}}}}
	return a, host
}

func pickCoreLibraryFile(t *testing.T, a *App, path string) string {
	t.Helper()
	a.mu.Lock()
	a.importCoreLibraryFileLocked(path)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.coreLibrary.Status
}

func TestChoosingAZipKeepsItsDisksAsASet(t *testing.T) {
	a, host := zipSetupApp(t)
	data, program := "Frontier (Europe) (Data Disk).ipf", "Frontier (Europe) (Program Disk).ipf"
	status := pickCoreLibraryFile(t, a, zipOf(t, "Frontier.zip", data, "docs/readme.txt", "__MACOSX/._"+data, program))
	host.mu.Lock()
	defer host.mu.Unlock()
	slot, _ := host.entry.Slot(protocol.PcFloppyUnitA)
	want := []hostclient.SetMedia{{MediaID: mediaIDOf(data), MediaName: data}}
	if slot.MediaID != mediaIDOf(program) || slot.Name != program || !reflect.DeepEqual(slot.More, want) {
		t.Fatalf("zip kept as %+v (status %q)", slot, status)
	}
	if !strings.Contains(status, "All 2 disks") {
		t.Fatalf("status %q", status)
	}
}

func TestChoosingAZipWithOneDisk(t *testing.T) {
	a, host := zipSetupApp(t)
	name := "Gods (Europe).ipf"
	status := pickCoreLibraryFile(t, a, zipOf(t, "Gods.zip", name))
	host.mu.Lock()
	defer host.mu.Unlock()
	slot, _ := host.entry.Slot(protocol.PcFloppyUnitA)
	if slot.MediaID != mediaIDOf(name) || slot.Name != name || len(slot.More) != 0 {
		t.Fatalf("zip kept as %+v (status %q)", slot, status)
	}
}

// The library keeps equal disks once, and refuses a set with one twice.
func TestEqualDisksOfAZipCountOnce(t *testing.T) {
	a, host := zipSetupApp(t)
	status := pickCoreLibraryFile(t, a, writeZip(t, "Game.zip", map[string]string{
		"Game (Disk 1).ipf": "game", "Game (Disk 2).ipf": "blank", "Game (Disk 3).ipf": "blank"}))
	host.mu.Lock()
	defer host.mu.Unlock()
	slot, _ := host.entry.Slot(protocol.PcFloppyUnitA)
	want := []hostclient.SetMedia{{MediaID: mediaIDOf("blank"), MediaName: "Game (Disk 2).ipf"}}
	if slot.MediaID != mediaIDOf("game") || !reflect.DeepEqual(slot.More, want) {
		t.Fatalf("zip kept as %+v (status %q)", slot, status)
	}
}

func TestAZipThatFitsNoDriveChangesNothing(t *testing.T) {
	many := make([]string, maxSetDisks+1)
	for i := range many {
		many[i] = fmt.Sprintf("Biing (Disk %02d).ipf", i+1)
	}
	for want, members := range map[string][]string{
		"holds no disk": {"readme.txt", "tape.tap"},
		"17 disks":      many,
	} {
		a, host := zipSetupApp(t)
		status := pickCoreLibraryFile(t, a, zipOf(t, "bad.zip", members...))
		host.mu.Lock()
		slot, _ := host.entry.Slot(protocol.PcFloppyUnitA)
		host.mu.Unlock()
		if slot.MediaID != strings.Repeat("b", 64) || !strings.Contains(status, want) {
			t.Fatalf("%s: slot %+v status %q", want, slot, status)
		}
	}
}

// Zips that are numbered as one set may together hold too many disks.
func TestZipsOfOneSetTogetherHoldASetAtMost(t *testing.T) {
	a, host := zipSetupApp(t)
	var rows []FirmwarePickerRow
	for part := 1; part <= 2; part++ {
		var members []string
		for i := range maxSetDisks/2 + 1 {
			members = append(members, fmt.Sprintf("Part %d (Disk %d).ipf", part, i+1))
		}
		name := fmt.Sprintf("Game (Disk %d).zip", part)
		rows = append(rows, FirmwarePickerRow{Name: name, Path: zipOf(t, name, members...), Kind: firmwarePickerKindFile})
	}
	a.coreLibrary.Files = rows
	status := pickCoreLibraryFile(t, a, rows[0].Path)
	host.mu.Lock()
	defer host.mu.Unlock()
	if slot, _ := host.entry.Slot(protocol.PcFloppyUnitA); slot.MediaID != strings.Repeat("b", 64) || !strings.Contains(status, "more disks") {
		t.Fatalf("slot %+v status %q", slot, status)
	}
}

func TestANewGameKeepsTheFloppiesOfAZip(t *testing.T) {
	a, _ := zipSetupApp(t)
	a.coreLibrary.HardwareMode = ""
	status := pickCoreLibraryFile(t, a, zipOf(t, "Game.zip", "Game (Disk 2).ipf", "Game (Disk 1).ipf"))
	a.mu.Lock()
	defer a.mu.Unlock()
	picked := a.coreLibrary.MediaByUnit[protocol.PcFloppyUnitA]
	if picked.MediaID != mediaIDOf("Game (Disk 1).ipf") || len(picked.Disks) != 2 || picked.Disks[1].Name != "Game (Disk 2).ipf" {
		t.Fatalf("picked %+v status %q", picked, status)
	}
}

func TestAddDiskTakesEveryDiskOfAZip(t *testing.T) {
	first := hostclient.SetMedia{MediaID: strings.Repeat("c", 64), MediaName: "Second.adf"}
	a, host := zipSetupApp(t, first)
	a.coreLibrary.AddDisk, a.coreLibrary.AddDiskRole, a.coreLibrary.AddDiskUnit = true, protocol.FloppyRole, protocol.PcFloppyUnitA
	path := zipOf(t, "Extras.zip", "Extras (Disk 2).ipf", "Extras (Disk 1).ipf")
	status := pickCoreLibraryFile(t, a, path)
	host.mu.Lock()
	defer host.mu.Unlock()
	slot, _ := host.entry.Slot(protocol.PcFloppyUnitA)
	want := []hostclient.SetMedia{first,
		{MediaID: mediaIDOf("Extras (Disk 1).ipf"), MediaName: "Extras (Disk 1).ipf"},
		{MediaID: mediaIDOf("Extras (Disk 2).ipf"), MediaName: "Extras (Disk 2).ipf"}}
	if !reflect.DeepEqual(slot.More, want) || !strings.Contains(status, "Added 2 disks") {
		t.Fatalf("set %+v status %q", slot.More, status)
	}
}
