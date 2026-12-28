package main

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

type observationControl struct {
	misterruntime.Control
	response misterruntime.Protocol2Response
}

func (c observationControl) Protocol2Status(context.Context) (misterruntime.Protocol2Response, error) {
	return c.response, nil
}

func TestObserveRuntimeInputBindsComputerKeyboardHID(t *testing.T) {
	generation := uint64(4)
	instance := strings.Repeat("1", 32)
	response := func(abi string, interfaces ...string) misterruntime.Protocol2Response {
		r := misterruntime.Protocol2Response{OK: true, State: "running_development", Execution: "development", RuntimeInstance: &instance, Generation: &generation,
			ActivePackage: &misterruntime.Protocol2ActivePackage{PackageID: strings.Repeat("a", 64), Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.sms"}, ABI: corepackage.Contract{ID: abi, Major: 1}}}}
		for _, id := range interfaces {
			r.Capabilities.ActiveInterfaces = append(r.Capabilities.ActiveInterfaces, misterruntime.Protocol2Interface{ID: id, Major: 1})
		}
		return r
	}
	obs, err := observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response("fes.computer", "fes.gamepad.ports", "fes.keyboard.hid")}, "", 0, 0))
	if err != nil || obs.KeyboardHID == nil || obs.KeyboardHID.RuntimeInstance != instance || obs.RuntimeInstance != instance || obs.KeyboardHID.Generation != 4 || obs.Generation != 4 || obs.Keyboard || obs.Binding == nil || obs.Binding.Keypad || obs.CoreID != "fes.sms" {
		t.Fatalf("computer observation %+v %v", obs, err)
	}
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response("fes.computer", "fes.keyboard.hid")}, "", 0, 0))
	if err != nil || obs.KeyboardHID == nil || obs.Binding != nil || !obs.Active {
		t.Fatalf("keyboard-only observation %+v %v", obs, err)
	}
	computer11 := response("fes.computer", "fes.keyboard.hid", "fes.mouse.relative")
	computer11.ActivePackage.Descriptor.ABI.Minor = 1
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: computer11}, "", 0, 0))
	if err != nil || obs.KeyboardHID == nil || obs.Mouse == nil || obs.KeyboardHID.Generation != 4 || obs.Mouse.Generation != 4 {
		t.Fatalf("computer 1.1 input observation %+v %v", obs, err)
	}
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response("fes.simple-computer", "fes.keyboard.hid")}, "", 0, 0))
	if err != nil || obs.KeyboardHID != nil {
		t.Fatalf("HID outside fes.computer bound: %+v %v", obs, err)
	}
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response("fes.mister-shell", "fes.gamepad")}, "", 0, 0))
	if err != nil || obs.Binding == nil || !obs.Binding.Shoulders || !obs.Binding.XY || obs.Binding.Keypad || obs.Binding.Generation != 4 {
		t.Fatalf("MiSTer shell observation %+v %v", obs, err)
	}
	if obs.KeyboardHID != nil {
		t.Fatalf("a port without the keyboard bound one: %+v", obs)
	}
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response("fes.mister-shell", "fes.gamepad", "fes.keyboard.hid")}, "", 0, 0))
	if err != nil || obs.Binding == nil || obs.KeyboardHID == nil || obs.KeyboardHID.RuntimeInstance != instance || obs.KeyboardHID.Generation != 4 {
		t.Fatalf("MiSTer shell keyboard observation %+v %v", obs, err)
	}
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response("fes.simple-computer", "fes.gamepad")}, "", 0, 0))
	if err != nil || obs.Binding != nil {
		t.Fatalf("single gamepad outside the MiSTer shell bound to ports: %+v %v", obs, err)
	}
}

func TestDreamcastControllerBinding(t *testing.T) {
	generation := uint64(4)
	instance := strings.Repeat("1", 32)
	descriptor := corepackage.Descriptor{
		Format: 2, Core: corepackage.Core{ID: "fes.dreamcast", System: "dc"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: "de25-linux-dreamcast-v1"},
		ABI:    corepackage.Contract{ID: "fes.application", Major: 1},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Required: true},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3, Required: true},
			{ID: "fes.gamepad.ports", Major: 1, Required: true},
			{ID: "fes.memory.hps-ddr", Major: 1, Required: true},
			{ID: "fes.fabric.de25-hps-window", Major: 1, Required: true},
			{ID: "fes.video.session-display", Major: 1, Required: true},
			{ID: "fes.capture.de25-native", Major: 1},
		},
	}
	status := misterruntime.Protocol2Response{
		OK: true, State: "running_development", Execution: "development",
		RuntimeInstance: &instance, Generation: &generation,
		ActivePackage: &misterruntime.Protocol2ActivePackage{PackageID: strings.Repeat("a", 64), Descriptor: descriptor},
	}
	observe := func(wantPorts, wantXY bool) {
		t.Helper()
		obs, err := observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: status}, "", 0, 0))
		if err != nil || (obs.Binding != nil) != wantPorts || wantPorts && (obs.Binding.XY != wantXY || obs.Binding.Shoulders || obs.Binding.Keypad) {
			t.Fatalf("binding %+v, error %v, want ports %t and XY %t", obs.Binding, err, wantPorts, wantXY)
		}
	}
	status.Capabilities.ActiveInterfaces = []misterruntime.Protocol2Interface{{ID: "fes.gamepad.ports", Major: 1, Minor: 1}}
	observe(false, false)
	status.Capabilities.ActiveInterfaces[0].Minor = 0
	observe(true, true)
	status.ActivePackage.Descriptor.Target.ProgrammingProfile = "fes-gp-v1"
	observe(true, false)
}

func TestNDSControllerBinding(t *testing.T) {
	generation := uint64(4)
	instance, id := strings.Repeat("1", 32), strings.Repeat("a", 64)
	d := corepackage.Descriptor{
		Format: 2, Core: corepackage.Core{ID: protocol.NDSCore, System: "nds"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: protocol.NDSProfile},
		ABI:    corepackage.Contract{ID: "fes.computer", Major: 1},
		Interfaces: []corepackage.Interface{
			{ID: protocol.NDSLoaderInterface, Major: 1, Required: true},
			{ID: "fes.memory.hps-ddr", Major: 1, Required: true},
			{ID: "fes.fabric.de25-hps-window", Major: 1, Required: true},
			{ID: "fes.capture.de25-native", Major: 1},
			{ID: "fes.gamepad.ports", Major: 1, Required: true},
		},
	}
	status := misterruntime.Protocol2Response{
		OK: true, State: "running_development", Execution: "development",
		RuntimeInstance: &instance, Generation: &generation,
		ActivePackage: &misterruntime.Protocol2ActivePackage{PackageID: id, Descriptor: d},
	}
	observe := func(want *input.ControllerBinding, active ...misterruntime.Protocol2Interface) {
		t.Helper()
		status.Capabilities.ActiveInterfaces = active
		rt := misterruntime.NewRuntime(observationControl{response: status}, "", 0, 0)
		obs, err := observeRuntimeInput(context.Background(), rt)
		if err != nil || !reflect.DeepEqual(obs.Binding, want) {
			t.Fatalf("active %+v: binding %+v, error %v, want %+v", active, obs.Binding, err, want)
		}
	}
	ports := misterruntime.Protocol2Interface{ID: "fes.gamepad.ports", Major: 1}
	basic := &input.ControllerBinding{PackageID: id, Generation: generation}
	observe(nil)
	observe(nil, misterruntime.Protocol2Interface{ID: "fes.gamepad.ports", Major: 1, Minor: 1})
	observe(basic, misterruntime.Protocol2Interface{ID: "fes.input.gamepad", Major: 1})
	observe(&input.ControllerBinding{PackageID: id, Generation: generation, XY: true, Shoulders: true}, ports)
	status.ActivePackage.Descriptor.Interfaces = d.Interfaces[1:] // same core ID, missing the DS loader
	observe(basic, ports)
	status.ActivePackage.Descriptor = d
	status.ActivePackage.Descriptor.Core.ID = "org.custom-nds"
	observe(&input.ControllerBinding{PackageID: id, Generation: generation, XY: true, Shoulders: true}, ports)
	status.ActivePackage.Descriptor.Core.ID = ""
	observe(basic, ports)
}

func TestModel3ControllerBinding(t *testing.T) {
	generation := uint64(4)
	instance, id := strings.Repeat("1", 32), strings.Repeat("a", 64)
	d := corepackage.Descriptor{
		Format: 2, Core: corepackage.Core{ID: protocol.Model3Core, System: "model3"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: protocol.Model3Profile},
		ABI:    corepackage.Contract{ID: "fes.computer", Major: 1},
		Interfaces: []corepackage.Interface{
			{ID: protocol.Model3LoaderInterface, Major: 1, Required: true},
			{ID: "fes.memory.hps-ddr", Major: 1, Required: true},
			{ID: "fes.fabric.de25-hps-window", Major: 1, Required: true},
			{ID: "fes.capture.de25-native", Major: 1},
			{ID: "fes.gamepad.ports", Major: 1, Required: true},
		},
	}
	status := misterruntime.Protocol2Response{
		OK: true, State: "running_development", Execution: "development",
		RuntimeInstance: &instance, Generation: &generation,
		ActivePackage: &misterruntime.Protocol2ActivePackage{PackageID: id, Descriptor: d},
	}
	observe := func(want *input.ControllerBinding, active ...misterruntime.Protocol2Interface) {
		t.Helper()
		status.Capabilities.ActiveInterfaces = active
		rt := misterruntime.NewRuntime(observationControl{response: status}, "", 0, 0)
		obs, err := observeRuntimeInput(context.Background(), rt)
		if err != nil || !reflect.DeepEqual(obs.Binding, want) {
			t.Fatalf("active %+v: binding %+v, error %v, want %+v", active, obs.Binding, err, want)
		}
	}
	ports := misterruntime.Protocol2Interface{ID: "fes.gamepad.ports", Major: 1}
	basic := &input.ControllerBinding{PackageID: id, Generation: generation}
	observe(nil)
	observe(nil, misterruntime.Protocol2Interface{ID: "fes.gamepad.ports", Major: 1, Minor: 1})
	observe(basic, misterruntime.Protocol2Interface{ID: "fes.input.gamepad", Major: 1})
	observe(&input.ControllerBinding{PackageID: id, Generation: generation, XY: true, Shoulders: true}, ports)
	status.ActivePackage.Descriptor.Interfaces = d.Interfaces[1:] // same core ID, missing the Model 3 loader
	observe(basic, ports)
	status.ActivePackage.Descriptor = d
	status.ActivePackage.Descriptor.Core.ID = "org.model3-alt"
	observe(&input.ControllerBinding{PackageID: id, Generation: generation, XY: true, Shoulders: true}, ports)
	status.ActivePackage.Descriptor.Core.ID = ""
	observe(basic, ports)
	status.ActivePackage.Descriptor = d
	status.ActivePackage.Descriptor.Target.ProgrammingProfile = "fes-gp-v1"
	observe(basic, ports)
}

func TestObserveRuntimeInputDirectDevelopmentKeepsRuntimeIdentity(t *testing.T) {
	generation := uint64(4)
	instance := strings.Repeat("1", 32)
	response := misterruntime.Protocol2Response{OK: true, State: "running_development", Execution: "development", RuntimeInstance: &instance, Generation: &generation}
	obs, err := observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response}, "", 0, 0))
	if err != nil || !obs.Active || obs.RuntimeInstance != instance || obs.PackageID != "" || obs.Generation != generation || obs.KeyboardHID != nil {
		t.Fatalf("direct development observation %+v %v", obs, err)
	}
	response.RuntimeInstance = nil
	obs, err = observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: response}, "", 0, 0))
	if err != nil || obs.Active {
		t.Fatalf("missing runtime identity admitted %+v %v", obs, err)
	}
}

func TestObserveRuntimeInputProvesOnlySuccessfulIdle(t *testing.T) {
	gen := uint64(1)
	instance := strings.Repeat("1", 32)
	cases := []struct {
		name   string
		status misterruntime.Protocol2Response
		idle   bool
	}{
		{"idle", misterruntime.Protocol2Response{OK: true, State: "idle", RuntimeInstance: &instance}, true},
		{"idle-no-instance", misterruntime.Protocol2Response{OK: true, State: "idle"}, false},
		{"not-ok", misterruntime.Protocol2Response{State: "idle"}, false},
		{"error", misterruntime.Protocol2Response{OK: true, State: "idle", Error: &misterruntime.Protocol2Error{Code: "x"}}, false},
		{"idle-generation", misterruntime.Protocol2Response{OK: true, State: "idle", Generation: &gen}, false},
		{"idle-package", misterruntime.Protocol2Response{OK: true, State: "idle", ActivePackage: &misterruntime.Protocol2ActivePackage{}}, false},
		{"unknown", misterruntime.Protocol2Response{OK: true, State: "unknown"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs, err := observeRuntimeInput(context.Background(), misterruntime.NewRuntime(observationControl{response: tc.status}, "", 0, 0))
			if err != nil {
				t.Fatal(err)
			}
			if obs.IdleConfirmed != tc.idle {
				t.Fatalf("obs=%+v", obs)
			}
			if tc.idle && obs.RuntimeInstance != instance {
				t.Fatalf("idle lost runtime identity: %+v", obs)
			}
		})
	}
}

func TestDreamcastFaultRetiresInputOnlyAfterIdle(t *testing.T) {
	instance := strings.Repeat("a", 32)
	expected, observed := "dreamcast_memory_ok", "dreamcast_memory_fault"
	fault := misterruntime.Protocol2Error{Code: "io_failed", Phase: "transport", Expected: &expected, Observed: &observed}
	idle := misterruntime.Protocol2Response{Protocol: 2, Version: "test", OK: true, RuntimeInstance: &instance,
		State: "idle", Execution: "none", Error: &fault}
	check := func(status misterruntime.Protocol2Response, wantIdle bool) {
		t.Helper()
		rt := misterruntime.NewRuntime(observationControl{response: status}, "", 0, 0)
		obs, err := observeRuntimeInput(context.Background(), rt)
		if err != nil || obs.IdleConfirmed != wantIdle || obs.Active || obs.Binding != nil ||
			obs.Generation != 0 || obs.PackageID != "" || (obs.RuntimeInstance == instance) != wantIdle {
			t.Fatalf("unexpected recovery observation %+v, %v, want idle %t", obs, err, wantIdle)
		}
	}
	check(idle, true)
	starting := idle
	starting.State = "starting"
	check(starting, false)
	stale := idle
	generation := uint64(3)
	stale.Generation = &generation
	check(stale, false)
	failed := idle
	failed.OK = false
	failed.State = "reboot_required"
	check(failed, false)
	observed = "unrelated"
	check(idle, false)
	expected, observed = "dreamcast_running", "dreamcast_status_lost"
	check(idle, true)
	fault.Phase = "input"
	check(idle, false)
}
