// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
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
					Disk: packagestore.TapeRequest{Path: p1, Size: protocol.AdfBytes},
				},
			},
		},
	}

	resp := doBackendReq(t, b, http.MethodGet, "/api/v1/library/core-entries/project-x-se", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET core-entries status = %d", resp.StatusCode)
	}
	var entry hostclient.CoreEntry
	if err := json.NewDecoder(resp.Body).Decode(&entry); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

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

func TestDescribeAmigaDiskProjectsPersistenceAndNames(t *testing.T) {
	b := &ProgramBackend{
		amigaDisks: map[uint8]amigaInsertedDisk{
			protocol.PcFloppyUnitA: {
				name:        "Project-X SE (Disk 2 of 2).adf",
				gameID:      "project-x-se",
				baseMediaID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				generation:  3,
			},
			protocol.PcFloppyUnitB: {
				name:           "SaveDisk.adf",
				gameID:         "project-x-se",
				baseMediaID:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				writeProtected: true,
				generation:     3,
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

	if pkg.MediaUnits[0].Persistence == nil || !pkg.MediaUnits[0].Persistence.Valid() ||
		pkg.MediaUnits[0].Persistence.GameID != "project-x-se" {
		t.Fatalf("DF0 persistence = %+v", pkg.MediaUnits[0].Persistence)
	}
	if pkg.MediaUnits[1].Persistence != nil {
		t.Fatalf("write-protected DF1 should omit persistence, got %+v", pkg.MediaUnits[1].Persistence)
	}
	names, ok := wire["media_names"].(map[uint8]string)
	if !ok || names[protocol.PcFloppyUnitA] != "Project-X SE (Disk 2 of 2).adf" || names[protocol.PcFloppyUnitB] != "SaveDisk.adf" {
		t.Fatalf("unexpected media_names: %+v", wire["media_names"])
	}
}
