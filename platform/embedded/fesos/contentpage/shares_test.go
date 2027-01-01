// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/contentpage"
)

type fakeSharesProvider struct {
	configured []ConfiguredShare
	servers    []ShareServer
	listErr    error
	addErr     error
	removeErr  error
	lastAdd    ShareAddRequest
	lastList   ShareListRequest
	removedID  string
}

func (f *fakeSharesProvider) ListConfiguredShares(context.Context) []ConfiguredShare {
	return append([]ConfiguredShare(nil), f.configured...)
}

func (f *fakeSharesProvider) FindShareServers(context.Context) ([]ShareServer, error) {
	return append([]ShareServer(nil), f.servers...), nil
}

func (f *fakeSharesProvider) ListShareNames(_ context.Context, req ShareListRequest) ([]string, error) {
	f.lastList = req
	if f.listErr != nil {
		return nil, f.listErr
	}
	return []string{"Games", "ROMs"}, nil
}

func (f *fakeSharesProvider) AddShare(_ context.Context, req ShareAddRequest) (ConfiguredShare, error) {
	f.lastAdd = req
	if f.addErr != nil {
		return ConfiguredShare{}, f.addErr
	}
	s := ConfiguredShare{ID: "smb0", Server: req.Server, Share: req.Share, Mounted: true}
	f.configured = []ConfiguredShare{s}
	return s, nil
}

func (f *fakeSharesProvider) RemoveShare(_ context.Context, id string) error {
	f.removedID = id
	if f.removeErr != nil {
		return f.removeErr
	}
	f.configured = nil
	return nil
}

func loginTestServer(t *testing.T, srv *Server) *http.Cookie {
	t.Helper()
	h := srv.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"pin":"`+srv.auth.PIN()+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(contentpage.Header, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		return c
	}
	t.Fatal("missing session cookie")
	return nil
}

func doShareReq(h http.Handler, cookie *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
	var r *bytes.Buffer
	if body == "" {
		r = &bytes.Buffer{}
	} else {
		r = bytes.NewBufferString(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.AddCookie(cookie)
	req.Header.Set(contentpage.Header, "1")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSharesRoutesUnconfiguredReturn404(t *testing.T) {
	srv, err := NewServer(context.Background(), Config{
		Storage:      &fakeStorage{},
		FailureDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginTestServer(t, srv)
	h := srv.Handler()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/shares/servers"},
		{http.MethodPost, "/api/shares/list"},
		{http.MethodPost, "/api/shares"},
		{http.MethodDelete, "/api/shares/smb0"},
	} {
		rec := doShareReq(h, cookie, tc.method, tc.path, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}

func TestSharesRoutesLifecycle(t *testing.T) {
	fake := &fakeSharesProvider{
		servers: []ShareServer{{Name: "NAS", Address: "192.168.1.10", Via: []string{"manual"}}},
	}
	srv, err := NewServer(context.Background(), Config{
		Storage:      &fakeStorage{},
		Shares:       fake,
		FailureDelay: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginTestServer(t, srv)
	h := srv.Handler()

	// Find servers
	rec := doShareReq(h, cookie, http.MethodGet, "/api/shares/servers", "")
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("192.168.1.10")) {
		t.Fatalf("servers = %d %s", rec.Code, rec.Body.String())
	}

	// List shares unsupported -> 501
	fake.listErr = ErrShareListUnsupported
	rec = doShareReq(h, cookie, http.MethodPost, "/api/shares/list", `{"address":"192.168.1.10"}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("list unsupported = %d, want 501", rec.Code)
	}

	// List shares validation
	rec = doShareReq(h, cookie, http.MethodPost, "/api/shares/list", `{"address":"  "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty address = %d, want 400", rec.Code)
	}

	// Add share
	rec = doShareReq(h, cookie, http.MethodPost, "/api/shares", `{"server":"192.168.1.10","share":"Games","username":"deano"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add = %d %s", rec.Code, rec.Body.String())
	}
	var added ConfiguredShare
	if err := json.Unmarshal(rec.Body.Bytes(), &added); err != nil || !added.Mounted || added.ID != "smb0" {
		t.Fatalf("added = %+v err=%v", added, err)
	}

	// State includes configured share
	rec = doShareReq(h, cookie, http.MethodGet, "/api/state", "")
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"smb0"`)) {
		t.Fatalf("state missing share: %d %s", rec.Code, rec.Body.String())
	}

	// Remove missing -> 404
	fake.removeErr = ErrShareNotFound
	rec = doShareReq(h, cookie, http.MethodDelete, "/api/shares/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("remove missing = %d, want 404", rec.Code)
	}

	// Remove existing -> 200
	fake.removeErr = nil
	rec = doShareReq(h, cookie, http.MethodDelete, "/api/shares/smb0", "")
	if rec.Code != http.StatusOK || fake.removedID != "smb0" {
		t.Fatalf("remove = %d id=%q", rec.Code, fake.removedID)
	}

	// Add error -> 502
	fake.addErr = errors.New("auth rejected")
	rec = doShareReq(h, cookie, http.MethodPost, "/api/shares", `{"server":"nas","share":"Games"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("add error = %d, want 502", rec.Code)
	}
}
