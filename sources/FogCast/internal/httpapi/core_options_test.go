package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsHTTPController struct {
	fakeDevelopmentController
	calls    int
	last     protocol.CoreOptionsRequest
	admitted bool
}

func (c *coreOptionsHTTPController) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, _ protocol.DevelopmentMediaBinding) (protocol.CoreOptions, *protocol.APIError) {
	c.calls++
	c.admitted = kitlease.Admitted(ctx)
	c.last = req
	return protocol.CoreOptions{Options: []protocol.CoreOption{}}, nil
}

func TestCoreOptionsRouteRequiresLeaseAndValidRequest(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	c := &coreOptionsHTTPController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithKitLease(manager))

	for _, tc := range []struct {
		body, lease string
		want        int
	}{
		{`{}`, "", http.StatusForbidden},
		{`{"set":{"id":0,"value":1}}`, grant.Token, http.StatusBadRequest},
		{`{"set":{"id":128,"value":1}}`, grant.Token, http.StatusBadRequest},
		{`{"set":{"id":70,"value":256}}`, grant.Token, http.StatusBadRequest},
		{`{"unknown":1}`, grant.Token, http.StatusBadRequest},
		{`{} {}`, grant.Token, http.StatusBadRequest},
		{`{}`, grant.Token, http.StatusOK},
		{`{"set":{"id":70,"value":4}}`, grant.Token, http.StatusOK},
		{`{"game_id":"game-seven","reset":true}`, grant.Token, http.StatusBadRequest},
		{`{"set":{"id":70,"value":0},"game_id":"game-seven","reset":true}`, grant.Token, http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/session/core-options", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer bearer")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(httpapi.KitLeaseHeader, tc.lease)
		(protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}).SetHeaders(r.Header)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("body=%s status=%d want=%d response=%s", tc.body, w.Code, tc.want, w.Body)
		}
	}
	if c.calls != 3 || c.last.Set == nil || !c.last.Reset || c.last.GameID != "game-seven" || *c.last.Set != (protocol.CoreOptionChange{ID: 70, Value: 0}) || !c.admitted {
		t.Fatalf("calls=%d last=%+v admitted=%v", c.calls, c.last, c.admitted)
	}
}
