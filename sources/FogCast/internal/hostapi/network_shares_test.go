package hostapi_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
)

type networkShareAPIService struct {
	coreLibraryAPIService
	added   []sharemount.Share
	removed []string
	addErr  error
}

func (s *networkShareAPIService) ListNetworkShares() (fogcast.NetworkShares, error) {
	return fogcast.NetworkShares{Supported: true, Shares: []sharemount.Status{{ID: "abc", Server: "nas", Name: "Games", Path: "/run/fogcast/shares/abc", Mounted: true}}}, nil
}

func (s *networkShareAPIService) AddNetworkShare(_ context.Context, share sharemount.Share) (sharemount.Status, error) {
	if s.addErr != nil {
		return sharemount.Status{}, s.addErr
	}
	s.added = append(s.added, share)
	return sharemount.Status{ID: "abc", Server: share.Server, Name: share.Name, Username: share.Username, Path: "/run/fogcast/shares/abc", Mounted: true}, nil
}

func (s *networkShareAPIService) RemoveNetworkShare(id string) error {
	if id != "abc" {
		return sharemount.ErrUnknownShare
	}
	s.removed = append(s.removed, id)
	return nil
}

func TestNetworkShareRoutes(t *testing.T) {
	s := &networkShareAPIService{}
	handler := hostapi.New(s)
	list := mediaRequest(handler, "GET", "/api/v1/library/network-shares", "", "")
	var got fogcast.NetworkShares
	if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &got) != nil || !got.Supported || len(got.Shares) != 1 || got.Shares[0].Path != "/run/fogcast/shares/abc" {
		t.Fatalf("list %d %s", list.Code, list.Body.String())
	}
	add := mediaRequest(handler, "POST", "/api/v1/library/network-shares", `{"server":"nas","share":"Games","username":"deano","password":"pw"}`, "application/json")
	if add.Code != 201 || len(s.added) != 1 || s.added[0].Password != "pw" {
		t.Fatalf("add %d %s", add.Code, add.Body.String())
	}
	var status map[string]any
	if json.Unmarshal(add.Body.Bytes(), &status) != nil || status["password"] != nil || status["mounted"] != true {
		t.Fatalf("add answer %s", add.Body.String())
	}
	for _, tc := range []struct {
		err  error
		code int
	}{{sharemount.ErrLogin, 403}, {sharemount.ErrUnsupported, 501}, {sharemount.ErrBadShare, 400}, {context.DeadlineExceeded, 502}} {
		s.addErr = tc.err
		if got := mediaRequest(handler, "POST", "/api/v1/library/network-shares", `{"server":"nas","share":"Games"}`, "application/json"); got.Code != tc.code {
			t.Fatalf("%v = %d %s", tc.err, got.Code, got.Body.String())
		}
	}
	for _, body := range []string{`{"server":"","share":"Games"}`, `{"server":"nas","share":"/"}`, `{"server":"nas","share":"Games","extra":1}`} {
		if got := mediaRequest(handler, "POST", "/api/v1/library/network-shares", body, "application/json"); got.Code != 400 {
			t.Fatalf("%s = %d", body, got.Code)
		}
	}
	if got := mediaRequest(handler, "DELETE", "/api/v1/library/network-shares/abc", "", ""); got.Code != 204 || len(s.removed) != 1 {
		t.Fatalf("remove %d %s", got.Code, got.Body.String())
	}
	if got := mediaRequest(handler, "DELETE", "/api/v1/library/network-shares/zzz", "", ""); got.Code != 404 {
		t.Fatalf("remove unknown %d", got.Code)
	}
	if got := mediaRequest(hostapi.New(&coreLibraryAPIService{}), "GET", "/api/v1/library/network-shares", "", ""); got.Code != 501 {
		t.Fatalf("host without shares %d", got.Code)
	}
}
