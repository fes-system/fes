package corepackage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/appcore"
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
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "fes.routine.nope"},
			}
		}},
		{"custom without binary", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:nope"},
			}
		}},
		{"binary without custom", func(d *Descriptor) {
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64),
				ScratchBytes: 4096, SharedBytes: 4096,
			}
		}},
		{"scanout_role on perf0", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:gfx", ScanoutRole: ScanoutRolePresenter},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64),
			}
		}},
		{"scanout_role with builtin", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineHDMIScanout, ScanoutRole: ScanoutRolePresenter},
			}
		}},
		{"scanout_role presenter combined with hdmi_scanout", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:presenter", ScanoutRole: ScanoutRolePresenter},
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineHDMIScanout},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64),
			}
		}},
		{"scanout_role presenter combined with hdmi_helper", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:presenter", ScanoutRole: ScanoutRolePresenter},
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineHDMIHelper},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64),
			}
		}},
		{"jit_exec_slots points to off slot", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:jitcore"},
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeOff},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64), JITBytes: 4096, JITExecSlots: []string{"perf0"},
			}
		}},
		{"jit_exec_slots points to builtin slot", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:jitcore"},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64), JITBytes: 4096, JITExecSlots: []string{"eff0"},
			}
		}},
		{"jit_bytes without exec slots", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:jitcore"},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64), JITBytes: 4096,
			}
		}},
		{"exec slots without jit_bytes", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:jitcore"},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64), JITExecSlots: []string{"perf0"},
			}
		}},
		{"combined arenas exceed 16MiB", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{
				Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:big"},
			}
			d.CPU.Binary = &CPUBinaryDeclaration{
				File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64),
				ScratchBytes: 8 << 20, SharedBytes: 4 << 20, JITBytes: (4 << 20) + 4096, JITExecSlots: []string{"perf0"},
			}
		}},
		{"hps_window_slice without interface", func(d *Descriptor) {
			d.CPU.FPGACoupling = &CPUFPGACoupling{
				HPSWindowSlice: &CPUHPSWindowSlice{Offset: 0x0200_0000, Bytes: 4096},
			}
		}},
		{"coherent_bytes non power of two", func(d *Descriptor) {
			d.Interfaces = []Interface{{ID: CoherentArenaInterfaceID, Major: 1, Minor: 0, Required: true}}
			d.CPU.Slots = &CPUSlotsDeclaration{Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:coh"}}
			d.CPU.Binary = &CPUBinaryDeclaration{File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64)}
			d.CPU.FPGACoupling = &CPUFPGACoupling{CoherentBytes: 300 * 1024}
		}},
		{"coherent_bytes without interface", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:coh"}}
			d.CPU.Binary = &CPUBinaryDeclaration{File: AppCoreELFFile, Size: 64, SHA256: strings.Repeat("a", 64)}
			d.CPU.FPGACoupling = &CPUFPGACoupling{CoherentBytes: MinCoherentBytes}
		}},
		{"coherent_bytes without custom binary", func(d *Descriptor) {
			d.Interfaces = []Interface{{ID: CoherentArenaInterfaceID, Major: 1, Minor: 0, Required: true}}
			d.CPU.FPGACoupling = &CPUFPGACoupling{CoherentBytes: MinCoherentBytes}
		}},
		{"fpga_irq targets off slot", func(d *Descriptor) {
			d.CPU.Slots = &CPUSlotsDeclaration{Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeOff}}
			d.CPU.FPGACoupling = &CPUFPGACoupling{
				FPGAIRQs: []CPUFPGAIRQ{{Line: 3, Target: "perf0", Trigger: "edge", Mode: "wfi"}},
			}
		}},
		{"duplicate fpga_irq line", func(d *Descriptor) {
			d.CPU.FPGACoupling = &CPUFPGACoupling{
				FPGAIRQs: []CPUFPGAIRQ{
					{Line: 7, Target: "perf0", Trigger: "edge", Mode: "wfi"},
					{Line: 7, Target: "eff0", Trigger: "level", Mode: "wfi"},
				},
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

func TestFormat6AppCore3MemberAndReseal(t *testing.T) {
	payload := []byte("fake-de25-rbf-payload-constant")
	elfA := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{
			Name:  "coproc",
			Run:   []uint32{appcore.InsnRET},
			Step:  []uint32{appcore.InsnRet0, appcore.InsnRET},
			OnIRQ: []uint32{appcore.InsnRET},
		}},
	})
	elfB := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{
			Name:  "coproc",
			Run:   []uint32{appcore.InsnNOP, appcore.InsnRET},
			Step:  []uint32{appcore.InsnRet0, appcore.InsnRET},
			OnIRQ: []uint32{appcore.InsnRET},
		}},
	})
	if string(elfA) == string(elfB) {
		t.Fatal("expected distinct ELF fixtures")
	}

	d := testFormat6DE25Descriptor(payload)
	d.Interfaces = []Interface{
		{ID: HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
		{ID: CoherentArenaInterfaceID, Major: 1, Minor: 0, Required: true},
	}
	d.CPU = &CPUDeclaration{
		ABI: AppCoreABI,
		Slots: &CPUSlotsDeclaration{
			Perf1: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: RoutineHDMIScanout},
			Perf0: &CPUSlotDescriptor{Mode: CPUSlotModeExclusive, Routine: "custom:coproc"},
			Eff0: &CPUSlotDescriptor{
				Mode:      CPUSlotModePipeline,
				Routines:  []string{RoutineUSBInput, RoutineAudioFIFO},
				MaxStepUS: 100,
			},
		},
		Binary: &CPUBinaryDeclaration{
			ScratchBytes: 64 << 10,
			SharedBytes:  64 << 10,
			JITBytes:     64 << 10,
			JITExecSlots: []string{"perf0"},
		},
		FPGACoupling: &CPUFPGACoupling{
			MMIOAperture:   MMIOApertureCore64K,
			BurstWindow:    true,
			HPSWindowSlice: &CPUHPSWindowSlice{Offset: 0x0200_0000, Bytes: 64 << 10},
			CoherentBytes:  MinCoherentBytes,
			FPGAIRQs: []CPUFPGAIRQ{
				{Line: 5, Target: "perf0", Trigger: "edge", Mode: "vector"},
			},
		},
	}
	archA, insA, err := BuildFormat6AppCoreArchive(d, payload, elfA)
	if err != nil {
		t.Fatalf("BuildFormat6AppCoreArchive: %v", err)
	}
	if insA.Descriptor.CPU.Binary == nil || insA.Descriptor.CPU.Binary.Size != int64(len(elfA)) {
		t.Fatalf("unexpected binary metadata: %+v", insA.Descriptor.CPU.Binary)
	}

	// Stage, inspect listing, and verify directory matching on 3-member archive.
	dir := t.TempDir()
	staged, err := StageBytes(context.Background(), dir, archA)
	if err != nil {
		t.Fatalf("StageBytes: %v", err)
	}
	defer func() { _ = staged.Cleanup() }()
	listed, err := InspectListing(context.Background(), staged.Directory)
	if err != nil {
		t.Fatalf("InspectListing: %v", err)
	}
	if listed.PackageID != insA.PackageID {
		t.Fatalf("InspectListing id = %s, want %s", listed.PackageID, insA.PackageID)
	}
	if err := MatchDirectoryToArchive(context.Background(), staged.Directory, archA); err != nil {
		t.Fatalf("MatchDirectoryToArchive: %v", err)
	}

	// Clone must isolate slices & pointers.
	cl := insA.Clone()
	cl.Descriptor.CPU.Binary.JITExecSlots[0] = "eff0"
	cl.Descriptor.CPU.FPGACoupling.HPSWindowSlice.Bytes = 4096
	cl.Descriptor.CPU.FPGACoupling.FPGAIRQs[0].Line = 9
	if insA.Descriptor.CPU.Binary.JITExecSlots[0] != "perf0" ||
		insA.Descriptor.CPU.FPGACoupling.HPSWindowSlice.Bytes != 64<<10 ||
		insA.Descriptor.CPU.FPGACoupling.FPGAIRQs[0].Line != 5 {
		t.Fatalf("Clone leaked mutation into CPU binary/coupling fields")
	}

	// Reseal replaces appcore.elf without changing core.rbf or build.id.
	archB, insB, err := ResealFormat6AppCore(archA, nil, elfB)
	if err != nil {
		t.Fatalf("ResealFormat6AppCore: %v", err)
	}
	if insB.PackageID == insA.PackageID {
		t.Fatalf("expected new package_id after reseal")
	}
	if insB.Descriptor.Payload.SHA256 != insA.Descriptor.Payload.SHA256 ||
		insB.Descriptor.Build.ID != insA.Descriptor.Build.ID {
		t.Fatalf("reseal modified payload or build.id")
	}
	sumB := sha256.Sum256(elfB)
	if insB.Descriptor.CPU.Binary.SHA256 != hex.EncodeToString(sumB[:]) {
		t.Fatalf("reseal binary sha256 mismatch")
	}

	// Negative: vector IRQ missing on_irq(), exclusive missing run(), pipeline missing step().
	noIRQ := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{
			Name: "coproc",
			Run:  []uint32{appcore.InsnRET},
		}},
	})
	if _, _, err := BuildFormat6AppCoreArchive(d, payload, noIRQ); err == nil {
		t.Fatal("expected rejection when vector IRQ slot lacks on_irq()")
	}
	noRun := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{
			Name:  "coproc",
			Step:  []uint32{appcore.InsnRet0, appcore.InsnRET},
			OnIRQ: []uint32{appcore.InsnRET},
		}},
	})
	if _, _, err := BuildFormat6AppCoreArchive(d, payload, noRun); err == nil {
		t.Fatal("expected rejection when exclusive custom slot lacks run()")
	}
	// Directory inspection rejects extra unexpected file beside appcore.elf.
	pkgDir := filepath.Join(t.TempDir(), "bad")
	if err := os.Mkdir(pkgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest, _, elfMember, err := readArchiveMembers(archB, true)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pkgDir, "manifest.toml"), manifest, 0o600)
	_ = os.WriteFile(filepath.Join(pkgDir, "core.rbf"), payload, 0o600)
	_ = os.WriteFile(filepath.Join(pkgDir, "appcore.elf"), elfMember, 0o600)
	_ = os.WriteFile(filepath.Join(pkgDir, "extra.bin"), []byte("x"), 0o600)
	if _, err := InspectPackage(pkgDir); err == nil {
		t.Fatal("expected InspectPackage to reject extra member")
	}
}
