package misterruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestNativeCaptureProtocolRequiresBoundReceipt(t *testing.T) {
	id, instance := strings.Repeat("1", 64), strings.Repeat("2", 32)
	req := protocol.NativeCaptureRequest{Action: "start", CaptureID: id, PackageID: strings.Repeat("6", 64), CoreGeneration: 1, Port: 4321, Ticket: strings.Repeat("a", 64)}
	var base map[string]any
	if err := json.Unmarshal([]byte(fixtureLines(t, "protocol-v2-pc386-responses.jsonl")[2]), &base); err != nil {
		t.Fatal(err)
	}
	base["runtime_instance"] = instance
	base["active_package"].(map[string]any)["package_id"] = req.PackageID
	base["capture_id"], base["capture_state"] = id, "running"
	line, _ := json.Marshal(base)
	socket := newSequenceSocketFixture(t, []string{string(line) + "\n"})
	_, result, err := NewClient(socket.path).NativeCapture(context.Background(), req, "192.168.1.80", instance)
	if err != nil || result.CaptureState != "running" {
		t.Fatal(result, err)
	}
	var command map[string]any
	if err := json.Unmarshal([]byte(socket.wait(t)[0]), &command); err != nil {
		t.Fatal(err)
	}
	if command["operation"] != "native_capture_start" || command["address"] != "192.168.1.80" || command["ticket"] != req.Ticket || command["runtime_instance"] != instance {
		t.Fatal("invalid native capture control frame")
	}
	for _, change := range []struct {
		k     string
		value any
	}{{"capture_state", "idle"}, {"capture_error", "unexpected"}, {"runtime_instance", strings.Repeat("3", 32)}, {"capture_id", strings.Repeat("4", 64)}, {"generation", 2}} {
		original, exists := base[change.k]
		base[change.k] = change.value
		raw, _ := json.Marshal(base)
		if _, _, err := decodeNativeCaptureResponse(raw, req, instance); err == nil {
			t.Fatalf("accepted bad %s", change.k)
		}
		if exists {
			base[change.k] = original
		} else {
			delete(base, change.k)
		}
	}
}
