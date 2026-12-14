package misterruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestZX81CaptureDestinationReasonSurvivesWire(t *testing.T) {
	const reason = "invalid ZX81 tape capture destination: directory permissions are not 0700"
	var response map[string]any
	if err := json.Unmarshal([]byte(fixtureLines(t, "protocol-v2.jsonl")[5]), &response); err != nil {
		t.Fatal(err)
	}
	response["ok"] = false
	response["error"] = map[string]any{"code": "invalid_request", "message": reason, "phase": "request"}
	wire, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	server := newSequenceSocketFixture(t, []string{string(wire) + "\n"})
	runtime := NewRuntime(NewClient(server.path), "", 0, 0)
	_, apiErr := runtime.CaptureZX81Tape(context.Background(), strings.Repeat("a", 64), 1)
	if apiErr == nil || apiErr.Code != protocol.CodeBadRequest || apiErr.Message != reason {
		t.Fatalf("capture error = %+v", apiErr)
	}
	requests := server.wait(t)
	if len(requests) != 1 || !strings.Contains(requests[0], `"operation":"capture_zx81_tape"`) {
		t.Fatalf("unexpected capture request: %v", requests)
	}
}
