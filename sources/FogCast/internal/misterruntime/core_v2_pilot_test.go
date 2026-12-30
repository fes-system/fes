package misterruntime

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Exact Protocol 2 status line observed on DE25 hardware (de25-461) while running
// sealed Format 6 fes.core-pilot package 260c49a5... (build 2e8d8557...).
const pilotLive = `{"protocol":2,"ok":true,"state":"running_development","execution":"development","system":null,"core":"fes.core-pilot","error":null,"version":"git-e491314effb3c4a130645dbd5daa3808da6eddcc","capabilities":{"programming_profiles":["de25-core-v2","de25-hps-first-v1","de25-linux-computer-v1","de25-linux-dreamcast-v1","de25-linux-menu-v1","de25-mister-shell-v1"],"abis":[{"id":"fes.application","major":1,"minor":0,"interfaces":[{"id":"fes.capture.de25-native","major":1,"minor":0},{"id":"fes.fabric.de25-hps-window","major":1,"minor":0},{"id":"fes.fabric.de25-scanout","major":1,"minor":3},{"id":"fes.gamepad.ports","major":1,"minor":0},{"id":"fes.memory.hps-ddr","major":1,"minor":0},{"id":"fes.video.fixed-720p60","major":1,"minor":0},{"id":"fes.video.menu-display","major":1,"minor":0},{"id":"fes.video.session-display","major":1,"minor":0}]},{"id":"fes.core","major":2,"minor":0,"interfaces":[{"id":"fes.audio.host-pcm","major":1,"minor":0},{"id":"fes.audio.pcm-s16-stereo-48k","major":1,"minor":0},{"id":"fes.capture.de25-native","major":1,"minor":0},{"id":"fes.fabric.de25-hps-window","major":1,"minor":0},{"id":"fes.fabric.de25-scanout","major":1,"minor":3},{"id":"fes.fabric.video.display-plane","major":1,"minor":0},{"id":"fes.input.gamepad","major":1,"minor":0},{"id":"fes.input.keyboard","major":1,"minor":0},{"id":"fes.input.keypad","major":1,"minor":0},{"id":"fes.input.pointer","major":1,"minor":0},{"id":"fes.memory.hps-ddr","major":1,"minor":0},{"id":"fes.persist.state","major":1,"minor":0},{"id":"fes.rtc.wall-clock","major":1,"minor":0},{"id":"fes.storage.block","major":1,"minor":0},{"id":"fes.storage.removable","major":1,"minor":0},{"id":"fes.storage.rom-load","major":1,"minor":0},{"id":"fes.video.blitter","major":1,"minor":0},{"id":"fes.video.overlay","major":1,"minor":0},{"id":"fes.video.scanout","major":1,"minor":0}]}],"active_interfaces":[{"id":"fes.audio.pcm-s16-stereo-48k","major":1,"minor":0},{"id":"fes.fabric.de25-scanout","major":1,"minor":3},{"id":"fes.fabric.video.display-plane","major":1,"minor":0},{"id":"fes.input.gamepad","major":1,"minor":0},{"id":"fes.storage.removable","major":1,"minor":0},{"id":"fes.storage.rom-load","major":1,"minor":0},{"id":"fes.video.overlay","major":1,"minor":0},{"id":"fes.video.scanout","major":1,"minor":0}],"media_units":[{"unit":0,"interface":{"id":"fes.storage.rom-load","major":1,"minor":0},"min_bytes":16,"max_bytes":16384,"chunk_bytes":512,"state":"empty","saveable":false},{"unit":1,"interface":{"id":"fes.storage.removable","major":1,"minor":0},"min_bytes":16,"max_bytes":16384,"chunk_bytes":512,"state":"empty","saveable":false}]},"active_package":{"package_id":"260c49a54b38c7c8ea69e943214117a92d7d5a88fe5ed941b0952d48436689cd","descriptor":{"format":6,"core":{"id":"fes.core-pilot","name":"Core Pilot","description":"DE25 fes.core 2.0 Format 6 pilot core: unit-0 rom-load, unit-1 removable hot-swap, overlay, gamepad, 48 kHz audio","version":"1.0.0"},"target":{"platform":"de25_nano","device":"A5EB013BB23BE4SCS","programming_profile":"de25-core-v2"},"payload":{"file":"core.rbf","size":1388544,"sha256":"4d4b8a974a7ed342c71637f886d8faf3cc50a80742c7e7b478ea512c78a41be3"},"abi":{"id":"fes.core","major":2,"minor":0},"interfaces":[{"id":"fes.video.scanout","major":1,"minor":0,"required":true},{"id":"fes.video.overlay","major":1,"minor":0,"required":true},{"id":"fes.fabric.video.display-plane","major":1,"minor":0,"required":true},{"id":"fes.audio.pcm-s16-stereo-48k","major":1,"minor":0,"required":true},{"id":"fes.input.gamepad","major":1,"minor":0,"required":true},{"id":"fes.storage.rom-load","major":1,"minor":0,"required":true},{"id":"fes.storage.removable","major":1,"minor":0,"required":true},{"id":"fes.fabric.de25-scanout","major":1,"minor":3,"required":true}],"build":{"id":"2e8d8557a0d249b50ff12cf325b55e77","repository":"https://github.com/fes-system/fes","revision":"4a4ef8caa74e0049523deeb337925ebfc2e27f5c","recipe_sha256":"d715298b2cc5011cbc3b490254f6201ff00887421384c4ebe1a3d8db10fd3419","toolchain":"quartus Version 26.3.0"},"media":{"slots":[{"id":"cartridge","kind":"cartridge","transport":"rom-load","target_index":0,"required":false,"hot_swap":false,"writable":false,"extensions":[".bin"],"min_bytes":16,"max_bytes":16384},{"id":"disk","kind":"disk","transport":"removable","target_index":1,"required":false,"hot_swap":true,"writable":false,"extensions":[".img"],"min_bytes":16,"max_bytes":16384}]}},"persistence_mode":"volatile","observed":{"abi":{"id":"fes.core","major":2,"minor":0},"build_id":"2e8d8557a0d249b50ff12cf325b55e77"}},"menu_display":{"available":false,"package_id":"260c49a54b38c7c8ea69e943214117a92d7d5a88fe5ed941b0952d48436689cd","session":true,"core_generation":1,"focus":"machine","picture":[0,0,1280,720],"generation":0,"width":1280,"height":720,"stride":5120,"byte_count":3686400,"slot_bytes":4194304,"slots":2,"format":"bgrx8888","displayed_sequence":0,"frame_mapping":true,"underflows":0,"error":null},"runtime_instance":"4ec3ac8ea0020c94a9de11c19c6c8a2f","generation":1,"inspected_package":null}`
const pilotID = "260c49a54b38c7c8ea69e943214117a92d7d5a88fe5ed941b0952d48436689cd"

func TestDecodeLiveDe25CoreV2PilotResponse(t *testing.T) {
	resp, err := decodeProtocol2Response([]byte(pilotLive))
	if err != nil {
		t.Fatalf("decodeProtocol2Response failed: %v", err)
	}
	if !computerResponseMatches(resp, pilotID, 1) {
		t.Fatal("computerResponseMatches rejected live fes.core 2.0 response")
	}
	activation := activationFromProtocol2(pilotID, resp.ActivePackage.Descriptor, resp)
	status := corePackageStatus(activation)
	if ports, _ := protocol.ControllerPorts(status); !ports || !status.Gamepad {
		t.Fatal("a negotiated fes.input.gamepad must enable session input and controller ports")
	}
	// A declaration alone cannot enable session input after negotiation.
	inactive := resp
	inactive.Capabilities.ActiveInterfaces = nil
	if activationFromProtocol2(pilotID, inactive.ActivePackage.Descriptor, inactive).Gamepad {
		t.Fatal("attached a gamepad without an active interface")
	}
	for unit, want := range map[uint8]string{0: protocol.MediaUnitEmpty, 1: protocol.MediaUnitEmpty} {
		state, ok := computerMediaUnitState(resp, protocol.MediaUnitBinding{PackageID: pilotID, Generation: 1, Unit: unit})
		if !ok || state != want {
			t.Fatalf("unit %d: got state=%q ok=%v, want %q/true", unit, state, ok, want)
		}
	}
	if !protocol.SessionDisplayCapable(computerMediaStatus(resp).CorePackage) {
		t.Fatal("SessionDisplayCapable rejected live fes.core 2.0 pilot with fes.video.overlay")
	}
}

func TestROMLoadProtocol(t *testing.T) {
	// The second generation commits unit 0 before reporting success.
	empty := strings.Replace(pilotLive, `"generation":1`, `"generation":2`, 1)
	ready := strings.Replace(empty, `"state":"empty"`, `"state":"ready"`, 1)
	stale := strings.Replace(pilotLive, `"state":"empty"`, `"state":"ready"`, 1)
	rom := corepackage.StagedInitialMedia{InterfaceID: protocol.StorageRomLoadInterface().ID,
		Path: "/staging/input", BaseMediaID: strings.Repeat("c", 64), Size: 1024}
	for _, tc := range []struct {
		root, op, reply string
		want            bool
	}{
		{"", "load_core", ready, true},
		{CoreDataRoot, "load_library_core", ready, true},
		{CoreDataRoot, "load_library_core", empty, false},
		{CoreDataRoot, "load_library_core", stale, false},
	} {
		server := newSequenceSocketFixture(t, []string{pilotLive + "\n", tc.reply + "\n"})
		_, err := NewClient(server.path).LoadCoreWithROM(t.Context(), "/package", pilotID, tc.root, rom)
		if (err == nil) != tc.want {
			t.Fatalf("expected success %v, got %v", tc.want, err)
		}
		requests := server.wait(t)
		var sent struct {
			Op      string         `json:"operation"`
			Root    string         `json:"data_root"`
			Initial map[string]any `json:"initial_media"`
		}
		if err := json.Unmarshal([]byte(requests[1]), &sent); err != nil {
			t.Fatal(err)
		}
		m := sent.Initial
		if sent.Op != tc.op || sent.Root != tc.root || len(m) != 4 || m["path"] != rom.Path || m["base_media_id"] != rom.BaseMediaID ||
			m["size"] != float64(rom.Size) || m["unit"] != float64(0) {
			t.Fatalf("initial media wire: %s", requests[1])
		}
	}
}
