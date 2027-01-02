// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type fakeMediaDataStore struct {
	lastQuery    MediaDataQuery
	lastRevision string
	lastPath     string
	info         MediaDataInspection
}

func (f *fakeMediaDataStore) InspectMediaData(_ context.Context, q MediaDataQuery) (MediaDataInspection, *ErrorPayload) {
	f.lastQuery = q
	return f.info, nil
}

func (f *fakeMediaDataStore) DiscardMediaData(_ context.Context, q MediaDataQuery, rev string) (MediaDataInspection, *ErrorPayload) {
	f.lastQuery, f.lastRevision = q, rev
	return f.info, nil
}

func (f *fakeMediaDataStore) ExportMediaData(_ context.Context, q MediaDataQuery, rev, p string) (MediaDataInspection, *ErrorPayload) {
	f.lastQuery, f.lastRevision, f.lastPath = q, rev, p
	return f.info, nil
}

type fakeCoreDataStore struct {
	lastQuery  CoreDataQuery
	lastUpdate CoreSettingsUpdate
	data       CoreData
}

func (f *fakeCoreDataStore) InspectCoreData(_ context.Context, q CoreDataQuery) (CoreData, *ErrorPayload) {
	f.lastQuery = q
	return f.data, nil
}

func (f *fakeCoreDataStore) UpdateCoreSettings(_ context.Context, u CoreSettingsUpdate) (CoreData, *ErrorPayload) {
	f.lastUpdate = u
	return f.data, nil
}

func TestM10MediaDataRPCs(t *testing.T) {
	ctx := context.Background()
	hex64 := strings.Repeat("a", 64)
	rev := strings.Repeat("b", 64)
	store := &fakeMediaDataStore{info: MediaDataInspection{State: "present", Revision: rev, Bytes: 4096, Changed: true}}
	eng, err := New(Config{FPGA: &fakeFPGA{}, SkipBoardCheck: true, MediaData: store})
	if err != nil {
		t.Fatal(err)
	}

	// Validation errors.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_media_data", DataRoot: "relative", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("relative data_root = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_media_data", DataRoot: "/data", CoreID: "Bad.Core", GameID: "game-1", BaseMediaID: hex64}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad core_id = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64, Unit: 1}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("nonzero unit = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "discard_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64, ExpectedRevision: "absent"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("discard absent revision = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "export_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64, ExpectedRevision: rev, Path: "rel.img"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("export relative path = %+v", resp)
	}

	// Happy paths.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64}); !resp.OK || resp.MediaData == nil || resp.MediaData.Revision != rev || !resp.MediaData.Changed {
		t.Fatalf("inspect_media_data = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "discard_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64, ExpectedRevision: rev}); !resp.OK || store.lastRevision != rev {
		t.Fatalf("discard_media_data = %+v", resp)
	}
	// Discard must fail with busy when engine is not idle.
	eng.mu.Lock()
	eng.state = "running_development"
	eng.mu.Unlock()
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "discard_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64, ExpectedRevision: rev}); resp.OK || resp.Error.Code != "busy" {
		t.Fatalf("discard while running = %+v, want busy", resp)
	}
	eng.mu.Lock()
	eng.state = "idle"
	eng.mu.Unlock()
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "export_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64, ExpectedRevision: rev, Path: "/tmp/out.d64"}); !resp.OK || store.lastPath != "/tmp/out.d64" {
		t.Fatalf("export_media_data = %+v", resp)
	}

	// Unsupported when backend absent.
	bare, _ := New(Config{FPGA: &fakeFPGA{}, SkipBoardCheck: true})
	if resp := bare.Handle(ctx, Request{Protocol: 2, Operation: "inspect_media_data", DataRoot: "/data", CoreID: "fes.c64", GameID: "game-1", BaseMediaID: hex64}); resp.OK || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("bare inspect_media_data = %+v", resp)
	}
}

func TestM10CoreDataRPCs(t *testing.T) {
	ctx := context.Background()
	hex64 := strings.Repeat("c", 64)
	rev := strings.Repeat("d", 64)
	store := &fakeCoreDataStore{data: CoreData{PackageID: hex64, CoreID: "fes.pc386", Mode: "persistent", Revision: rev, GameID: "dos-1"}}
	eng, err := New(Config{FPGA: &fakeFPGA{}, SkipBoardCheck: true, CoreData: store})
	if err != nil {
		t.Fatal(err)
	}

	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_core_data", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", GameID: "dos-1"}); !resp.OK || resp.CoreData == nil || resp.CoreData.Revision != rev {
		t.Fatalf("inspect_core_data = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: "bad"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad expected_revision = %+v", resp)
	}
	speed := int64(2)
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: "absent", PaddleSpeed: &speed, Machine: json.RawMessage(`{"preset":0,"frequency":0,"code_profile":0,"turbo":0,"sb_base":0,"sb_irq":0,"sb_dma":0}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("multiple layouts = %+v", resp)
	}
	badSpeed := int64(3)
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: "absent", PaddleSpeed: &badSpeed}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("paddle speed 3 = %+v", resp)
	}
	// Missing fields, nulls, unknown keys, and range overflows are rejected.
	for _, raw := range []string{
		`{"video_card":1}`,
		`{"video_card":1,"mono_tint":null}`,
		`{"video_card":1,"mono_tint":0,"extra":1}`,
		`{"video_card":9,"mono_tint":0}`,
		`null`,
	} {
		if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: "absent", PCXTMachine: json.RawMessage(raw)}); resp.OK || resp.Error.Code != "invalid_request" {
			t.Fatalf("bad pcxt_machine %s = %+v", raw, resp)
		}
	}
	for _, raw := range []string{`{}`, `{"model":1}`, `{"model":99,"memory":0}`} {
		if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: rev, MachineModel: json.RawMessage(raw)}); resp.OK || resp.Error.Code != "invalid_request" {
			t.Fatalf("bad machine_model %s = %+v", raw, resp)
		}
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: "absent", Machine: json.RawMessage(`{"preset":1,"frequency":33}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("incomplete pc386 machine = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", GameID: "dos-1", ExpectedRevision: "absent", Machine: json.RawMessage(`{"preset":1,"frequency":33,"code_profile":0,"turbo":1,"sb_base":544,"sb_irq":7,"sb_dma":1,"gameport":1}`)}); !resp.OK || store.lastUpdate.Machine == nil || store.lastUpdate.Machine.Gameport != 1 {
		t.Fatalf("valid pc386 update_core_settings = %+v upd=%+v", resp, store.lastUpdate)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "update_core_settings", PackagePath: "/cores/a.fcore", PackageID: hex64, DataRoot: "/data", ExpectedRevision: rev, PaddleSpeed: &speed}); !resp.OK || store.lastUpdate.PaddleSpeed == nil || *store.lastUpdate.PaddleSpeed != 2 {
		t.Fatalf("valid paddle_speed update_core_settings = %+v", resp)
	}
}
