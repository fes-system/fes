// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type stubLibraryPersistenceController struct {
	*stubDevController

	paddleSpeed    protocol.PaddleSpeed
	bestRally      uint16
	coreDataRev    string
	pc386GameID    string
	pc386Settings  protocol.MachineSettings
	pc386Rev       string
	pcxtGameID     string
	pcxtSettings   protocol.PcxtMachineSettings
	pcxtRev        string
	lastMachinePkg string
	lastMachine    protocol.LibraryMachineBinding

	diskImages   map[string][]byte
	soundFonts   map[string][]byte
	mediaRecords map[protocol.MediaRecordIdentity][]byte
	floppyRev    string
	zx81Pending  []byte
	zx81Acked    int
}

func testPongDescriptor(pkgID string) corepackage.Descriptor {
	return corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: "fes.pong", Name: "Pong", Description: "test", Version: "1.0.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"},
		Payload: corepackage.Payload{
			File: "core.rbf", Size: 512, SHA256: strings.Repeat("1", 64),
		},
		ABI: corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
			{ID: "fes.persistence.words", Major: 1, Minor: 0, Required: true},
			{ID: "fes.pong.progress", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID: strings.Repeat("b", 32), Repository: "https://example.invalid/fes",
			Revision: strings.Repeat("c", 40), RecipeSHA256: strings.Repeat("d", 64), Toolchain: "quartus",
		},
	}
}

func testPC386Descriptor() corepackage.Descriptor {
	return corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: "fes.pc386", Name: "PC386", Description: "test", Version: "1.0.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"},
		Payload: corepackage.Payload{
			File: "core.rbf", Size: 512, SHA256: strings.Repeat("2", 64),
		},
		ABI: corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 1},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
			{ID: "fes.persistence.words", Major: 1, Minor: 0, Required: true},
			{ID: "fes.pc386.machine", Major: 1, Minor: 0, Required: true},
			{ID: "fes.media.ata-disk", Major: 1, Minor: 0, Required: true},
			{ID: "fes.media.pc-floppy", Major: 1, Minor: 0, Required: true},
			{ID: "fes.media.atapi-cd", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID: strings.Repeat("e", 32), Repository: "https://example.invalid/fes",
			Revision: strings.Repeat("f", 40), RecipeSHA256: strings.Repeat("0", 64), Toolchain: "quartus",
		},
	}
}

func testPCXTDescriptor() corepackage.Descriptor {
	return corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: "fes.pcxt-dos", Name: "PCXT", Description: "test", Version: "1.0.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"},
		Payload: corepackage.Payload{
			File: "core.rbf", Size: 512, SHA256: strings.Repeat("3", 64),
		},
		ABI: corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 1},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
			{ID: "fes.persistence.words", Major: 1, Minor: 0, Required: true},
			{ID: "fes.pcxt.machine", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID: strings.Repeat("9", 32), Repository: "https://example.invalid/fes",
			Revision: strings.Repeat("8", 40), RecipeSHA256: strings.Repeat("7", 64), Toolchain: "quartus",
		},
	}
}

func (s *stubLibraryPersistenceController) InspectCoreData(_ context.Context, size int64, r io.Reader, pkgID string) (protocol.CoreDataInspection, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rev := s.coreDataRev
	if rev == "" {
		rev = protocol.MediaRecordAbsent
	}
	layout := protocol.RuntimeContract{ID: "fes.pong.progress", Major: 1, Minor: 0}
	return protocol.CoreDataInspection{
		CoreData: protocol.CoreData{
			PackageID:   pkgID,
			CoreID:      "fes.pong",
			Layout:      &layout,
			Mode:        "persistent",
			Revision:    rev,
			PaddleSpeed: s.paddleSpeed,
			BestRally:   s.bestRally,
		},
		Descriptor: testPongDescriptor(pkgID),
	}, nil
}

func (s *stubLibraryPersistenceController) InspectGameCoreData(_ context.Context, size int64, r io.Reader, pkgID, gameID string) (protocol.CoreDataInspection, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gameID == s.pcxtGameID {
		layout := protocol.PcxtMachineInterface()
		settings := s.pcxtSettings
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID:   pkgID,
				CoreID:      "fes.pcxt-dos",
				Layout:      &layout,
				Mode:        "persistent",
				Revision:    s.pcxtRev,
				GameID:      gameID,
				PcxtMachine: &settings,
			},
			Descriptor: testPCXTDescriptor(),
		}, nil
	}
	layout := protocol.Pc386MachineInterface()
	settings := s.pc386Settings
	return protocol.CoreDataInspection{
		CoreData: protocol.CoreData{
			PackageID: pkgID,
			CoreID:    "fes.pc386",
			Layout:    &layout,
			Mode:      "persistent",
			Revision:  s.pc386Rev,
			GameID:    gameID,
			Machine:   &settings,
		},
		Descriptor: testPC386Descriptor(),
	}, nil
}

func (s *stubLibraryPersistenceController) UpdateCoreSettings(_ context.Context, size int64, r io.Reader, u protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.PcxtMachine != nil {
		if u.ExpectedRevision != s.pcxtRev {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "stale"}
		}
		s.pcxtSettings = *u.PcxtMachine
		s.pcxtRev = strings.Repeat("5", 64)
		layout := protocol.PcxtMachineInterface()
		settings := s.pcxtSettings
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID: u.ExpectedPackageID, CoreID: "fes.pcxt-dos", Layout: &layout,
				Mode: "persistent", Revision: s.pcxtRev, GameID: u.GameID, PcxtMachine: &settings,
			},
			Descriptor: testPCXTDescriptor(),
		}, nil
	}
	if u.Machine != nil {
		if u.ExpectedRevision != s.pc386Rev {
			return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "stale"}
		}
		s.pc386Settings = *u.Machine
		s.pc386Rev = strings.Repeat("4", 64)
		layout := protocol.Pc386MachineInterface()
		settings := s.pc386Settings
		return protocol.CoreDataInspection{
			CoreData: protocol.CoreData{
				PackageID: u.ExpectedPackageID, CoreID: "fes.pc386", Layout: &layout,
				Mode: "persistent", Revision: s.pc386Rev, GameID: u.GameID, Machine: &settings,
			},
			Descriptor: testPC386Descriptor(),
		}, nil
	}
	if u.ExpectedRevision != s.coreDataRev {
		return protocol.CoreDataInspection{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "stale"}
	}
	s.paddleSpeed = u.PaddleSpeed
	s.coreDataRev = strings.Repeat("3", 64)
	layout := protocol.RuntimeContract{ID: "fes.pong.progress", Major: 1, Minor: 0}
	return protocol.CoreDataInspection{
		CoreData: protocol.CoreData{
			PackageID: u.ExpectedPackageID, CoreID: "fes.pong", Layout: &layout,
			Mode: "persistent", Revision: s.coreDataRev, PaddleSpeed: s.paddleSpeed, BestRally: s.bestRally,
		},
		Descriptor: testPongDescriptor(u.ExpectedPackageID),
	}, nil
}

func (s *stubLibraryPersistenceController) LoadLibraryMachineCore(_ context.Context, size int64, r io.Reader, pkgID string, machine protocol.LibraryMachineBinding) (protocol.Status, *protocol.APIError) {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastMachinePkg = pkgID
	s.lastMachine = machine
	st := s.activeStatus
	st.CorePackage.PersistenceMode = "persistent"
	return st, nil
}

func (s *stubLibraryPersistenceController) DiskImage(_ context.Context, sha string) (protocol.DiskImageStatus, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.diskImages[sha]
	if !ok {
		return protocol.DiskImageStatus{SHA256: sha}, nil
	}
	return protocol.DiskImageStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func (s *stubLibraryPersistenceController) StageDiskImage(_ context.Context, sha string, size int64, r io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "short upload"}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "digest differs"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diskImages[sha] = data
	return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
}

func (s *stubLibraryPersistenceController) InsertLibraryMedia(_ context.Context, size int64, r io.Reader, b protocol.LibraryMediaBinding) (protocol.Status, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "short body"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.insertCalls++
	s.lastPayload = data
	st := s.activeStatus
	return st, nil
}

func (s *stubLibraryPersistenceController) SaveMedia(_ context.Context, b protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nextRev := strings.Repeat("6", 64)
	s.floppyRev = nextRev
	st := s.activeStatus
	units := append([]protocol.MediaUnitStatus(nil), st.CorePackage.MediaUnits...)
	for i := range units {
		if units[i].Unit == b.Unit && units[i].Persistence != nil {
			cp := *units[i].Persistence
			cp.Revision = nextRev
			units[i].Persistence = &cp
		}
	}
	pkgCopy := *st.CorePackage
	pkgCopy.MediaUnits = units
	st.CorePackage = &pkgCopy
	s.activeStatus = st
	return st, nil
}

func (s *stubLibraryPersistenceController) InspectMediaRecord(_ context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.mediaRecords[id]
	if !ok {
		return protocol.MediaRecord{State: protocol.MediaRecordAbsent, Revision: protocol.MediaRecordAbsent}, nil
	}
	sum := sha256.Sum256(data)
	return protocol.MediaRecord{
		State:    protocol.MediaRecordPresent,
		Revision: hex.EncodeToString(sum[:]),
		Bytes:    int64(len(data)),
		Changed:  true,
	}, nil
}

func (s *stubLibraryPersistenceController) ExportMediaRecord(_ context.Context, d protocol.MediaRecordDiscard) ([]byte, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.mediaRecords[d.MediaRecordIdentity]
	if !ok {
		return nil, &protocol.APIError{Code: protocol.CodeContentNotCached, Message: "missing"}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != d.ExpectedRevision {
		return nil, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "stale"}
	}
	return bytes.Clone(data), nil
}

func (s *stubLibraryPersistenceController) DiscardMediaRecord(_ context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.mediaRecords[d.MediaRecordIdentity]
	if !ok {
		return protocol.MediaRecord{State: protocol.MediaRecordAbsent, Revision: protocol.MediaRecordAbsent}, nil
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != d.ExpectedRevision {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "stale"}
	}
	delete(s.mediaRecords, d.MediaRecordIdentity)
	return protocol.MediaRecord{State: protocol.MediaRecordAbsent, Revision: protocol.MediaRecordAbsent}, nil
}

func (s *stubLibraryPersistenceController) CaptureZX81Tape(_ context.Context, _ string, _ uint64) ([]byte, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.zx81Pending), nil
}

func (s *stubLibraryPersistenceController) AcknowledgeZX81Tape(_ context.Context, _ string, _ uint64) (protocol.Status, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.zx81Acked++
	s.zx81Pending = nil
	return s.activeStatus, nil
}

func newLibraryPersistenceTestStub() (*stubLibraryPersistenceController, string, string) {
	dev, pkgID := testDevStub()
	stID := "atari-game"
	baseID := strings.Repeat("1", 64)
	coreID := "fes.atarist"
	dev.activeStatus = protocol.Status{
		State:        protocol.StateActive,
		Development:  true,
		ObservedCore: &coreID,
		CorePackage: &protocol.CorePackageStatus{
			PackageID:       pkgID,
			CoreID:          coreID,
			Generation:      2,
			PersistenceMode: "persistent",
			ABI:             protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 0},
			BuildID:         strings.Repeat("b", 32),
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: "fes.gamepad.ports", Major: 1},
				protocol.RuntimeInterface(protocol.AtariStFloppyInterface()),
				protocol.RuntimeInterface(protocol.AtariStFloppyWriteInterface()),
				{ID: "fes.video.fixed-720p60", Major: 1},
			},
			Gamepad: true,
			MediaUnits: []protocol.MediaUnitStatus{{
				Unit:       protocol.AtariStFloppyUnit,
				Interface:  protocol.AtariStFloppyInterface(),
				MinBytes:   uint32(protocol.AtariStFloppyBytes),
				MaxBytes:   uint32(protocol.AtariStFloppyBytes),
				ChunkBytes: protocol.ComputerMediaChunkBytes,
				State:      protocol.MediaUnitReady,
				Persistence: &protocol.MediaDataStatus{
					Mode:        "persistent",
					GameID:      stID,
					BaseMediaID: baseID,
					Revision:    protocol.MediaRecordAbsent,
				},
			}},
		},
	}
	recID := protocol.MediaRecordIdentity{CoreID: coreID, GameID: stID, BaseMediaID: baseID, Unit: 0}
	stub := &stubLibraryPersistenceController{
		stubDevController: dev,
		paddleSpeed:       protocol.PaddleNormal,
		bestRally:         7,
		coreDataRev:       protocol.MediaRecordAbsent,
		pc386GameID:       "doom-shareware",
		pc386Settings:     protocol.DefaultMachineSettings(),
		pc386Rev:          protocol.MediaRecordAbsent,
		pcxtGameID:        "prince-xt",
		pcxtSettings:      protocol.PcxtMachineSettings{},
		pcxtRev:           protocol.MediaRecordAbsent,
		diskImages:        make(map[string][]byte),
		mediaRecords: map[protocol.MediaRecordIdentity][]byte{
			recID: bytes.Repeat([]byte{0x42}, 368640),
		},
		floppyRev: protocol.MediaRecordAbsent,
	}
	return stub, pkgID, baseID
}

func TestLibraryPersistenceHTTPWithTargetClient(t *testing.T) {
	stub, pkgID, baseID := newLibraryPersistenceTestStub()
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/kit/claim":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{
				Token: "lease-tok",
				Status: kitlease.Status{
					State:       "held",
					Generation:  "gen",
					Owner:       "test",
					Purpose:     "library",
					ExpiresInMS: 60000,
					ExpiresAt:   time.Now().Add(time.Minute),
				},
			})
		case "/v1/kit/release":
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "available"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	mux := newDevMux(fallback, stub, stub, nil, false, "secret", false, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	ctx := context.Background()
	lease := targetclient.NewKitLease(u, "secret", srv.Client(), "test", "library")
	defer lease.Close(ctx)
	authReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/library/core/load", nil)
	if err := lease.Authorize(authReq, true); err != nil {
		t.Fatal(err)
	}
	client := targetclient.NewClient(u, "secret", srv.Client()).WithKitLease(lease)

	// 1. Core data inspect & settings update (Pong + PC386 + PCXT)
	insp, err := client.InspectCoreData(ctx, 5, strings.NewReader("fcore"), pkgID)
	if err != nil || insp.PaddleSpeed != protocol.PaddleNormal || insp.BestRally != 7 || insp.Revision != protocol.MediaRecordAbsent {
		t.Fatalf("InspectCoreData = %+v err=%v", insp, err)
	}
	updated, err := client.UpdateCoreSettings(ctx, 5, strings.NewReader("fcore"), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pkgID,
		ExpectedRevision:  insp.Revision,
		PaddleSpeed:       protocol.PaddleFast,
	})
	if err != nil || updated.PaddleSpeed != protocol.PaddleFast || updated.BestRally != 7 {
		t.Fatalf("UpdateCoreSettings(pong) = %+v err=%v", updated, err)
	}

	gInsp, err := client.InspectGameCoreData(ctx, 5, strings.NewReader("fcore"), pkgID, "doom-shareware")
	if err != nil || gInsp.Machine == nil || gInsp.GameID != "doom-shareware" {
		t.Fatalf("InspectGameCoreData(pc386) = %+v err=%v", gInsp, err)
	}
	ms := *gInsp.Machine
	ms.Turbo = 1
	gUpdated, err := client.UpdateCoreSettings(ctx, 5, strings.NewReader("fcore"), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pkgID,
		ExpectedRevision:  gInsp.Revision,
		GameID:            "doom-shareware",
		Machine:           &ms,
	})
	if err != nil || gUpdated.Machine == nil || gUpdated.Machine.Turbo != 1 {
		t.Fatalf("UpdateCoreSettings(pc386) = %+v err=%v", gUpdated, err)
	}

	xtInsp, err := client.InspectGameCoreData(ctx, 5, strings.NewReader("fcore"), pkgID, "prince-xt")
	if err != nil || xtInsp.PcxtMachine == nil {
		t.Fatalf("InspectGameCoreData(pcxt) = %+v err=%v", xtInsp, err)
	}
	xtSettings := protocol.PcxtMachineSettings{VideoCard: 1, MonoTint: 2}
	xtUpdated, err := client.UpdateCoreSettings(ctx, 5, strings.NewReader("fcore"), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pkgID,
		ExpectedRevision:  xtInsp.Revision,
		GameID:            "prince-xt",
		PcxtMachine:       &xtSettings,
	})
	if err != nil || xtUpdated.PcxtMachine == nil || *xtUpdated.PcxtMachine != xtSettings {
		t.Fatalf("UpdateCoreSettings(pcxt) = %+v err=%v", xtUpdated, err)
	}

	// 2. Disk image probe & stage
	imgBytes := bytes.Repeat([]byte{0x5a}, 1<<20)
	imgSum := sha256.Sum256(imgBytes)
	imgSHA := hex.EncodeToString(imgSum[:])
	probeAbsent, err := client.DiskImage(ctx, imgSHA)
	if err != nil || probeAbsent.Staged || probeAbsent.SHA256 != imgSHA {
		t.Fatalf("DiskImage(absent) = %+v err=%v", probeAbsent, err)
	}
	if _, err := client.StageDiskImage(ctx, strings.Repeat("f", 64), int64(len(imgBytes)), bytes.NewReader(imgBytes)); err == nil {
		t.Fatal("expected digest mismatch error")
	} else {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeDigestMismatch {
			t.Fatalf("expected CodeDigestMismatch, got %v", err)
		}
	}
	staged, err := client.StageDiskImage(ctx, imgSHA, int64(len(imgBytes)), bytes.NewReader(imgBytes))
	if err != nil || !staged.Staged || staged.Size != int64(len(imgBytes)) {
		t.Fatalf("StageDiskImage = %+v err=%v", staged, err)
	}
	probePresent, err := client.DiskImage(ctx, imgSHA)
	if err != nil || !probePresent.Staged || probePresent.Size != int64(len(imgBytes)) {
		t.Fatalf("DiskImage(present) = %+v err=%v", probePresent, err)
	}

	// 3. LoadLibraryMachineCore
	falseVal := false
	pc386CoreID := "fes.pc386"
	stub.activeStatus.ObservedCore = &pc386CoreID
	stub.activeStatus.CorePackage.CoreID = pc386CoreID
	stub.activeStatus.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}
	stub.activeStatus.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{
		{ID: "fes.gamepad.ports", Major: 1},
		protocol.RuntimeInterface(protocol.AtaDiskInterface()),
		protocol.RuntimeInterface(protocol.Pc386MachineInterface()),
		protocol.RuntimeInterface(protocol.PersistenceWordsInterface()),
		{ID: "fes.video.fixed-720p60", Major: 1},
	}
	stub.activeStatus.CorePackage.Gamepad = true
	stub.activeStatus.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{
		Unit:       protocol.AtaDiskUnit,
		Interface:  protocol.AtaDiskInterface(),
		MinBytes:   uint32(protocol.AtaDiskMinBytes),
		MaxBytes:   uint32(protocol.AtaDiskMaxBytes),
		ChunkBytes: protocol.AtaDiskChunkBytes,
		State:      protocol.MediaUnitReady,
		Saveable:   &falseVal,
		Persistence: &protocol.MediaDataStatus{
			Mode:        "persistent",
			GameID:      "doom-shareware",
			BaseMediaID: imgSHA,
			Revision:    protocol.MediaRecordAbsent,
		},
	}}
	geom := protocol.DiskGeometry{Cylinders: 64, Heads: 2, SectorsPerTrack: 16, Translation: protocol.AtaDiskTranslationLBA}
	st, err := client.LoadLibraryMachineCore(ctx, 5, strings.NewReader("fcore"), pkgID, protocol.LibraryMachineBinding{
		GameID: "doom-shareware",
		Disk:   &protocol.StagedDisk{SHA256: imgSHA, Size: int64(len(imgBytes)), Geometry: geom},
	})
	if err != nil || st.CorePackage == nil || stub.lastMachine.GameID != "doom-shareware" || stub.lastMachine.Disk.SHA256 != imgSHA {
		t.Fatalf("LoadLibraryMachineCore = %+v err=%v machine=%+v", st, err, stub.lastMachine)
	}

	// Restore Atari ST status for InsertLibraryMedia & SaveMedia.
	stCoreID := "fes.atarist"
	stub.activeStatus.ObservedCore = &stCoreID
	stub.activeStatus.CorePackage.CoreID = stCoreID
	stub.activeStatus.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 0}
	stub.activeStatus.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{
		{ID: "fes.gamepad.ports", Major: 1},
		protocol.RuntimeInterface(protocol.AtariStFloppyInterface()),
		protocol.RuntimeInterface(protocol.AtariStFloppyWriteInterface()),
		{ID: "fes.video.fixed-720p60", Major: 1},
	}
	stub.activeStatus.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{
		Unit:       protocol.AtariStFloppyUnit,
		Interface:  protocol.AtariStFloppyInterface(),
		MinBytes:   uint32(protocol.AtariStFloppyBytes),
		MaxBytes:   uint32(protocol.AtariStFloppyBytes),
		ChunkBytes: protocol.ComputerMediaChunkBytes,
		State:      protocol.MediaUnitReady,
		Persistence: &protocol.MediaDataStatus{
			Mode:        "persistent",
			GameID:      "atari-game",
			BaseMediaID: baseID,
			Revision:    protocol.MediaRecordAbsent,
		},
	}}

	// 4. InsertLibraryMedia & SaveMedia
	floppy := bytes.Repeat([]byte{0x33}, 737280)
	insertSt, err := client.InsertLibraryMedia(ctx, int64(len(floppy)), bytes.NewReader(floppy), protocol.LibraryMediaBinding{
		MediaUnitBinding: protocol.MediaUnitBinding{PackageID: pkgID, Generation: 2, Unit: protocol.AtariStFloppyUnit},
		GameID:           "atari-game",
		BaseMediaID:      baseID,
	})
	if err != nil || insertSt.CorePackage == nil {
		t.Fatalf("InsertLibraryMedia = %+v err=%v", insertSt, err)
	}
	saveSt, err := client.SaveMedia(ctx, protocol.MediaUnitBinding{PackageID: pkgID, Generation: 2, Unit: protocol.AtariStFloppyUnit})
	if err != nil || saveSt.CorePackage.MediaUnits[0].Persistence.Revision == protocol.MediaRecordAbsent {
		t.Fatalf("SaveMedia = %+v err=%v", saveSt, err)
	}

	// 5. Media records: single inspect, batch inspect order, export, discard
	presentID := protocol.MediaRecordIdentity{CoreID: "fes.atarist", GameID: "atari-game", BaseMediaID: baseID, Unit: 0}
	absentID := protocol.MediaRecordIdentity{CoreID: "fes.atarist", GameID: "other-game", BaseMediaID: baseID, Unit: 0}
	rec, err := client.InspectMediaRecord(ctx, presentID)
	if err != nil || rec.State != protocol.MediaRecordPresent {
		t.Fatalf("InspectMediaRecord = %+v err=%v", rec, err)
	}
	batch, err := client.InspectMediaRecords(ctx, []protocol.MediaRecordIdentity{absentID, presentID})
	if err != nil || len(batch) != 2 || batch[0].State != protocol.MediaRecordAbsent || batch[1].State != protocol.MediaRecordPresent {
		t.Fatalf("InspectMediaRecords = %+v err=%v", batch, err)
	}
	exported, err := client.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: presentID, ExpectedRevision: rec.Revision})
	if err != nil || !bytes.Equal(exported, bytes.Repeat([]byte{0x42}, 368640)) {
		t.Fatalf("ExportMediaRecord len=%d err=%v", len(exported), err)
	}
	discarded, err := client.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: presentID, ExpectedRevision: rec.Revision})
	if err != nil || discarded.State != protocol.MediaRecordAbsent {
		t.Fatalf("DiscardMediaRecord = %+v err=%v", discarded, err)
	}

	// 6. ZX81 tape capture (204 when empty, 200 + bytes when non-empty) & acknowledge
	zxPkg := strings.Repeat("a", 64)
	stub.activeStatus.CorePackage.CoreID = "fes.zx81"
	stub.activeStatus.CorePackage.PersistenceMode = "volatile"
	stub.activeStatus.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{
		{ID: "fes.gamepad.ports", Major: 1},
		{ID: "fes.media.zx81-tape", Major: 1},
		{ID: "fes.media.zx81-tape-write", Major: 1},
		{ID: "fes.video.fixed-720p60", Major: 1},
	}
	stub.activeStatus.CorePackage.Gamepad = true
	stub.activeStatus.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{
		Unit: protocol.Zx81TapeUnit, Interface: protocol.Zx81TapeInterface(), MinBytes: uint32(protocol.Zx81TapeMinBytes), MaxBytes: uint32(protocol.Zx81TapeMaxBytes), ChunkBytes: protocol.ComputerMediaChunkBytes, State: protocol.MediaUnitEmpty,
	}}
	emptyCapture, err := client.CaptureZX81Tape(ctx, zxPkg, 2)
	if err != nil || len(emptyCapture) != 0 {
		t.Fatalf("CaptureZX81Tape(empty) = %x err=%v", emptyCapture, err)
	}
	stub.zx81Pending = []byte{0x00, 0x01, 0x02, 0x76}
	captured, err := client.CaptureZX81Tape(ctx, zxPkg, 2)
	if err != nil || !bytes.Equal(captured, []byte{0x00, 0x01, 0x02, 0x76}) {
		t.Fatalf("CaptureZX81Tape(present) = %x err=%v", captured, err)
	}
	if err := client.AcknowledgeZX81Tape(ctx, zxPkg, 2); err != nil {
		t.Fatalf("AcknowledgeZX81Tape err=%v", err)
	}
}

func TestLibraryPersistenceHTTPReadOnlyBlocksMutations(t *testing.T) {
	stub, pkgID, baseID := newLibraryPersistenceTestStub()
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux := newDevMux(fallback, stub, stub, nil, true, "secret", false, 0)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(u, "secret", srv.Client())
	ctx := context.Background()

	// Read-only routes still work.
	if insp, err := client.InspectCoreData(ctx, 5, strings.NewReader("fcore"), pkgID); err != nil || insp.PackageID != pkgID {
		t.Fatalf("readOnly InspectCoreData = %+v err=%v", insp, err)
	}
	id := protocol.MediaRecordIdentity{CoreID: "fes.atarist", GameID: "atari-game", BaseMediaID: baseID, Unit: 0}
	rec, err := client.InspectMediaRecord(ctx, id)
	if err != nil || rec.State != protocol.MediaRecordPresent {
		t.Fatalf("readOnly InspectMediaRecord = %+v err=%v", rec, err)
	}
	if _, err := client.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: rec.Revision}); err != nil {
		t.Fatalf("readOnly ExportMediaRecord err=%v", err)
	}
	if _, err := client.DiskImage(ctx, strings.Repeat("1", 64)); err != nil {
		t.Fatalf("readOnly DiskImage probe err=%v", err)
	}

	// Mutating routes return 404 in ReadOnly mode.
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/library/core/settings", "fcore"},
		{"/v1/library/disk-images", "img"},
		{"/v1/library/media/insert", "img"},
		{"/v1/library/media/save", ""},
		{"/v1/library/media/record/discard", "{}"},
		{"/v1/zx81-tape/capture", ""},
		{"/v1/zx81-tape/acknowledge", ""},
	} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s request err=%v", tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s in ReadOnly returned %d, want 404", tc.path, resp.StatusCode)
		}
	}
}
