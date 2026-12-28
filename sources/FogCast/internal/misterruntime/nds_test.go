// SPDX-License-Identifier: GPL-3.0-or-later
package misterruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Replace the DE25 fixture's tape units with the DS loader and its backing.
func ndsResponse(t *testing.T) Protocol2Response {
	t.Helper()
	var r Protocol2Response
	if err := json.Unmarshal([]byte(fixtureLines(t, "protocol-v2-de25-standard-computer.jsonl")[0]), &r); err != nil {
		t.Fatal(err)
	}
	instance, core := "0123456789abcdef0123456789abcdef", "fes.nds"
	r.RuntimeInstance, r.Core, r.MenuDisplay = &instance, &core, nil
	*r.Generation = 1<<53 + 1
	r.Capabilities.MediaUnits = nil
	d := &r.ActivePackage.Descriptor
	d.Core.ID = core
	d.Interfaces = slices.DeleteFunc(d.Interfaces, func(i corepackage.Interface) bool {
		return strings.HasPrefix(i.ID, "fes.media.")
	})
	for _, id := range []string{"fes.fabric.de25-nds-loader", "fes.fabric.de25-hps-window", "fes.memory.hps-ddr"} {
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: id, Major: 1, Required: true})
	}
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.capture.de25-native", Major: 1})
	abi := Protocol2ABI{ID: d.ABI.ID, Major: 1}
	for _, i := range d.Interfaces {
		abi.Interfaces = append(abi.Interfaces, Protocol2Interface{ID: i.ID, Major: uint16(i.Major), Minor: uint16(i.Minor)})
	}
	slices.SortFunc(abi.Interfaces, func(a, b Protocol2Interface) int { return strings.Compare(a.ID, b.ID) })
	r.Capabilities.ABIs = []Protocol2ABI{abi}
	r.Capabilities.ActiveInterfaces = abi.Interfaces
	return r
}

func TestNDSLaunchAndTouchSocket(t *testing.T) {
	r := ndsResponse(t)
	volatile := responseLine(t, r) + "\n"
	r.ActivePackage.PersistenceMode = "persistent"
	line := responseLine(t, r) + "\n"
	socket := newSequenceSocketFixture(t, []string{volatile, line, line, line})
	client := NewClient(socket.path)
	ctx, id := context.Background(), r.ActivePackage.PackageID
	files := NDSLaunchFiles{ImagePath: "/media/touch.nds", SaveBytes: 512}
	if _, err := client.LoadNDSCore(ctx, "/core", id, files); err != nil {
		t.Fatal(err)
	}
	files.SaveBytes = 1048576
	files.BIOS7Path, files.BIOS9Path, files.FirmwarePath = "/boot/b7", "/boot/b9", "/boot/fw"
	files.DataRoot, files.GameID = "/data", "touch-1"
	resp, err := client.LoadNDSCore(ctx, "/core", id, files)
	if err != nil || runtimeInputIdentity(resp) == nil {
		t.Fatalf("no DS session: %v", err)
	}
	session := *runtimeInputIdentity(resp)
	runtime := NewRuntime(client, "", 0, 0)
	if err := runtime.SetNDSTouch(ctx, session, 1279, 719, true); err != nil {
		t.Fatal(err)
	}
	if err := runtime.SetNDSTouch(ctx, session, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	load := fmt.Sprintf(`{"protocol":2,"operation":"load_nds_core","package_path":"/core","package_id":"%s","image_path":"/media/touch.nds",`, id)
	touch := fmt.Sprintf(`{"protocol":2,"operation":"set_nds_touch","runtime_instance":"%s","package_id":"%s","expected_generation":9007199254740993,`, *r.RuntimeInstance, id)
	want := []string{
		load + `"save_bytes":512}`,
		load + `"save_bytes":1048576,"bios7_path":"/boot/b7","bios9_path":"/boot/b9","firmware_path":"/boot/fw","data_root":"/data","game_id":"touch-1"}`,
		touch + `"x":1279,"y":719,"down":true}`,
		touch + `"x":0,"y":0,"down":false}`,
	}
	for i, line := range socket.wait(t) {
		var got, expected map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &got) != nil || json.Unmarshal([]byte(want[i]), &expected) != nil || !reflect.DeepEqual(got, expected) {
			t.Errorf("wire request %d = %s, want %s", i, line, want[i])
		}
	}
}

func TestNDSPreflight(t *testing.T) {
	client := NewClient(temporarySocketPath(t)) // deliberately no listener
	ctx := context.Background()
	target := *runtimeInputIdentity(ndsResponse(t))
	files := NDSLaunchFiles{ImagePath: "/media/touch.nds", SaveBytes: 8192}
	for _, size := range []uint32{512, 8192, 65536, 262144, 524288, 1048576} {
		f := files
		f.SaveBytes = size
		if !f.valid() {
			t.Errorf("save size %d rejected", size)
		}
	}
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, errInvalidRuntimeRequest) || protocol2MutationAttempted(err) {
			t.Errorf("expected pre-dispatch rejection, got %v", err)
		}
	}
	_, err := client.LoadNDSCore(ctx, "package", target.PackageID, files)
	check(err)
	_, err = client.LoadNDSCore(ctx, "/core", "bad", files)
	check(err)
	large := "/" + strings.Repeat("<", 4094)
	for _, f := range []NDSLaunchFiles{
		{SaveBytes: 512}, {ImagePath: "/card"}, {ImagePath: "/card", SaveBytes: 513},
		{ImagePath: "/bad/../card", SaveBytes: 512}, {ImagePath: "/bad\x00", SaveBytes: 512},
		{ImagePath: "/card", SaveBytes: 512, FirmwarePath: "/bad\xff"},
		{ImagePath: "/card", SaveBytes: 512, BIOS7Path: "/b7"},
		{ImagePath: "/card", SaveBytes: 512, BIOS9Path: "/b9"},
		{ImagePath: "/card", SaveBytes: 512, BIOS7Path: "/b7", BIOS9Path: "b9"},
		{ImagePath: "/card", SaveBytes: 512, DataRoot: "/data"},
		{ImagePath: "/card", SaveBytes: 512, GameID: "touch"},
		{ImagePath: "/card", SaveBytes: 512, DataRoot: "/data", GameID: "a--b"},
		{ImagePath: large, SaveBytes: 512, BIOS7Path: large, BIOS9Path: large},
	} {
		_, err := client.LoadNDSCore(ctx, "/core", target.PackageID, f)
		check(err)
	}
	for _, point := range [][2]int{{-1, 0}, {0, -1}, {1280, 0}, {0, 720}} {
		_, err := client.SetNDSTouch(ctx, target, point[0], point[1], true)
		check(err)
	}
	_, err = client.SetNDSTouch(ctx, target, 1, 0, false)
	check(err)
	for _, bad := range []protocol.RuntimeInputIdentity{
		{Kind: protocol.RuntimeInputDevelopment, RuntimeInstance: target.RuntimeInstance, Generation: 1},
		{Kind: target.Kind, RuntimeInstance: target.RuntimeInstance, PackageID: target.PackageID},
		{Kind: target.Kind, RuntimeInstance: strings.Repeat("0", 32), PackageID: target.PackageID, Generation: 1},
		{Kind: target.Kind, RuntimeInstance: "bad", PackageID: target.PackageID, Generation: 1},
		{Kind: target.Kind, RuntimeInstance: target.RuntimeInstance, PackageID: "bad", Generation: 1},
	} {
		_, err := client.SetNDSTouch(ctx, bad, 0, 0, false)
		check(err)
	}
	_, err = client.LoadNDSCore(ctx, "/core", target.PackageID, files)
	if !errors.Is(err, errRuntimeConnection) || protocol2MutationAttempted(err) {
		t.Fatalf("unexpected dial failure: %v", err)
	}
}

func TestNDSResponseBinding(t *testing.T) {
	ctx := context.Background()
	target := *runtimeInputIdentity(ndsResponse(t))
	files := NDSLaunchFiles{ImagePath: "/card", SaveBytes: 65536}
	for _, tc := range []struct {
		name   string
		input  bool
		change func(*Protocol2Response)
	}{
		{"missing instance", false, func(r *Protocol2Response) { r.RuntimeInstance = nil }},
		{"wrong package", false, func(r *Protocol2Response) { r.ActivePackage.PackageID = strings.Repeat("b", 64) }},
		{"other machine", false, func(r *Protocol2Response) { r.ActivePackage.Descriptor.Core.ID = "fes.other" }},
		{"other core", false, func(r *Protocol2Response) { *r.Core = "fes.other" }},
		{"new instance", true, func(r *Protocol2Response) { *r.RuntimeInstance = strings.Repeat("c", 32) }},
		{"new generation", true, func(r *Protocol2Response) { *r.Generation++ }},
		{"new package", true, func(r *Protocol2Response) { r.ActivePackage.PackageID = strings.Repeat("b", 64) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ndsResponse(t)
			tc.change(&r)
			line := responseLine(t, r)
			if _, err := decodeProtocol2Response([]byte(line)); err != nil {
				t.Fatalf("bad test status: %v", err)
			}
			socket := newSequenceSocketFixture(t, []string{line + "\n"})
			client := NewClient(socket.path)
			var err error
			if tc.input {
				_, err = client.SetNDSTouch(ctx, target, 0, 0, false)
			} else {
				_, err = client.LoadNDSCore(ctx, "/core", target.PackageID, files)
			}
			socket.wait(t)
			if !errors.Is(err, errInvalidRuntimeResponse) || !protocol2MutationAttempted(err) {
				t.Fatalf("unbound success: %v", err)
			}
		})
	}
	r := ndsResponse(t)
	*r.Generation++
	r.OK, r.Error = false, &Protocol2Error{Code: "core_mismatch", Phase: "input", Message: "stale session"}
	socket := newSequenceSocketFixture(t, []string{responseLine(t, r) + "\n", ""})
	client := NewClient(socket.path)
	resp, err := client.SetNDSTouch(ctx, target, 0, 0, true)
	if err != nil || resp.OK || resp.Error == nil || resp.Error.Code != "core_mismatch" {
		t.Fatalf("lost daemon refusal: %+v %v", resp.Error, err)
	}
	if _, err := client.LoadNDSCore(ctx, "/core", target.PackageID, files); err == nil || !protocol2MutationAttempted(err) {
		t.Fatalf("ambiguous load: %v", err)
	}
	socket.wait(t)
}

type touchFailure struct{ controllerRetirementControl }

func (c *touchFailure) SetNDSTouch(context.Context, protocol.RuntimeInputIdentity, int, int, bool) (Protocol2Response, error) {
	return Protocol2Response{}, errors.New("lost acknowledgement")
}

func TestNDSTouchReleaseRetiresOnlyOldIdentity(t *testing.T) {
	active := ndsResponse(t)
	target := *runtimeInputIdentity(active)
	if !active.NDSTouchActive() {
		t.Fatal("DS binding missing")
	}
	noDevices := active
	noDevices.Capabilities.ActiveInterfaces = nil
	if noDevices.NDSTouchActive() {
		t.Fatal("missing active interfaces")
	}
	c := &touchFailure{}
	r := NewRuntime(c, "", 0, 0)
	c.status = active
	if r.SetNDSTouch(t.Context(), target, 0, 0, false) == nil {
		t.Fatal("ambiguous release on same session")
	}
	other := strings.Repeat("a", 32)
	c.status.RuntimeInstance = &other
	if err := r.SetNDSTouch(t.Context(), target, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if r.SetNDSTouch(t.Context(), target, 1, 1, true) == nil || c.reads != 2 {
		t.Fatal("ambiguous press reconciled")
	}
}
