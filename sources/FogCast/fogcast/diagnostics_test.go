package fogcast

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRetainedErrorAdmissionDiagnosticDoesNotChangeLifecycle(t *testing.T) {
	for _, retained := range []bool{false, true} {
		prior := protocol.Status{State: protocol.StateIdle}
		if retained {
			prior.LastError = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "secret /private/core.rbf"}
		}
		client := &fakeServiceClient{statusResult: prior, coreLoad: func(context.Context, int64, io.Reader) (protocol.Status, error) {
			return protocol.Status{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime is unavailable", Phase: "admission"}
		}}
		service := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
		_, err := service.LoadCore(context.Background(), 3, strings.NewReader("rbf"))
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Phase != "admission" || client.coreCalls != 1 || client.stopCalls != 0 {
			t.Fatalf("err=%v calls=%d stops=%d", err, client.coreCalls, client.stopCalls)
		}
		if retained && apiErr.Message != targetRetainedErrorMessage {
			t.Fatalf("missing retained diagnostic: %v", err)
		}
		if !retained && apiErr.Message == targetRetainedErrorMessage {
			t.Fatal("invented retained failure")
		}
	}
}

func TestCanonicalRemoteDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name           string
		err            error
		message, phase string
	}{
		{"recovery", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target runtime recovery is required"}, "Target recovery is required; use Stop to recover before launching again.", "recovery"},
		{"recovery phase", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "secret /private/token", Phase: "recovery"}, "Target recovery is required; use Stop to recover before launching again.", "recovery"},
		{"transport", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("secret endpoint")}, "Cannot reach the target; check its address, network, and agent service.", "connection"},
		{"unknown", &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "missing /private/core.rbf token", Phase: "secret"}, "MiSTer is unavailable", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := canonicalRemoteError(tc.err, protocol.CodeMiSTerUnavailable)
			var got *protocol.APIError
			if !errors.As(err, &got) || got.Message != tc.message || got.Phase != tc.phase {
				t.Fatalf("got=%+v", got)
			}
		})
	}
}

func TestSafeTargetDiagnosticRecognizedPhases(t *testing.T) {
	for _, phase := range []string{"request", "admission", "compatibility", "identity", "transfer", "transport", "program", "programming", "quiesce", "load", "save", "core_data", "recovery", "connection", "input", "lifecycle", "video"} {
		_, got := SafeTargetDiagnostic(&protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "secret", Phase: phase})
		if got != phase {
			t.Fatalf("lost recognized phase %q: %q", phase, got)
		}
	}
}

func TestCanonicalKitLeaseBusyRemainsBusy(t *testing.T) {
	err := canonicalRemoteError(&protocol.APIError{Code: protocol.CodeKitLeaseBusy, Message: "secret owner", Phase: "request"}, protocol.CodeMiSTerUnavailable)
	var got *protocol.APIError
	if !errors.As(err, &got) || got.Code != protocol.CodeKitLeaseBusy || got.Phase != "request" || strings.Contains(got.Message, "secret") || strings.Contains(got.Message, "internally") {
		t.Fatalf("%+v", got)
	}
	if got.Message != "Another session is using this FES; release it from that session before retrying." {
		t.Fatalf("message %q", got.Message)
	}
}

func TestCanonicalRemoteRuntimePhasesRemainSafe(t *testing.T) {
	for _, phase := range []string{"quiesce", "programming", "private-token-phase"} {
		t.Run(phase, func(t *testing.T) {
			source := &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "secret /private/core.rbf", Phase: phase}
			err := canonicalRemoteError(source, protocol.CodeMiSTerUnavailable)
			var got *protocol.APIError
			if !errors.As(err, &got) {
				t.Fatalf("missing API error: %v", err)
			}
			want := phase
			if phase == "private-token-phase" {
				want = ""
			}
			if got.Code != source.Code || got.Phase != want || got.Message != "MiSTer is unavailable" {
				t.Fatalf("unexpected diagnostic: %+v", got)
			}
			message, publicPhase := SafeTargetDiagnostic(got)
			if message != "" || publicPhase != want {
				t.Fatalf("public diagnostic message=%q phase=%q", message, publicPhase)
			}
		})
	}
}

func TestSafeTargetDiagnosticROMAdmission(t *testing.T) {
	wantMsg := "Select a matching firmware or ROM file for this core package before launch."
	var romErr *protocol.APIError
	if !errors.As(romAdmissionError(), &romErr) {
		t.Fatal("expected *protocol.APIError from romAdmissionError")
	}
	for _, tc := range []struct {
		name      string
		err       *protocol.APIError
		wantMsg   string
		wantPhase string
	}{
		{"admission", romErr, wantMsg, "admission"},
		{"request phase", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request", Message: romAdmissionMessage}, wantMsg, "admission"},
		{"unknown bad request", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", Message: "secret /private/rom"}, "", "admission"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotMsg, gotPhase := SafeTargetDiagnostic(tc.err)
			if gotMsg != tc.wantMsg || gotPhase != tc.wantPhase {
				t.Fatalf("SafeTargetDiagnostic(%+v) = (%q, %q), want (%q, %q)", tc.err, gotMsg, gotPhase, tc.wantMsg, tc.wantPhase)
			}
		})
	}
}
