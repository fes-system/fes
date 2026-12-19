package hostapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

type fakeKitNetwork struct {
	state    kitnetwork.State
	setErr   error
	set      []kitnetwork.Settings
	confirms int
}

func (f *fakeKitNetwork) State() kitnetwork.State { return f.state }
func (f *fakeKitNetwork) Set(_ context.Context, s kitnetwork.Settings) (kitnetwork.State, error) {
	f.set = append(f.set, s)
	if f.setErr != nil {
		return f.state, f.setErr
	}
	f.state = kitnetwork.State{Settings: s, Trial: s.Mode == kitnetwork.ModeStatic}
	return f.state, nil
}
func (f *fakeKitNetwork) Confirm() (kitnetwork.State, error) {
	f.confirms++
	if !f.state.Trial {
		return f.state, kitnetwork.ErrNoTrial
	}
	f.state.Trial = false
	return f.state, nil
}

func TestKitNetworkRoutes(t *testing.T) {
	n := &fakeKitNetwork{state: kitnetwork.State{Settings: kitnetwork.Settings{Mode: kitnetwork.ModeDHCP}}}
	h := KitNetworkHandler(n)
	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: not no-store", method, path)
		}
		return rec.Code, out
	}
	if code, out := do(http.MethodGet, "/api/v1/kit/network", ""); code != 200 || out["mode"] != "dhcp" {
		t.Fatalf("GET = %d %v", code, out)
	}
	if code, out := do(http.MethodPut, "/api/v1/kit/network", `{"mode":"static","address":"192.168.1.50/24","gateway":"192.168.1.1"}`); code != 200 || out["trial"] != true {
		t.Fatalf("PUT = %d %v", code, out)
	}
	if code, _ := do(http.MethodPut, "/api/v1/kit/network", `{"mode":"static","bogus":1}`); code != 400 {
		t.Fatalf("unknown field = %d", code)
	}
	if code, out := do(http.MethodPost, "/api/v1/kit/network/confirm", ""); code != 200 || out["trial"] != false {
		t.Fatalf("confirm = %d %v", code, out)
	}
	if code, out := do(http.MethodPost, "/api/v1/kit/network/confirm", ""); code != 409 {
		t.Fatalf("second confirm = %d %v", code, out)
	}
	n.setErr = &wrapped{kitnetwork.ErrInvalid, "the gateway must be another address in 192.168.1.0/24"}
	code, out := do(http.MethodPut, "/api/v1/kit/network", `{"mode":"static","address":"192.168.1.50/24","gateway":"10.0.0.1"}`)
	msg, _ := out["error"].(map[string]any)["message"].(string)
	if code != 400 || msg != "the gateway must be another address in 192.168.1.0/24" {
		t.Fatalf("invalid = %d %v", code, out)
	}
	n.setErr = errors.New("ip: boom")
	if code, out := do(http.MethodPut, "/api/v1/kit/network", `{"mode":"dhcp"}`); code != 500 || strings.Contains(out["error"].(map[string]any)["message"].(string), "boom") {
		t.Fatalf("apply failure = %d %v", code, out)
	}
}

type wrapped struct {
	err error
	msg string
}

func (w *wrapped) Error() string { return w.err.Error() + ": " + w.msg }
func (w *wrapped) Unwrap() error { return w.err }
