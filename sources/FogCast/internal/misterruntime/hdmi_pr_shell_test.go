package misterruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestHdmiPrShellDispatchesStagedPC286Disk(t *testing.T) {
	ctx := context.Background()
	image := bytes.Repeat([]byte{0xf6}, 1<<20)
	sum := sha256.Sum256(image)
	sha := hex.EncodeToString(sum[:])
	reply := `{"protocol":2,"ok":true,"state":"idle","execution":"none","system":null,"core":null,"error":null,"version":"test","capabilities":{"programming_profiles":[],"abis":[],"active_interfaces":[]},"active_package":null,"runtime_instance":"0123456789abcdef0123456789abcdef","generation":null,"inspected_package":null,"hdmi_pr_shell":{"supported":true,"active":true,"scanout_active":true,"window_open":true,"core_running":true,"active_persona":"pc286","personas":["idle","pc286"]}}` + "\n"
	socket := newSequenceSocketFixture(t, []string{reply})
	root := t.TempDir()
	runtime := NewRuntime(NewClient(socket.path), "", 0, 0, WithDiskImageRoot(root))
	if _, apiErr := runtime.StageDiskImage(ctx, sha, int64(len(image)), bytes.NewReader(image)); apiErr != nil {
		t.Fatal(apiErr)
	}
	req := protocol.HdmiPrShellRequest{Action: "switch", Persona: "pc286", GameID: "dos", ATADisk: &protocol.StagedDisk{
		SHA256: sha, Size: int64(len(image)), Geometry: protocol.DiskGeometry{Cylinders: 2, Heads: 16, SectorsPerTrack: 63},
	}}
	if _, apiErr := runtime.HdmiPrShell(ctx, req); apiErr != nil {
		t.Fatal(apiErr)
	}
	frames := socket.wait(t)
	var frame struct {
		Operation string         `json:"operation"`
		GameID    string         `json:"game_id"`
		Disk      ataDiskRequest `json:"ata_disk"`
	}
	if err := json.Unmarshal([]byte(frames[0]), &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Operation != "hdmi_pr_shell_switch" || frame.GameID != "dos" || frame.Disk.Path != filepath.Join(root, sha+".img") ||
		frame.Disk.DataRoot != MediaDataRoot || frame.Disk.BaseMediaID != sha || frame.Disk.Size != int64(len(image)) || frame.Disk.Heads != 16 {
		t.Fatalf("unexpected disk dispatch: %+v", frame)
	}
}

func TestHdmiPrShellForwardsDiskForNonPC286PersonaAndPropagatesRejection(t *testing.T) {
	ctx := context.Background()
	image := bytes.Repeat([]byte{0xf6}, 1<<20)
	sum := sha256.Sum256(image)
	sha := hex.EncodeToString(sum[:])
	reply := `{"protocol":2,"ok":false,"state":"idle","execution":"none","system":null,"core":null,"error":{"code":"invalid_request","message":"persona does not support a hard disk","phase":"admission"},"version":"test","capabilities":{"programming_profiles":[],"abis":[],"active_interfaces":[]},"active_package":null,"runtime_instance":"0123456789abcdef0123456789abcdef","generation":null,"inspected_package":null,"hdmi_pr_shell":{"supported":true,"active":true,"scanout_active":true,"window_open":false,"core_running":false,"active_persona":"idle","personas":["idle","custom-ata"]}}` + "\n"
	socket := newSequenceSocketFixture(t, []string{reply})
	root := t.TempDir()
	runtime := NewRuntime(NewClient(socket.path), "", 0, 0, WithDiskImageRoot(root))
	if _, apiErr := runtime.StageDiskImage(ctx, sha, int64(len(image)), bytes.NewReader(image)); apiErr != nil {
		t.Fatal(apiErr)
	}
	req := protocol.HdmiPrShellRequest{Action: "switch", Persona: "custom-ata", GameID: "dos", ATADisk: &protocol.StagedDisk{
		SHA256: sha, Size: int64(len(image)), Geometry: protocol.DiskGeometry{Cylinders: 2, Heads: 16, SectorsPerTrack: 63},
	}}
	if _, apiErr := runtime.HdmiPrShell(ctx, req); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected runtime rejection error, got %v", apiErr)
	}
	frames := socket.wait(t)
	var frame struct {
		Operation string         `json:"operation"`
		Persona   string         `json:"persona"`
		Disk      ataDiskRequest `json:"ata_disk"`
	}
	if err := json.Unmarshal([]byte(frames[0]), &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Operation != "hdmi_pr_shell_switch" || frame.Persona != "custom-ata" || frame.Disk.Path != filepath.Join(root, sha+".img") {
		t.Fatalf("unexpected disk dispatch: %+v", frame)
	}
}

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
	got, apiErr = runtime.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true, FirmwarePath: "/tmp/test.rom"})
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
	if cmd2["operation"] != "hdmi_pr_shell_switch" || cmd2["persona"] != "486sx" || cmd2["requires_hps_window"] != true || cmd2["firmware_path"] != "/tmp/test.rom" {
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

func TestHdmiPrShellActivePersonaValidationAndReconcile(t *testing.T) {
	pkgID := "aa8596db9a84341633b856f00e5119dc9ec93016f908e90304db4bb50a599ed5"
	zeros64 := "0000000000000000000000000000000000000000000000000000000000000000"
	zeros40 := "0000000000000000000000000000000000000000"
	buildResponse := func(persona, coreID, system string, abiMajor, abiMinor uint16, abiID, buildID string, ifaces []map[string]any, units []map[string]any) map[string]any {
		capsIfaces := make([]map[string]any, len(ifaces))
		for i, item := range ifaces {
			capsIfaces[i] = map[string]any{"id": item["id"], "major": item["major"], "minor": item["minor"]}
		}
		abiList := []map[string]any{{
			"id":         abiID,
			"major":      abiMajor,
			"minor":      abiMinor,
			"interfaces": capsIfaces,
		}}
		if abiID == "fes.computer" && abiMinor == 0 {
			abiList[0]["minor"] = 1
		}
		caps := map[string]any{
			"programming_profiles": []string{"de25-hdmi-pr-shell-v1"},
			"abis":                 abiList,
			"active_interfaces":    capsIfaces,
		}
		if units != nil {
			caps["media_units"] = units
		}
		return map[string]any{
			"protocol":         2,
			"ok":               true,
			"state":            "running_development",
			"execution":        "development",
			"system":           nil,
			"core":             coreID,
			"error":            nil,
			"version":          "test",
			"runtime_instance": "0123456789abcdef0123456789abcdef",
			"generation":       1,
			"capabilities":     caps,
			"active_package": map[string]any{
				"package_id":       pkgID,
				"persistence_mode": "volatile",
				"descriptor": map[string]any{
					"format": 2,
					"core": map[string]any{
						"id":          coreID,
						"name":        persona,
						"description": "",
						"version":     "0.1.0",
						"system":      system,
					},
					"target": map[string]any{
						"platform":            "de25_nano",
						"device":              "A5EB013BB23BE4SCS",
						"programming_profile": "de25-hdmi-pr-shell-v1",
					},
					"payload":    map[string]any{"file": "core.rbf", "size": 1024, "sha256": zeros64},
					"abi":        map[string]any{"id": abiID, "major": abiMajor, "minor": abiMinor},
					"interfaces": ifaces,
					"build": map[string]any{
						"id":            buildID,
						"repository":    "https://github.com/fes-system/fes",
						"revision":      zeros40,
						"recipe_sha256": zeros64,
						"toolchain":     "de25-hdmi-pr-shell-v1",
					},
				},
				"observed": map[string]any{
					"abi":      map[string]any{"id": abiID, "major": abiMajor, "minor": abiMinor},
					"build_id": buildID,
				},
			},
			"inspected_package": nil,
		}
	}

	req := func(v map[string]any) []byte {
		b, _ := json.Marshal(v)
		return b
	}

	zx81Ifaces := []map[string]any{
		{"id": "fes.audio.pcm-s16-stereo-48k", "major": 1, "minor": 0, "required": true},
		{"id": "fes.capture.de25-native", "major": 1, "minor": 0, "required": false},
		{"id": "fes.fabric.de25-hps-window", "major": 1, "minor": 0, "required": true},
		{"id": "fes.fabric.de25-scanout", "major": 1, "minor": 3, "required": true},
		{"id": "fes.gamepad.ports", "major": 1, "minor": 0, "required": true},
		{"id": "fes.keyboard.hid", "major": 1, "minor": 0, "required": true},
		{"id": "fes.media.zx81-tape", "major": 1, "minor": 0, "required": true},
		{"id": "fes.media.zx81-tape-write", "major": 1, "minor": 0, "required": true},
		{"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.session-display", "major": 1, "minor": 0, "required": true},
	}
	zx81Units := []map[string]any{{
		"unit":        0,
		"interface":   map[string]any{"id": "fes.media.zx81-tape", "major": 1, "minor": 0},
		"min_bytes":   1,
		"max_bytes":   16384,
		"chunk_bytes": 512,
		"state":       "empty",
	}}
	zx81WithPicture := buildResponse("zx81", "fes.zx81", "zx81", 1, 0, "fes.computer", "000000000000000000000000c0030002", zx81Ifaces, zx81Units)
	zx81WithPicture["menu_display"] = map[string]any{
		"available":          false,
		"package_id":         pkgID,
		"session":            true,
		"core_generation":    1,
		"focus":              "machine",
		"picture":            []int{160, 0, 960, 720},
		"generation":         0,
		"width":              1280,
		"height":             720,
		"stride":             5120,
		"byte_count":         3686400,
		"slot_bytes":         4194304,
		"slots":              2,
		"format":             "bgrx8888",
		"displayed_sequence": 0,
		"underflows":         0,
		"error":              nil,
	}
	zx81NoPicture := buildResponse("zx81", "fes.zx81", "zx81", 1, 0, "fes.computer", "000000000000000000000000c0030002", zx81Ifaces, zx81Units)
	zx81NoPicture["menu_display"] = map[string]any{
		"available":          false,
		"package_id":         pkgID,
		"session":            true,
		"core_generation":    1,
		"focus":              "machine",
		"generation":         0,
		"width":              1280,
		"height":             720,
		"stride":             5120,
		"byte_count":         3686400,
		"slot_bytes":         4194304,
		"slots":              2,
		"format":             "bgrx8888",
		"displayed_sequence": 0,
		"underflows":         0,
		"error":              nil,
	}
	colecoIfaces := []map[string]any{
		{"id": "fes.capture.de25-native", "major": 1, "minor": 0, "required": false},
		{"id": "fes.fabric.de25-hps-window", "major": 1, "minor": 0, "required": true},
		{"id": "fes.fabric.de25-scanout", "major": 1, "minor": 3, "required": true},
		{"id": "fes.gamepad.ports", "major": 1, "minor": 0, "required": true},
		{"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.session-display", "major": 1, "minor": 0, "required": true},
	}
	pcIfaces := []map[string]any{
		{"id": "fes.fabric.de25-ata-paged", "major": 1, "minor": 0, "required": true},
		{"id": "fes.fabric.de25-hps-window", "major": 1, "minor": 0, "required": true},
		{"id": "fes.keyboard.events", "major": 1, "minor": 0, "required": true},
		{"id": "fes.media.ata-disk", "major": 1, "minor": 0, "required": true},
		{"id": "fes.media.pc-floppy", "major": 1, "minor": 0, "required": true},
		{"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": true},
		{"id": "fes.mouse.relative", "major": 1, "minor": 0, "required": true},
		{"id": "fes.pc386.machine", "major": 1, "minor": 0, "required": true},
		{"id": "fes.persistence.words", "major": 1, "minor": 0, "required": true},
		{"id": "fes.rtc.wall-clock", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": true},
	}
	pcUnits := []map[string]any{
		{"unit": 0, "interface": map[string]any{"id": "fes.media.ata-disk", "major": 1, "minor": 0}, "min_bytes": 1048576, "max_bytes": int64(2147483648), "chunk_bytes": 65536, "state": "empty", "saveable": false},
		{"unit": 1, "interface": map[string]any{"id": "fes.media.pc-floppy", "major": 1, "minor": 0}, "min_bytes": 163840, "max_bytes": 2949120, "chunk_bytes": 512, "state": "empty", "saveable": false},
		{"unit": 2, "interface": map[string]any{"id": "fes.media.pc-floppy", "major": 1, "minor": 0}, "min_bytes": 163840, "max_bytes": 2949120, "chunk_bytes": 512, "state": "empty", "saveable": false},
	}
	pongIfaces := []map[string]any{
		{"id": "fes.gamepad", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": true},
	}

	cases := []struct {
		name   string
		coreID string
		env    map[string]any
		shell  bool
	}{
		{"zx81", "fes.zx81", buildResponse("zx81", "fes.zx81", "zx81", 1, 0, "fes.computer", "000000000000000000000000c0030002", zx81Ifaces, zx81Units), true},
		{"zx81_with_picture", "fes.zx81", zx81WithPicture, true},
		{"zx81_no_picture", "fes.zx81", zx81NoPicture, true},
		{"coleco", "fes.coleco", buildResponse("coleco", "fes.coleco", "coleco", 1, 0, "fes.application", "000000000000000000000000c003000d", colecoIfaces, nil), false},
		{"486sx", "fes.pc386", buildResponse("486sx", "fes.pc386", "pc386", 1, 1, "fes.computer", "000000000000000000000000c0030003", pcIfaces, pcUnits), false},
		{"pong", "fes.pong", buildResponse("pong", "fes.pong", "pong", 1, 0, "fes.simple-game", "000000000000000000000000c0030004", pongIfaces, nil), false},
		{"riscv", "fes.riscv", buildResponse("riscv", "fes.riscv", "riscv", 1, 0, "fes.application", "000000000000000000000000c0030005", pongIfaces, nil), false},
		{"sms", "fes.sms", buildResponse("sms", "fes.sms", "sms", 1, 0, "fes.simple-computer", "000000000000000000000000c003000e", []map[string]any{
			{"id": "fes.keyboard", "major": 1, "minor": 0, "required": true},
			{"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": true},
		}, nil), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withShell := make(map[string]any, len(tc.env)+1)
			for k, v := range tc.env {
				withShell[k] = v
			}
			withShell["hdmi_pr_shell"] = map[string]any{
				"supported":      true,
				"active":         true,
				"scanout_active": true,
				"core_running":   true,
				"active_persona": tc.name,
				"active_core_id": tc.coreID,
				"package_id":     pkgID,
				"personas":       []string{"idle", "zx81", "486sx", "pong", "riscv"},
			}
			if _, shell, err := decodeHdmiPrShellResponse(req(withShell)); err != nil || !shell.CoreRunning {
				t.Fatalf("decodeHdmiPrShellResponse failed: err=%v shell=%+v", err, shell)
			}
			decoded, err := decodeProtocol2Response(req(tc.env))
			if err != nil {
				t.Fatalf("decodeProtocol2Response failed: %v", err)
			}
			rt := NewRuntime(nil, "", 0, 0)
			st := rt.reconcileActiveCore(decoded, false)
			if st.State != protocol.StateActive || st.CorePackage == nil || st.CorePackage.CoreID != tc.coreID || st.RuntimeInput == nil {
				t.Fatalf("reconcileActiveCore = %+v", st)
			}
		})
	}
	pc286Ifaces := []map[string]any{
		{"id": "fes.audio.pcm-s16-stereo-48k", "major": 1, "minor": 0, "required": true},
		{"id": "fes.fabric.de25-ata-paged", "major": 1, "minor": 0, "required": true},
		{"id": "fes.fabric.de25-hps-window", "major": 1, "minor": 0, "required": true},
		{"id": "fes.keyboard.events", "major": 1, "minor": 0, "required": true},
		{"id": "fes.media.ata-disk", "major": 1, "minor": 0, "required": true},
		{"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": true},
		{"id": "fes.video.fixed-720p60", "major": 1, "minor": 0, "required": true},
	}
	pc286Units := []map[string]any{{"unit": 0,
		"interface": map[string]any{"id": "fes.media.ata-disk", "major": 1, "minor": 0},
		"min_bytes": 1048576, "max_bytes": int64(2147483648), "chunk_bytes": 65536, "state": "ready", "saveable": false,
		"persistence": map[string]any{"mode": "persistent", "game_id": "dos", "base_media_id": zeros64, "revision": "absent"}}}
	pc286 := buildResponse("pc286", "fes.pc286", "pc286", 1, 1, "fes.computer", "000000000000000000000000c003000b", pc286Ifaces, pc286Units)
	pc286["active_package"].(map[string]any)["persistence_mode"] = "persistent"
	decoded, err := decodeProtocol2Response(req(pc286))
	if err != nil {
		t.Fatalf("persistent pc286 status rejected: %v", err)
	}
	status := NewRuntime(nil, "", 0, 0).reconcileActiveCore(decoded, false)
	if status.CorePackage == nil || status.CorePackage.PersistenceMode != "persistent" || !protocol.PersistentMediaBound(status.CorePackage) {
		t.Fatalf("pc286 disk binding lost during reconciliation: %+v", status)
	}
	pc286["active_package"].(map[string]any)["persistence_mode"] = "volatile"
	if _, err := decodeProtocol2Response(req(pc286)); err == nil {
		t.Fatal("persistent disk must not be reported as volatile")
	}

	// Negative cases: wrong platform or missing observed ABI must be rejected.
	badPlatform := buildResponse("pong", "fes.pong", "pong", 1, 0, "fes.simple-game", "000000000000000000000000c0030004", pongIfaces, nil)
	badPkg := badPlatform["active_package"].(map[string]any)
	badPkg["descriptor"].(map[string]any)["target"] = map[string]any{"platform": "de10_nano", "device": "5CSEBA6U23I7", "programming_profile": "de25-hdmi-pr-shell-v1"}
	if _, err := decodeProtocol2Response(req(badPlatform)); err == nil {
		t.Fatal("expected de10_nano target to be rejected for de25-hdmi-pr-shell-v1")
	}
	badObs := buildResponse("pong", "fes.pong", "pong", 1, 0, "fes.simple-game", "000000000000000000000000c0030004", pongIfaces, nil)
	badObs["active_package"].(map[string]any)["observed"] = map[string]any{}
	if _, err := decodeProtocol2Response(req(badObs)); err == nil {
		t.Fatal("expected missing observed ABI to be rejected for de25-hdmi-pr-shell-v1")
	}
}
