package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type capController struct {
	fakeController
	caps   protocol.TargetCapabilities
	capErr *protocol.APIError
}

func (c *capController) Capabilities(context.Context) (protocol.TargetCapabilities, *protocol.APIError) {
	return c.caps, c.capErr
}

func TestCapabilitiesEndpointAuthSuccessAndErrors(t *testing.T) {
	noCapSrv := httptest.NewServer(httpapi.New(&fakeController{}, "test-token", "test", discardLogger()))
	defer noCapSrv.Close()
	if status, _ := corePackageRequest(t, noCapSrv, http.MethodGet, "/v1/capabilities", "", "test-token", nil); status != http.StatusNotImplemented {
		t.Fatalf("unsupported controller status = %d, want 501", status)
	}

	want := protocol.TargetCapabilities{
		Platform:            "de10_nano",
		ProgrammingProfiles: []string{"fes-gp-v1", "mister-gameboy-v1"},
		ABIs: []protocol.RuntimeABI{{
			ID:         "fes.application",
			Major:      1,
			Minor:      0,
			Interfaces: []protocol.RuntimeInterface{{ID: "fes.gamepad", Major: 1, Minor: 0}},
		}},
	}
	ctrl := &capController{caps: want}
	srv := httptest.NewServer(httpapi.New(ctrl, "test-token", "test", discardLogger()))
	defer srv.Close()

	if status, _ := corePackageRequest(t, srv, http.MethodGet, "/v1/capabilities", "", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", status)
	}
	status, body := corePackageRequest(t, srv, http.MethodGet, "/v1/capabilities", "", "test-token", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d body=%s", status, body)
	}
	var got protocol.TargetCapabilities
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	ctrl.capErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "offline"}
	if status, _ := corePackageRequest(t, srv, http.MethodGet, "/v1/capabilities", "", "test-token", nil); status != http.StatusServiceUnavailable {
		t.Fatalf("unavailable status = %d, want 503", status)
	}
}
