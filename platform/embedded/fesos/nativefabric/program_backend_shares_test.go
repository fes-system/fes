// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

type fakeNetworkShares struct {
	mounted        bool
	shares         []hostclient.NetworkShare
	tree           fstest.MapFS
	addErr         error
	sawChildDeadln bool
}

func (f *fakeNetworkShares) ListNetworkShares(context.Context) hostclient.NetworkShares {
	return hostclient.NetworkShares{
		Supported: true,
		Shares:    append([]hostclient.NetworkShare(nil), f.shares...),
	}
}

func (f *fakeNetworkShares) AddNetworkShare(_ context.Context, server, share, username, _, _ string) (hostclient.NetworkShare, error) {
	if f.addErr != nil {
		return hostclient.NetworkShare{}, f.addErr
	}
	s := hostclient.NetworkShare{
		ID:       "smb0",
		Server:   server,
		Share:    share,
		Username: username,
		Path:     "/smb0",
		Mounted:  true,
	}
	f.mounted = true
	f.shares = []hostclient.NetworkShare{s}
	return s, nil
}

func (f *fakeNetworkShares) RemoveNetworkShare(_ context.Context, id string) error {
	if id != "smb0" || len(f.shares) == 0 {
		return ErrShareNotFound
	}
	f.mounted = false
	f.shares = nil
	return nil
}

func (f *fakeNetworkShares) BrowseSMBFolder(ctx context.Context, relPath string) ([]fs.DirEntry, error) {
	if !f.mounted {
		return nil, ErrShareNotMounted
	}
	if relPath != "" {
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= browseCountTimeBudget+time.Second {
			f.sawChildDeadln = true
		}
	}
	p := relPath
	if p == "" {
		p = "."
	}
	return fs.ReadDir(f.tree, p)
}

func doBackendReq(t *testing.T, b *ProgramBackend, method, target, body string) *http.Response {
	t.Helper()
	var r *http.Request
	var err error
	if body != "" {
		r, err = http.NewRequestWithContext(context.Background(), method, "http://fes.local"+target, strings.NewReader(body))
	} else {
		r, err = http.NewRequestWithContext(context.Background(), method, "http://fes.local"+target, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp, err := b.RoundTrip(r)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	return resp
}

func TestProgramBackendNetworkSharesAndBrowse(t *testing.T) {
	_, b, _ := backendFixture(t)

	// Without a provider: supported=false and browse returns 501.
	resp := doBackendReq(t, b, http.MethodGet, "/api/v1/library/network-shares", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET network-shares (nil) status = %d, want 200", resp.StatusCode)
	}
	var ns hostclient.NetworkShares
	if err := json.NewDecoder(resp.Body).Decode(&ns); err != nil {
		t.Fatal(err)
	}
	if ns.Supported || len(ns.Shares) != 0 {
		t.Fatalf("unexpected nil-provider shares: %+v", ns)
	}
	if r := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path=/smb0", ""); r.StatusCode != http.StatusNotImplemented {
		t.Fatalf("GET browse (nil) status = %d, want 501", r.StatusCode)
	}

	fake := &fakeNetworkShares{
		tree: fstest.MapFS{
			"Games/ZX81/maze.p":        {Data: []byte("p")},
			"Games/ZX81/readme.txt":    {Data: []byte("r")},
			"Games/ZX81/.DS_Store":     {Data: []byte("x")},
			"Games/ZX81/Extras/a.tzx":  {Data: []byte("t")},
			"Games/notes.txt":          {Data: []byte("n")},
			"Games/mslug.zip":          {Data: []byte("z")},
			"Games/.hidden/secret.p":   {Data: []byte("h")},
			"Empty/.keep":              {Data: []byte("k")},
			"README.md":                {Data: []byte("m")},
		},
	}
	b.SetNetworkShares(fake)

	// Unmounted browse returns 404.
	if r := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path=/smb0", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("GET browse (unmounted) status = %d, want 404", r.StatusCode)
	}

	// Bad POST rejected with 400.
	if r := doBackendReq(t, b, http.MethodPost, "/api/v1/library/network-shares", `{"server":"nas"}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST network-shares (missing share) status = %d, want 400", r.StatusCode)
	}

	// POST mounts share and GET lists it with /smb0 path.
	rAdd := doBackendReq(t, b, http.MethodPost, "/api/v1/library/network-shares", `{"server":"nas.local","share":"Games","username":"alice"}`)
	defer rAdd.Body.Close()
	if rAdd.StatusCode != http.StatusCreated {
		t.Fatalf("POST network-shares status = %d, want 201", rAdd.StatusCode)
	}
	rList := doBackendReq(t, b, http.MethodGet, "/api/v1/library/network-shares", "")
	defer rList.Body.Close()
	var list hostclient.NetworkShares
	if err := json.NewDecoder(rList.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if !list.Supported || len(list.Shares) != 1 || list.Shares[0].ID != "smb0" || list.Shares[0].Path != "/smb0" || !list.Shares[0].Mounted {
		t.Fatalf("unexpected listed shares: %+v", list)
	}

	// Reject paths outside /smb0 and traversal attempts.
	for _, bad := range []string{"/usb0", "/smb01", "/smb0/../etc", "/smb0/Games/../../etc"} {
		if r := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path="+bad, ""); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET browse(%q) status = %d, want 400", bad, r.StatusCode)
		}
	}

	// Browse root /smb0.
	rRoot := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path=/smb0", "")
	defer rRoot.Body.Close()
	if rRoot.StatusCode != http.StatusOK {
		t.Fatalf("GET browse(/smb0) status = %d, want 200", rRoot.StatusCode)
	}
	var root hostclient.GamesFolderListing
	if err := json.NewDecoder(rRoot.Body).Decode(&root); err != nil {
		t.Fatal(err)
	}
	if root.Path != "/smb0" || root.Files != 1 || root.Usable != 0 || len(root.Folders) != 2 {
		t.Fatalf("unexpected root listing: %+v", root)
	}
	if root.Folders[0].Name != "Empty" || root.Folders[0].Files != 0 || root.Folders[0].Usable != 0 {
		t.Fatalf("unexpected Empty folder: %+v", root.Folders[0])
	}
	if root.Folders[1].Name != "Games" || root.Folders[1].Folders != 1 || root.Folders[1].Files != 2 || root.Folders[1].Usable != 1 {
		t.Fatalf("unexpected Games folder: %+v", root.Folders[1])
	}

	// Browse /smb0/Games/ZX81.
	rZX := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path=/smb0/Games/ZX81", "")
	defer rZX.Body.Close()
	var zx hostclient.GamesFolderListing
	if err := json.NewDecoder(rZX.Body).Decode(&zx); err != nil {
		t.Fatal(err)
	}
	if zx.Path != "/smb0/Games/ZX81" || zx.Files != 2 || zx.Usable != 1 || len(zx.Folders) != 1 {
		t.Fatalf("unexpected ZX81 listing: %+v", zx)
	}
	if zx.Folders[0].Name != "Extras" || zx.Folders[0].Files != 1 || zx.Folders[0].Usable != 1 {
		t.Fatalf("unexpected Extras folder: %+v", zx.Folders[0])
	}

	// DELETE unknown returns 404; DELETE smb0 returns 204 and unmounts.
	if r := doBackendReq(t, b, http.MethodDelete, "/api/v1/library/network-shares/nope", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE unknown status = %d, want 404", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodDelete, "/api/v1/library/network-shares/smb0", ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE smb0 status = %d, want 204", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path=/smb0", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("GET browse after DELETE status = %d, want 404", r.StatusCode)
	}
}

func TestProgramBackendBrowseKeepsFoldersBeyondCountLimit(t *testing.T) {
	_, b, _ := backendFixture(t)
	tree := fstest.MapFS{}
	for i := range maxBrowseFolders + 5 {
		tree[fmt.Sprintf("Many/d%03d/rom.p", i)] = &fstest.MapFile{Data: []byte("r")}
	}
	fake := &fakeNetworkShares{mounted: true, tree: tree}
	b.SetNetworkShares(fake)

	resp := doBackendReq(t, b, http.MethodGet, "/api/v1/library/browse?path=/smb0/Many", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET browse(/smb0/Many) status = %d, want 200", resp.StatusCode)
	}
	var listing hostclient.GamesFolderListing
	if err := json.NewDecoder(resp.Body).Decode(&listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Folders) != maxBrowseFolders+5 {
		t.Fatalf("got %d folders, want %d (must not truncate)", len(listing.Folders), maxBrowseFolders+5)
	}
	if listing.Folders[maxBrowseFolders-1].Uncounted || listing.Folders[maxBrowseFolders-1].Usable != 1 {
		t.Fatalf("folder %d should be counted: %+v", maxBrowseFolders-1, listing.Folders[maxBrowseFolders-1])
	}
	for i := maxBrowseFolders; i < len(listing.Folders); i++ {
		if !listing.Folders[i].Uncounted {
			t.Fatalf("folder %d beyond limit should be Uncounted: %+v", i, listing.Folders[i])
		}
	}
	if !fake.sawChildDeadln {
		t.Fatal("expected child BrowseSMBFolder to receive bounded counting deadline")
	}
}
