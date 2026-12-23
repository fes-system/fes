// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
)

func TestProgramBackendDevModeRoutes(t *testing.T) {
	b := &ProgramBackend{}
	// Unset handlers return 404.
	req := httptest.NewRequest(http.MethodGet, "http://native.invalid/api/v1/kit/dev-mode", nil)
	resp, err := b.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unset GET: resp=%v err=%v", resp, err)
	}

	var cur ProgramDevModeState
	b.SetDevModeHandlers(
		func(context.Context) (ProgramDevModeState, error) {
			return cur, nil
		},
		func(_ context.Context, enabled, hold bool) (ProgramDevModeState, error) {
			if _, err := storagepolicy.EncodeDevMode(storagepolicy.DevModeSettings{Enabled: enabled, Hold: hold}); err != nil {
				return ProgramDevModeState{}, err
			}
			if !enabled {
				hold = false
			}
			cur = ProgramDevModeState{Enabled: enabled, Hold: hold}
			return cur, nil
		},
	)

	// Enable + hold.
	putReq := httptest.NewRequest(http.MethodPut, "http://native.invalid/api/v1/kit/dev-mode", strings.NewReader(`{"enabled":true,"hold":true}`))
	putResp, err := b.RoundTrip(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT enable+hold: resp=%v err=%v", putResp, err)
	}
	var got ProgramDevModeState
	if err := json.NewDecoder(putResp.Body).Decode(&got); err != nil || !got.Enabled || !got.Hold {
		t.Fatalf("PUT body: %+v err=%v", got, err)
	}

	// GET returns updated state.
	getResp, err := b.RoundTrip(httptest.NewRequest(http.MethodGet, "http://native.invalid/api/v1/kit/dev-mode", nil))
	if err != nil || getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET: resp=%v err=%v", getResp, err)
	}
	if err := json.NewDecoder(getResp.Body).Decode(&got); err != nil || !got.Enabled || !got.Hold {
		t.Fatalf("GET body: %+v err=%v", got, err)
	}

	// Hold while disabled returns 409 DEV_MODE_OFF directly through ParseDevMode -> EncodeDevMode.
	conflictResp, err := b.RoundTrip(httptest.NewRequest(http.MethodPut, "http://native.invalid/api/v1/kit/dev-mode", strings.NewReader(`{"enabled":false,"hold":true}`)))
	if err != nil || conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got resp=%v err=%v", conflictResp, err)
	}
	var errBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(conflictResp.Body).Decode(&errBody); err != nil || errBody.Error.Code != "DEV_MODE_OFF" {
		t.Fatalf("expected DEV_MODE_OFF error code, got %+v err=%v", errBody, err)
	}
}
