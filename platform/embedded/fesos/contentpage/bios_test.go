// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeBIOSProvider struct {
	mu          sync.Mutex
	descriptors []corepackage.Descriptor
	storage     *fakeStorage
	updates     int
	mountErr    error
}

func (p *fakeBIOSProvider) InstalledDescriptors(context.Context) ([]corepackage.Descriptor, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.descriptors), nil
}

func (p *fakeBIOSProvider) WithDataFS(_ context.Context, fn func(fsys fs.FS) error) error {
	if p.mountErr != nil {
		return p.mountErr
	}
	p.storage.mu.Lock()
	mem := fstest.MapFS{}
	for rel, data := range p.storage.files {
		mem[rel] = &fstest.MapFile{Data: data}
	}
	p.storage.mu.Unlock()
	return fn(mem)
}

func (p *fakeBIOSProvider) OnBIOSUpdated(context.Context) {
	p.mu.Lock()
	p.updates++
	p.mu.Unlock()
}

func makeTestZip(t *testing.T, files map[string]int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, size := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Repeat([]byte{0x42}, size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestContentPageBIOSStateAndUploads(t *testing.T) {
	fsys := newFakeStorage()
	fsys.files["games/BIOS/psx/scph1001.bin"] = make([]byte, 512<<10)
	provider := &fakeBIOSProvider{
		storage: fsys,
		descriptors: []corepackage.Descriptor{
			{
				Core: corepackage.Core{ID: "fes.atari-st", Name: "Atari ST", System: "atari-st"},
				ROM:  &corepackage.ROM{ID: "machine-rom", Role: protocol.FirmwareRole, SourceSize: 8192},
			},
			{
				Core: corepackage.Core{ID: "mister.neogeo", Name: "MiSTer Neo Geo", System: "neogeo"},
			},
			{
				Core: corepackage.Core{ID: "mister.nes", Name: "NES", System: "nes"},
			},
			{
				Core: corepackage.Core{ID: "mister.psx", Name: "PSX", System: "psx"},
			},
		},
	}

	srv, err := NewServer(context.Background(), Config{
		Storage:      fsys,
		BIOS:         provider,
		FailureDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	resp := doContentReq(t, client, http.MethodPost, ts.URL+"/api/login",
		strings.NewReader(`{"pin":"`+srv.auth.PIN()+`"}`), map[string]string{contentpage.Header: "1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d", resp.StatusCode)
	}
	resp.Body.Close()

	readBIOS := func() []contentpage.BIOSItem {
		r := doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
		defer r.Body.Close()
		var st statePayload
		if r.StatusCode != http.StatusOK || json.NewDecoder(r.Body).Decode(&st) != nil {
			t.Fatalf("state = %d", r.StatusCode)
		}
		return st.BIOS
	}

	items := readBIOS()
	if len(items) < 5 {
		t.Fatalf("expected BIOS items, got %+v", items)
	}
	findItem := func(coreID, romID string) (contentpage.BIOSItem, bool) {
		for _, it := range items {
			if it.CoreID == coreID && it.ROMID == romID {
				return it, true
			}
		}
		return contentpage.BIOSItem{}, false
	}
	if psx, ok := findItem("mister.psx", "bios"); !ok || !slices.Equal(psx.Files, []string{"scph1001.bin"}) {
		t.Fatalf("psx shared BIOS = (%+v, %v)", psx, ok)
	}
	if nes, ok := findItem("mister.nes", "nes_fds_bios"); !ok || !nes.Auto || nes.Label != "Famicom Disk System BIOS" {
		t.Fatalf("nes boot ROM = (%+v, %v)", nes, ok)
	}

	// Wrong size rejected.
	r := doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?core=fes.atari-st&rom=machine-rom&name=tos.img",
		bytes.NewReader(make([]byte, 100)), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong size = %d", r.StatusCode)
	}
	r.Body.Close()

	// Valid plain firmware.
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?core=fes.atari-st&rom=machine-rom&name=tos206.img",
		bytes.NewReader(make([]byte, 8192)), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("plain bios upload = %d", r.StatusCode)
	}
	r.Body.Close()

	// Duplicate without replace=1 returns 409; with replace=1 returns 200.
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?core=fes.atari-st&rom=machine-rom&name=tos206.img",
		bytes.NewReader(make([]byte, 8192)), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("dup bios = %d, want 409", r.StatusCode)
	}
	r.Body.Close()
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?core=fes.atari-st&rom=machine-rom&name=tos206.img&replace=1",
		bytes.NewReader(make([]byte, 8192)), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("replace bios = %d, want 200", r.StatusCode)
	}
	r.Body.Close()

	// Bad ZIP rejected; valid zipped firmware accepted.
	badZip := makeTestZip(t, map[string]int{"wrong.img": 100})
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?core=fes.atari-st&rom=machine-rom&name=bad.zip",
		bytes.NewReader(badZip), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad zip = %d, want 400", r.StatusCode)
	}
	r.Body.Close()

	goodZip := makeTestZip(t, map[string]int{"tos100.img": 8192})
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?core=fes.atari-st&rom=machine-rom&name=tos100.zip",
		bytes.NewReader(goodZip), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("good zip = %d, want 200", r.StatusCode)
	}
	r.Body.Close()

	// Neo Geo multi-part neogeo.zip unpacks all 3 parts.
	neoZip := makeTestZip(t, map[string]int{
		"sp-s2.sp1": 128 << 10,
		"000-lo.lo": 128 << 10,
		"SFIX.SFIX": 128 << 10,
	})
	q := url.Values{"core": {"mister.neogeo"}, "rom": {"system"}, "name": {"neogeo.zip"}}
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/bios?"+q.Encode(),
		bytes.NewReader(neoZip), map[string]string{contentpage.Header: "1"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("neogeo zip = %d, want 200", r.StatusCode)
	}
	r.Body.Close()

	items = readBIOS()
	if st, ok := findItem("fes.atari-st", "machine-rom"); !ok || !slices.Equal(st.Files, []string{"tos100.zip", "tos206.img"}) {
		t.Fatalf("atari-st files = %+v", st)
	}
	for _, partID := range []string{"system", "lo", "sfix"} {
		if got, ok := findItem("mister.neogeo", partID); !ok || len(got.Files) != 1 {
			t.Fatalf("neogeo %s missing after neogeo.zip: %+v", partID, got)
		}
	}

	fsys.mu.Lock()
	refreshes := fsys.refreshCalls
	fsys.mu.Unlock()
	if refreshes != 0 {
		t.Fatalf("BIOS uploads triggered %d library scans, want 0", refreshes)
	}
	provider.mu.Lock()
	updates := provider.updates
	provider.mu.Unlock()
	if updates != 4 {
		t.Fatalf("OnBIOSUpdated calls = %d, want 4", updates)
	}
}

// Tenfoot on an offline kit has no content-page listener, catalog cache or
// paired host. Use the same card and callbacks that a LAN upload would use.
func TestCardBIOSPicker(t *testing.T) {
	ctx := t.Context()
	card := newFakeStorage()
	provider := &fakeBIOSProvider{storage: card, descriptors: []corepackage.Descriptor{
		{Core: corepackage.Core{ID: protocol.MisterPsxCore, Name: "PSX"}},
		{Core: corepackage.Core{ID: "mister.neogeo", Name: "Neo Geo"}},
	}}
	store := NewBIOSStore(card, provider)
	psx := []string{protocol.MisterPsxCore}
	neo := []string{"mister.neogeo"}
	sample := bytes.Repeat([]byte{0x15}, 512<<10)
	card.files["games/source/sample.bin"] = sample
	card.files["games/source/wrong.bin"] = make([]byte, 1024)
	card.files["games/source/.fes-upload-abcd.part"] = sample
	card.files["private/sample.bin"] = sample
	card.files["games/source/neogeo.zip"] = makeTestZip(t, map[string]int{
		"neo/sp-s2.sp1": 128 << 10, "000-lo.lo": 64 << 10, "SFIX.SFIX": 128 << 10,
		"other.rom": 64,
	})
	root, err := store.BIOSDirectory(ctx, ".")
	if err != nil || len(root) != 1 || root[0].Name() != "games" || !root[0].IsDir() {
		t.Fatalf("card root = %v, %v", root, err)
	}
	dir, err := store.BIOSDirectory(ctx, "games/source")
	if err != nil || len(dir) != 3 {
		t.Fatalf("source folder = %v, %v", dir, err)
	}
	for _, entry := range dir {
		if info, err := entry.Info(); err != nil || !info.Mode().IsRegular() || strings.HasPrefix(entry.Name(), ".") {
			t.Fatalf("unexpected entry after SD lease: %v, %v", entry, err)
		}
	}
	for _, bad := range []string{"private", "games/../private", "/games", "games/.staging", "games\\other"} {
		if _, err := store.BIOSDirectory(ctx, bad); err == nil {
			t.Errorf("listed %q", bad)
		}
	}
	for _, pick := range []struct {
		cores []string
		src   string
	}{
		{psx, "games/source/wrong.bin"},
		{psx, "games/source/neogeo.zip"},
		{psx, "games/source/.fes-upload-abcd.part"},
		{psx, "private/sample.bin"},
		{psx, "games/../private/sample.bin"},
		{neo, "games/source/sample.bin"},
		{[]string{"mister.uninstalled"}, "games/source/sample.bin"},
		{[]string{psx[0], neo[0]}, "games/source/sample.bin"},
	} {
		if _, err := store.AddBIOSFromCard(ctx, pick.cores, pick.src); err == nil {
			t.Errorf("accepted %v", pick)
		}
	}
	provider.mountErr = fs.ErrClosed
	if _, err := store.BIOSFiles(ctx); err != fs.ErrClosed {
		t.Errorf("card read error became a missing BIOS: %v", err)
	}
	if _, err := store.AddBIOSFromCard(ctx, psx, "games/source/sample.bin"); err != fs.ErrClosed {
		t.Errorf("read from a closed card: %v", err)
	}
	provider.mountErr = nil
	card.freeBytes = contentpage.ReserveBytes
	if _, err := store.AddBIOSFromCard(ctx, psx, "games/source/sample.bin"); err == nil || !strings.Contains(err.Error(), "room") {
		t.Errorf("card reserve ignored: %v", err)
	}
	card.freeBytes = 512 << 20
	card.publishErr = fs.ErrPermission
	if _, err := store.AddBIOSFromCard(ctx, psx, "games/source/sample.bin"); err == nil {
		t.Fatal("publish failure was ignored")
	}
	card.publishErr = nil
	if len(card.files) != 5 || provider.updates != 0 {
		t.Fatalf("failed picks changed storage: %d files, %d updates", len(card.files), provider.updates)
	}
	names, err := store.AddBIOSFromCard(ctx, psx, "games/source/sample.bin")
	if err != nil || !slices.Equal(names, []string{"sample.bin"}) || !bytes.Equal(card.files["games/psx/BIOS/sample.bin"], sample) {
		t.Fatalf("PSX import: %v, %v", names, err)
	}
	names, err = store.AddBIOSFromCard(ctx, neo, "games/source/neogeo.zip")
	if err != nil || len(names) != 3 || provider.updates != 2 {
		t.Fatalf("Neo Geo import: %v, %v, %d updates", names, err, provider.updates)
	}
	for name, size := range map[string]int{"sp-s2.sp1": 128 << 10, "000-lo.lo": 64 << 10, "sfix.sfix": 128 << 10} {
		if got := card.files["games/neogeo/BIOS/"+name]; !bytes.Equal(got, bytes.Repeat([]byte{0x42}, size)) {
			t.Errorf("saved %s: %d bytes", name, len(got))
		}
	}
	list, err := store.BIOSFiles(ctx)
	if err != nil || len(list.Files) != 4 || len(card.files) != 9 {
		t.Fatalf("inventory after picks: %+v, %v, %d files", list, err, len(card.files))
	}
	for _, item := range list.Files {
		if !item.Auto || len(item.Files) != 1 {
			t.Errorf("expected a ready BIOS: %+v", item)
		}
	}
}
