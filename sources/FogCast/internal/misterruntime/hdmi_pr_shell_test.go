package misterruntime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestHdmiPrShellClientAndRuntimeDispatch(t *testing.T) {
	reply := func(ok bool, state string, shell map[string]any, errObj map[string]any) string {
		env := map[string]any{
			"protocol":          2,
			"ok":                ok,
			"state":             state,
			"execution":         "none",
			"system":            nil,
			"core":              nil,
			"error":             errObj,
			"version":           "test",
			"capabilities":      map[string]any{"programming_profiles": []any{}, "abis": []any{}, "active_interfaces": []any{}},
			"active_package":    nil,
			"runtime_instance":  "0123456789abcdef0123456789abcdef",
			"generation":        nil,
			"inspected_package": nil,
			"hdmi_pr_shell":     shell,
		}
		raw, _ := json.Marshal(env)
		return string(raw) + "\n"
	}

	socket := newSequenceSocketFixture(t, []string{
		reply(true, "idle", map[string]any{"supported": true, "active": false, "personas": []string{}}, nil),
		reply(true, "idle", map[string]any{"supported": true, "active": true, "scanout_active": true, "active_persona": "idle", "personas": []string{"idle", "zx81", "486sx"}}, nil),
		reply(true, "idle", map[string]any{"supported": true, "active": true, "scanout_active": true, "window_open": true, "core_running": true, "active_persona": "486sx", "hot_swap_count": 1, "personas": []string{"idle", "zx81", "486sx"}}, nil),
		reply(true, "idle", map[string]any{"supported": true, "active": true, "scanout_active": true, "active_persona": "idle", "hot_swap_count": 2, "personas": []string{"idle", "zx81", "486sx"}}, nil),
		reply(true, "idle", map[string]any{"supported": true, "active": false, "personas": []string{}}, nil),
	})
	runtime := NewRuntime(NewClient(socket.path), "", 0, 0)

	got, apiErr := runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "status"})
	if apiErr != nil || !got.Supported || got.Active {
		t.Fatalf("status = (%+v, %v)", got, apiErr)
	}
	got, apiErr = runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"})
	if apiErr != nil || !got.Active || got.ActivePersona != "idle" {
		t.Fatalf("start = (%+v, %v)", got, apiErr)
	}
	got, apiErr = runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true})
	if apiErr != nil || !got.WindowOpen || !got.CoreRunning || got.ActivePersona != "486sx" {
		t.Fatalf("switch = (%+v, %v)", got, apiErr)
	}
	got, apiErr = runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "stop_to_idle"})
	if apiErr != nil || got.WindowOpen || got.ActivePersona != "idle" {
		t.Fatalf("stop_to_idle = (%+v, %v)", got, apiErr)
	}
	got, apiErr = runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "shutdown"})
	if apiErr != nil || got.Active {
		t.Fatalf("shutdown = (%+v, %v)", got, apiErr)
	}

	frames := socket.wait(t)
	var cmd0, cmd1, cmd2, cmd3, cmd4 map[string]any
	_ = json.Unmarshal([]byte(frames[0]), &cmd0)
	_ = json.Unmarshal([]byte(frames[1]), &cmd1)
	_ = json.Unmarshal([]byte(frames[2]), &cmd2)
	_ = json.Unmarshal([]byte(frames[3]), &cmd3)
	_ = json.Unmarshal([]byte(frames[4]), &cmd4)
	if cmd0["operation"] != "hdmi_pr_shell_status" || len(cmd0) != 2 {
		t.Fatalf("unexpected status frame: %#v", cmd0)
	}
	if cmd1["operation"] != "hdmi_pr_shell_start" || cmd1["bundle_path"] != "/tmp/pr-shell" {
		t.Fatalf("unexpected start frame: %#v", cmd1)
	}
	if cmd2["operation"] != "hdmi_pr_shell_switch" || cmd2["persona"] != "486sx" || cmd2["requires_hps_window"] != true {
		t.Fatalf("unexpected switch frame: %#v", cmd2)
	}
	if cmd3["operation"] != "hdmi_pr_shell_stop_to_idle" || cmd4["operation"] != "hdmi_pr_shell_shutdown" {
		t.Fatalf("unexpected frames: %#v %#v", cmd3, cmd4)
	}
}

func TestHdmiPrShellPackageIDAndMetadata(t *testing.T) {
	pkgID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	keyID := "0123456789abcdef"
	reply := func(shell map[string]any) string {
		env := map[string]any{
			"protocol":          2,
			"ok":                true,
			"state":             "idle",
			"execution":         "none",
			"system":            nil,
			"core":              nil,
			"error":             nil,
			"version":           "test",
			"capabilities":      map[string]any{"programming_profiles": []any{}, "abis": []any{}, "active_interfaces": []any{}},
			"active_package":    nil,
			"runtime_instance":  "0123456789abcdef0123456789abcdef",
			"generation":        nil,
			"inspected_package": nil,
			"hdmi_pr_shell":     shell,
		}
		raw, _ := json.Marshal(env)
		return string(raw) + "\n"
	}

	socket := newSequenceSocketFixture(t, []string{
		reply(map[string]any{
			"supported":        true,
			"active":           true,
			"scanout_active":   true,
			"active_persona":   "idle",
			"personas":         []string{"idle", "zx81"},
			"package_id":       pkgID,
			"signature_key_id": keyID,
		}),
	})
	runtime := NewRuntime(NewClient(socket.path), "", 0, 0)

	if _, apiErr := runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start"}); apiErr == nil {
		t.Fatal("expected start without bundle_path or package_id to fail at runtime client")
	}

	got, apiErr := runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{
		Action:    "start",
		PackageID: pkgID,
	})
	if apiErr != nil || got.PackageID != pkgID || got.SignatureKeyID != keyID {
		t.Fatalf("start by package_id = (%+v, %v)", got, apiErr)
	}

	frames := socket.wait(t)
	var cmd map[string]any
	_ = json.Unmarshal([]byte(frames[0]), &cmd)
	if cmd["operation"] != "hdmi_pr_shell_start" || cmd["package_id"] != pkgID {
		t.Fatalf("unexpected start frame: %#v", cmd)
	}
	if _, hasPath := cmd["bundle_path"]; hasPath {
		t.Fatalf("expected omitted bundle_path, got %#v", cmd)
	}
}
