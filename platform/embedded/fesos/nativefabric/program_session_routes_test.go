// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type noopProgramInputPolling struct{}

func (noopProgramInputPolling) PausePolling(context.Context) error  { return nil }
func (noopProgramInputPolling) ResumePolling(context.Context) error { return nil }

func TestSessionRoutesValidationAndLivePersistence(t *testing.T) {
	ctx, r, target, pcxtPort, _, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)

	floppy := bytes.Repeat([]byte{0x42}, int(cg.FesComputerPcxtFloppyBytes))
	floppySum := fmt.Sprintf("%x", sha256.Sum256(floppy))
	romIn, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: pcxtPkg,
		ROM:     pcxtROM,
		InitialMedia: &corepackage.InitialMedia{
			GameID:      "pcxt-routes",
			BaseMediaID: floppySum,
			Unit:        0,
			Bytes:       floppy,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stLoad, apiErr := target.LoadLibraryCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), pcxtPkgID)
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil {
		t.Fatalf("LoadLibraryCore failed: st=%+v err=%v", stLoad, apiErr)
	}

	b := target.backend
	b.play = programPlay{
		ID:         "session-1",
		Game:       "pcxt-routes",
		Target:     "de25-nano",
		TargetID:   "0123456789abcdef",
		PackageID:  pcxtPkgID,
		Generation: stLoad.CorePackage.Generation,
	}
	b.amigaDisks = map[uint8]amigaInsertedDisk{
		0: {name: "Disk 1.adf", generation: b.play.Generation},
	}

	setUnitHeaders := func(req *http.Request, unit uint8, gen uint64, sessID string) {
		mb := protocol.MediaUnitBinding{
			PackageID:  pcxtPkgID,
			Generation: gen,
			Unit:       unit,
			Target:     b.play.Target,
			TargetID:   b.play.TargetID,
		}
		mb.SetHeaders(req.Header)
		req.Header.Set(protocol.HostSessionIDHeader, sessID)
	}
	setDevHeaders := func(req *http.Request, gen uint64, sessID string) {
		db := protocol.DevelopmentMediaBinding{
			PackageID:  pcxtPkgID,
			Generation: gen,
			Target:     b.play.Target,
			TargetID:   b.play.TargetID,
		}
		db.SetHeaders(req.Header)
		if sessID != "" {
			req.Header.Set(protocol.HostSessionIDHeader, sessID)
		}
	}

	// 1. disk/save rejects non-empty body (400) and stale session (409).
	badSave := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/disk/save", bytes.NewBufferString("x"))
	setUnitHeaders(badSave, 0, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(badSave); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disk/save non-empty body: resp=%v err=%v, want 400", resp, err)
	}
	staleSave := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/disk/save", nil)
	setUnitHeaders(staleSave, 0, b.play.Generation+1, b.play.ID)
	if resp, err := b.RoundTrip(staleSave); err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("disk/save stale generation: resp=%v err=%v, want 409", resp, err)
	}

	// 2. disk/save persists dirty unit 0 and returns updated session snapshot.
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xab
	saveReq := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/disk/save", nil)
	setUnitHeaders(saveReq, 0, b.play.Generation, b.play.ID)
	saveResp, err := b.RoundTrip(saveReq)
	if err != nil || saveResp.StatusCode != http.StatusOK {
		t.Fatalf("disk/save valid: resp=%v err=%v, want 200", saveResp, err)
	}
	var savedSnap map[string]any
	if err := json.NewDecoder(saveResp.Body).Decode(&savedSnap); err != nil {
		t.Fatalf("decode disk/save response: %v", err)
	}
	saveResp.Body.Close()
	if savedSnap["state"] != "active" {
		t.Fatalf("disk/save snapshot state = %v, want active", savedSnap["state"])
	}
	if pcxtPort.mediaUnits[0].dirty {
		t.Fatalf("expected disk/save to clear dirty flag")
	}
	if r.f.s.state.mediaUnits[0].revision == "" || r.f.s.state.mediaUnits[0].revision == protocol.MediaRecordAbsent {
		t.Fatalf("expected disk/save to record revision, got %q", r.f.s.state.mediaUnits[0].revision)
	}

	// 3. disk/eject rejects non-PC floppy unit 0 (400) and stale session on unit 1 (409).
	badEject := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/disk/eject", nil)
	setUnitHeaders(badEject, 0, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(badEject); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disk/eject unit 0: resp=%v err=%v, want 400", resp, err)
	}
	staleEject := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/disk/eject", nil)
	setUnitHeaders(staleEject, protocol.PcFloppyUnitA, b.play.Generation+1, b.play.ID)
	if resp, err := b.RoundTrip(staleEject); err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("disk/eject stale generation: resp=%v err=%v, want 409", resp, err)
	}

	// 4. cd/insert and cd/eject reject wrong unit (400) and stale session (409).
	badCDInsert := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/cd/insert", bytes.NewBufferString(`{"game_id":"cd-game","media_id":"`+floppySum+`"}`))
	badCDInsert.Header.Set("Content-Type", "application/json")
	setUnitHeaders(badCDInsert, 0, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(badCDInsert); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cd/insert unit 0: resp=%v err=%v, want 400", resp, err)
	}
	staleCDInsert := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/cd/insert", bytes.NewBufferString(`{"game_id":"cd-game","media_id":"`+floppySum+`"}`))
	staleCDInsert.Header.Set("Content-Type", "application/json")
	setUnitHeaders(staleCDInsert, protocol.AtapiCdUnit, b.play.Generation+1, b.play.ID)
	if resp, err := b.RoundTrip(staleCDInsert); err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("cd/insert stale generation: resp=%v err=%v, want 409", resp, err)
	}
	missingCDInsert := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/cd/insert", bytes.NewBufferString(`{"game_id":"missing-cd","media_id":"`+floppySum+`"}`))
	missingCDInsert.Header.Set("Content-Type", "application/json")
	setUnitHeaders(missingCDInsert, protocol.AtapiCdUnit, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(missingCDInsert); err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cd/insert missing game: resp=%v err=%v, want 404", resp, err)
	}
	badCD := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/cd/eject", nil)
	setUnitHeaders(badCD, 0, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(badCD); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("cd/eject unit 0: resp=%v err=%v, want 400", resp, err)
	}
	staleCD := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/cd/eject", nil)
	setUnitHeaders(staleCD, protocol.AtapiCdUnit, b.play.Generation+1, b.play.ID)
	if resp, err := b.RoundTrip(staleCD); err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("cd/eject stale generation: resp=%v err=%v, want 409", resp, err)
	}

	// 5. core-options rejects bad JSON / Reset / GameID (400) and non-MiSTer session (409).
	badOpts := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/core-options", bytes.NewBufferString(`{"reset":true,"set":{"id":1,"value":0}}`))
	badOpts.Header.Set("Content-Type", "application/json")
	setDevHeaders(badOpts, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(badOpts); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("core-options reset: resp=%v err=%v, want 400", resp, err)
	}
	nonMisterOpts := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/core-options", bytes.NewBufferString(`{}`))
	nonMisterOpts.Header.Set("Content-Type", "application/json")
	setDevHeaders(nonMisterOpts, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(nonMisterOpts); err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("core-options non-MiSTer session: resp=%v err=%v, want 409", resp, err)
	}

	// 6. live-media/clear rejects unknown field (400) and clears unit 0 + amigaDisks[0] (200).
	badClear := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/live-media/clear", bytes.NewBufferString(`{"unit":0,"extra":1}`))
	badClear.Header.Set("Content-Type", "application/json")
	setDevHeaders(badClear, b.play.Generation, b.play.ID)
	if resp, err := b.RoundTrip(badClear); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("live-media/clear extra field: resp=%v err=%v, want 400", resp, err)
	}
	clearReq := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/live-media/clear", bytes.NewBufferString(`{"unit":0}`))
	clearReq.Header.Set("Content-Type", "application/json")
	setDevHeaders(clearReq, b.play.Generation, b.play.ID)
	clearResp, err := b.RoundTrip(clearReq)
	if err != nil || clearResp.StatusCode != http.StatusOK {
		t.Fatalf("live-media/clear valid: resp=%v err=%v, want 200", clearResp, err)
	}
	clearResp.Body.Close()
	if _, stillNamed := b.amigaDisks[0]; stillNamed {
		t.Fatalf("expected live-media/clear to clear inserted disk name for unit 0")
	}
	if r.f.s.state.mediaUnits[0].mounted {
		t.Fatalf("expected live-media/clear to eject unit 0")
	}
}

func TestSessionCdInsertClosesDiscWhenInputPauseFails(t *testing.T) {
	ctx, r, target, _, _, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)
	floppy := bytes.Repeat([]byte{0x42}, int(cg.FesComputerPcxtFloppyBytes))
	floppySum := fmt.Sprintf("%x", sha256.Sum256(floppy))
	romIn, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: pcxtPkg,
		ROM:     pcxtROM,
		InitialMedia: &corepackage.InitialMedia{
			GameID:      "pcxt-cd-close",
			BaseMediaID: floppySum,
			Unit:        0,
			Bytes:       floppy,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stLoad, apiErr := target.LoadLibraryCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), pcxtPkgID)
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil {
		t.Fatalf("LoadLibraryCore failed: st=%+v err=%v", stLoad, apiErr)
	}

	iso := bytes.Repeat([]byte{0x5a}, 2048)
	sourceKey := fmt.Sprintf("%x", sha256.Sum256([]byte("cd-insert-close-source")))
	status, err := r.f.s.state.store.StageDiscImage(ctx, sourceKey, int64(len(iso)), bytes.NewReader(iso))
	if err != nil {
		t.Fatalf("StageDiscImage: %v", err)
	}
	isoPath := r.f.s.state.store.DiskImagePath(status.SHA256)

	b := target.backend
	b.play = programPlay{
		ID:         "session-cd-close",
		Game:       "cd-game",
		Target:     "de25-nano",
		TargetID:   "0123456789abcdef",
		PackageID:  pcxtPkgID,
		Generation: stLoad.CorePackage.Generation,
	}
	b.entries = []ProgramEntry{{
		ID: "cd-game",
		Request: packagestore.Request{
			Disk: packagestore.TapeRequest{
				Path:   isoPath,
				Format: packagestore.AtapiCdFormat,
				SHA256: status.SHA256,
				Size:   int64(len(iso)),
			},
		},
	}}
	// Force withInputPaused to return an error without invoking its callback.
	b.inputPolling = noopProgramInputPolling{}
	b.inputBoundary = ^uint64(0)

	req := httptest.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/cd/insert",
		bytes.NewBufferString(`{"game_id":"cd-game","media_id":"`+status.SHA256+`"}`))
	req.Header.Set("Content-Type", "application/json")
	mb := protocol.MediaUnitBinding{
		PackageID:  pcxtPkgID,
		Generation: b.play.Generation,
		Unit:       protocol.AtapiCdUnit,
		Target:     b.play.Target,
		TargetID:   b.play.TargetID,
	}
	mb.SetHeaders(req.Header)
	req.Header.Set(protocol.HostSessionIDHeader, b.play.ID)

	resp, err := b.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip error: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("cd/insert with exhausted inputBoundary: status = %d, want 409", resp.StatusCode)
	}

	// If disc was not closed, openBasePaths still holds isoPath and StageDiscImage returns ErrBusy.
	if _, err := r.f.s.state.store.StageDiscImage(ctx, sourceKey, int64(len(iso)), bytes.NewReader(iso)); err != nil {
		t.Fatalf("StageDiscImage after failed cd/insert returned %v (disc backing file leaked)", err)
	}
}
