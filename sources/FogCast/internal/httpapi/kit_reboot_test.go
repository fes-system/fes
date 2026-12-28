package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeKitRebootController struct {
	prepare func(context.Context) (func(context.Context) error, *protocol.APIError)
}

func (f *fakeKitRebootController) PrepareKitReboot(ctx context.Context) (func(context.Context) error, *protocol.APIError) {
	return f.prepare(ctx)
}

func (f *fakeKitRebootController) PrepareKitShutdown(ctx context.Context) (func(context.Context) error, *protocol.APIError) {
	return f.prepare(ctx)
}

func TestKitShutdownEndpoint(t *testing.T) {
	finishCalls := 0
	shutdown := &fakeKitRebootController{prepare: func(context.Context) (func(context.Context) error, *protocol.APIError) {
		return func(context.Context) error { finishCalls++; return nil }, nil
	}}
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithKitShutdown(shutdown))
	post := func(handler http.Handler, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/kit/shutdown", nil)
		req.Header.Set("Authorization", "Bearer bearer")
		req.Header.Set(httpapi.KitLeaseHeader, token)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	if resp := post(handler, "someone-else"); resp.Code != http.StatusForbidden || finishCalls != 0 {
		t.Fatalf("without the lease: %d, finish calls %d", resp.Code, finishCalls)
	}
	if resp := post(handler, grant.Token); resp.Code != http.StatusAccepted || !resp.Flushed || finishCalls != 1 || resp.Body.String() != "{\"shutting_down\":true}\n" {
		t.Fatalf("shutdown: %d %q, finish calls %d", resp.Code, resp.Body, finishCalls)
	}
	guarded, _, _, token, _ := updateFixture(t, true, nil, httpapi.WithKitShutdown(shutdown))
	if resp := post(guarded, token); resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), `"UPDATE_CONFLICT"`) {
		t.Fatalf("during an update: %d %q", resp.Code, resp.Body)
	}
}

// The caller has the whole answer while the shutdown still waits for the menu
// to be read.
func TestKitShutdownAnswersBeforeItFinishes(t *testing.T) {
	finish := make(chan struct{})
	shutdown := &fakeKitRebootController{prepare: func(context.Context) (func(context.Context) error, *protocol.APIError) {
		return func(context.Context) error { <-finish; return nil }, nil
	}}
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	server := httptest.NewServer(httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitLease(manager), httpapi.WithKitShutdown(shutdown)))
	defer server.Close()
	defer close(finish)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/kit/shutdown", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer bearer")
	req.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusAccepted || string(body) != "{\"shutting_down\":true}\n" {
		t.Fatalf("shutdown: %d %q, %v", resp.StatusCode, body, err)
	}
}

func TestKitRebootEndpoint(t *testing.T) {
	t.Run("requires empty body and flushes 202 before finish", func(t *testing.T) {
		manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
		defer manager.Close()
		grant := claimKit(t, manager)
		finishCalls := 0
		kitReboot := &fakeKitRebootController{
			prepare: func(context.Context) (func(context.Context) error, *protocol.APIError) {
				return func(context.Context) error {
					finishCalls++
					return nil
				}, nil
			},
		}
		handler := httpapi.New(&fakeController{}, "bearer", "test", nil,
			httpapi.WithKitLease(manager),
			httpapi.WithKitReboot(kitReboot),
		)

		unauth := httptest.NewRequest(http.MethodPost, "/v1/kit/reboot", nil)
		unauthResp := httptest.NewRecorder()
		handler.ServeHTTP(unauthResp, unauth)
		if unauthResp.Code != http.StatusUnauthorized {
			t.Fatalf("unauth status = %d", unauthResp.Code)
		}

		nonEmpty := httptest.NewRequest(http.MethodPost, "/v1/kit/reboot", strings.NewReader("{}"))
		nonEmpty.Header.Set("Authorization", "Bearer bearer")
		nonEmpty.Header.Set(httpapi.KitLeaseHeader, grant.Token)
		nonEmptyResp := httptest.NewRecorder()
		handler.ServeHTTP(nonEmptyResp, nonEmpty)
		if nonEmptyResp.Code != http.StatusBadRequest {
			t.Fatalf("nonEmpty status = %d", nonEmptyResp.Code)
		}

		req := httptest.NewRequest(http.MethodPost, "/v1/kit/reboot", nil)
		req.Header.Set("Authorization", "Bearer bearer")
		req.Header.Set(httpapi.KitLeaseHeader, grant.Token)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusAccepted || !resp.Flushed || finishCalls != 1 {
			t.Fatalf("status=%d flushed=%v finishCalls=%d body=%q", resp.Code, resp.Flushed, finishCalls, resp.Body.String())
		}
		var payload map[string]bool
		if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil || !payload["rebooting"] {
			t.Fatalf("body=%q err=%v", resp.Body.String(), err)
		}
	})

	t.Run("maps busy and honors update exclusion", func(t *testing.T) {
		kitReboot := &fakeKitRebootController{
			prepare: func(context.Context) (func(context.Context) error, *protocol.APIError) {
				return nil, &protocol.APIError{Code: protocol.CodeBusy, Message: "kit reboot requires an idle kit"}
			},
		}
		handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithKitReboot(kitReboot))
		req := httptest.NewRequest(http.MethodPost, "/v1/kit/reboot", nil)
		req.Header.Set("Authorization", "Bearer bearer")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusConflict {
			t.Fatalf("busy status = %d", resp.Code)
		}

		guarded, _, _, token, _ := updateFixture(t, true, nil, httpapi.WithKitReboot(kitReboot))
		req2 := httptest.NewRequest(http.MethodPost, "/v1/kit/reboot", nil)
		req2.Header.Set("Authorization", "Bearer bearer")
		req2.Header.Set(httpapi.KitLeaseHeader, token)
		resp2 := httptest.NewRecorder()
		guarded.ServeHTTP(resp2, req2)
		if resp2.Code != http.StatusConflict || !strings.Contains(resp2.Body.String(), `"UPDATE_CONFLICT"`) {
			t.Fatalf("update blocked status = %d body=%q", resp2.Code, resp2.Body.String())
		}
	})
}
