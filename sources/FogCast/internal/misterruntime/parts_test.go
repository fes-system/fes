package misterruntime

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestPartsStatusRequiresDeclaredShellAndExactUnchangedCapabilities(t *testing.T) {
	r, c, link := stVideoResponse(t)
	encoded, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeProtocol2Response(encoded); err != nil {
		t.Fatalf("valid parts response: %v", err)
	}
	find := func(r *Protocol2Response, id string) *corepackage.Interface {
		for i := range r.ActivePackage.Descriptor.Interfaces {
			if r.ActivePackage.Descriptor.Interfaces[i].ID == id {
				return &r.ActivePackage.Descriptor.Interfaces[i]
			}
		}
		t.Fatalf("fixture lacks %s", id)
		return nil
	}
	for name, change := range map[string]func(*Protocol2Response){
		"unmarked shell":  func(r *Protocol2Response) { find(r, expansion.VideoSlot).ID = "fes.other" },
		"no cpu bus":      func(r *Protocol2Response) { find(r, expansion.AtariStSlot).ID = "fes.other" },
		"required marker": func(r *Protocol2Response) { find(r, expansion.VideoSlot).Required = true },
		"persistent":      func(r *Protocol2Response) { r.ActivePackage.PersistenceMode = "persistent" },
		"wrong digest":    func(r *Protocol2Response) { r.ActivePackage.PartsComposition.PayloadSHA256 = strings.Repeat("9", 64) },
		"unregistered operational capability": func(r *Protocol2Response) {
			r.ActivePackage.Descriptor.Interfaces = append(r.ActivePackage.Descriptor.Interfaces, corepackage.Interface{ID: "unknown.operational", Major: 1, Required: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var bad Protocol2Response
			if err := json.Unmarshal(encoded, &bad); err != nil {
				t.Fatal(err)
			}
			change(&bad)
			if validProtocol2Response(bad) {
				t.Fatal("accepted invalid parts status")
			}
		})
	}
	activation := activationFromProtocol2(c.PackageID, r.ActivePackage.Descriptor, r)
	status := corePackageStatus(activation)
	if !reflect.DeepEqual(status.PartsComposition, &c) || status.BuildID != r.ActivePackage.Descriptor.Build.ID || len(status.ActiveInterfaces) != len(r.Capabilities.ActiveInterfaces) {
		t.Fatal("parts altered base identity or capabilities")
	}
	r.ActivePackage.PartsComposition.Parts[0].PartID = strings.Repeat("e", 64)
	if activation.PartsComposition.Parts[0].PartID != c.Parts[0].PartID {
		t.Fatal("activation aliases role selection")
	}
	staged := corepackage.Staged{PackageID: c.PackageID, Descriptor: r.ActivePackage.Descriptor, PartsComposition: &c, ROMLink: &link}
	if matchingAdoptedPackage([]corepackage.Staged{staged}, *r.ActivePackage) != -1 {
		t.Fatal("adopted different presentation parts")
	}
}

func TestLostPartsResponseRequiresExactSelectionForConfirmation(t *testing.T) {
	response, composition, link := stVideoResponse(t)
	staged := corepackage.Staged{PackageID: composition.PackageID,
		Descriptor: response.ActivePackage.Descriptor, PartsComposition: clonePartsComposition(&composition), ROMLink: &link}
	before := Protocol2Response{State: "idle"}
	runtime := &Runtime{}
	_, disposition := runtime.observeLostCoreLoad(context.Background(), compositionStatusControl{response}, staged, before)
	if disposition != coreLoadConfirmed {
		t.Fatalf("matching selection disposition=%v", disposition)
	}
	other := clonePartsComposition(&composition)
	other.Parts[0].PartID = strings.Repeat("e", 64)
	other.ID, _ = expansion.PartsCompositionID(other.PackageID, other.Layout, other.Parts, other.PayloadSHA256)
	response.ActivePackage.PartsComposition = other
	_, disposition = runtime.observeLostCoreLoad(context.Background(), compositionStatusControl{response}, staged, before)
	if disposition != coreLoadRecovery {
		t.Fatal("different video selection falsely confirmed", disposition)
	}
	response.ActivePackage.PartsComposition = nil
	_, disposition = runtime.observeLostCoreLoad(context.Background(), compositionStatusControl{response}, staged, before)
	if disposition != coreLoadRecovery {
		t.Fatal("plain shell falsely confirmed", disposition)
	}
}

func TestNativePartsFixtureMatchesTypedIdentity(t *testing.T) {
	for _, line := range fixtureLines(t, "protocol-v2-parts-responses.jsonl") {
		response, err := decodeProtocol2Response([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		c := response.ActivePackage.PartsComposition
		if c == nil || !validPartsComposition(*c, response.ActivePackage.PackageID) || response.ActivePackage.Composition != nil || len(response.Capabilities.ActiveInterfaces) != 1 {
			t.Fatal("native serializer and Go typed parts disagree")
		}
	}
}
