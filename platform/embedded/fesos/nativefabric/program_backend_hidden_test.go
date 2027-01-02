// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"hash/crc32"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/hiddengames"
	"github.com/fes-system/fes/sources/software/hostclient"
)

func TestEncodeDecodeHiddenGames(t *testing.T) {
	in := map[string]map[string]bool{
		"fes.amiga": {"game-a": true, "game-b": false},
	}
	raw, err := EncodeHiddenGames(in)
	if err != nil {
		t.Fatalf("EncodeHiddenGames: %v", err)
	}
	got, err := DecodeHiddenGames(raw)
	if err != nil {
		t.Fatalf("DecodeHiddenGames: %v", err)
	}
	if !got["fes.amiga"]["game-a"] || got["fes.amiga"]["game-b"] {
		t.Fatalf("unexpected decoded map: %+v", got)
	}
	if _, err := DecodeHiddenGames([]byte(`{"version":1,"hidden":{},"extra":true}`)); err == nil {
		t.Fatal("expected unknown field rejection")
	}
	if _, err := DecodeHiddenGames([]byte(`{"version":2,"hidden":{}}`)); err == nil {
		t.Fatal("expected version rejection")
	}
}

func makeTestZip(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestHiddenGamesWindowAndPutRoute(t *testing.T) {
	ctx := context.Background()
	f := newProgramMenuFixtureContext(t, ctx, "")

	// Build a synthetic known-failure copy matching hiddengames.KnownFailures[3] (worms-1.adf, 901120 bytes)
	// and a zip containing a matching entry for CRC-32 zip lookup.
	var fail hiddengames.KnownFailure
	for _, kf := range hiddengames.KnownFailures {
		if kf.Name == "worms-1.adf" {
			fail = kf
			break
		}
	}
	if fail.Name == "" {
		t.Fatal("worms-1.adf not found in KnownFailures")
	}
	// Replace KnownFailures temporarily with deterministic small test copies.
	saved := hiddengames.KnownFailures
	looseData := []byte("loose-bad-adf-content")
	zipInnerData := []byte("zipped-bad-adf-content")
	hiddengames.KnownFailures = []hiddengames.KnownFailure{
		{GameCopy: hiddengames.GameCopy{Name: "bad.adf", Size: int64(len(looseData)), CRC32: crc32.ChecksumIEEE(looseData)}, CoreIDs: []string{"fes.amiga"}, Why: "Needs A1200."},
		{GameCopy: hiddengames.GameCopy{Name: "zbad.adf", Size: int64(len(zipInnerData)), CRC32: crc32.ChecksumIEEE(zipInnerData)}, CoreIDs: []string{"fes.amiga"}, Why: "Needs PAL."},
	}
	t.Cleanup(func() { hiddengames.KnownFailures = saved })

	loosePath := "fesdata3/games/amiga/bad.adf"
	zipPath := "fesdata3/games/amiga/zbad.zip"
	whdPath := "fesdata3/games/amiga/turrican.lha"
	finePath := "fesdata3/games/amiga/fine.adf"
	f.r.f.files.files[loosePath] = &fstest.MapFile{Data: looseData}
	f.r.f.files.files[zipPath] = &fstest.MapFile{Data: makeTestZip(t, "zbad.adf", zipInnerData)}
	f.r.f.files.files[whdPath] = &fstest.MapFile{Data: []byte("lha")}
	f.r.f.files.files[finePath] = &fstest.MapFile{Data: []byte("fine")}

	b := &ProgramBackend{
		service: f.s,
		entries: []ProgramEntry{
			{ID: "amiga-bad", Title: "Bad ADF", System: "amiga", Request: packagestore.Request{Tape: packagestore.TapeRequest{Path: loosePath, Size: int64(len(looseData))}}},
			{ID: "amiga-zip", Title: "Zipped Bad", System: "amiga", Request: packagestore.Request{Tape: packagestore.TapeRequest{Path: zipPath, Size: int64(len(f.r.f.files.files[zipPath].Data))}}},
			{ID: "amiga-whd", Title: "Turrican", System: "amiga", Request: packagestore.Request{Tape: packagestore.TapeRequest{Path: whdPath, Size: 3}}},
			{ID: "amiga-fine", Title: "Fine ADF", System: "amiga", Request: packagestore.Request{Tape: packagestore.TapeRequest{Path: finePath, Size: 4}}},
		},
	}

	var savedRaw []byte
	var failSave bool
	b.SetHiddenGamesStore(nil, func(_ context.Context, raw []byte) error {
		if failSave {
			return errors.New("disk full")
		}
		savedRaw = append([]byte(nil), raw...)
		return nil
	})

	// Without hidden_on, Hidden is omitted (nil) and all 4 games appear.
	rPlain := doBackendReq(t, b, http.MethodGet, "/api/v1/games/window?limit=20", "")
	var plain hostclient.GameWindowPage
	if err := json.NewDecoder(rPlain.Body).Decode(&plain); err != nil {
		t.Fatal(err)
	}
	_ = rPlain.Body.Close()
	if plain.Hidden != nil || plain.Total != 4 {
		t.Fatalf("plain window = (total=%d hidden=%v), want (4, nil)", plain.Total, plain.Hidden)
	}

	// With hidden_on=fes.amiga: bad.adf, zbad.zip, and turrican.lha are hidden; only fine.adf remains.
	rHid := doBackendReq(t, b, http.MethodGet, "/api/v1/games/window?limit=20&hidden_on=fes.amiga", "")
	var hid hostclient.GameWindowPage
	if err := json.NewDecoder(rHid.Body).Decode(&hid); err != nil {
		t.Fatal(err)
	}
	_ = rHid.Body.Close()
	if hid.Hidden == nil || *hid.Hidden != 3 || hid.Total != 1 || hid.Games[0].ID != "amiga-fine" {
		t.Fatalf("hidden_on=fes.amiga = (total=%d hidden=%v games=%+v)", hid.Total, hid.Hidden, hid.Games)
	}

	// show_hidden=1 lists all 4 with HiddenWhy populated on the 3 hidden entries.
	rShow := doBackendReq(t, b, http.MethodGet, "/api/v1/games/window?limit=20&hidden_on=fes.amiga&show_hidden=1", "")
	var show hostclient.GameWindowPage
	if err := json.NewDecoder(rShow.Body).Decode(&show); err != nil {
		t.Fatal(err)
	}
	_ = rShow.Body.Close()
	if show.Hidden == nil || *show.Hidden != 3 || show.Total != 4 {
		t.Fatalf("show_hidden=1 = (total=%d hidden=%v)", show.Total, show.Hidden)
	}
	whyByID := map[string]string{}
	for _, g := range show.Games {
		whyByID[g.ID] = g.HiddenWhy
	}
	if whyByID["amiga-bad"] != "Needs A1200." || whyByID["amiga-zip"] != "Needs PAL." || whyByID["amiga-whd"] == "" || whyByID["amiga-fine"] != "" {
		t.Fatalf("unexpected HiddenWhy map: %+v", whyByID)
	}

	// PUT validation and 404.
	if r := doBackendReq(t, b, http.MethodPut, "/api/v1/library/hidden-games/missing", `{"core_id":"fes.amiga","hidden":true}`); r.StatusCode != http.StatusNotFound {
		t.Fatalf("PUT unknown game = %d, want 404", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodPut, "/api/v1/library/hidden-games/amiga-fine", `{"core_id":"fes.amiga"}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT missing hidden = %d, want 400", r.StatusCode)
	}

	// Save failure rolls back state.
	failSave = true
	if r := doBackendReq(t, b, http.MethodPut, "/api/v1/library/hidden-games/amiga-fine", `{"core_id":"fes.amiga","hidden":true}`); r.StatusCode != http.StatusInternalServerError {
		t.Fatalf("PUT save failure = %d, want 500", r.StatusCode)
	}
	failSave = false

	// Player hides amiga-fine and unhides amiga-bad on fes.amiga.
	if r := doBackendReq(t, b, http.MethodPut, "/api/v1/library/hidden-games/amiga-fine", `{"core_id":"fes.amiga","hidden":true}`); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT hide fine = %d, want 200", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodPut, "/api/v1/library/hidden-games/amiga-bad", `{"core_id":"fes.amiga","hidden":false}`); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT unhide bad = %d, want 200", r.StatusCode)
	}
	if len(savedRaw) == 0 {
		t.Fatal("expected persistence callback invoked")
	}
	rAfter := doBackendReq(t, b, http.MethodGet, "/api/v1/games/window?limit=20&hidden_on=fes.amiga", "")
	var after hostclient.GameWindowPage
	if err := json.NewDecoder(rAfter.Body).Decode(&after); err != nil {
		t.Fatal(err)
	}
	_ = rAfter.Body.Close()
	if after.Hidden == nil || *after.Hidden != 3 || after.Total != 1 || after.Games[0].ID != "amiga-bad" {
		t.Fatalf("after overrides = (total=%d hidden=%v games=%+v)", after.Total, after.Hidden, after.Games)
	}
}

func TestHiddenGamesFilteredBeforeGrouping(t *testing.T) {
	ctx := context.Background()
	f := newProgramMenuFixtureContext(t, ctx, "")

	saved := hiddengames.KnownFailures
	badData := []byte("bad-variant")
	hiddengames.KnownFailures = []hiddengames.KnownFailure{
		{GameCopy: hiddengames.GameCopy{Name: "bad.adf", Size: int64(len(badData)), CRC32: crc32.ChecksumIEEE(badData)}, CoreIDs: []string{"fes.amiga"}, Why: "Needs A1200."},
	}
	t.Cleanup(func() { hiddengames.KnownFailures = saved })

	badPath := "fesdata3/games/amiga/bad.adf"
	goodPath := "fesdata3/games/amiga/good.adf"
	f.r.f.files.files[badPath] = &fstest.MapFile{Data: badData}
	f.r.f.files.files[goodPath] = &fstest.MapFile{Data: []byte("good")}

	// Same Title + System so grouped=game collapses them into one entry;
	// machine entry (no tape/disk) must remain excluded when grouped=game.
	b := &ProgramBackend{
		service: f.s,
		entries: []ProgramEntry{
			{ID: "amiga-machine", Title: "Amiga 500", System: "amiga"},
			{ID: "amiga-copy-bad", Title: "Same Game", System: "amiga", Request: packagestore.Request{Tape: packagestore.TapeRequest{Path: badPath, Size: int64(len(badData))}}},
			{ID: "amiga-copy-good", Title: "Same Game", System: "amiga", Request: packagestore.Request{Tape: packagestore.TapeRequest{Path: goodPath, Size: 4}}},
		},
	}

	r := doBackendReq(t, b, http.MethodGet, "/api/v1/games/window?limit=20&grouped=game&hidden_on=fes.amiga", "")
	var page hostclient.GameWindowPage
	if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if page.Hidden == nil || *page.Hidden != 1 || page.Total != 1 || len(page.Games) != 1 {
		t.Fatalf("grouped+hidden page = (total=%d hidden=%v games=%+v)", page.Total, page.Hidden, page.Games)
	}
	if page.Games[0].ID != "amiga-copy-good" || page.Games[0].VariantCount != 1 {
		t.Fatalf("surviving grouped game = %+v, want amiga-copy-good with VariantCount=1", page.Games[0])
	}
}
