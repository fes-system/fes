package rooms

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestHomeDrawHardBudgetStays48ms(t *testing.T) {
	b := DefaultBudget()
	if b.Frame != 12*time.Millisecond {
		t.Fatalf("frame budget %s", b.Frame)
	}
	hard := b.Frame * callbackHardLimitFactor
	if hard != 48*time.Millisecond {
		t.Fatalf("hard budget %s", hard)
	}
}

type c64Host struct {
	fakeServices
	hardwareMu    sync.Mutex
	snap          hostclient.HardwareSnapshot
	hardwareErr   error
	hardwareReads int
}

type c64ServicesWithEmptyHardware struct {
	Services
}

func (c64ServicesWithEmptyHardware) Hardware(context.Context) (hostclient.HardwareSnapshot, error) {
	return hostclient.HardwareSnapshot{}, nil
}

func (c64ServicesWithEmptyHardware) SelectCoreEntryExpansion(context.Context, string, string, string, string) (hostclient.CoreEntryExpansion, error) {
	return hostclient.CoreEntryExpansion{}, nil
}

func (h *c64Host) setHardwareSnapshot(snap hostclient.HardwareSnapshot) {
	h.hardwareMu.Lock()
	defer h.hardwareMu.Unlock()
	h.snap = snap
}

func (h *c64Host) Hardware(context.Context) (hostclient.HardwareSnapshot, error) {
	h.hardwareMu.Lock()
	defer h.hardwareMu.Unlock()
	h.hardwareReads++
	return h.snap, h.hardwareErr
}

func (h *c64Host) SelectCoreEntryExpansion(context.Context, string, string, string, string) (hostclient.CoreEntryExpansion, error) {
	return hostclient.CoreEntryExpansion{}, nil
}

func c64DiskSession(gameID string) *hostclient.SessionResult {
	disk := protocol.C64DiskInterface()
	return &hostclient.SessionResult{
		ID: "c64-session", Target: "kit", TargetID: "a", State: "active", GameID: gameID,
		CorePackage: &hostclient.SessionCorePackage{
			PackageID:  strings.Repeat("ab", 32),
			Generation: 7,
			ABI:        hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1, Minor: 0},
			ActiveInterfaces: []hostclient.SessionCoreInterface{{
				ID: disk.ID, Major: disk.Major, Minor: disk.Minor,
			}},
			MediaUnits: []protocol.MediaUnitStatus{{
				Unit:       protocol.C64DiskUnit,
				Interface:  disk,
				MinBytes:   uint32(protocol.C64DiskBytes),
				MaxBytes:   uint32(protocol.C64DiskBytes),
				ChunkBytes: protocol.ComputerMediaChunkBytes,
				State:      protocol.MediaUnitEmpty,
			}},
		},
	}
}

func preparedComputer(id, title, coreID string) hostclient.Game {
	return hostclient.Game{
		ID: id, Title: title, System: "fpga", CoreID: coreID,
		State: "available", RootOnline: true, Launchable: true,
	}
}

// A port's catalog presentation names no media and no hint. The workbench
// opens over its running game all the same (it failed on a DE25 kit when
// Select was pressed in a Game Boy game).
// amigaPresentations adds an Amiga, whose media profile takes .adf disks.
func amigaPresentations() []corecatalog.CoreV2 {
	out := append(coreinfotest.Cores(), corecatalog.CoreV2{
		CoreID: "fes.amiga", Label: "Amiga 500", System: "amiga", FamilyID: "fes.amiga",
		CoreClass:    corecatalog.ClassComputer,
		MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".adf"}},
		Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Mark: "A500", Model: "A500", Media: "Disk .adf"},
	})
	coreinfo.SortPresented(out)
	return out
}

// An Amiga's floppy slot carries its own drive name.
func TestAmigaFloppySlotsNameTheirDrives(t *testing.T) {
	game := preparedComputer("two-disks", "Two disks", "fes.amiga")
	game.PackageID = strings.Repeat("a", 64)
	df0, df1 := strings.Repeat("2", 64), strings.Repeat("3", 64)
	game.Media = []hostclient.SlotMedia{
		{Unit: 1, Role: "floppy", MediaID: df0},
		{Unit: 2, Role: "floppy", MediaID: df1},
	}
	svc := c64ServicesWithEmptyHardware{Services: &fakeServices{games: []hostclient.Game{game}}}
	r := newRoom(t, examplePack(t, "example.core"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: game.ID, InitialCoreID: "fes.amiga",
		CorePresentations: amigaPresentations,
	})
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, coreScreenSettled)
	r.Input("details")
	frame := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Choose a disk for DF0:\n") })
	text := frameText(frame)
	if !strings.Contains(text, "Choose a disk for DF1:\n") || strings.Contains(text, "Floppy A") || strings.Contains(text, "Floppy B") {
		t.Fatalf("the menu does not name the Amiga's drives:\n%s", text)
	}
}
