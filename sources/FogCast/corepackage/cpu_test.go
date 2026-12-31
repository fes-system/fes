package corepackage

import (
	"reflect"
	"strings"
	"testing"
)

func testFormat6DE25Descriptor(payload []byte) Descriptor {
	d := Descriptor{
		Format: 6,
		Core:   Core{ID: "fes.test", Name: "Test", Description: "App core test", Version: "1.0.0"},
		Target: Target{
			Platform:           "de25_nano",
			Device:             "A5EB013BB23BE4SCS",
			ProgrammingProfile: "de25-linux-computer-v1",
		},
		Payload:    Payload{File: "core.rbf", Size: int64(len(payload))},
		ABI:        Contract{ID: "fes.core", Major: 2, Minor: 0},
		Interfaces: []Interface{},
		Build: Build{
			ID:           strings.Repeat("a", 32),
			Repository:   "https://github.com/fes-system/fes",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro-26.3",
		},
	}
	return d
}

func TestFormat6CPUDeclarationAndResolve(t *testing.T) {
	payload := []byte("fake-de25-rbf-payload")
	d := testFormat6DE25Descriptor(payload)

	// Omitted [cpu] resolves to default 2-HDMI + eff0 [usb_input, audio_fifo].
	def := ResolveCPUTopology(d)
	pSlot, hSlot, ok := def.HDMISlots()
	if !ok || pSlot != "perf1" || hSlot != "perf0" {
		t.Fatalf("default HDMISlots = (%q, %q, %v), want (perf1, perf0, true)", pSlot, hSlot, ok)
	}
	if !def.SlotRuns("eff0", RoutineUSBInput) || !def.SlotRuns("eff0", RoutineAudioFIFO) {
		t.Fatalf("default eff0 = %+v", def.Eff0)
	}

	// Custom override: 1 HDMI on perf1, perf0 off, eff0 pipeline with ata_paged + custom max_step_us.
	d.CPU = &CPUDeclaration{
		ABI: AppCoreABI,
		Slots: &CPUSlotsDeclaration{
			Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeOff},
			Eff0: &CPUSlotDescriptor{
				Mode:      CPUSlotModePipeline,
				Routines:  []string{RoutineUSBInput, RoutineATAPaged, RoutineAudioFIFO},
				MaxStepUS: 250,
			},
		},
	}
	archive, ins, err := BuildFormat6Archive(d, payload)
	if err != nil {
		t.Fatalf("BuildFormat6Archive: %v", err)
	}
	if !reflect.DeepEqual(ins.Descriptor.CPU, d.CPU) {
		t.Fatalf("CPU round-trip mismatch: got %+v want %+v", ins.Descriptor.CPU, d.CPU)
	}
	// Mutating returned clone must not corrupt original inspection.
	clone := ins.Clone()
	clone.Descriptor.CPU.Slots.Eff0.Routines[0] = "evil"
	clone.Descriptor.CPU.Slots.Perf0.Mode = "bad"
	if ins.Descriptor.CPU.Slots.Eff0.Routines[0] != RoutineUSBInput || ins.Descriptor.CPU.Slots.Perf0.Mode != CPUSlotModeOff {
		t.Fatalf("Clone leaked mutation into original: %+v", ins.Descriptor.CPU.Slots)
	}
	_ = archive

	res := ResolveCPUTopology(d)
	pSlot, hSlot, ok = res.HDMISlots()
	if !ok || pSlot != "perf1" || hSlot != "" {
		t.Fatalf("single-HDMI HDMISlots = (%q, %q, %v), want (perf1, '', true)", pSlot, hSlot, ok)
	}
	if res.Eff0.MaxStepUS != 250 || !res.SlotRuns("eff0", RoutineATAPaged) {
		t.Fatalf("eff0 resolved = %+v", res.Eff0)
	}

	// All slots off resolves cleanly.
	off := testFormat6DE25Descriptor(payload)
	off.CPU = &CPUDeclaration{
		ABI: AppCoreABI,
		Slots: &CPUSlotsDeclaration{
			Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeOff},
			Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeOff},
			Eff0:  &CPUSlotDescriptor{Mode: CPUSlotModeOff},
		},
	}
	if _, _, err := BuildFormat6Archive(off, payload); err != nil {
		t.Fatalf("all-off BuildFormat6Archive: %v", err)
	}
	if _, _, ok := ResolveCPUTopology(off).HDMISlots(); ok {
		t.Fatalf("expected ok=false when all slots are off")
	}

	// Omitting perf0 when perf1 is off must default perf0 to off (no orphaned hdmi_helper).
	noHDMI := testFormat6DE25Descriptor(payload)
	noHDMI.CPU = &CPUDeclaration{
		ABI:   AppCoreABI,
		Slots: &CPUSlotsDeclaration{Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeOff}},
	}
	if _, _, err := BuildFormat6Archive(noHDMI, payload); err != nil {
		t.Fatalf("perf1-off BuildFormat6Archive: %v", err)
	}
	if ResolveCPUTopology(noHDMI).Perf0.Mode != CPUSlotModeOff {
		t.Fatalf("expected perf0 to default off when perf1 is off, got %+v", ResolveCPUTopology(noHDMI).Perf0)
	}
}

func TestFormat6CPURejections(t *testing.T) {
	payload := []byte("fake-rbf")
	cases := []struct {
		name   string
		mutate func(*Descriptor)
	}{
		{"format 2 with cpu", func(d *Descriptor) { d.Format = 2 }},
		{"de10_nano target", func(d *Descriptor) {
			d.Target.Platform = "de10_nano"
			d.Target.Device = "5CSEBA6U23I7"
		}},
		{"bad abi", func(d *Descriptor) { d.CPU.ABI = "fes.appcore.v2" }},
		{"empty slots table", func(d *Descriptor) { d.CPU.Slots = &CPUSlotsDeclaration{} }},
		{"duplicate routine across slots", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineHDMIScanout},
			}
		}},
		{"helper in pipeline", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Eff0: &CPUSlotDescriptor{Mode: CPUSlotModePipeline, Routines: []string{RoutineHDMIHelper}},
			}
		}},
		{"helper without scanout", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeOff},
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineHDMIHelper},
			}
		}},
		{"max_step_us too low", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Eff0: &CPUSlotDescriptor{Mode: CPUSlotModePipeline, Routines: []string{RoutineUSBInput}, MaxStepUS: 9},
			}
		}},
		{"max_step_us too high", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Eff0: &CPUSlotDescriptor{Mode: CPUSlotModePipeline, Routines: []string{RoutineUSBInput}, MaxStepUS: 2001},
			}
		}},
		{"unknown routine", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:nope"},
			}
		}},
		{"off with routine", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeOff, Routine: RoutineAudioFIFO},
			}
		}},
		{"exclusive with routines", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineATAPaged, Routines: []string{RoutineAudioFIFO}},
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := testFormat6DE25Descriptor(payload)
			d.CPU = &CPUDeclaration{ABI: AppCoreABI}
			tc.mutate(&d)
			if err := ValidateDescriptor(d); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
