package hostapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/smbdiscover"
)

func TestShareRoutesFindServersAndListShares(t *testing.T) {
	was, wasList := shareFinder, shareLister
	t.Cleanup(func() { shareFinder, shareLister = was, wasList })
	shareFinder = func(context.Context, time.Duration) []smbdiscover.Server {
		return []smbdiscover.Server{{Name: "DEANO-CLAWZ", Address: "192.0.2.5", Via: []string{"netbios"}}}
	}
	var gotUser, gotPass string
	shareLister = func(_ context.Context, address, user, pass, _ string) ([]string, error) {
		gotUser, gotPass = user, pass
		if address == "192.0.2.9" {
			return nil, smbdiscover.ErrShares
		}
		return []string{"Games"}, nil
	}
	mux := http.NewServeMux()
	registerLibraryShares(mux)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodGet, "/api/v1/library/shares", "")
	var found struct{ Servers []smbdiscover.Server }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &found) != nil || len(found.Servers) != 1 || found.Servers[0].Name != "DEANO-CLAWZ" {
		t.Fatalf("find = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodPost, "/api/v1/library/shares/list", `{"address":"192.0.2.5","username":"deano","password":"pw"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Games"`) || gotUser != "deano" || gotPass != "pw" {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/v1/library/shares/list", `{"address":"192.0.2.9"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("refused login = %d", rec.Code)
	}
	for _, body := range []string{`{"address":""}`, `{"address":"//x/y"}`, `{"address":"a","extra":1}`} {
		if rec := do(http.MethodPost, "/api/v1/library/shares/list", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", body, rec.Code)
		}
	}
	shareLister = func(context.Context, string, string, string, string) ([]string, error) {
		return nil, errors.New("that server is not answering")
	}
	if rec := do(http.MethodPost, "/api/v1/library/shares/list", `{"address":"192.0.2.5"}`); rec.Code != http.StatusBadGateway {
		t.Fatalf("silent server = %d", rec.Code)
	}
}
