// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestAmigaDiskSetCoreEntryDiscovery(t *testing.T) {
	ctx := context.Background()
	f := newProgramMenuFixtureContext(t, ctx, "")

	d1 := make([]byte, protocol.AdfBytes)
	d1[0] = 1
	d2 := make([]byte, protocol.AdfBytes)
	d2[0] = 2
	s1 := sha256.Sum256(d1)
	s2 := sha256.Sum256(d2)
	sha1 := hex.EncodeToString(s1[:])
	sha2 := hex.EncodeToString(s2[:])
	pkgID := strings.Repeat("a", 64)

	p1 := "fesdata3/games/amiga/Project-X SE (Disk 1 of 2).adf"
	p2 := "fesdata3/games/amiga/Project-X SE (Disk 2 of 2).adf"
	f.r.f.files.files[p1] = &fstest.MapFile{Data: d1}
	f.r.f.files.files[p2] = &fstest.MapFile{Data: d2}

	b := &ProgramBackend{
		service: f.s,
		entries: []ProgramEntry{
			{
				ID:     "project-x-se",
				Title:  "Project-X SE",
				System: "amiga",
				Request: packagestore.Request{
					PackageID: pkgID,
					Disk:      packagestore.TapeRequest{Path: p1, Size: protocol.AdfBytes},
				},
			},
		},
	}

	// Verify through hostclient.Client.CoreEntry so package ID and digest checks match Tenfoot.
	client := hostclient.NewClient("http://native.invalid", &http.Client{Transport: b})
	entry, err := client.CoreEntry(ctx, "project-x-se")
	if err != nil {
		t.Fatalf("hostclient.CoreEntry: %v", err)
	}
	if entry.PackageID != pkgID {
		t.Fatalf("entry.PackageID = %q, want %q", entry.PackageID, pkgID)
	}

	for _, unit := range []uint8{protocol.PcFloppyUnitA, protocol.PcFloppyUnitB} {
		slot, ok := entry.Slot(unit)
		if !ok {
			t.Fatalf("missing slot for unit %d in %+v", unit, entry.Media)
		}
		if slot.Role != protocol.FloppyRole || slot.MediaID != sha1 || len(slot.More) != 1 || slot.More[0].MediaID != sha2 {
			t.Fatalf("unexpected slot for unit %d: %+v", unit, slot)
		}
	}
}

func TestDescribeAmigaDiskProjectsNamesWithoutFabricatingPersistence(t *testing.T) {
	b := &ProgramBackend{
		amigaDisks: map[uint8]amigaInsertedDisk{
			protocol.PcFloppyUnitA: {
				name:       "Project-X SE (Disk 2 of 2).adf",
				generation: 3,
			},
			protocol.PcFloppyUnitB: {
				name:       "SaveDisk.adf",
				generation: 3,
			},
		},
	}
	pkg := &hostclient.SessionCorePackage{
		MediaUnits: []protocol.MediaUnitStatus{
			{Unit: protocol.PcFloppyUnitA, Interface: protocol.PcFloppyInterface(), State: protocol.MediaUnitReady},
			{Unit: protocol.PcFloppyUnitB, Interface: protocol.PcFloppyInterface(), State: protocol.MediaUnitReady},
		},
	}
	wire := map[string]any{}
	b.describeAmigaDisk(ProgramServiceStatus{State: ProgramRunning, Generation: 3}, pkg, wire)

	if pkg.MediaUnits[0].Persistence != nil || pkg.MediaUnits[1].Persistence != nil {
		t.Fatalf("describeAmigaDisk must not fabricate persistence: %+v", pkg.MediaUnits)
	}
	names, ok := wire["media_names"].(map[uint8]string)
	if !ok || names[protocol.PcFloppyUnitA] != "Project-X SE (Disk 2 of 2).adf" || names[protocol.PcFloppyUnitB] != "SaveDisk.adf" {
		t.Fatalf("unexpected media_names: %+v", wire["media_names"])
	}
}
