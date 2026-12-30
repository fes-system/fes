package corepackage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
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

	// Pipeline bounds shared across Go, C++, and Python validators.
	MaxPipelineRoutines   = 8
	MinPipelineStepUS     = 10
	MaxPipelineStepUS     = 2000
	DefaultPipelineStepUS = 100
)

var (
	cpuKeys     = []string{"abi"}
	cpuOptKeys  = []string{"slots"}
	cpuSlotName = []string{"perf1", "perf0", "eff0"}
	cpuSlotReq  = []string{"mode"}
	cpuSlotOpt  = []string{"routine", "routines", "max_step_us"}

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
)

// CPUDeclaration declares a format-6 DE25 core's App Core slot allocation (ADR 0020).
type CPUDeclaration struct {
	ABI   string               `toml:"abi" json:"abi"`
	Slots *CPUSlotsDeclaration `toml:"slots,omitempty" json:"slots,omitempty"`
}

// CPUSlotsDeclaration optionally overrides any subset of the 3 DE25 App Core slots.
type CPUSlotsDeclaration struct {
	Perf1 *CPUSlotDescriptor `toml:"perf1,omitempty" json:"perf1,omitempty"`
	Perf0 *CPUSlotDescriptor `toml:"perf0,omitempty" json:"perf0,omitempty"`
	Eff0  *CPUSlotDescriptor `toml:"eff0,omitempty" json:"eff0,omitempty"`
}

// CPUSlotDescriptor describes one App Core slot's execution mode and routines.
type CPUSlotDescriptor struct {
	Mode      string   `toml:"mode" json:"mode"`
	Routine   string   `toml:"routine,omitempty" json:"routine,omitempty"`
	Routines  []string `toml:"routines,omitempty" json:"routines,omitempty"`
	MaxStepUS int64    `toml:"max_step_us,omitempty" json:"max_step_us,omitempty"`
}

// ResolvedCPUTopology holds the effective Phase-1 assignment for all 3 App Core slots.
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
			if err := validateCPUSlot(*item.slot, "cpu.slots."+item.name); err != nil {
				return err
			}
		}
	}

	resolved := ResolveCPUTopology(d)
	seen := make(map[string]string)
	hasScanout := false
	hasHelper := false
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
		}
	}
	if hasHelper && !hasScanout {
		return errors.New("core package: fes.routine.hdmi_helper requires fes.routine.hdmi_scanout on another slot")
	}
	return nil
}

func validateCPUSlot(s CPUSlotDescriptor, field string) error {
	if !validCPUSlotModes[s.Mode] {
		return fmt.Errorf("core package: invalid %s.mode", field)
	}
	switch s.Mode {
	case CPUSlotModeOff:
		if s.Routine != "" || len(s.Routines) != 0 || s.MaxStepUS != 0 {
			return fmt.Errorf("core package: %s mode off cannot specify routine, routines, or max_step_us", field)
		}
	case CPUSlotModeExclusive:
		if !validBuiltinRoutines[s.Routine] {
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
			if !validBuiltinRoutines[r] {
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
	slotsRaw, hasSlots := table["slots"]
	if !hasSlots {
		return nil
	}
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
		switch mode {
		case CPUSlotModeOff:
			for _, forbidden := range cpuSlotOpt {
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
			if _, exists := slotTable["routine"]; exists {
				return fmt.Errorf("core package: %s mode pipeline cannot specify routine", field)
			}
			if maxRaw, exists := slotTable["max_step_us"]; exists {
				if _, ok := maxRaw.(int64); !ok {
					return fmt.Errorf("core package: %s.max_step_us must be an integer", field)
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
	return out
}

func writeCPUTOML(b *strings.Builder, c *CPUDeclaration) {
	if c == nil {
		return
	}
	b.WriteString("\n[cpu]\n")
	writeTOMLStringKV(b, "abi", c.ABI)
	if c.Slots == nil {
		return
	}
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
		} else if item.slot.Mode == CPUSlotModePipeline {
			writeTOMLStringArrayKV(b, "routines", item.slot.Routines)
			if item.slot.MaxStepUS != 0 {
				writeTOMLIntKV(b, "max_step_us", item.slot.MaxStepUS)
			}
		}
	}
}
