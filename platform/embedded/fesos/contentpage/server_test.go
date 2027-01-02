// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type fakeStorage struct {
	mu           sync.Mutex
	freeBytes    int64
	totalBytes   int64
	dirs         map[string]bool
	files        map[string][]byte
	playingID    string
	publishErr   error
	refreshCalls int
}

func newFakeStorage() *fakeStorage {
	return &fakeStorage{
		freeBytes:  512 << 20,
		totalBytes: 1 << 30,
		dirs:       map[string]bool{"games": true, "games/zx81": true},
		files:      map[string][]byte{},
	}
}

func (f *fakeStorage) StorageStatus(context.Context) (hostclient.LibraryStorage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var used, unusedObj, unusedBytes int64
	for rel, b := range f.files {
		sz := int64(len(b))
		used += sz
		if strings.HasPrefix(path.Base(rel), ".fes-upload-") && strings.HasSuffix(rel, ".part") {
			unusedObj++
			unusedBytes += sz
		}
	}
	return hostclient.LibraryStorage{
		DiskFreeBytes:  f.freeBytes - used,
		DiskTotalBytes: f.totalBytes,
		UnusedObjects:  unusedObj,
		UnusedBytes:    unusedBytes,
	}, nil
}

func (f *fakeStorage) ScanUserGames(context.Context) ([]nativefabric.FESData3UserGame, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []nativefabric.FESData3UserGame
	for rel, data := range f.files {
		base := path.Base(rel)
		if strings.HasPrefix(base, ".") {
			continue
		}
		dir := path.Dir(rel)
		if !strings.HasPrefix(dir, "games/") {
			continue
		}
		sys := strings.TrimPrefix(dir, "games/")
		stem := strings.TrimSuffix(base, path.Ext(base))
		out = append(out, nativefabric.FESData3UserGame{
			ID:           sys + "-" + strings.ToLower(stem),
			System:       sys,
			Title:        stem,
			Path:         nativefabric.FESData3MountPrefix + "/" + rel,
			RelativePath: base,
			Folder:       nativefabric.FESData3MountPrefix + "/" + dir,
			SizeBytes:    int64(len(data)),
		})
	}
	return out, nil
}

func (f *fakeStorage) RefreshLibrary(context.Context) error {
	f.mu.Lock()
	f.refreshCalls++
	f.mu.Unlock()
	return nil
}

func (f *fakeStorage) PlayingGameID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.playingID
}

func (f *fakeStorage) StatFile(_ context.Context, relPath string) (bool, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dirs[relPath] {
		return true, true, nil
	}
	if _, ok := f.files[relPath]; ok {
		return true, false, nil
	}
	return false, false, nil
}

func (f *fakeStorage) MkdirAll(_ context.Context, relDir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(relDir, "/")
	cur := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		f.dirs[cur] = true
	}
	return nil
}

func (f *fakeStorage) AppendPart(_ context.Context, partRel string, offset int64, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur := f.files[partRel]
	if int64(len(cur)) != offset {
		return errors.New("offset mismatch")
	}
	f.files[partRel] = append(cur, data...)
	return nil
}

func (f *fakeStorage) PublishPart(_ context.Context, partRel, targetRel string, replace bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.publishErr != nil {
		return f.publishErr
	}
	data, ok := f.files[partRel]
	if !ok {
		return fs.ErrNotExist
	}
	if _, exists := f.files[targetRel]; exists && !replace {
		return fs.ErrExist
	}
	f.files[targetRel] = data
	delete(f.files, partRel)
	return nil
}

func (f *fakeStorage) RemoveFile(_ context.Context, relPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[relPath]; !ok {
		return fs.ErrNotExist
	}
	delete(f.files, relPath)
	return nil
}

func (f *fakeStorage) CleanupParts(context.Context) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count, size int64
	for rel, b := range f.files {
		if strings.HasPrefix(path.Base(rel), ".fes-upload-") && strings.HasSuffix(rel, ".part") {
			count++
			size += int64(len(b))
			delete(f.files, rel)
		}
	}
	return count, size, nil
}

func newTestServer(t *testing.T) (*Server, *fakeStorage, *httptest.Server) {
	t.Helper()
	fsys := newFakeStorage()
	srv, err := NewServer(context.Background(), Config{
		Storage:      fsys,
		FailureDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetPort(8080)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Stop(context.Background())
	})
	return srv, fsys, ts
}

func doContentReq(t *testing.T, client *http.Client, method, url string, body io.Reader, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestContentPageAuthPINRotationAndLogout(t *testing.T) {
	srv, _, ts := newTestServer(t)
	client := &http.Client{Jar: newCookieJar()}

	// HTML page headers & content.
	resp := doContentReq(t, client, http.MethodGet, ts.URL+"/", nil, nil)
	rawHTML, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawHTML), "<title>Games on your FES</title>") {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Security-Policy") != contentpage.CSP ||
		resp.Header.Get("X-Frame-Options") != "DENY" ||
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected security headers: %+v", resp.Header)
	}

	// Missing X-FES-Content -> 403.
	resp = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing header GET /api/state = %d, want 403", resp.StatusCode)
	}

	// Missing session cookie -> 401.
	resp = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/state = %d, want 401", resp.StatusCode)
	}

	// 10 wrong PINs rotate the PIN.
	initialPIN := srv.ContentPageInfo().PIN
	for i := 0; i < contentpage.PINTries; i++ {
		bad := "000000"
		if initialPIN == bad {
			bad = "111111"
		}
		r := doContentReq(t, client, http.MethodPost, ts.URL+"/api/login",
			strings.NewReader(`{"pin":"`+bad+`"}`),
			map[string]string{contentpage.Header: "1", "Content-Type": "application/json"})
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong PIN attempt %d = %d, want 401", i, r.StatusCode)
		}
	}
	rotatedPIN := srv.ContentPageInfo().PIN
	if rotatedPIN == initialPIN {
		t.Fatalf("expected PIN rotation after %d failures, stayed %q", contentpage.PINTries, rotatedPIN)
	}

	// Login with rotated PIN succeeds and grants access.
	r := doContentReq(t, client, http.MethodPost, ts.URL+"/api/login",
		strings.NewReader(`{"pin":"`+rotatedPIN+`"}`),
		map[string]string{contentpage.Header: "1", "Content-Type": "application/json"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("valid login = %d, want 200", r.StatusCode)
	}

	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET /api/state = %d, want 200", r.StatusCode)
	}

	// Logout invalidates session.
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/logout", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/logout = %d, want 200", r.StatusCode)
	}
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/state after logout = %d, want 401", r.StatusCode)
	}
}

func TestContentPageUploadReplaceDeleteAndCleanup(t *testing.T) {
	srv, fsys, ts := newTestServer(t)
	client := &http.Client{Jar: newCookieJar()}
	pin := srv.ContentPageInfo().PIN
	r := doContentReq(t, client, http.MethodPost, ts.URL+"/api/login",
		strings.NewReader(`{"pin":"`+pin+`"}`),
		map[string]string{contentpage.Header: "1", "Content-Type": "application/json"})
	r.Body.Close()

	// Seed a stale .part file, confirm GET /api/state reports it, and verify POST /api/cleanup removes it.
	fsys.files["games/zx81/.fes-upload-stale.part"] = []byte("orphan")
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	var stBefore statePayload
	_ = json.NewDecoder(r.Body).Decode(&stBefore)
	r.Body.Close()
	if stBefore.Storage.UnusedObjects != 1 || stBefore.Storage.UnusedBytes != 6 {
		t.Fatalf("pre-cleanup storage = %+v, want unused 1/6", stBefore.Storage)
	}
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/cleanup", nil, map[string]string{contentpage.Header: "1"})
	var cleanRes hostclient.UnusedMediaCleanup
	_ = json.NewDecoder(r.Body).Decode(&cleanRes)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || cleanRes.DeletedObjects != 1 || cleanRes.DeletedBytes != 6 {
		t.Fatalf("cleanup = status:%d res:%+v", r.StatusCode, cleanRes)
	}
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	var stAfter statePayload
	_ = json.NewDecoder(r.Body).Decode(&stAfter)
	r.Body.Close()
	if stAfter.Storage.UnusedObjects != 0 || stAfter.Storage.UnusedBytes != 0 {
		t.Fatalf("post-cleanup storage = %+v, want unused 0/0", stAfter.Storage)
	}

	// Wrong file extension is rejected cleanly.
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?system=zx81&name=bad.tap",
		strings.NewReader("abc"), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad extension PUT = %d, want 400", r.StatusCode)
	}

	// Upload > uploadChunkSize (600 KiB) using atari-st (2 MiB limit) to verify multi-chunk AppendPart streaming.
	large := bytes.Repeat([]byte("Z"), 600<<10)
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?system=atari-st&name=Manic.st",
		bytes.NewReader(large), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("large upload = %d, want 200", r.StatusCode)
	}
	if !bytes.Equal(fsys.files["games/atari-st/Manic.st"], large) {
		t.Fatalf("uploaded bytes mismatch len=%d", len(fsys.files["games/atari-st/Manic.st"]))
	}

	// Wait briefly for async scan to finish, then confirm duplicate fails with 409 EXISTS.
	waitStateGame(t, client, ts.URL, "atari-st-manic", 600<<10)
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?system=atari-st&name=Manic.st",
		strings.NewReader("dup"), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate PUT = %d, want 409", r.StatusCode)
	}

	// Replace by game ID.
	replacement := []byte("new-manic-payload")
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?game=atari-st-manic&name=other.st",
		bytes.NewReader(replacement), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("replace PUT = %d, want 200", r.StatusCode)
	}
	waitStateGame(t, client, ts.URL, "atari-st-manic", int64(len(replacement)))

	// Delete and replace while playing return 409 BUSY (both ?game= and ?system=&name=&replace=1).
	fsys.mu.Lock()
	fsys.playingID = "atari-st-manic"
	fsys.mu.Unlock()
	r = doContentReq(t, client, http.MethodDelete, ts.URL+"/api/games/atari-st-manic", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE while playing = %d, want 409", r.StatusCode)
	}
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?game=atari-st-manic&name=other.st",
		strings.NewReader("busy"), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("replace PUT (?game) while playing = %d, want 409", r.StatusCode)
	}
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?system=atari-st&name=Manic.st&replace=1",
		strings.NewReader("busy"), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("replace PUT (?system=&replace=1) while playing = %d, want 409", r.StatusCode)
	}

	// Publish-time ErrMediaBusy race also returns 409 BUSY and removes its .part file.
	fsys.mu.Lock()
	fsys.playingID = ""
	fsys.publishErr = nativefabric.ErrMediaBusy
	fsys.mu.Unlock()
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?system=atari-st&name=Manic.st&replace=1",
		strings.NewReader("race"), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("publish-race PUT = %d, want 409", r.StatusCode)
	}
	fsys.mu.Lock()
	fsys.publishErr = nil
	for k := range fsys.files {
		if strings.HasSuffix(k, ".part") {
			t.Fatalf("leftover part %q after busy publish", k)
		}
	}
	fsys.mu.Unlock()

	// Stop playing and delete succeeds.
	fsys.mu.Lock()
	fsys.playingID = ""
	fsys.mu.Unlock()
	r = doContentReq(t, client, http.MethodDelete, ts.URL+"/api/games/atari-st-manic", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("DELETE idle = %d, want 200", r.StatusCode)
	}
	if _, exists := fsys.files["games/atari-st/Manic.st"]; exists {
		t.Fatal("deleted file still exists on card")
	}

	// Exceeding reserve space returns 507 Insufficient Storage.
	fsys.mu.Lock()
	fsys.freeBytes = contentpage.ReserveBytes + 100
	fsys.mu.Unlock()
	r = doContentReq(t, client, http.MethodPut, ts.URL+"/api/upload?system=zx81&name=TooBig.p",
		bytes.NewReader(make([]byte, 200)), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("over-capacity PUT = %d, want 507", r.StatusCode)
	}

	// Interrupted/truncated upload must remove its temporary .part file.
	prTrunc, pwTrunc := io.Pipe()
	go func() {
		_, _ = pwTrunc.Write([]byte("short"))
		_ = pwTrunc.CloseWithError(io.ErrUnexpectedEOF)
	}()
	reqTrunc, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/upload?system=zx81&name=Truncated.p", prTrunc)
	reqTrunc.ContentLength = 1024
	reqTrunc.Header.Set(contentpage.Header, "1")
	_, _ = client.Do(reqTrunc)
	deadline := time.Now().Add(2 * time.Second)
	for {
		leftover := ""
		fsys.mu.Lock()
		for k := range fsys.files {
			if strings.HasSuffix(k, ".part") || strings.Contains(k, "Truncated.p") {
				leftover = k
				break
			}
		}
		fsys.mu.Unlock()
		if leftover == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("leftover file %q after failed upload", leftover)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := srv.Addr(); got != "" {
		t.Fatalf("unstarted srv.Addr() = %q, want empty", got)
	}
}

func waitStateGame(t *testing.T, client *http.Client, baseURL, wantID string, wantSize int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r := doContentReq(t, client, http.MethodGet, baseURL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
		var st statePayload
		_ = json.NewDecoder(r.Body).Decode(&st)
		r.Body.Close()
		for _, g := range st.Games {
			if g.ID == wantID && g.SizeBytes == wantSize && !st.Scanning {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for game %q size=%d", wantID, wantSize)
}

type simpleCookieJar struct {
	mu      sync.Mutex
	cookies []*http.Cookie
}

func newCookieJar() http.CookieJar { return &simpleCookieJar{} }

func (j *simpleCookieJar) SetCookies(_ *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cookies {
		if c.MaxAge < 0 {
			for i := range j.cookies {
				if j.cookies[i].Name == c.Name {
					j.cookies = append(j.cookies[:i], j.cookies[i+1:]...)
					break
				}
			}
			continue
		}
		replaced := false
		for i := range j.cookies {
			if j.cookies[i].Name == c.Name {
				j.cookies[i] = c
				replaced = true
				break
			}
		}
		if !replaced {
			j.cookies = append(j.cookies, c)
		}
	}
}

func (j *simpleCookieJar) Cookies(_ *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]*http.Cookie(nil), j.cookies...)
}

type wireLinkDev struct {
	in  <-chan []byte
	out chan<- []byte
}

func (d wireLinkDev) Receive(buf []byte) (int, error) {
	select {
	case f := <-d.in:
		return copy(buf, f), nil
	default:
		return 0, nil
	}
}

func (d wireLinkDev) Transmit(frame []byte) error {
	select {
	case d.out <- append([]byte(nil), frame...):
		return nil
	default:
		return errors.New("tx ring full")
	}
}

type linkEndpoint struct {
	link *network.Link
}

func (e linkEndpoint) NewHTTPServer(cfg network.ServerConfig) (*network.HTTPServer, error) {
	return network.NewHTTPServer(e.link, cfg)
}

func TestContentPageStartAndStopLifecycle(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	sToC := make(chan []byte, 256)
	cToS := make(chan []byte, 256)
	linkSrv, err := network.NewLink(nil, wireLinkDev{in: cToS, out: sToC}, "192.0.2.10/24", "02:aa:00:00:01:01", "")
	if err != nil {
		t.Fatalf("NewLink srv: %v", err)
	}
	linkCli, err := network.NewLink(nil, wireLinkDev{in: sToC, out: cToS}, "192.0.2.20/24", "02:aa:00:00:01:02", "")
	if err != nil {
		t.Fatalf("NewLink cli: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkSrv.Start(ctx) }()
	go func() { defer wg.Done(); _ = linkCli.Start(ctx) }()
	defer func() { cancel(); wg.Wait() }()

	// Start content page on :8080 first and a second HTTPServer on :8182 second, matching cmd/fpgaload order.
	srv, err := NewServer(ctx, Config{Storage: newFakeStorage()})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(ctx, linkEndpoint{link: linkSrv}, uint16(contentpage.DefaultPort)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = srv.Stop(stopCtx)
	}()
	if got := srv.Addr(); got != "192.0.2.10:8080" {
		t.Fatalf("Addr() = %q, want 192.0.2.10:8080", got)
	}
	if info := srv.ContentPageInfo(); info.Port != contentpage.DefaultPort || len(info.PIN) != 6 {
		t.Fatalf("ContentPageInfo() = %+v, want port %d and 6-digit PIN", info, contentpage.DefaultPort)
	}

	otherSrv, err := network.NewHTTPServer(linkSrv, network.ServerConfig{
		Port:    8182,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }),
	})
	if err != nil {
		t.Fatalf("NewHTTPServer 8182: %v", err)
	}
	if err := otherSrv.Start(ctx); err != nil {
		t.Fatalf("otherSrv.Start: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = otherSrv.Shutdown(stopCtx)
	}()

	cli, err := network.NewHTTPClient(linkCli, network.TransportConfig{})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	r1, err := cli.Get("http://192.0.2.10:8182/health")
	if err != nil {
		t.Fatalf("GET :8182: %v", err)
	}
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf(":8182 status = %d", r1.StatusCode)
	}

	r2, err := cli.Get("http://192.0.2.10:8080/")
	if err != nil {
		t.Fatalf("GET :8080: %v", err)
	}
	body2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK || !bytes.Equal(body2, contentpage.HTML) {
		t.Fatalf(":8080 status=%d bodyLen=%d", r2.StatusCode, len(body2))
	}
}

func TestMaintenanceEndpointsAndAuth(t *testing.T) {
	ctx := context.Background()
	srv, err := NewServer(ctx, Config{Storage: newFakeStorage(), FailureDelay: -1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	client := &http.Client{Jar: newCookieJar()}

	// Login helper.
	pin := srv.ContentPageInfo().PIN
	r := doContentReq(t, client, http.MethodPost, ts.URL+"/api/login", bytes.NewReader([]byte(`{"pin":"`+pin+`"}`)), map[string]string{
		contentpage.Header: "1",
		"Content-Type":     "application/json",
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("login = %d", r.StatusCode)
	}
	r.Body.Close()

	// Without Maintenance configured, /api/state omits maintenance and routes return 501.
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	var stRaw map[string]any
	_ = json.NewDecoder(r.Body).Decode(&stRaw)
	r.Body.Close()
	if _, exists := stRaw["maintenance"]; exists {
		t.Fatalf("expected maintenance omitted when unconfigured, got %+v", stRaw["maintenance"])
	}
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/maintenance/screenshot"},
		{http.MethodGet, "/api/maintenance/dmesg"},
		{http.MethodGet, "/api/maintenance/backup"},
		{http.MethodPost, "/api/maintenance/restore"},
	} {
		r = doContentReq(t, client, ep.method, ts.URL+ep.path, bytes.NewReader([]byte("x")), map[string]string{contentpage.Header: "1"})
		r.Body.Close()
		if r.StatusCode != http.StatusNotImplemented {
			t.Fatalf("%s %s unconfigured = %d, want 501", ep.method, ep.path, r.StatusCode)
		}
	}

	// Register Maintenance callbacks via late-binding SetMaintenance.
	var gotDmesgLines int
	var gotDryRun bool
	var restoreErr error
	srv.SetMaintenance(&Maintenance{
		Screenshot: func(context.Context) ([]byte, error) {
			return []byte("\x89PNG\r\n\x1a\nfake"), nil
		},
		Dmesg: func(lines int) string {
			gotDmesgLines = lines
			return "line1\nline2\n"
		},
		Backup: func(context.Context) ([]byte, string, error) {
			return []byte("PK\x03\x04fake"), "fes-backup-20261226.zip", nil
		},
		Restore: func(_ context.Context, _ []byte, dryRun bool) (RestoreSummary, error) {
			gotDryRun = dryRun
			if restoreErr != nil {
				return RestoreSummary{}, restoreErr
			}
			return RestoreSummary{
				DryRun:     dryRun,
				TotalBytes: 12,
				Files:      []RestoreFileSummary{{Path: "FES/PREFS.JSON", Size: 12, SHA256: "abc"}},
			}, nil
		},
	})

	// Missing X-FES-Content -> 403; unauthenticated -> 401.
	noHdr := &http.Client{Jar: newCookieJar()}
	r = doContentReq(t, noHdr, http.MethodGet, ts.URL+"/api/maintenance/dmesg", nil, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("missing header dmesg = %d, want 403", r.StatusCode)
	}
	r = doContentReq(t, noHdr, http.MethodGet, ts.URL+"/api/maintenance/dmesg", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dmesg = %d, want 401", r.StatusCode)
	}

	// /api/state exposes all four capabilities.
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/state", nil, map[string]string{contentpage.Header: "1"})
	var st struct {
		Maintenance *maintenanceCaps `json:"maintenance"`
	}
	_ = json.NewDecoder(r.Body).Decode(&st)
	r.Body.Close()
	if st.Maintenance == nil || !st.Maintenance.Screenshot || !st.Maintenance.Dmesg || !st.Maintenance.Backup || !st.Maintenance.Restore {
		t.Fatalf("unexpected state maintenance caps: %+v", st.Maintenance)
	}

	// Screenshot.
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/maintenance/screenshot", nil, map[string]string{contentpage.Header: "1"})
	shotBody, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "image/png" || r.Header.Get("X-Content-Type-Options") != "nosniff" || !bytes.HasPrefix(shotBody, []byte("\x89PNG")) {
		t.Fatalf("screenshot status=%d ct=%q nosniff=%q", r.StatusCode, r.Header.Get("Content-Type"), r.Header.Get("X-Content-Type-Options"))
	}

	// Dmesg clamping and validation.
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/maintenance/dmesg?lines=99999", nil, map[string]string{contentpage.Header: "1"})
	dmesgBody, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || gotDmesgLines != contentpage.MaxDmesgLines || string(dmesgBody) != "line1\nline2\n" {
		t.Fatalf("dmesg clamp status=%d lines=%d body=%q", r.StatusCode, gotDmesgLines, string(dmesgBody))
	}
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/maintenance/dmesg?lines=abc", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid dmesg lines = %d, want 400", r.StatusCode)
	}

	// Backup download.
	r = doContentReq(t, client, http.MethodGet, ts.URL+"/api/maintenance/backup", nil, map[string]string{contentpage.Header: "1"})
	bkBody, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "application/zip" || !strings.Contains(r.Header.Get("Content-Disposition"), "fes-backup-20261226.zip") || !bytes.HasPrefix(bkBody, []byte("PK")) {
		t.Fatalf("backup status=%d ct=%q cd=%q", r.StatusCode, r.Header.Get("Content-Type"), r.Header.Get("Content-Disposition"))
	}

	// Restore dry_run, live, empty body, invalid backup error, and oversized body.
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/maintenance/restore?dry_run=1", bytes.NewReader([]byte("PK")), map[string]string{contentpage.Header: "1"})
	var rs RestoreSummary
	_ = json.NewDecoder(r.Body).Decode(&rs)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || !gotDryRun || !rs.DryRun || len(rs.Files) != 1 {
		t.Fatalf("restore dry_run status=%d gotDry=%t body=%+v", r.StatusCode, gotDryRun, rs)
	}
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/maintenance/restore", bytes.NewReader([]byte("PK")), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK || gotDryRun {
		t.Fatalf("restore live status=%d gotDry=%t", r.StatusCode, gotDryRun)
	}
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/maintenance/restore", nil, map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("restore empty = %d, want 400", r.StatusCode)
	}
	restoreErr = shell.ErrInvalidBackup
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/maintenance/restore", bytes.NewReader([]byte("bad")), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("restore invalid = %d, want 400", r.StatusCode)
	}
	restoreErr = nil
	r = doContentReq(t, client, http.MethodPost, ts.URL+"/api/maintenance/restore", bytes.NewReader(make([]byte, shell.MaxBackupArchiveSize+1)), map[string]string{contentpage.Header: "1"})
	r.Body.Close()
	if r.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("restore oversized = %d, want 413", r.StatusCode)
	}
}
