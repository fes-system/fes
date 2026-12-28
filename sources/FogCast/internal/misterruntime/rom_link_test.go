package misterruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestAdoptionDistinguishesROMsOnSamePackage(t *testing.T) {
	first := &corepackage.ROMLinkIdentity{ROMID: "machine", SourceSHA256: strings.Repeat("a", 64), ProgrammedSHA256: strings.Repeat("b", 64)}
	second := *first
	second.SourceSHA256 = strings.Repeat("c", 64)
	staged := []corepackage.Staged{{PackageID: "same", ROMLink: first}, {PackageID: "same", ROMLink: &second}}
	if got := matchingAdoptedPackage(staged, Protocol2ActivePackage{PackageID: "same", ROMLink: &second}); got != 1 {
		t.Fatalf("adopted ROM %d, want second", got)
	}
	if got := matchingAdoptedPackage(staged, Protocol2ActivePackage{PackageID: "same"}); got != -1 {
		t.Fatal("adopted without ROM identity")
	}
}

func TestROMLinkClientRequiresCapabilityBeforeMutation(t *testing.T) {
	fixture := newSequenceSocketFixture(t, []string{fixtureLines(t, "protocol-v2.jsonl")[1] + "\n"})
	identity := corepackage.ROMLinkIdentity{ROMID: "machine", Role: "cartridge", MapSHA256: strings.Repeat("a", 64), SourceSHA256: strings.Repeat("b", 64), SourceSize: 8192, ProgrammedSHA256: strings.Repeat("c", 64), ProgrammedSize: 2000}
	if _, err := NewClient(fixture.path).LoadROMLinkedCore(context.Background(), "/tmp/package", fixturePackageID, "", "", "", nil, "/tmp/programmed.rbf", identity); err == nil {
		t.Fatal("ROM load accepted without negotiated capability")
	}
	requests := fixture.wait(t)
	if len(requests) != 1 || requests[0] != `{"protocol":2,"operation":"status"}` {
		t.Fatalf("mutated without capability: %v", requests)
	}
}

func TestROMLinkedMachineLoadNamesItsGame(t *testing.T) {
	line := fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")[1]
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	identity := *active.ActivePackage.ROMLink
	fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	client := NewClient(fixture.path)
	for _, bad := range []string{"", "Bad Game"} {
		if _, err := client.LoadROMLinkedMachineCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, "/tmp/data", bad, "/tmp/programmed.rbf", identity, nil); err == nil {
			t.Fatalf("accepted game %q", bad)
		}
	}
	if _, err := client.LoadROMLinkedMachineCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, "/tmp/data", "maze-game", "/tmp/programmed.rbf", identity, nil); err != nil {
		t.Fatal(err)
	}
	requests := fixture.wait(t)
	var sent map[string]any
	if len(requests) != 2 || json.Unmarshal([]byte(requests[1]), &sent) != nil || sent["operation"] != "load_rom_library_core" ||
		sent["game_id"] != "maze-game" || sent["programmed_path"] != "/tmp/programmed.rbf" || sent["firmware_path"] != nil {
		t.Fatalf("unexpected load request sequence: %v", requests)
	}
}

func TestROMLinkProtocolRoundTrip(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")
	active, err := decodeProtocol2Response([]byte(lines[1]))
	if err != nil {
		t.Fatal(err)
	}
	if active.ActivePackage == nil || active.ActivePackage.ROMLink == nil {
		t.Fatal("missing runtime ROM identity")
	}
	identity := *active.ActivePackage.ROMLink
	for _, root := range []string{"", "/tmp/data"} {
		fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n", lines[1] + "\n"})
		response, err := NewClient(fixture.path).LoadROMLinkedCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, root, "", "", nil, "/tmp/programmed.rbf", identity)
		if err != nil || response.ActivePackage == nil || *response.ActivePackage.ROMLink != identity {
			t.Fatalf("roundtrip: %+v %v", response, err)
		}
		requests := fixture.wait(t)
		var request map[string]json.RawMessage
		if err := json.Unmarshal([]byte(requests[1]), &request); err != nil {
			t.Fatal(err)
		}
		var got protocol2ROMLink
		if err := json.Unmarshal(request["rom_link"], &got); err != nil || got != protocol2ROMLinkFromIdentity(identity) {
			t.Fatalf("identity changed: %+v %v", got, err)
		}
		var wireLink map[string]json.RawMessage
		if err := json.Unmarshal(request["rom_link"], &wireLink); err != nil || len(wireLink) != 6 {
			t.Fatalf("runtime ROM receipt shape changed: %s %v", request["rom_link"], err)
		}
		var op string
		_ = json.Unmarshal(request["operation"], &op)
		want := "load_rom_core"
		if root != "" {
			want = "load_rom_library_core"
		}
		if op != want {
			t.Fatalf("operation %s, want %s", op, want)
		}
	}
	changed := active
	copyActive := *active.ActivePackage
	copyROM := identity
	copyROM.SourceSHA256 = strings.Repeat("f", 64)
	copyActive.ROMLink = &copyROM
	changed.ActivePackage = &copyActive
	if sameProtocol2RuntimeState(active, changed) {
		t.Fatal("different ROM reported as unchanged state")
	}
	wrong, _ := json.Marshal(changed)
	fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n", string(wrong) + "\n"})
	_, err = NewClient(fixture.path).LoadROMLinkedCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, "", "", "", nil, "/tmp/programmed.rbf", identity)
	if err == nil {
		t.Fatal("accepted wrong ROM response")
	}
	fixture.wait(t)
}

func TestROMLinkStatusAcceptsLegacyIdentityWithoutRole(t *testing.T) {
	line := fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")[1]
	var response map[string]any
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatal(err)
	}
	active := response["active_package"].(map[string]any)
	delete(active["rom_link"].(map[string]any), "role")
	legacy, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeProtocol2Response(legacy)
	if err != nil || decoded.ActivePackage == nil || decoded.ActivePackage.ROMLink == nil || decoded.ActivePackage.Descriptor.ROM == nil || decoded.ActivePackage.ROMLink.Role != "firmware" {
		t.Fatalf("legacy ROM identity: %+v %v", decoded.ActivePackage, err)
	}
}

func TestROMLinkStatusRejectsMalformedIdentity(t *testing.T) {
	line := fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")[1]
	for _, mutation := range []func(map[string]any){
		func(v map[string]any) { delete(v["active_package"].(map[string]any), "rom_link") },
		func(v map[string]any) { v["active_package"].(map[string]any)["rom_link"] = nil },
		func(v map[string]any) { v["capabilities"].(map[string]any)["rom_linking"] = float64(0) },
		func(v map[string]any) {
			v["active_package"].(map[string]any)["rom_link"].(map[string]any)["source_size"] = "1024"
		},
		func(v map[string]any) {
			v["active_package"].(map[string]any)["rom_link"].(map[string]any)["map_sha256"] = strings.Repeat("0", 64)
		},
		func(v map[string]any) {
			v["active_package"].(map[string]any)["rom_link"].(map[string]any)["source_size"] = float64(2048)
		},
		func(v map[string]any) {
			v["active_package"].(map[string]any)["rom_link"].(map[string]any)["unsealed_map"] = "/tmp/map"
		},
	} {
		var object map[string]any
		if err := json.Unmarshal([]byte(line), &object); err != nil {
			t.Fatal(err)
		}
		mutation(object)
		data, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = decodeProtocol2Response(data); err == nil {
			t.Fatalf("accepted malformed ROM identity: %s", data)
		}
	}
}

func TestTwoSourceROMStatusAndClientRoundTrip(t *testing.T) {
	old, err := decodeProtocol2Response([]byte(fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")[1]))
	if err != nil {
		t.Fatal(err)
	}
	active := *old.ActivePackage
	d := active.Descriptor
	d.Format = 4
	d.ROM = nil
	d.ROMs = []corepackage.ROMRequirement{{ID: "coleco-bios", Role: "firmware", SourceSize: 1024, SourceOffset: 0}, {ID: "coleco-cart", Role: "cartridge", SourceSize: 1024, SourceOffset: 1024}}
	d.ROMMap = &corepackage.ROMMapDescriptor{File: "rom-map.json", Size: 72424, SHA256: old.ActivePackage.ROMLink.MapSHA256}
	active.Descriptor = d
	active.ROMLink = nil
	identity := corepackage.ROMLinksIdentity{Sources: []corepackage.ROMSourceIdentity{{ID: "coleco-bios", Role: "firmware", SourceSize: 1024, SourceSHA256: strings.Repeat("a", 64)}, {ID: "coleco-cart", Role: "cartridge", SourceSize: 1024, SourceSHA256: strings.Repeat("b", 64)}}, MapSHA256: d.ROMMap.SHA256, ProgrammedSHA256: d.Payload.SHA256, ProgrammedSize: d.Payload.Size}
	active.ROMLinks = &identity
	old.ActivePackage = &active
	line, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = decodeProtocol2Response(line); err != nil {
		t.Fatal(err)
	}
	fixture := newSequenceSocketFixture(t, []string{string(line) + "\n", string(line) + "\n"})
	response, err := NewClient(fixture.path).LoadROMLinksLinkedCore(context.Background(), "/tmp/package", active.PackageID, "", "", "", nil, "/tmp/programmed.rbf", identity)
	if err != nil || response.ActivePackage == nil || response.ActivePackage.ROMLinks == nil {
		t.Fatalf("roundtrip: %v", err)
	}
	requests := fixture.wait(t)
	if len(requests) != 2 || !strings.Contains(requests[1], `"rom_links"`) || strings.Contains(requests[1], `"rom_link"`) {
		t.Fatalf("wrong wire identity: %v", requests)
	}
	bad := old
	changed := *bad.ActivePackage
	wrong := identity
	wrong.Sources = append([]corepackage.ROMSourceIdentity(nil), identity.Sources...)
	wrong.Sources[1].SourceSHA256 = "bad"
	changed.ROMLinks = &wrong
	bad.ActivePackage = &changed
	broken, _ := json.Marshal(bad)
	if _, err := decodeProtocol2Response(broken); err == nil {
		t.Fatal("changed cartridge digest accepted")
	}
}
