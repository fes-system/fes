package hostapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
	"github.com/fes-system/fes/sources/software/internal/smbdiscover"
)

// shareContentFake is a kit host: the content page fake plus shares.
type shareContentFake struct {
	contentFake
	shareMu   sync.Mutex
	supported bool
	shares    []sharemount.Status
	added     []sharemount.Share
	addErr    error
}

func (f *shareContentFake) ListNetworkShares() (fogcast.NetworkShares, error) {
	f.shareMu.Lock()
	defer f.shareMu.Unlock()
	return fogcast.NetworkShares{Supported: f.supported, Shares: append([]sharemount.Status(nil), f.shares...)}, nil
}

func (f *shareContentFake) AddNetworkShare(_ context.Context, share sharemount.Share) (sharemount.Status, error) {
	f.shareMu.Lock()
	defer f.shareMu.Unlock()
	if f.addErr != nil {
		return sharemount.Status{}, f.addErr
	}
	f.added = append(f.added, share)
	status := sharemount.Status{ID: sharemount.ShareID(share.Server, share.Name), Server: share.Server, Name: share.Name,
		Username: share.Username, Mounted: true, Path: "/run/fogcast/shares/x"}
	f.shares = append(f.shares, status)
	return status, nil
}

func (f *shareContentFake) RemoveNetworkShare(id string) error {
	f.shareMu.Lock()
	defer f.shareMu.Unlock()
	for i, share := range f.shares {
		if share.ID == id {
			f.shares = append(f.shares[:i], f.shares[i+1:]...)
			return nil
		}
	}
	return sharemount.ErrUnknownShare
}

func shareContentFixture(t *testing.T, service ContentPageService) *contentClient {
	t.Helper()
	previous := contentPageFailureDelay
	contentPageFailureDelay = 0
	t.Cleanup(func() { contentPageFailureDelay = previous })
	page, err := NewContentPage(context.Background(), service, t.TempDir(), filepath.Join(t.TempDir(), "content-page.json"))
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	server := httptest.NewServer(page.Handler())
	t.Cleanup(server.Close)
	client := &contentClient{t: t, server: server}
	if code := client.login(contentPIN(t, page)); code != http.StatusOK {
		t.Fatalf("login %d", code)
	}
	return client
}

func contentStateOf(t *testing.T, client *contentClient) contentState {
	t.Helper()
	response := client.do(http.MethodGet, "/api/state", nil, true)
	var state contentState
	if err := json.NewDecoder(response.Body).Decode(&state); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("state %d %v", response.StatusCode, err)
	}
	return state
}

func TestContentPageAddsAndRemovesNetworkShares(t *testing.T) {
	was, wasList := shareFinder, shareLister
	t.Cleanup(func() { shareFinder, shareLister = was, wasList })
	shareFinder = func(context.Context, time.Duration) []smbdiscover.Server {
		return []smbdiscover.Server{{Name: "NAS", Address: "192.0.2.5"}}
	}
	shareLister = func(_ context.Context, address, user, pass, _ string) ([]string, error) {
		if pass != "pw" {
			return nil, smbdiscover.ErrShares
		}
		return []string{"Games", "Music"}, nil
	}
	fake := &shareContentFake{supported: true}
	client := shareContentFixture(t, fake)

	if state := contentStateOf(t, client); state.NetworkShares == nil || !state.NetworkShares.Supported || len(state.NetworkShares.Shares) != 0 {
		t.Fatalf("state shares %+v", state.NetworkShares)
	}
	response := client.do(http.MethodGet, "/api/shares/servers", nil, true)
	var servers struct{ Servers []smbdiscover.Server }
	if err := json.NewDecoder(response.Body).Decode(&servers); err != nil || len(servers.Servers) != 1 {
		t.Fatalf("servers %d %+v %v", response.StatusCode, servers, err)
	}
	if code := client.do(http.MethodPost, "/api/shares/list", []byte(`{"address":"NAS","username":"player","password":"no"}`), true).StatusCode; code != http.StatusForbidden {
		t.Fatalf("wrong password listed shares: %d", code)
	}
	response = client.do(http.MethodPost, "/api/shares/list", []byte(`{"address":"NAS","username":"player","password":"pw"}`), true)
	var names struct{ Shares []string }
	if err := json.NewDecoder(response.Body).Decode(&names); err != nil || len(names.Shares) != 2 {
		t.Fatalf("list %d %+v %v", response.StatusCode, names, err)
	}

	response = client.do(http.MethodPost, "/api/shares", []byte(`{"server":"NAS","share":"Games","username":"player","password":"pw","domain":"HOME"}`), true)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("add %d", response.StatusCode)
	}
	if len(fake.added) != 1 || fake.added[0] != (sharemount.Share{Server: "NAS", Name: "Games", Username: "player", Password: "pw", Domain: "HOME"}) {
		t.Fatalf("added %+v", fake.added)
	}
	state := contentStateOf(t, client)
	if len(state.NetworkShares.Shares) != 1 || !state.NetworkShares.Shares[0].Mounted {
		t.Fatalf("after add %+v", state.NetworkShares)
	}
	id := state.NetworkShares.Shares[0].ID
	if code := client.do(http.MethodDelete, "/api/shares/"+id, nil, true).StatusCode; code != http.StatusNoContent {
		t.Fatalf("remove %d", code)
	}
	if code := client.do(http.MethodDelete, "/api/shares/"+id, nil, true).StatusCode; code != http.StatusNotFound {
		t.Fatalf("remove again %d", code)
	}

	fake.addErr = sharemount.ErrLogin
	if code := client.do(http.MethodPost, "/api/shares", []byte(`{"server":"NAS","share":"Games","password":"bad"}`), true).StatusCode; code != http.StatusForbidden {
		t.Fatalf("bad login %d", code)
	}
}

func TestContentPageShareRoutesNeedTheSession(t *testing.T) {
	fake := &shareContentFake{supported: true}
	client := shareContentFixture(t, fake)
	client.cookie = nil
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/shares/servers"},
		{http.MethodPost, "/api/shares/list"},
		{http.MethodPost, "/api/shares"},
		{http.MethodDelete, "/api/shares/abc"},
	} {
		if code := client.do(route.method, route.path, []byte(`{}`), true).StatusCode; code != http.StatusUnauthorized {
			t.Fatalf("%s %s without a session: %d", route.method, route.path, code)
		}
	}
	if len(fake.added) != 0 {
		t.Fatalf("added without a session: %+v", fake.added)
	}
}

func TestContentPageHasNoShareTabWhereTheHostMountsNone(t *testing.T) {
	client := shareContentFixture(t, &contentFake{})
	if state := contentStateOf(t, client); state.NetworkShares != nil {
		t.Fatalf("desktop host offered shares: %+v", state.NetworkShares)
	}
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/shares/servers", ""},
		{http.MethodPost, "/api/shares/list", `{"address":"NAS"}`},
		{http.MethodPost, "/api/shares", `{"server":"NAS","share":"Games"}`},
	} {
		if code := client.do(route.method, route.path, []byte(route.body), true).StatusCode; code != http.StatusNotImplemented {
			t.Fatalf("%s %s: %d", route.method, route.path, code)
		}
	}
}

func TestContentPageSaysWhenTheCardCannotMountShares(t *testing.T) {
	fake := &shareContentFake{supported: false}
	client := shareContentFixture(t, fake)
	if state := contentStateOf(t, client); state.NetworkShares == nil || state.NetworkShares.Supported {
		t.Fatalf("state shares %+v", state.NetworkShares)
	}
}
