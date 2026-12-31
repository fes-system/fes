package corepackage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/appcore"
)

const (
	// AppCoreABI is the Phase 1+ DE25 App Core contract identifier (ADR 0020).
	AppCoreABI = "fes.appcore.v1"

	// CPUSlotMode values for [cpu.slots.<slot>].mode.
	CPUSlotModeOff       = "off"
	CPUSlotModeExclusive = "exclusive"
	CPUSlotModePipeline  = "pipeline"

	// Built-in Phase 1 system routine IDs (ADR 0020 / de25-appcore-hybrid.md).
	RoutineHDMIScanout = "fes.routine.hdmi_scanout"
	RoutineHDMIHelper  = "fes.routine.hdmi_helper"
	RoutineUSBInput    = "fes.routine.usb_input"
	RoutineAudioFIFO   = "fes.routine.audio_fifo"
	RoutineATAPaged    = "fes.routine.ata_paged"
	RoutineATAPICD     = "fes.routine.atapi_cd"

	// Custom routine prefix in [cpu.slots.<slot>].
	CustomRoutinePrefix = "custom:"

	// Scanout role values for [cpu.slots.perf1].scanout_role.
	ScanoutRolePresenter = "presenter"

	// MMIO aperture values for [cpu.fpga_coupling].mmio_aperture.
	MMIOApertureCore64K = "core-64k"

	// HPS window slice contract bounds (Tier A).
	HPSWindowInterfaceID = "fes.fabric.de25-hps-window"
	MinHPSWindowOffset   = 0x0200_0000
	MaxHPSWindowEnd      = 0x1000_0000

	// Coherent arena bounds (Tier B).
	CoherentArenaInterfaceID = "fes.fabric.de25-coherent-arena"
	MinCoherentBytes         = 256 << 10
	MaxCoherentBytes         = 2 << 20

	// Binary arena bounds shared across Go, C++, and Python validators.
	AppCoreELFFile       = "appcore.elf"
	MaxAppCoreELFBytes   = appcore.MaxELFBytes
	MaxScratchBytes      = 8 << 20
	MaxSharedBytes       = 4 << 20
	MaxJITBytes          = 16 << 20
	MaxCombinedArenaSize = appcore.MaxCombinedArenaBytes
	MaxFPGAIRQs          = 8

	// Pipeline bounds shared across Go, C++, and Python validators.
	MaxPipelineRoutines   = 8
	MinPipelineStepUS     = 10
	MaxPipelineStepUS     = 2000
	DefaultPipelineStepUS = 100
)

var (
	customRoutineRE = regexp.MustCompile(`^custom:[a-z_][a-z0-9_]{0,63}$`)

	cpuKeys           = []string{"abi"}
	cpuOptKeys        = []string{"slots", "binary", "fpga_coupling"}
	cpuSlotName       = []string{"perf1", "perf0", "eff0"}
	cpuSlotReq        = []string{"mode"}
	cpuSlotOpt        = []string{"routine", "routines", "max_step_us", "scanout_role"}
	cpuBinaryReq      = []string{"file", "size", "sha256", "scratch_bytes", "shared_bytes"}
	cpuBinaryOpt      = []string{"jit_bytes", "jit_exec_slots"}
	cpuCouplingOpt    = []string{"mmio_aperture", "burst_window", "hps_window_slice", "coherent_bytes", "fpga_irqs"}
	cpuWindowSliceReq = []string{"offset", "bytes"}
	cpuIRQReq         = []string{"line", "target", "trigger", "mode"}

	validCPUSlotModes = map[string]bool{
		CPUSlotModeOff:       true,
		CPUSlotModeExclusive: true,
		CPUSlotModePipeline:  true,
	}

	validBuiltinRoutines = map[string]bool{
		RoutineHDMIScanout: true,
		RoutineHDMIHelper:  true,
		RoutineUSBInput:    true,
		RoutineAudioFIFO:   true,
		RoutineATAPaged:    true,
		RoutineATAPICD:     true,
	}

	validCPUSlotNames = map[string]bool{
		"perf1": true,
		"perf0": true,
		"eff0":  true,
	}
)

// CPUDeclaration declares a format-6 DE25 core's App Core slot allocation (ADR 0020).
type CPUDeclaration struct {
	ABI          string                  `toml:"abi" json:"abi"`
	Slots        *CPUSlotsDeclaration    `toml:"slots,omitempty" json:"slots,omitempty"`
	Binary       *CPUBinaryDeclaration   `toml:"binary,omitempty" json:"binary,omitempty"`
	FPGACoupling *CPUFPGACoupling        `toml:"fpga_coupling,omitempty" json:"fpga_coupling,omitempty"`
}

// CPUBinaryDeclaration declares the sealed appcore.elf companion member and arenas.
type CPUBinaryDeclaration struct {
	File         string   `toml:"file" json:"file"`
	Size         int64    `toml:"size" json:"size"`
	SHA256       string   `toml:"sha256" json:"sha256"`
	ScratchBytes int64    `toml:"scratch_bytes" json:"scratch_bytes"`
	SharedBytes  int64    `toml:"shared_bytes" json:"shared_bytes"`
	JITBytes     int64    `toml:"jit_bytes,omitempty" json:"jit_bytes,omitempty"`
	JITExecSlots []string `toml:"jit_exec_slots,omitempty" json:"jit_exec_slots,omitempty"`
}

// CPUHPSWindowSlice declares a 4 KiB-aligned sub-slice of fes.fabric.de25-hps-window.
type CPUHPSWindowSlice struct {
	Offset int64 `toml:"offset" json:"offset"`
	Bytes  int64 `toml:"bytes" json:"bytes"`
}

// CPUFPGAIRQ declares one direct f2s_irq routing entry.
type CPUFPGAIRQ struct {
	Line    int64  `toml:"line" json:"line"`
	Target  string `toml:"target" json:"target"`
	Trigger string `toml:"trigger" json:"trigger"`
	Mode    string `toml:"mode" json:"mode"`
}

// CPUFPGACoupling declares optional Tier A / Tier B FPGA coupling planes.
type CPUFPGACoupling struct {
	MMIOAperture   string             `toml:"mmio_aperture,omitempty" json:"mmio_aperture,omitempty"`
	BurstWindow    bool               `toml:"burst_window,omitempty" json:"burst_window,omitempty"`
	HPSWindowSlice *CPUHPSWindowSlice `toml:"hps_window_slice,omitempty" json:"hps_window_slice,omitempty"`
	CoherentBytes  int64              `toml:"coherent_bytes,omitempty" json:"coherent_bytes,omitempty"`
	FPGAIRQs       []CPUFPGAIRQ       `toml:"fpga_irqs,omitempty" json:"fpga_irqs,omitempty"`
}

// CPUSlotsDeclaration optionally overrides any subset of the 3 DE25 App Core slots.
type CPUSlotsDeclaration struct {
	Perf1 *CPUSlotDescriptor `toml:"perf1,omitempty" json:"perf1,omitempty"`
	Perf0 *CPUSlotDescriptor `toml:"perf0,omitempty" json:"perf0,omitempty"`
	Eff0  *CPUSlotDescriptor `toml:"eff0,omitempty" json:"eff0,omitempty"`
}

// CPUSlotDescriptor describes one App Core slot's execution mode and routines.
type CPUSlotDescriptor struct {
	Mode        string   `toml:"mode" json:"mode"`
	Routine     string   `toml:"routine,omitempty" json:"routine,omitempty"`
	Routines    []string `toml:"routines,omitempty" json:"routines,omitempty"`
	MaxStepUS   int64    `toml:"max_step_us,omitempty" json:"max_step_us,omitempty"`
	ScanoutRole string   `toml:"scanout_role,omitempty" json:"scanout_role,omitempty"`
}

// IsCustomRoutine reports whether r names a custom export ("custom:<name>").
func IsCustomRoutine(r string) bool {
	return customRoutineRE.MatchString(r)
}

// CustomRoutineName strips the "custom:" prefix if present.
func CustomRoutineName(r string) (string, bool) {
	if !customRoutineRE.MatchString(r) {
		return "", false
	}
	return r[len(CustomRoutinePrefix):], true
}

// HasAppCoreBinary reports whether a descriptor declares [cpu.binary].
func (d Descriptor) HasAppCoreBinary() bool {
	return d.Format == 6 && d.CPU != nil && d.CPU.Binary != nil
}

// ResolvedCPUTopology holds the effective assignment for all 3 App Core slots.
type ResolvedCPUTopology struct {
	Perf1 CPUSlotDescriptor
	Perf0 CPUSlotDescriptor
	Eff0  CPUSlotDescriptor
}

// ResolveCPUTopology resolves d.CPU into the effective assignments for perf1, perf0, and eff0,
// applying ADR 0020 defaults whenever [cpu] or an individual slot override is omitted.
func ResolveCPUTopology(d Descriptor) ResolvedCPUTopology {
	var slots CPUSlotsDeclaration
	if d.CPU != nil && d.CPU.Slots != nil {
		slots = *d.CPU.Slots
	}

	resolveExplicit := func(s *CPUSlotDescriptor) CPUSlotDescriptor {
		out := cloneCPUSlotValue(*s)
		if out.Mode == CPUSlotModePipeline && out.MaxStepUS == 0 {
			out.MaxStepUS = DefaultPipelineStepUS
		}
		return out
	}

	var out ResolvedCPUTopology
	if slots.Perf1 != nil {
		out.Perf1 = resolveExplicit(slots.Perf1)
	} else {
		out.Perf1 = CPUSlotDescriptor{
			Mode:    CPUSlotModeExclusive,
			Routine: RoutineHDMIScanout,
		}
	}

	if slots.Eff0 != nil {
		out.Eff0 = resolveExplicit(slots.Eff0)
	} else {
		out.Eff0 = CPUSlotDescriptor{
			Mode:      CPUSlotModePipeline,
			Routines:  []string{RoutineUSBInput, RoutineAudioFIFO},
			MaxStepUS: DefaultPipelineStepUS,
		}
	}

	if slots.Perf0 != nil {
		out.Perf0 = resolveExplicit(slots.Perf0)
	} else if slotHasRoutine(out.Perf1, RoutineHDMIScanout) || slotHasRoutine(out.Eff0, RoutineHDMIScanout) {
		out.Perf0 = CPUSlotDescriptor{
			Mode:    CPUSlotModeExclusive,
			Routine: RoutineHDMIHelper,
		}
	} else {
		out.Perf0 = CPUSlotDescriptor{Mode: CPUSlotModeOff}
	}
	return out
}

// HDMISlots returns the slot names running fes.routine.hdmi_scanout and optional
// fes.routine.hdmi_helper, plus ok=true if hdmi_scanout is assigned.
func (t ResolvedCPUTopology) HDMISlots() (primarySlot, helperSlot string, ok bool) {
	for _, item := range []struct {
		name string
		slot CPUSlotDescriptor
	}{
		{"perf1", t.Perf1},
		{"perf0", t.Perf0},
		{"eff0", t.Eff0},
	} {
		if slotHasRoutine(item.slot, RoutineHDMIScanout) {
			primarySlot = item.name
			ok = true
		}
		if slotHasRoutine(item.slot, RoutineHDMIHelper) {
			helperSlot = item.name
		}
	}
	return primarySlot, helperSlot, ok
}

// SlotRuns reports whether the named slot ("perf1", "perf0", or "eff0") runs routine.
func (t ResolvedCPUTopology) SlotRuns(slotName, routine string) bool {
	switch slotName {
	case "perf1":
		return slotHasRoutine(t.Perf1, routine)
	case "perf0":
		return slotHasRoutine(t.Perf0, routine)
	case "eff0":
		return slotHasRoutine(t.Eff0, routine)
	default:
		return false
	}
}

func (t ResolvedCPUTopology) slotByName(slotName string) (CPUSlotDescriptor, bool) {
	switch slotName {
	case "perf1":
		return t.Perf1, true
	case "perf0":
		return t.Perf0, true
	case "eff0":
		return t.Eff0, true
	default:
		return CPUSlotDescriptor{}, false
	}
}

func slotHasRoutine(s CPUSlotDescriptor, routine string) bool {
	switch s.Mode {
	case CPUSlotModeExclusive:
		return s.Routine == routine
	case CPUSlotModePipeline:
		return slices.Contains(s.Routines, routine)
	default:
		return false
	}
}

func slotHasCustomRoutine(s CPUSlotDescriptor) bool {
	switch s.Mode {
	case CPUSlotModeExclusive:
		return IsCustomRoutine(s.Routine)
	case CPUSlotModePipeline:
		for _, r := range s.Routines {
			if IsCustomRoutine(r) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func isAllowedRoutine(r string) bool {
	return validBuiltinRoutines[r] || IsCustomRoutine(r)
}

func isPowerOfTwo(v int64) bool {
	return v > 0 && (v&(v-1)) == 0
}

func validateCPUDeclaration(d Descriptor) error {
	if d.CPU == nil {
		return nil
	}
	if d.Format != 6 {
		return errors.New("core package: cpu declaration requires format 6")
	}
	if d.Target.Platform != "de25_nano" || d.Target.Device != "A5EB013BB23BE4SCS" {
		return errors.New("core package: cpu declaration requires de25_nano target")
	}
	if d.CPU.ABI != AppCoreABI {
		return fmt.Errorf("core package: unsupported cpu.abi %q", d.CPU.ABI)
	}
	if slots := d.CPU.Slots; slots != nil {
		if slots.Perf1 == nil && slots.Perf0 == nil && slots.Eff0 == nil {
			return errors.New("core package: cpu.slots must declare at least one slot")
		}
		for _, item := range []struct {
			name string
			slot *CPUSlotDescriptor
		}{
			{"perf1", slots.Perf1},
			{"perf0", slots.Perf0},
			{"eff0", slots.Eff0},
		} {
			if item.slot == nil {
				continue
			}
			if err := validateCPUSlot(*item.slot, item.name, "cpu.slots."+item.name); err != nil {
				return err
			}
		}
	}

	resolved := ResolveCPUTopology(d)
	seen := make(map[string]string)
	hasScanout := false
	hasHelper := false
	usesCustom := false
	for _, item := range []struct {
		name string
		slot CPUSlotDescriptor
	}{
		{"perf1", resolved.Perf1},
		{"perf0", resolved.Perf0},
		{"eff0", resolved.Eff0},
	} {
		var list []string
		switch item.slot.Mode {
		case CPUSlotModeExclusive:
			list = []string{item.slot.Routine}
		case CPUSlotModePipeline:
			list = item.slot.Routines
		}
		for _, r := range list {
			if prev, dup := seen[r]; dup {
				return fmt.Errorf("core package: routine %s assigned to both %s and %s", r, prev, item.name)
			}
			seen[r] = item.name
			if r == RoutineHDMIScanout {
				hasScanout = true
			}
			if r == RoutineHDMIHelper {
				hasHelper = true
			}
			if IsCustomRoutine(r) {
				usesCustom = true
			}
		}
	}
	if hasHelper && !hasScanout {
		return errors.New("core package: fes.routine.hdmi_helper requires fes.routine.hdmi_scanout on another slot")
	}
	if resolved.Perf1.ScanoutRole == ScanoutRolePresenter && (hasScanout || hasHelper) {
		return errors.New("core package: perf1 scanout_role presenter cannot be combined with fes.routine.hdmi_scanout or fes.routine.hdmi_helper")
	}

	if usesCustom && d.CPU.Binary == nil {
		return errors.New("core package: cpu.binary is required when any slot uses a custom: routine")
	}
	if !usesCustom && d.CPU.Binary != nil {
		return errors.New("core package: cpu.binary is forbidden when no slot uses a custom: routine")
	}
	if d.CPU.Binary != nil {
		if err := validateCPUBinary(*d.CPU.Binary); err != nil {
			return err
		}
		for _, es := range d.CPU.Binary.JITExecSlots {
			slot, ok := resolved.slotByName(es)
			if !ok || !slotHasCustomRoutine(slot) {
				return fmt.Errorf("core package: cpu.binary.jit_exec_slots entry %q must run a custom: routine", es)
			}
		}
	}
	if d.CPU.FPGACoupling != nil {
		if err := validateCPUFPGACoupling(d, *d.CPU.FPGACoupling, resolved); err != nil {
			return err
		}
	}
	return nil
}

func validateCPUBinary(b CPUBinaryDeclaration) error {
	if b.File != AppCoreELFFile {
		return fmt.Errorf("core package: cpu.binary.file must be %q", AppCoreELFFile)
	}
	if b.Size < 1 || b.Size > MaxAppCoreELFBytes {
		return fmt.Errorf("core package: cpu.binary.size must be 1 through %d", MaxAppCoreELFBytes)
	}
	if !hex64RE.MatchString(b.SHA256) {
		return errors.New("core package: invalid cpu.binary.sha256")
	}
	if b.ScratchBytes < 0 || b.ScratchBytes > MaxScratchBytes || b.ScratchBytes%appcore.PageSize != 0 {
		return fmt.Errorf("core package: cpu.binary.scratch_bytes must be 4096-aligned in 0..%d", MaxScratchBytes)
	}
	if b.SharedBytes < 0 || b.SharedBytes > MaxSharedBytes || b.SharedBytes%appcore.PageSize != 0 {
		return fmt.Errorf("core package: cpu.binary.shared_bytes must be 4096-aligned in 0..%d", MaxSharedBytes)
	}
	if b.JITBytes < 0 || b.JITBytes > MaxJITBytes || b.JITBytes%appcore.PageSize != 0 {
		return fmt.Errorf("core package: cpu.binary.jit_bytes must be 4096-aligned in 0..%d", MaxJITBytes)
	}
	if b.ScratchBytes+b.SharedBytes+b.JITBytes > MaxCombinedArenaSize {
		return fmt.Errorf("core package: cpu.binary combined arenas exceed %d bytes", MaxCombinedArenaSize)
	}
	if b.JITBytes > 0 {
		if len(b.JITExecSlots) == 0 {
			return errors.New("core package: cpu.binary.jit_exec_slots is required when jit_bytes > 0")
		}
		seen := make(map[string]struct{}, len(b.JITExecSlots))
		for _, s := range b.JITExecSlots {
			if !validCPUSlotNames[s] {
				return fmt.Errorf("core package: invalid cpu.binary.jit_exec_slots entry %q", s)
			}
			if _, dup := seen[s]; dup {
				return fmt.Errorf("core package: duplicate cpu.binary.jit_exec_slots entry %q", s)
			}
			seen[s] = struct{}{}
		}
	} else if len(b.JITExecSlots) > 0 {
		return errors.New("core package: cpu.binary.jit_exec_slots is forbidden when jit_bytes == 0")
	}
	return nil
}

func validateCPUFPGACoupling(d Descriptor, c CPUFPGACoupling, resolved ResolvedCPUTopology) error {
	if c.MMIOAperture != "" && c.MMIOAperture != MMIOApertureCore64K {
		return fmt.Errorf("core package: invalid cpu.fpga_coupling.mmio_aperture %q", c.MMIOAperture)
	}
	if slice := c.HPSWindowSlice; slice != nil {
		if slice.Offset < MinHPSWindowOffset || slice.Bytes <= 0 ||
			slice.Offset%appcore.PageSize != 0 || slice.Bytes%appcore.PageSize != 0 ||
			slice.Offset+slice.Bytes <= slice.Offset || slice.Offset+slice.Bytes > MaxHPSWindowEnd {
			return errors.New("core package: invalid cpu.fpga_coupling.hps_window_slice bounds or alignment")
		}
		hasIface := false
		for _, iface := range d.Interfaces {
			if iface.ID == HPSWindowInterfaceID && iface.Major == 1 {
				hasIface = true
				break
			}
		}
		if !hasIface {
			return fmt.Errorf("core package: cpu.fpga_coupling.hps_window_slice requires interface %s 1.x", HPSWindowInterfaceID)
		}
	}
	if c.CoherentBytes != 0 {
		if c.CoherentBytes < MinCoherentBytes || c.CoherentBytes > MaxCoherentBytes || !isPowerOfTwo(c.CoherentBytes) {
			return fmt.Errorf("core package: cpu.fpga_coupling.coherent_bytes must be 0 or power-of-two in %d..%d", MinCoherentBytes, MaxCoherentBytes)
		}
		if !d.HasAppCoreBinary() {
			return errors.New("core package: cpu.fpga_coupling.coherent_bytes requires a custom: routine and [cpu.binary]")
		}
		hasIface := false
		for _, iface := range d.Interfaces {
			if iface.ID == CoherentArenaInterfaceID && iface.Major == 1 {
				hasIface = true
				break
			}
		}
		if !hasIface {
			return fmt.Errorf("core package: cpu.fpga_coupling.coherent_bytes requires interface %s 1.x", CoherentArenaInterfaceID)
		}
	}
	if len(c.FPGAIRQs) > MaxFPGAIRQs {
		return fmt.Errorf("core package: cpu.fpga_coupling.fpga_irqs exceeds %d entries", MaxFPGAIRQs)
	}
	seenLines := make(map[int64]struct{}, len(c.FPGAIRQs))
	for i, irq := range c.FPGAIRQs {
		if irq.Line < 0 || irq.Line > 63 {
			return fmt.Errorf("core package: cpu.fpga_coupling.fpga_irqs[%d].line must be 0..63", i)
		}
		if _, dup := seenLines[irq.Line]; dup {
			return fmt.Errorf("core package: duplicate cpu.fpga_coupling.fpga_irqs line %d", irq.Line)
		}
		seenLines[irq.Line] = struct{}{}
		slot, ok := resolved.slotByName(irq.Target)
		if !ok {
			return fmt.Errorf("core package: invalid cpu.fpga_coupling.fpga_irqs[%d].target %q", i, irq.Target)
		}
		if slot.Mode == CPUSlotModeOff {
			return fmt.Errorf("core package: cpu.fpga_coupling.fpga_irqs[%d] targets off slot %q", i, irq.Target)
		}
		if irq.Trigger != "edge" && irq.Trigger != "level" {
			return fmt.Errorf("core package: invalid cpu.fpga_coupling.fpga_irqs[%d].trigger %q", i, irq.Trigger)
		}
		if irq.Mode != "wfi" && irq.Mode != "vector" {
			return fmt.Errorf("core package: invalid cpu.fpga_coupling.fpga_irqs[%d].mode %q", i, irq.Mode)
		}
	}
	return nil
}

// validateAppCoreMember verifies appcore.elf bytes against [cpu.binary] and
// ensures every declared custom: routine and vector IRQ export is present.
func validateAppCoreMember(d Descriptor, elfBytes []byte) error {
	if !d.HasAppCoreBinary() {
		if elfBytes != nil {
			return errors.New("core package: format 6 cannot contain appcore.elf without [cpu.binary]")
		}
		return nil
	}
	bin := d.CPU.Binary
	if elfBytes == nil {
		return errors.New("core package: format 6 with [cpu.binary] requires appcore.elf")
	}
	if int64(len(elfBytes)) != bin.Size {
		return errors.New("core package: appcore.elf size does not match manifest")
	}
	sum := sha256.Sum256(elfBytes)
	if hex.EncodeToString(sum[:]) != bin.SHA256 {
		return errors.New("core package: appcore.elf digest does not match manifest")
	}
	parsed, err := appcore.ValidateELF(elfBytes)
	if err != nil {
		return fmt.Errorf("core package: %w", err)
	}
	resolved := ResolveCPUTopology(d)
	customVectorSlots := make(map[string]bool)
	if d.CPU.FPGACoupling != nil {
		for _, irq := range d.CPU.FPGACoupling.FPGAIRQs {
			if irq.Mode == "vector" {
				customVectorSlots[irq.Target] = true
			}
		}
	}
	for _, item := range []struct {
		name string
		slot CPUSlotDescriptor
	}{
		{"perf1", resolved.Perf1},
		{"perf0", resolved.Perf0},
		{"eff0", resolved.Eff0},
	} {
		switch item.slot.Mode {
		case CPUSlotModeExclusive:
			if expName, ok := CustomRoutineName(item.slot.Routine); ok {
				exp, exists := parsed.Exports[expName]
				if !exists {
					return fmt.Errorf("core package: appcore.elf missing export %q for %s", expName, item.name)
				}
				if exp.Run == 0 {
					return fmt.Errorf("core package: appcore.elf export %q for exclusive %s missing run()", expName, item.name)
				}
				if customVectorSlots[item.name] && exp.OnIRQ == 0 {
					return fmt.Errorf("core package: appcore.elf export %q for vector IRQ on %s missing on_irq()", expName, item.name)
				}
			}
		case CPUSlotModePipeline:
			for _, r := range item.slot.Routines {
				if expName, ok := CustomRoutineName(r); ok {
					exp, exists := parsed.Exports[expName]
					if !exists {
						return fmt.Errorf("core package: appcore.elf missing export %q for %s", expName, item.name)
					}
					if exp.Step == 0 {
						return fmt.Errorf("core package: appcore.elf export %q for pipeline %s missing step()", expName, item.name)
					}
					if customVectorSlots[item.name] && exp.OnIRQ == 0 {
						return fmt.Errorf("core package: appcore.elf export %q for vector IRQ on %s missing on_irq()", expName, item.name)
					}
				}
			}
		}
	}
	return nil
}

func validateCPUSlot(s CPUSlotDescriptor, slotName, field string) error {
	if !validCPUSlotModes[s.Mode] {
		return fmt.Errorf("core package: invalid %s.mode", field)
	}
	if s.ScanoutRole != "" {
		if slotName != "perf1" {
			return fmt.Errorf("core package: %s.scanout_role is allowed only on perf1", field)
		}
		if s.ScanoutRole != ScanoutRolePresenter {
			return fmt.Errorf("core package: invalid %s.scanout_role %q", field, s.ScanoutRole)
		}
		if s.Mode != CPUSlotModeExclusive || !IsCustomRoutine(s.Routine) {
			return fmt.Errorf("core package: %s.scanout_role presenter requires exclusive custom: routine", field)
		}
	}
	switch s.Mode {
	case CPUSlotModeOff:
		if s.Routine != "" || len(s.Routines) != 0 || s.MaxStepUS != 0 {
			return fmt.Errorf("core package: %s mode off cannot specify routine, routines, or max_step_us", field)
		}
	case CPUSlotModeExclusive:
		if !isAllowedRoutine(s.Routine) {
			return fmt.Errorf("core package: invalid %s.routine", field)
		}
		if len(s.Routines) != 0 || s.MaxStepUS != 0 {
			return fmt.Errorf("core package: %s mode exclusive cannot specify routines or max_step_us", field)
		}
	case CPUSlotModePipeline:
		if s.Routine != "" {
			return fmt.Errorf("core package: %s mode pipeline cannot specify routine", field)
		}
		if len(s.Routines) < 1 || len(s.Routines) > MaxPipelineRoutines {
			return fmt.Errorf("core package: %s.routines must contain 1 through %d entries", field, MaxPipelineRoutines)
		}
		seen := make(map[string]struct{}, len(s.Routines))
		for _, r := range s.Routines {
			if !isAllowedRoutine(r) {
				return fmt.Errorf("core package: invalid %s.routines entry %q", field, r)
			}
			if r == RoutineHDMIHelper {
				return fmt.Errorf("core package: %s.routines cannot include %s (exclusive only)", field, RoutineHDMIHelper)
			}
			if _, dup := seen[r]; dup {
				return fmt.Errorf("core package: duplicate %s.routines entry %q", field, r)
			}
			seen[r] = struct{}{}
		}
		if s.MaxStepUS != 0 && (s.MaxStepUS < MinPipelineStepUS || s.MaxStepUS > MaxPipelineStepUS) {
			return fmt.Errorf("core package: %s.max_step_us must be %d through %d", field, MinPipelineStepUS, MaxPipelineStepUS)
		}
	}
	return nil
}

func validateCPUShape(raw any) error {
	table, ok := raw.(map[string]any)
	if !ok {
		return errors.New("core package: cpu must be a TOML table")
	}
	if err := exactKeys(table, cpuKeys, cpuOptKeys, "cpu"); err != nil {
		return err
	}
	if slotsRaw, hasSlots := table["slots"]; hasSlots {
		slotsTable, ok := slotsRaw.(map[string]any)
		if !ok {
			return errors.New("core package: cpu.slots must be a TOML table")
		}
		if err := exactKeys(slotsTable, nil, cpuSlotName, "cpu.slots"); err != nil {
			return err
		}
		if len(slotsTable) == 0 {
			return errors.New("core package: cpu.slots must declare at least one slot")
		}
		for _, name := range cpuSlotName {
			slotRaw, present := slotsTable[name]
			if !present {
				continue
			}
			slotTable, ok := slotRaw.(map[string]any)
			if !ok {
				return fmt.Errorf("core package: cpu.slots.%s must be a TOML table", name)
			}
			field := "cpu.slots." + name
			if err := exactKeys(slotTable, cpuSlotReq, cpuSlotOpt, field); err != nil {
				return err
			}
			mode, ok := slotTable["mode"].(string)
			if !ok {
				return fmt.Errorf("core package: %s.mode must be a string", field)
			}
			if _, hasRole := slotTable["scanout_role"]; hasRole && name != "perf1" {
				return fmt.Errorf("core package: %s.scanout_role is allowed only on perf1", field)
			}
			switch mode {
			case CPUSlotModeOff:
				for _, forbidden := range []string{"routine", "routines", "max_step_us", "scanout_role"} {
					if _, exists := slotTable[forbidden]; exists {
						return fmt.Errorf("core package: %s mode off cannot specify %s", field, forbidden)
					}
				}
			case CPUSlotModeExclusive:
				if _, exists := slotTable["routine"]; !exists {
					return fmt.Errorf("core package: %s mode exclusive requires routine", field)
				}
				for _, forbidden := range []string{"routines", "max_step_us"} {
					if _, exists := slotTable[forbidden]; exists {
						return fmt.Errorf("core package: %s mode exclusive cannot specify %s", field, forbidden)
					}
				}
			case CPUSlotModePipeline:
				if _, exists := slotTable["routines"]; !exists {
					return fmt.Errorf("core package: %s mode pipeline requires routines", field)
				}
				for _, forbidden := range []string{"routine", "scanout_role"} {
					if _, exists := slotTable[forbidden]; exists {
						return fmt.Errorf("core package: %s mode pipeline cannot specify %s", field, forbidden)
					}
				}
				if maxRaw, exists := slotTable["max_step_us"]; exists {
					if _, ok := maxRaw.(int64); !ok {
						return fmt.Errorf("core package: %s.max_step_us must be an integer", field)
					}
				}
			}
		}
	}
	if binRaw, hasBin := table["binary"]; hasBin {
		binTable, ok := binRaw.(map[string]any)
		if !ok {
			return errors.New("core package: cpu.binary must be a TOML table")
		}
		if err := exactKeys(binTable, cpuBinaryReq, cpuBinaryOpt, "cpu.binary"); err != nil {
			return err
		}
	}
	if coupRaw, hasCoup := table["fpga_coupling"]; hasCoup {
		coupTable, ok := coupRaw.(map[string]any)
		if !ok {
			return errors.New("core package: cpu.fpga_coupling must be a TOML table")
		}
		if err := exactKeys(coupTable, nil, cpuCouplingOpt, "cpu.fpga_coupling"); err != nil {
			return err
		}
		if wsRaw, hasWS := coupTable["hps_window_slice"]; hasWS {
			wsTable, ok := wsRaw.(map[string]any)
			if !ok {
				return errors.New("core package: cpu.fpga_coupling.hps_window_slice must be a TOML table")
			}
			if err := exactKeys(wsTable, cpuWindowSliceReq, nil, "cpu.fpga_coupling.hps_window_slice"); err != nil {
				return err
			}
		}
		if irqsRaw, hasIRQs := coupTable["fpga_irqs"]; hasIRQs {
			irqs, ok := irqsRaw.([]any)
			if !ok {
				return errors.New("core package: cpu.fpga_coupling.fpga_irqs must be an array of tables")
			}
			for i, rawItem := range irqs {
				itemTable, ok := rawItem.(map[string]any)
				if !ok {
					return fmt.Errorf("core package: cpu.fpga_coupling.fpga_irqs[%d] must be a TOML table", i)
				}
				if err := exactKeys(itemTable, cpuIRQReq, nil, fmt.Sprintf("cpu.fpga_coupling.fpga_irqs[%d]", i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func cloneCPUSlotValue(s CPUSlotDescriptor) CPUSlotDescriptor {
	if s.Routines != nil {
		s.Routines = append([]string(nil), s.Routines...)
	}
	return s
}

func cloneCPUDeclaration(c *CPUDeclaration) *CPUDeclaration {
	if c == nil {
		return nil
	}
	out := &CPUDeclaration{ABI: c.ABI}
	if c.Slots != nil {
		slots := &CPUSlotsDeclaration{}
		if c.Slots.Perf1 != nil {
			v := cloneCPUSlotValue(*c.Slots.Perf1)
			slots.Perf1 = &v
		}
		if c.Slots.Perf0 != nil {
			v := cloneCPUSlotValue(*c.Slots.Perf0)
			slots.Perf0 = &v
		}
		if c.Slots.Eff0 != nil {
			v := cloneCPUSlotValue(*c.Slots.Eff0)
			slots.Eff0 = &v
		}
		out.Slots = slots
	}
	if c.Binary != nil {
		b := *c.Binary
		if b.JITExecSlots != nil {
			b.JITExecSlots = append([]string(nil), b.JITExecSlots...)
		}
		out.Binary = &b
	}
	if c.FPGACoupling != nil {
		fc := *c.FPGACoupling
		if fc.HPSWindowSlice != nil {
			ws := *fc.HPSWindowSlice
			fc.HPSWindowSlice = &ws
		}
		if fc.FPGAIRQs != nil {
			fc.FPGAIRQs = append([]CPUFPGAIRQ(nil), fc.FPGAIRQs...)
		}
		out.FPGACoupling = &fc
	}
	return out
}

func writeCPUTOML(b *strings.Builder, c *CPUDeclaration) {
	if c == nil {
		return
	}
	b.WriteString("\n[cpu]\n")
	writeTOMLStringKV(b, "abi", c.ABI)
	if c.Slots != nil {
		for _, item := range []struct {
			name string
			slot *CPUSlotDescriptor
		}{
			{"perf1", c.Slots.Perf1},
			{"perf0", c.Slots.Perf0},
			{"eff0", c.Slots.Eff0},
		} {
			if item.slot == nil {
				continue
			}
			b.WriteString("\n[cpu.slots.")
			b.WriteString(item.name)
			b.WriteString("]\n")
			writeTOMLStringKV(b, "mode", item.slot.Mode)
			if item.slot.Mode == CPUSlotModeExclusive {
				writeTOMLStringKV(b, "routine", item.slot.Routine)
				if item.slot.ScanoutRole != "" {
					writeTOMLStringKV(b, "scanout_role", item.slot.ScanoutRole)
				}
			} else if item.slot.Mode == CPUSlotModePipeline {
				writeTOMLStringArrayKV(b, "routines", item.slot.Routines)
				if item.slot.MaxStepUS != 0 {
					writeTOMLIntKV(b, "max_step_us", item.slot.MaxStepUS)
				}
			}
		}
	}
	if bin := c.Binary; bin != nil {
		b.WriteString("\n[cpu.binary]\n")
		writeTOMLStringKV(b, "file", bin.File)
		writeTOMLIntKV(b, "size", bin.Size)
		writeTOMLStringKV(b, "sha256", bin.SHA256)
		writeTOMLIntKV(b, "scratch_bytes", bin.ScratchBytes)
		writeTOMLIntKV(b, "shared_bytes", bin.SharedBytes)
		if bin.JITBytes > 0 {
			writeTOMLIntKV(b, "jit_bytes", bin.JITBytes)
		}
		if len(bin.JITExecSlots) > 0 {
			writeTOMLStringArrayKV(b, "jit_exec_slots", bin.JITExecSlots)
		}
	}
	if fc := c.FPGACoupling; fc != nil {
		b.WriteString("\n[cpu.fpga_coupling]\n")
		if fc.MMIOAperture != "" {
			writeTOMLStringKV(b, "mmio_aperture", fc.MMIOAperture)
		}
		if fc.BurstWindow {
			writeTOMLBoolKV(b, "burst_window", true)
		}
		if fc.CoherentBytes > 0 {
			writeTOMLIntKV(b, "coherent_bytes", fc.CoherentBytes)
		}
		if ws := fc.HPSWindowSlice; ws != nil {
			b.WriteString("\n[cpu.fpga_coupling.hps_window_slice]\n")
			writeTOMLIntKV(b, "offset", ws.Offset)
			writeTOMLIntKV(b, "bytes", ws.Bytes)
		}
		for _, irq := range fc.FPGAIRQs {
			b.WriteString("\n[[cpu.fpga_coupling.fpga_irqs]]\n")
			writeTOMLIntKV(b, "line", irq.Line)
			writeTOMLStringKV(b, "target", irq.Target)
			writeTOMLStringKV(b, "trigger", irq.Trigger)
			writeTOMLStringKV(b, "mode", irq.Mode)
		}
	}
}
