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
}

func (p *fakeBIOSProvider) InstalledDescriptors(context.Context) ([]corepackage.Descriptor, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.descriptors), nil
}

func (p *fakeBIOSProvider) WithDataFS(_ context.Context, fn func(fsys fs.FS) error) error {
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
