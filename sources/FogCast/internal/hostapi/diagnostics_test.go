package hostapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestMeshLaunchErrorsUseTheirOwnStatuses(t *testing.T) {
	cart := meshcontent.SumSHA256([]byte("cart"))
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"checking", &meshcontent.ExecuteBlockedError{Block: meshcontent.BlockEnsureProgress}, http.StatusConflict, "CONTENT_CHECKING"},
		{"missing", &meshcontent.ContentMissingError{Kind: meshcontent.SlotPrimaryMedia, ID: cart}, http.StatusUnprocessableEntity, "CONTENT_MISSING"},
		{"missing after check", &meshcontent.ExecuteBlockedError{Block: meshcontent.BlockContentMissing}, http.StatusUnprocessableEntity, "CONTENT_MISSING"},
		{"pull failed", meshcontent.ErrContentPullFailed, http.StatusUnprocessableEntity, "CONTENT_PULL_FAILED"},
		{"link failed", meshcontent.ErrContentLinkFailed, http.StatusUnprocessableEntity, "CONTENT_LINK_FAILED"},
		{"unreachable", meshcontent.ErrContentUnreachable, http.StatusServiceUnavailable, "CONTENT_UNREACHABLE"},
		{"lease required", &meshcontent.LeaseDeniedError{Code: "KIT_LEASE_REQUIRED"}, http.StatusForbidden, "KIT_LEASE_DENIED"},
		{"abi skew", &meshcontent.ExecuteBlockedError{Block: meshcontent.BlockVersionSkew}, http.StatusConflict, "ABI_INELIGIBLE"},
		{"abi missing", &meshcontent.ExecuteBlockedError{Block: meshcontent.BlockNoExecutor}, http.StatusConflict, "ABI_INELIGIBLE"},
		{"lease", meshcontent.ErrLeaseNotFree, http.StatusForbidden, "KIT_LEASE_DENIED"},
		{"timeout", meshcontent.ErrCheckingTimeout, http.StatusGatewayTimeout, "CONTENT_CHECKING_TIMEOUT"},
		{"snapshot", &fogcast.LaunchSnapshotError{Reason: "target disabled"}, http.StatusConflict, "LAUNCH_CHANGED"},
		{"other block", &meshcontent.ExecuteBlockedError{Block: meshcontent.BlockBrowseOnly}, http.StatusServiceUnavailable, "TARGET_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeSessionError(w, tc.err)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
			if tc.code != "TARGET_UNAVAILABLE" && strings.Contains(w.Body.String(), "TARGET_UNAVAILABLE") {
				t.Fatalf("collapsed to target unavailable: %s", w.Body.String())
			}
		})
	}
}

func TestKitLeaseBusyLaunchIsConflict(t *testing.T) {
	w := httptest.NewRecorder()
	writeSessionError(w, &protocol.APIError{Code: protocol.CodeKitLeaseBusy, Message: "KIT_LEASE_BUSY", Phase: "request"})
	body := w.Body.String()
	if w.Code != http.StatusConflict || !strings.Contains(body, `"code":"KIT_LEASE_BUSY"`) || !strings.Contains(body, "Another session is using this FES") || strings.Contains(body, "failed internally") {
		t.Fatalf("status %d body %s", w.Code, body)
	}
}

func TestSessionErrorSafeDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  *protocol.APIError
		want string
	}{
		{"retained admission", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "Target retains an earlier error; use Stop to clear it, then retry.", Phase: "admission"}, "Target retains an earlier error; use Stop"},
		{"recovery", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime recovery is required", Phase: "recovery"}, "Target recovery is required; use Stop"},
		{"transport", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "Cannot reach the target; check its address, network, and agent service.", Phase: "connection"}, "Cannot reach the target"},
		{"unknown", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "secret /private/token", Phase: "secret"}, "MiSTer is unavailable"},
		{"api", &protocol.APIError{Code: protocol.CodeVersionMismatch, Message: "secret"}, "target API version is missing or unsupported; expected v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeSessionError(w, tc.err)
			body := w.Body.String()
			if !strings.Contains(body, tc.want) || strings.Contains(body, "secret") || strings.Contains(body, "/private") {
				t.Fatalf("unsafe or unhelpful response: %s", body)
			}
		})
	}
}

func TestSessionMissingDirectVideoPartIsActionable(t *testing.T) {
	for _, tc := range []struct {
		name, message, phase, want string
	}{
		{"missing part", "native video shell requires a matching Direct video part for this exact core package", "request", "Install a matching Direct video part for this core package before launch."},
		{"unknown target message", "native video shell requires a matching Direct video part /private/secret", "request", "FogCast request is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeBadRequest, Message: tc.message, Phase: tc.phase})
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "/private") {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
			if tc.name == "missing part" && !strings.Contains(w.Body.String(), `"phase":"admission"`) {
				t.Fatalf("lost admission phase: %s", w.Body.String())
			}
		})
	}
}

func TestSessionROMRequirementIsActionable(t *testing.T) {
	for _, tc := range []struct {
		name, message, phase, want string
	}{
		{"admission phase", "required ROM must select an exact-size binary for this package and named ROM requirement", "admission", "Select a matching firmware or ROM file for this core package before launch."},
		{"request phase", "required ROM must select an exact-size binary for this package and named ROM requirement", "request", "Select a matching firmware or ROM file for this core package before launch."},
		{"unknown target message", "required ROM must select an exact-size binary /private/secret", "admission", "FogCast request is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeSessionError(w, &protocol.APIError{Code: protocol.CodeBadRequest, Message: tc.message, Phase: tc.phase})
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "/private") {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
			if tc.name != "unknown target message" && !strings.Contains(w.Body.String(), `"phase":"admission"`) {
				t.Fatalf("lost admission phase: %s", w.Body.String())
			}
		})
	}
}

func TestMessageForTheUserIsShown(t *testing.T) {
	const want = "this game needs your own copy of its DSP-1B chip: put dsp1b.rom in the BIOS folder"
	for name, write := range map[string]func(http.ResponseWriter, error){"launch": writeSessionError, "entry": writeCoreLibraryError} {
		w := httptest.NewRecorder()
		write(w, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", Message: want, ForUser: true})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) || !strings.Contains(w.Body.String(), `"phase":"admission"`) {
			t.Fatalf("%s: status %d body %s", name, w.Code, w.Body.String())
		}
		// The same words decoded from a remote do not pass.
		var remote protocol.APIError
		if err := json.Unmarshal([]byte(`{"code":"BAD_REQUEST","message":"/private/secret","phase":"admission","ForUser":true}`), &remote); err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		write(w, &remote)
		if strings.Contains(w.Body.String(), "/private") {
			t.Fatalf("%s leaked a remote message: %s", name, w.Body.String())
		}
	}
}
