// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"fmt"
	"time"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// DataLayout identifies a registered fes.persistence.words layout on fes.computer.
type DataLayout struct {
	Tag       uint16
	Major     uint16
	Minor     uint16
	WordCount uint16
}

// PcxtMachineLayout is the fes.pcxt.machine 1.0 persistence layout.
var PcxtMachineLayout = DataLayout{
	Tag:       uint16(g.FesComputerPcxtMachineTag),
	Major:     1,
	Minor:     0,
	WordCount: uint16(g.FesComputerPcxtMachineWordCount),
}

// MachineModelLayout is the fes.machine.model 1.0 persistence layout.
var MachineModelLayout = DataLayout{
	Tag:       uint16(g.FesComputerMachineModelTag),
	Major:     1,
	Minor:     0,
	WordCount: uint16(g.FesComputerMachineModelWordCount),
}

// Pc386MachineLayout is the fes.pc386.machine 1.0 persistence layout.
var Pc386MachineLayout = DataLayout{
	Tag:       uint16(g.FesComputerPc386MachineTag),
	Major:     1,
	Minor:     0,
	WordCount: uint16(g.FesComputerPc386MachineWordCount),
}

// ValidPcxtMachine checks a fes.pcxt.machine 1.0 word slice against pcxt_machine.hpp.
func ValidPcxtMachine(w []uint16) bool {
	return len(w) == int(g.FesComputerPcxtMachineWordCount) &&
		uint32(w[g.FesComputerPcxtVideoCardIndex]) <= g.FesComputerPcxtVideoCardMax &&
		uint32(w[g.FesComputerPcxtMonoTintIndex]) <= g.FesComputerPcxtMonoTintMax &&
		w[g.FesComputerPcxtReserved0Index] == 0 &&
		w[g.FesComputerPcxtReserved1Index] == 0
}

// PcxtMachineDefaults returns the default fes.pcxt.machine 1.0 settings words.
func PcxtMachineDefaults() []uint16 {
	return make([]uint16, g.FesComputerPcxtMachineWordCount)
}

// ValidMachineModel checks a fes.machine.model 1.0 word slice against
// machine_model.hpp. The core itself refuses a model or memory size it lacks.
func ValidMachineModel(w []uint16) bool {
	return len(w) == int(g.FesComputerMachineModelWordCount) &&
		uint32(w[g.FesComputerMachineModelModelIndex]) <= g.FesComputerMachineModelModelMax &&
		uint32(w[g.FesComputerMachineModelMemoryIndex]) <= g.FesComputerMachineModelMemoryMax &&
		w[g.FesComputerMachineModelReserved0Index] == 0 &&
		w[g.FesComputerMachineModelReserved1Index] == 0
}

// MachineModelDefaults returns a family's first model with its first memory size.
func MachineModelDefaults() []uint16 {
	return make([]uint16, g.FesComputerMachineModelWordCount)
}

// ValidPc386Machine checks a fes.pc386.machine 1.0 word slice against pc386_machine.hpp.
func ValidPc386Machine(w []uint16) bool {
	if len(w) != int(g.FesComputerPc386MachineWordCount) {
		return false
	}
	preset := uint32(w[g.FesComputerPc386PresetIndex])
	frequency := uint32(w[g.FesComputerPc386FrequencyIndex])
	irq := uint32(w[g.FesComputerPc386SbIrqIndex])
	if preset >= g.FesComputerPc386PresetCount ||
		uint32(w[g.FesComputerPc386CodeProfileIndex]) > g.FesComputerPc386CodeProfileQueue16 ||
		uint32(w[g.FesComputerPc386TurboIndex]) > g.FesComputerPc386TurboMax ||
		uint32(w[g.FesComputerPc386GameportIndex]) > g.FesComputerPc386GameportMax ||
		uint32(w[g.FesComputerPc386SbDmaIndex]) != g.FesComputerPc386SbDma {
		return false
	}
	if frequency != 0 && (preset == g.FesComputerPc386PresetMaxPerformance ||
		frequency < g.FesComputerPc386FrequencyMin || frequency > g.FesComputerPc386FrequencyMax) {
		return false
	}
	base := uint32(w[g.FesComputerPc386SbBaseIndex])
	return (base == g.FesComputerPc386SbBase220 || base == g.FesComputerPc386SbBase240) &&
		irq < 16 && ((g.FesComputerPc386SbIrqMask>>irq)&1) != 0
}

// Pc386MachineDefaults returns the default fes.pc386.machine 1.0 settings + CMOS words.
func Pc386MachineDefaults() []uint16 {
	words := make([]uint16, g.FesComputerPc386MachineWordCount)
	words[g.FesComputerPc386SbBaseIndex] = uint16(g.FesComputerPc386SbBase220)
	words[g.FesComputerPc386SbIrqIndex] = uint16(g.FesComputerPc386SbIrqDefault)
	words[g.FesComputerPc386SbDmaIndex] = uint16(g.FesComputerPc386SbDma)
	return words
}

// Pc386RecordClock extracts the saved CMOS wall-clock time from a fes.pc386.machine
// word slice, matching Pc386RecordClock in pc386_machine.hpp.
func Pc386RecordClock(w []uint16) (time.Time, bool) {
	if len(w) != int(g.FesComputerPc386MachineWordCount) {
		return time.Time{}, false
	}
	cmos := func(n int) uint {
		word := w[int(g.FesComputerPc386CmosStartIndex)+n/2]
		if n&1 != 0 {
			return uint(word >> 8)
		}
		return uint(word & 0xff)
	}
	binaryMode := (cmos(0x0b) & 0x04) != 0
	hour24 := (cmos(0x0b) & 0x02) != 0
	valid := true
	field := func(value uint) uint {
		if binaryMode {
			return value
		}
		if (value&0x0f) > 9 || (value>>4) > 9 {
			valid = false
		}
		return (value>>4)*10 + (value & 0x0f)
	}
	second := field(cmos(0x00))
	minute := field(cmos(0x02))
	hourByte := cmos(0x04)
	hourArg := hourByte
	if !hour24 {
		hourArg &= 0x7f
	}
	hour := field(hourArg)
	day := field(cmos(0x07))
	month := field(cmos(0x08))
	year := field(cmos(0x09))
	centuryByte := cmos(0x32)
	if (centuryByte&0x0f) > 9 || (centuryByte>>4) > 9 {
		valid = false
	}
	century := (centuryByte>>4)*10 + (centuryByte & 0x0f)
	if !hour24 {
		if hour < 1 || hour > 12 {
			valid = false
		}
		pm := uint(0)
		if hourByte&0x80 != 0 {
			pm = 12
		}
		hour = hour%12 + pm
	}
	fullYear := century*100 + year
	days := [12]uint{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	leap := fullYear%4 == 0 && (fullYear%100 != 0 || fullYear%400 == 0)
	if !valid || second > 59 || minute > 59 || hour > 23 || year > 99 || month < 1 || month > 12 {
		return time.Time{}, false
	}
	maxDay := days[month-1]
	if month == 2 && leap {
		maxDay++
	}
	if day < 1 || day > maxDay ||
		fullYear < uint(g.FesComputerWallClockMinYear) ||
		fullYear > uint(g.FesComputerWallClockMaxYear) {
		return time.Time{}, false
	}
	return time.Date(int(fullYear), time.Month(month), int(day), int(hour), int(minute), int(second), 0, time.UTC), true
}

func validMachineWords(layout DataLayout, words []uint16) bool {
	if len(words) != int(layout.WordCount) {
		return false
	}
	switch layout.Tag {
	case uint16(g.FesComputerPcxtMachineTag):
		return ValidPcxtMachine(words)
	case uint16(g.FesComputerMachineModelTag):
		return ValidMachineModel(words)
	case uint16(g.FesComputerPc386MachineTag):
		return ValidPc386Machine(words)
	default:
		return true
	}
}

func (o *operation) verifyDataLayout(layout DataLayout) error {
	expected := [...]uint16{layout.WordCount, layout.Tag, layout.Major, layout.Minor}
	for i, want := range expected {
		got, err := o.exchange(g.FesComputerOpcodeDataInfo, uint32(i), 0)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("%w: persistence info word %d got %#x want %#x", ErrIdentity, i, got, want)
		}
	}
	return nil
}

// RestoreData restores a validated persistence word slice while execution is held.
func (c *Computer) RestoreData(ctx context.Context, layout DataLayout, words []uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityPersistenceWords == 0 ||
		!c.resetHeld || layout.WordCount == 0 || uint32(layout.WordCount) > g.FesComputerDataMaximumWords ||
		!validMachineWords(layout, words) {
		return ErrArgument
	}
	o, err := c.begin(ctx, "restore-data")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	if err := o.verifyDataLayout(layout); err != nil {
		return err
	}
	if err := o.mutate(g.FesComputerOpcodeDataControl, g.FesComputerControlIndex, uint16(g.FesComputerDataBegin)); err != nil {
		return err
	}
	for idx, word := range words {
		if err := o.mutate(g.FesComputerOpcodeDataWrite, uint32(idx), word); err != nil {
			return err
		}
	}
	return o.mutate(g.FesComputerOpcodeDataControl, g.FesComputerControlIndex, uint16(g.FesComputerDataCommit))
}

// CaptureData freezes and reads back the active core's persistence words.
func (c *Computer) CaptureData(ctx context.Context, layout DataLayout) (words []uint16, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityPersistenceWords == 0 ||
		c.resetHeld || layout.WordCount == 0 || uint32(layout.WordCount) > g.FesComputerDataMaximumWords {
		return nil, ErrArgument
	}
	o, err := c.begin(ctx, "capture-data")
	if err != nil {
		return nil, err
	}
	defer func() { o.finish(err) }()
	if err := o.verifyDataLayout(layout); err != nil {
		return nil, err
	}
	if err := o.mutate(g.FesComputerOpcodeDataControl, g.FesComputerControlIndex, uint16(g.FesComputerDataFreeze)); err != nil {
		return nil, err
	}
	out := make([]uint16, layout.WordCount)
	for i := uint32(0); i < uint32(layout.WordCount); i++ {
		w, err := o.exchange(g.FesComputerOpcodeDataRead, i, 0)
		if err != nil {
			return nil, err
		}
		out[i] = w
	}
	if !validMachineWords(layout, out) {
		return nil, ErrProtocol
	}
	return out, nil
}

// ResumeData unfreezes persistence state after CaptureData.
func (c *Computer) ResumeData(ctx context.Context) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityPersistenceWords == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "resume-data")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesComputerOpcodeDataControl, g.FesComputerControlIndex, uint16(g.FesComputerDataResume))
}
