package corepackage

import (
	"bytes"
	"context"
	"testing"

	"github.com/fes-system/fes/sources/fpga/expansion"
)

func TestPartsShellAdmitsOnlyTheDeclaredSTShell(t *testing.T) {
	in := stVideoROMFixture(t)
	manifest, payload, mapping, err := readArchive(in.Package)
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := decode(manifest, payload, mapping)
	if err != nil {
		t.Fatal(err)
	}
	inspection := Inspection{PackageID: packageIdentity(manifest, payload, mapping), Descriptor: descriptor}
	shell, err := PartsShell(inspection, payload)
	if err != nil || shell.Layout != expansion.AtariStVideoLayout || shell.PackageID != inspection.PackageID {
		t.Fatalf("ST shell: %+v %v", shell, err)
	}
	// The shell is chosen by its declared interfaces, not its core ID.
	renamed := inspection
	renamed.Descriptor.Core.ID = "community.st-clone"
	if _, err := PartsShell(renamed, payload); err != nil {
		t.Fatal(err)
	}
	find := func(d *Descriptor, id string) *Interface {
		for i := range d.Interfaces {
			if d.Interfaces[i].ID == id {
				return &d.Interfaces[i]
			}
		}
		t.Fatalf("fixture lacks %s", id)
		return nil
	}
	for name, change := range map[string]func(*Descriptor){
		"format 2":        func(d *Descriptor) { d.Format, d.ROM = 2, nil },
		"cartridge ROM":   func(d *Descriptor) { rom := *d.ROM; rom.Role = "cartridge"; d.ROM = &rom },
		"application ABI": func(d *Descriptor) { d.ABI.ID = "fes.application" },
		"duplicate video": func(d *Descriptor) {
			d.Interfaces = append(d.Interfaces, Interface{ID: expansion.VideoSlot, Major: 1})
		},
		"required video":  func(d *Descriptor) { find(d, expansion.VideoSlot).Required = true },
		"video version":   func(d *Descriptor) { find(d, expansion.VideoSlot).Major = 2 },
		"no video socket": func(d *Descriptor) { find(d, expansion.VideoSlot).ID = "unknown.fabric.marker" },
		"required bus":    func(d *Descriptor) { find(d, expansion.AtariStSlot).Required = true },
		"no cartridge bus": func(d *Descriptor) {
			find(d, expansion.AtariStSlot).ID = expansion.Slot
		},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := inspection
			candidate.Descriptor.Interfaces = append([]Interface(nil), inspection.Descriptor.Interfaces...)
			change(&candidate.Descriptor)
			if _, err := PartsShell(candidate, payload); err == nil {
				t.Fatal("accepted a shell outside the ST video contract")
			}
		})
	}
}

func TestPartsRequireDeclaredShellAndStayOutOfCPUComposition(t *testing.T) {
	ctx := context.Background()
	in := stVideoROMFixture(t)
	bundle, err := ComposePartsArchive(ctx, in.Package, in.Parts)
	if err != nil || len(bundle.Composition.Parts) != 2 || bundle.Composition.PayloadSHA256 != romDigest(bundle.Payload) {
		t.Fatalf("ST composition: %+v %v", bundle.Composition, err)
	}
	manifest, payload, mapping, err := readArchive(in.Package)
	if err != nil {
		t.Fatal(err)
	}
	unmarked := bytes.Replace(manifest, []byte(expansion.VideoSlot), []byte("unknown.fabric.marker"), 1)
	if _, err := ComposePartsArchive(ctx, romArchive(unmarked, payload, mapping), in.Parts); err == nil {
		t.Fatal("unmarked shell accepted")
	}
	if _, err := ComposeArchive(in.Package, in.Parts[0]); err == nil {
		t.Fatal("video accepted through CPU library composition")
	}
}
