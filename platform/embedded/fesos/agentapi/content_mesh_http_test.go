// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type memContentEntry struct {
	data    []byte
	modTime time.Time
}

type memContentFS struct {
	mu    sync.Mutex
	files map[string]memContentEntry
	total uint64
	free  uint64
	clock time.Time
}

func newMemContentFS(total, free uint64) *memContentFS {
	return &memContentFS{
		files: make(map[string]memContentEntry),
		total: total,
		free:  free,
		clock: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
	}
}

func (m *memContentFS) advance(d time.Duration) {
	m.mu.Lock()
	m.clock = m.clock.Add(d)
	m.mu.Unlock()
}

type memFileInfo struct {
	name    string
	size    int64
	dir     bool
	modTime time.Time
}

func (fi memFileInfo) Name() string       { return fi.name }
func (fi memFileInfo) Size() int64        { return fi.size }
func (fi memFileInfo) Mode() fs.FileMode  { if fi.dir { return fs.ModeDir | 0o755 }; return 0o644 }
func (fi memFileInfo) ModTime() time.Time { return fi.modTime }
func (fi memFileInfo) IsDir() bool        { return fi.dir }
func (fi memFileInfo) Sys() any           { return nil }

type memDirEntry struct {
	info memFileInfo
}

func (de memDirEntry) Name() string               { return de.info.name }
func (de memDirEntry) IsDir() bool                { return de.info.dir }
func (de memDirEntry) Type() fs.FileMode          { return de.info.Mode().Type() }
func (de memDirEntry) Info() (fs.FileInfo, error) { return de.info, nil }

func (m *memContentFS) ReadDir(_ context.Context, relDir string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := strings.TrimSuffix(relDir, "/") + "/"
	seen := make(map[string]memFileInfo)
	found := false
	for k, e := range m.files {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		found = true
		rest := strings.TrimPrefix(k, prefix)
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			name := rest[:idx]
			if _, ok := seen[name]; !ok {
				seen[name] = memFileInfo{name: name, dir: true, modTime: e.modTime}
			}
			continue
		}
		seen[rest] = memFileInfo{name: rest, size: int64(len(e.data)), modTime: e.modTime}
	}
	if !found {
		return nil, fs.ErrNotExist
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, 0, len(names))
	for _, n := range names {
		out = append(out, memDirEntry{info: seen[n]})
	}
	return out, nil
}

func (m *memContentFS) Stat(_ context.Context, relPath string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.files[relPath]; ok {
		return memFileInfo{name: path.Base(relPath), size: int64(len(e.data)), modTime: e.modTime}, nil
	}
	prefix := strings.TrimSuffix(relPath, "/") + "/"
	for k, e := range m.files {
		if strings.HasPrefix(k, prefix) {
			return memFileInfo{name: path.Base(relPath), dir: true, modTime: e.modTime}, nil
		}
	}
	return nil, fs.ErrNotExist
}

func (m *memContentFS) ReadFile(_ context.Context, relPath string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.files[relPath]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return bytes.Clone(e.data), nil
}

func (m *memContentFS) WriteAtomic(_ context.Context, relPath string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clock = m.clock.Add(time.Second)
	m.files[relPath] = memContentEntry{data: bytes.Clone(data), modTime: m.clock}
	return nil
}

func (m *memContentFS) Remove(_ context.Context, relPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[relPath]; !ok {
		return fs.ErrNotExist
	}
	delete(m.files, relPath)
	return nil
}

func (m *memContentFS) StatFS(context.Context) (uint64, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.total, m.free, nil
}

func sha256HexBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestContentCacheHTTPWithTargetClient(t *testing.T) {
	const bearer = "cache-test-bearer"
	ctx := context.Background()
	mem := newMemContentFS(1<<30, 1<<30)
	cache := NewContentCache(ContentCacheConfig{
		FS:           mem,
		MaxBytes:     200,
		ReserveBytes: 0,
	})
	handler := newContentCacheMux(http.NotFoundHandler(), cache, false, bearer, false)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(u, bearer, srv.Client())

	// 1. Empty index has non-nil Entries slice.
	idx, err := client.CacheIndex(ctx)
	if err != nil || idx.UsedBytes != 0 || idx.MaxBytes != 200 || idx.FreeBytes != 200 || len(idx.Entries) != 0 {
		t.Fatalf("empty CacheIndex = %+v err=%v", idx, err)
	}

	rom1 := bytes.Repeat([]byte{0x11}, 120)
	id1 := protocol.ContentIdentity{SHA256: sha256HexBytes(rom1), Size: int64(len(rom1)), Extension: "nes"}

	// 2. Absent probe.
	pr, err := client.ProbeContent(ctx, protocol.SystemNES, id1)
	if err != nil || pr.Present {
		t.Fatalf("absent ProbeContent = %+v err=%v", pr, err)
	}

	// 3. Digest mismatch -> 422, nothing stored.
	badData := bytes.Repeat([]byte{0x99}, 120)
	if _, err := client.UploadContent(ctx, protocol.SystemNES, id1, bytes.NewReader(badData)); err == nil || !strings.Contains(err.Error(), string(protocol.CodeDigestMismatch)) {
		t.Fatalf("expected DIGEST_MISMATCH, got %v", err)
	}
	if _, statErr := mem.Stat(ctx, path.Join(DefaultContentCacheRoot, "nes", id1.SHA256+".nes")); statErr == nil {
		t.Fatalf("digest mismatch must not persist file")
	}

	// 4. Unsupported extension -> 422.
	badExt := protocol.ContentIdentity{SHA256: id1.SHA256, Size: id1.Size, Extension: "sfc"}
	if _, err := client.UploadContent(ctx, protocol.SystemNES, badExt, bytes.NewReader(rom1)); err == nil || !strings.Contains(err.Error(), string(protocol.CodeUnsupportedSystem)) {
		t.Fatalf("expected UNSUPPORTED_SYSTEM, got %v", err)
	}

	// 5. Bad Content-Type -> 400.
	badCTReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/v2/cache/nes/"+id1.SHA256+"?extension=nes", bytes.NewReader(rom1))
	badCTReq.Header.Set("Authorization", "Bearer "+bearer)
	badCTReq.Header.Set("Content-Type", "text/plain")
	if resp, err := srv.Client().Do(badCTReq); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad Content-Type = %v err=%v", resp, err)
	} else {
		_ = resp.Body.Close()
	}

	// 6. Oversized upload > MaxBytes -> 507 CACHE_FULL.
	bigROM := bytes.Repeat([]byte{0x77}, 250)
	bigID := protocol.ContentIdentity{SHA256: sha256HexBytes(bigROM), Size: int64(len(bigROM)), Extension: "nes"}
	if _, err := client.UploadContent(ctx, protocol.SystemNES, bigID, bytes.NewReader(bigROM)); err == nil || !strings.Contains(err.Error(), string(protocol.CodeCacheFull)) {
		t.Fatalf("expected CACHE_FULL, got %v", err)
	}

	// 7. Valid upload -> created, re-upload -> present, probe -> hit, index -> 1 entry.
	up1, err := client.UploadContent(ctx, protocol.SystemNES, id1, bytes.NewReader(rom1))
	if err != nil || up1.Result != protocol.CacheUploadCreated {
		t.Fatalf("UploadContent(1) = %+v err=%v", up1, err)
	}
	up1Again, err := client.UploadContent(ctx, protocol.SystemNES, id1, bytes.NewReader(rom1))
	if err != nil || up1Again.Result != protocol.CacheUploadPresent {
		t.Fatalf("UploadContent(1 again) = %+v err=%v", up1Again, err)
	}
	prHit, err := client.ProbeContent(ctx, protocol.SystemNES, id1)
	if err != nil || !prHit.Present || prHit.Content == nil || *prHit.Content != id1 {
		t.Fatalf("ProbeContent hit = %+v err=%v", prHit, err)
	}
	idx, err = client.CacheIndex(ctx)
	if err != nil || idx.UsedBytes != 120 || idx.FreeBytes != 80 || len(idx.Entries) != 1 {
		t.Fatalf("CacheIndex after upload 1 = %+v err=%v", idx, err)
	}

	// 8. LRU eviction: uploading 120 more bytes evicts rom1 (MaxBytes=200).
	mem.advance(10 * time.Second)
	rom2 := bytes.Repeat([]byte{0x22}, 120)
	id2 := protocol.ContentIdentity{SHA256: sha256HexBytes(rom2), Size: int64(len(rom2)), Extension: "nes"}
	up2, err := client.UploadContent(ctx, protocol.SystemNES, id2, bytes.NewReader(rom2))
	if err != nil || up2.Result != protocol.CacheUploadCreated {
		t.Fatalf("UploadContent(2) = %+v err=%v", up2, err)
	}
	if prOld, err := client.ProbeContent(ctx, protocol.SystemNES, id1); err != nil || prOld.Present {
		t.Fatalf("expected rom1 evicted, got %+v err=%v", prOld, err)
	}

	// 9. CachedIdentity: absent, invalid slug, present (mapped + cached), missing file.
	if ci, err := client.CachedIdentity(ctx, "my-nes-game"); err != nil || ci.Present {
		t.Fatalf("absent CachedIdentity = %+v err=%v", ci, err)
	}
	badSlugReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v2/hostless/identity/BAD_SLUG", nil)
	badSlugReq.Header.Set("Authorization", "Bearer "+bearer)
	if resp, err := srv.Client().Do(badSlugReq); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad slug status = %v err=%v", resp, err)
	} else {
		_ = resp.Body.Close()
	}
	lmBytes, _ := json.Marshal(contentLaunchMapFile{
		Format: 1,
		Entries: map[string]contentLaunchMapItem{
			"my-nes-game":  {GameID: "my-nes-game", System: protocol.SystemNES, Content: id2},
			"missing-game": {GameID: "missing-game", System: protocol.SystemNES, Content: id1},
		},
	})
	_ = mem.WriteAtomic(ctx, path.Join(DefaultContentCacheRoot, contentCacheLaunchMapFile), lmBytes)
	ciHit, err := client.CachedIdentity(ctx, "my-nes-game")
	if err != nil || !ciHit.Present || ciHit.System == nil || *ciHit.System != protocol.SystemNES || ciHit.Content == nil || *ciHit.Content != id2 {
		t.Fatalf("CachedIdentity hit = %+v err=%v", ciHit, err)
	}
	ciMiss, err := client.CachedIdentity(ctx, "missing-game")
	if err != nil || ciMiss.Present {
		t.Fatalf("CachedIdentity missing file = %+v err=%v", ciMiss, err)
	}

	// 10. Read-only mode rejects PUT with 405 Allow: GET.
	roSrv := httptest.NewServer(newContentCacheMux(http.NotFoundHandler(), cache, true, bearer, false))
	defer roSrv.Close()
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, roSrv.URL+"/v2/cache/nes/"+id2.SHA256+"?extension=nes", bytes.NewReader(rom2))
	putReq.Header.Set("Authorization", "Bearer "+bearer)
	putReq.Header.Set("Content-Type", "application/octet-stream")
	resp, err := roSrv.Client().Do(putReq)
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET" {
		t.Fatalf("read-only PUT = %v allow=%q err=%v", resp, resp.Header.Get("Allow"), err)
	}
	_ = resp.Body.Close()
}

func TestMeshContentHTTPAndStrictLeaseGuard(t *testing.T) {
	const (
		bearer    = "mesh-test-bearer"
		nodeID    = "11111111-2222-4333-8444-555555555555"
		hostToken = "launcher-secret"
	)
	ctx := context.Background()

	goodPayload := []byte("mesh-expansion-payload-ok")
	goodID := MeshContentID{Algorithm: "sha256", Digest: sha256HexBytes(goodPayload)}
	badPayload := []byte("mesh-bad-payload")
	badID := MeshContentID{Algorithm: "sha256", Digest: sha256HexBytes(badPayload)}
	absentID := MeshContentID{Algorithm: "sha256", Digest: strings.Repeat("a", 64)}

	// Mock host serving /api/v1/mesh/content/{source,object}.
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+hostToken || r.Header.Get("X-FogCast-Target-ID") != nodeID {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		qID := r.URL.Query().Get("id")
		switch r.URL.Path {
		case "/api/v1/mesh/content/source":
			adv := qID == goodID.String() || qID == badID.String()
			writeJSON(w, http.StatusOK, map[string]bool{"advertises": adv})
		case "/api/v1/mesh/content/object":
			w.Header().Set("Content-Type", "application/octet-stream")
			switch qID {
			case goodID.String():
				_, _ = w.Write(goodPayload)
			case badID.String():
				_, _ = w.Write([]byte("corrupted-bytes"))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hostSrv.Close()

	mem := newMemContentFS(1<<30, 1<<30)
	launcherCfg, _ := json.Marshal(map[string]string{
		"api":       hostSrv.URL,
		"token":     hostToken,
		"target_id": nodeID,
	})
	_ = mem.WriteAtomic(ctx, DefaultMeshLauncherConfigPath, launcherCfg)

	source := NewLauncherMeshSource(func(ctx context.Context) ([]byte, error) {
		return mem.ReadFile(ctx, DefaultMeshLauncherConfigPath)
	}, func() (*http.Client, error) {
		return hostSrv.Client(), nil
	})
	pkgID := strings.Repeat("b", 64)
	store := NewMeshContentStore(MeshContentStoreConfig{
		FS:           mem,
		NodeID:       nodeID,
		Source:       source,
		ReserveBytes: 0,
		PackageInventory: func() ([]MeshEligibleABI, []string) {
			return []MeshEligibleABI{{ID: "fes.computer", Major: 1}}, []string{pkgID}
		},
	})
	ctrl := NewStateController(StateControllerConfig{Board: "de25nano", BootID: "boot-mesh"})
	leaseMgr := NewKitLeaseManager(KitLeaseManagerConfig{TTL: 10 * time.Second, BootID: "boot-mesh"})
	defer leaseMgr.Close()

	meshMux := newMeshContentMux(http.NotFoundHandler(), store, false, bearer, false)
	root := newKitControlMux(meshMux, ctrl, leaseMgr, nil, nil, false, bearer, false)
	srv := httptest.NewServer(root)
	defer srv.Close()

	do := func(method, reqPath, leaseTok, body string) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+reqPath, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		if leaseTok != "" {
			req.Header.Set(KitLeaseHeader, leaseTok)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Node document (and query rejection).
	resp := do(http.MethodGet, "/v1/mesh/content/node", "", "")
	var nodeDoc struct {
		NodeID   string            `json:"node_id"`
		ABIs     []MeshEligibleABI `json:"abis"`
		Packages []string          `json:"packages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&nodeDoc); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || nodeDoc.NodeID != nodeID || len(nodeDoc.ABIs) != 1 || len(nodeDoc.Packages) != 1 || nodeDoc.Packages[0] != pkgID {
		t.Fatalf("node doc = %d %+v", resp.StatusCode, nodeDoc)
	}
	if resp := do(http.MethodGet, "/v1/mesh/content/node?x=1", "", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("node with query = %d, want 400", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}

	// 2. Read-only slot, slots, and source routes (lease-free).
	resp = do(http.MethodGet, "/v1/mesh/content/slot?id="+goodID.String(), "", "")
	var slotDoc struct{ State string `json:"state"` }
	_ = json.NewDecoder(resp.Body).Decode(&slotDoc)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || slotDoc.State != string(MeshStateMissing) {
		t.Fatalf("initial slot = %d %+v", resp.StatusCode, slotDoc)
	}
	resp = do(http.MethodGet, "/v1/mesh/content/source?id="+goodID.String(), "", "")
	var srcDoc struct{ Advertises bool `json:"advertises"` }
	_ = json.NewDecoder(resp.Body).Decode(&srcDoc)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !srcDoc.Advertises {
		t.Fatalf("source advertises = %d %+v", resp.StatusCode, srcDoc)
	}
	resp = do(http.MethodGet, "/v1/mesh/content/slots?id="+goodID.String()+"&id="+absentID.String(), "", "")
	var batchDoc struct {
		Slots []struct {
			ID         string `json:"id"`
			State      string `json:"state"`
			Advertises bool   `json:"advertises"`
		} `json:"slots"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&batchDoc)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(batchDoc.Slots) != 2 || !batchDoc.Slots[0].Advertises || batchDoc.Slots[1].Advertises {
		t.Fatalf("slots batch = %d %+v", resp.StatusCode, batchDoc)
	}
	var tooMany []string
	for i := 0; i < MeshMaxSlotBatch+1; i++ {
		tooMany = append(tooMany, "id="+goodID.String())
	}
	if resp := do(http.MethodGet, "/v1/mesh/content/slots?"+strings.Join(tooMany, "&"), "", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("slots >128 = %d, want 400", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}

	// 3. Strict kit lease guard on pull and link.
	for _, p := range []string{"/v1/mesh/content/pull?id=" + goodID.String(), "/v1/mesh/content/link?name=exp1"} {
		resp := do(http.MethodPost, p, "", "")
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("unleased POST %s = %d, want 403", p, resp.StatusCode)
		}
		if code := decodeErrorCode(t, resp); code != "KIT_LEASE_REQUIRED" {
			t.Fatalf("unleased POST %s code = %q", p, code)
		}
	}

	// 4. Leased pull & link lifecycle.
	grant, err := leaseMgr.Claim(kitlease.ClaimRequest{RequestID: randHex32(t), Owner: "host@mesh", Purpose: "mesh-test"})
	if err != nil {
		t.Fatal(err)
	}
	if resp := do(http.MethodPost, "/v1/mesh/content/pull?id="+goodID.String(), grant.Token, "x"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("pull with body = %d, want 400", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if resp := do(http.MethodPost, "/v1/mesh/content/pull?id="+absentID.String(), grant.Token, ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unadvertised pull = %d, want 422", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if resp := do(http.MethodPost, "/v1/mesh/content/pull?id="+badID.String(), grant.Token, ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt pull = %d, want 422", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if store.Slot(ctx, badID) != MeshStateMissing {
		t.Fatalf("corrupt pull must leave slot missing")
	}
	resp = do(http.MethodPost, "/v1/mesh/content/pull?id="+goodID.String(), grant.Token, "")
	_ = json.NewDecoder(resp.Body).Decode(&slotDoc)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || slotDoc.State != string(MeshStatePresent) {
		t.Fatalf("valid pull = %d %+v", resp.StatusCode, slotDoc)
	}
	if store.Slot(ctx, goodID) != MeshStatePresent {
		t.Fatalf("expected goodID present after pull")
	}

	// Link missing object -> 422; invalid link name -> 422.
	if resp := do(http.MethodPost, "/v1/mesh/content/link?name=exp1", grant.Token, `{"content_id":"`+absentID.String()+`"}`); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("link missing = %d, want 422", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	if resp := do(http.MethodPost, "/v1/mesh/content/link?name=BAD", grant.Token, `{"content_id":"`+goodID.String()+`"}`); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("link bad name = %d, want 422", resp.StatusCode)
	} else {
		_ = resp.Body.Close()
	}
	// Valid link + idempotent retry.
	for i := 0; i < 2; i++ {
		resp = do(http.MethodPost, "/v1/mesh/content/link?name=exp1", grant.Token, `{"content_id":"`+goodID.String()+`"}`)
		var linkDoc struct{ ContentID string `json:"content_id"` }
		_ = json.NewDecoder(resp.Body).Decode(&linkDoc)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || linkDoc.ContentID != goodID.String() {
			t.Fatalf("valid link #%d = %d %+v", i, resp.StatusCode, linkDoc)
		}
	}
	gotLink, err := mem.ReadFile(ctx, path.Join(DefaultMeshContentRoot, "links", "exp1"))
	if err != nil || string(gotLink) != goodID.String()+"\n" {
		t.Fatalf("stored link = %q err=%v", string(gotLink), err)
	}
}

type barrierMeshSource struct {
	objects map[string][]byte
	entered chan struct{}
	release chan struct{}
}

func (b *barrierMeshSource) Advertises(id MeshContentID) bool {
	_, ok := b.objects[id.String()]
	return ok
}

func (b *barrierMeshSource) Open(_ context.Context, id MeshContentID) (io.ReadCloser, error) {
	data, ok := b.objects[id.String()]
	if !ok {
		return nil, io.EOF
	}
	b.entered <- struct{}{}
	<-b.release
	return io.NopCloser(bytes.NewReader(data)), nil
}

func TestMeshContentConcurrentPullCapacity(t *testing.T) {
	ctx := context.Background()
	mem := newMemContentFS(1<<20, 1<<20)
	payloadA := bytes.Repeat([]byte("A"), 40)
	payloadB := bytes.Repeat([]byte("B"), 40)
	sumA := sha256.Sum256(payloadA)
	sumB := sha256.Sum256(payloadB)
	idA := MeshContentID{Algorithm: "sha256", Digest: hex.EncodeToString(sumA[:])}
	idB := MeshContentID{Algorithm: "sha256", Digest: hex.EncodeToString(sumB[:])}

	src := &barrierMeshSource{
		objects: map[string][]byte{
			idA.String(): payloadA,
			idB.String(): payloadB,
		},
		entered: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	store := NewMeshContentStore(MeshContentStoreConfig{
		FS:             mem,
		NodeID:         "de25-test",
		Source:         src,
		MaxBytes:       60,
		ReserveBytes:   0,
		MaxObjectBytes: 60,
	})

	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []MeshContentID{idA, idB} {
		wg.Add(1)
		go func(cid MeshContentID) {
			defer wg.Done()
			_, err := store.Pull(ctx, cid)
			errs <- err
		}(id)
	}
	<-src.entered
	<-src.entered
	close(src.release)
	wg.Wait()
	close(errs)

	var okCount, failCount int
	for err := range errs {
		if err == nil {
			okCount++
		} else {
			failCount++
		}
	}
	if okCount != 1 || failCount != 1 {
		t.Fatalf("concurrent pull ok=%d fail=%d, want 1 and 1", okCount, failCount)
	}
	if used := store.usedBytes(ctx); used != 40 {
		t.Fatalf("usedBytes = %d, want 40", used)
	}
	store.mu.Lock()
	pending := store.pendingBytes
	store.mu.Unlock()
	if pending != 0 {
		t.Fatalf("pendingBytes = %d, want 0", pending)
	}

	// Plenty of quota/free-space headroom: pendingBytes must not shrink maxAllowedBytes below MaxObjectBytes.
	headroom := NewMeshContentStore(MeshContentStoreConfig{
		FS:             newMemContentFS(1<<20, 1<<20),
		NodeID:         "de25-test",
		Source:         src,
		MaxBytes:       1 << 20,
		ReserveBytes:   0,
		MaxObjectBytes: 60,
	})
	headroom.mu.Lock()
	headroom.pendingBytes = 50
	headroom.mu.Unlock()
	if got := headroom.maxAllowedBytes(ctx); got != 60 {
		t.Fatalf("maxAllowedBytes with headroom and pending=50 = %d, want 60", got)
	}
}
