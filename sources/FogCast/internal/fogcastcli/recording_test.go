package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRecordingUsesOneMutationBoundToTheObservedActiveSession(t *testing.T) {
	captureID, packageID, targetID := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	for _, action := range []string{"start", "status", "stop"} {
		t.Run(action, func(t *testing.T) {
			var reads, writes atomic.Int32
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodGet && r.URL.Path == "/api/v1/session" {
					reads.Add(1)
					_ = json.NewEncoder(w).Encode(hostSession{ID: "pc-session", Target: "lab", TargetID: targetID, State: protocol.StateActive,
						CorePackage: &protocol.CorePackageStatus{CoreID: "fes.pc386", PackageID: packageID, Generation: 13}})
					return
				}
				writes.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/session/recording" ||
					r.Header.Get("Content-Type") != "application/json" || r.Header.Get(protocol.HostSessionIDHeader) != "pc-session" ||
					r.Header.Get(protocol.HostTargetHeader) != "lab" || r.Header.Get(protocol.HostTargetIDHeader) != targetID ||
					r.Header.Get(protocol.CorePackageIDHeader) != packageID || r.Header.Get(protocol.CoreGenerationHeader) != "13" {
					t.Errorf("recording mutation did not carry the observed binding: %s %s %v", r.Method, r.URL.Path, r.Header)
				}
				var request recordingCommand
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				expected := ""
				if action == "stop" {
					expected = captureID
				}
				if request.Action != action || request.CaptureID != expected {
					t.Errorf("unexpected recording request %+v", request)
				}
				_ = json.NewEncoder(w).Encode(recordingStatus{State: "recording", CaptureID: captureID})
			}))
			defer host.Close()
			args := []string{"--api", host.URL, "--json", "recording", action}
			if action == "stop" {
				args = append(args, captureID)
			}
			var out, stderr bytes.Buffer
			if code := Run(context.Background(), args, &out, &stderr, nil); code != 0 {
				t.Fatalf("exit %d: %s %s", code, &out, &stderr)
			}
			if reads.Load() != 1 || writes.Load() != 1 || !strings.Contains(out.String(), captureID) {
				t.Fatalf("reads=%d writes=%d out=%q", reads.Load(), writes.Load(), &out)
			}
		})
	}
}

func TestRecordingRejectsUnboundStopAndUnusableResults(t *testing.T) {
	id := strings.Repeat("a", 64)
	if recordingCommandValid([]string{"stop"}) || recordingCommandValid([]string{"stop", "fake"}) ||
		(recordingStatus{State: "complete", CaptureID: id, Filename: "../clip.mkv"}).valid(id) ||
		(recordingStatus{State: "encoding", CaptureID: id, Filename: "clip.mkv"}).valid(id) ||
		(recordingStatus{State: "complete", CaptureID: id, Filename: "clip.mkv"}).valid(strings.Repeat("b", 64)) {
		t.Fatal("an unbound Stop or unusable recording result was admitted")
	}
}
