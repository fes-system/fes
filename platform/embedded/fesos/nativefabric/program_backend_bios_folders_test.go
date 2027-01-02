// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func TestEncodeDecodeBIOSFolders(t *testing.T) {
	raw, err := EncodeBIOSFolders([]string{"/fesdata3/my-bios", "/fesdata3/my-bios/", "/smb0/EmuHD/BIOS"})
	if err != nil {
		t.Fatalf("EncodeBIOSFolders: %v", err)
	}
	got, err := DecodeBIOSFolders(raw)
	if err != nil {
		t.Fatalf("DecodeBIOSFolders: %v", err)
	}
	want := []string{"/fesdata3/my-bios", "/smb0/EmuHD/BIOS"}
	if !slices.Equal(got, want) {
		t.Fatalf("decoded = %v, want %v", got, want)
	}
	if _, err := DecodeBIOSFolders([]byte(`{"version":2,"folders":[]}`)); err == nil {
		t.Fatal("expected version rejection")
	}
	if _, err := EncodeBIOSFolders([]string{"/etc/passwd"}); err == nil {
		t.Fatal("expected non-media path rejection")
	}
	if display, rel, ok := NormalizeBIOSFolderPath("/smb0/EmuHD/BIOS"); !ok || display != "/smb0/EmuHD/BIOS" || rel != "smb0/EmuHD/BIOS" {
		t.Fatalf("NormalizeBIOSFolderPath(smb0) = (%q, %q, %t), want (/smb0/EmuHD/BIOS, smb0/EmuHD/BIOS, true)", display, rel, ok)
	}
}

func TestExtraBIOSRootsFeedInventoryAndDreamcastDirs(t *testing.T) {
	t.Cleanup(func() { SetExtraBIOSRoots(nil) })
	SetExtraBIOSRoots([]string{"custom/bios", "smb0/EmuHD/BIOS"})

	fsys := fstest.MapFS{
		"custom/bios/scph5501.bin":       &fstest.MapFile{Data: make([]byte, 512<<10)},
		"smb0/EmuHD/BIOS/neogeo/sp-s2.sp1": &fstest.MapFile{Data: make([]byte, 128<<10)},
	}
	sizes, _ := ScanFESData3BIOSSizesAndMissing(context.Background(), fsys)
	if !slices.Contains(sizes["psx"], 512<<10) {
		t.Fatalf("expected psx BIOS size from custom card folder, got %+v", sizes["psx"])
	}
	if !slices.Contains(sizes["neogeo"], 128<<10) {
		t.Fatalf("expected neogeo BIOS size from smb0 folder, got %+v", sizes["neogeo"])
	}
	dirs := dreamcastBIOSDirs()
	if !slices.Contains(dirs, "fesdata3/custom/bios") || !slices.Contains(dirs, "smb0/EmuHD/BIOS") {
		t.Fatalf("dreamcastBIOSDirs missing extra roots: %+v", dirs)
	}
}

type fakeBIOSFoldersProvider struct {
	folders []string
}

func (f *fakeBIOSFoldersProvider) list() hostclient.BIOSFolders {
	out := make([]hostclient.BIOSFolder, 0, len(f.folders))
	for _, p := range f.folders {
		out = append(out, hostclient.BIOSFolder{Path: p, Chosen: true, State: "read"})
	}
	return hostclient.BIOSFolders{Folders: out, Offers: []hostclient.BIOSShareOffer{}}
}

func (f *fakeBIOSFoldersProvider) ListBIOSFolders(context.Context, bool) (hostclient.BIOSFolders, error) {
	return f.list(), nil
}

func (f *fakeBIOSFoldersProvider) ChooseBIOSFolder(_ context.Context, folderPath string) (hostclient.BIOSFolders, error) {
	if !slices.Contains(f.folders, folderPath) {
		f.folders = append(f.folders, folderPath)
	}
	return f.list(), nil
}

func (f *fakeBIOSFoldersProvider) ForgetBIOSFolder(_ context.Context, folderPath string) (hostclient.BIOSFolders, error) {
	idx := slices.Index(f.folders, folderPath)
	if idx < 0 {
		return hostclient.BIOSFolders{}, ErrUnknownBIOSFolder
	}
	f.folders = append(f.folders[:idx], f.folders[idx+1:]...)
	return f.list(), nil
}

func TestProgramBackendBIOSFoldersRoutes(t *testing.T) {
	b := &ProgramBackend{}
	prov := &fakeBIOSFoldersProvider{}
	b.SetBIOSFolders(prov)

	// GET empty.
	r := doBackendReq(t, b, http.MethodGet, "/api/v1/library/bios/folders", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d", r.StatusCode)
	}
	var list hostclient.BIOSFolders
	if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if len(list.Folders) != 0 {
		t.Fatalf("expected empty folders, got %+v", list.Folders)
	}

	// POST invalid path -> 400.
	if r := doBackendReq(t, b, http.MethodPost, "/api/v1/library/bios/folders", `{"path":"/etc/passwd"}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST invalid path = %d, want 400", r.StatusCode)
	}

	// POST valid card path -> 201.
	r = doBackendReq(t, b, http.MethodPost, "/api/v1/library/bios/folders", `{"path":"/fesdata3/custom-bios"}`)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("POST valid path = %d, want 201", r.StatusCode)
	}
	if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if len(list.Folders) != 1 || list.Folders[0].Path != "/fesdata3/custom-bios" || !list.Folders[0].Chosen {
		t.Fatalf("unexpected POST list: %+v", list.Folders)
	}

	// DELETE unknown -> 404.
	if r := doBackendReq(t, b, http.MethodDelete, "/api/v1/library/bios/folders?path=/fesdata3/missing", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE missing = %d, want 404", r.StatusCode)
	}

	// DELETE chosen -> 200 empty.
	r = doBackendReq(t, b, http.MethodDelete, "/api/v1/library/bios/folders?path=/fesdata3/custom-bios", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("DELETE chosen = %d, want 200", r.StatusCode)
	}
	if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if len(list.Folders) != 0 {
		t.Fatalf("expected empty folders after DELETE, got %+v", list.Folders)
	}
}
