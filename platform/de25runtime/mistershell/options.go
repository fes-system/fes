// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Keep hardware bindings private. A caller may supply a choice from the core's
// own CONF_STR, never a status address or a raw 128-bit word.
type statusOption struct {
	option    coreoptions.Option
	low, high int
	gate      menuGate
	retunes   bool
}

type menuGate struct {
	set, clear uint16
}

// Both hidden and disabled entries are unavailable for editing. The shell's
// UIO 0x2e only reports 16 mask bits. Never guess at an unsupported condition.
func splitGate(entry string) (string, menuGate) {
	var gate menuGate
	for len(entry) >= 2 && strings.IndexByte("HhDd", entry[0]) >= 0 {
		bit := statusBit(entry[1])
		if bit < 0 || bit >= 16 {
			return "", menuGate{}
		}
		if entry[0] == 'h' || entry[0] == 'd' {
			gate.set |= 1 << bit
		} else {
			gate.clear |= 1 << bit
		}
		entry = entry[2:]
	}
	return entry, gate
}

// Decimal brackets use [high:low]. Legacy base-32 pairs run low to high,
// with lowercase 'o' addressing the upper half of the original 64-bit status.
func statusRange(code string) (low, high int, ok bool) {
	if len(code) < 2 {
		return 0, 0, false
	}
	addr := code[1:]
	if addr[0] == '[' && addr[len(addr)-1] == ']' && code[0] < 'a' {
		hi, lo, pair := strings.Cut(addr[1:len(addr)-1], ":")
		if !pair {
			lo = hi
		}
		h, errH := strconv.ParseUint(hi, 10, 7)
		l, errL := strconv.ParseUint(lo, 10, 7)
		return int(l), int(h), errH == nil && errL == nil && h >= l
	}
	if len(addr) > 2 {
		return 0, 0, false
	}
	low, high = statusBit(addr[0]), statusBit(addr[len(addr)-1])
	if low < 0 || high < low {
		return 0, 0, false
	}
	if code[0] >= 'a' {
		low, high = low+32, high+32
	}
	return low, high, true
}

// Keep in step with libmister-runtime's UnsupportedOption and RetunesMemory.
// The shell cannot provide these services and FES owns save and BIOS policy.
func unsupportedOption(core, label string) bool {
	switch strings.ToLower(label) {
	case "autosave", "save to sdcard", "automount memory card 1", "savestates to sdcard",
		"savestate slot", "autoincrement slot", "snac", "snac memcard",
		"pause when osd is open", "pause when osd open", "cheats enabled", "aspect ratio":
		return true
	case "system type", "bios":
		return strings.EqualFold(core, "NEOGEO")
	}
	return false
}

// These settings restart the SDRAM PLL, invalidating a loaded cartridge.
func retunesMemory(core, label string) bool {
	return strings.EqualFold(core, "NES") && strings.EqualFold(label, "System Type") ||
		strings.EqualFold(core, "SNES") && strings.EqualFold(label, "Video Region") ||
		strings.EqualFold(core, "NEOGEO") && strings.EqualFold(label, "Video Mode") ||
		strings.EqualFold(core, "MegaDrive") && (strings.EqualFold(label, "Region") ||
			strings.EqualFold(label, "Auto Region") || strings.EqualFold(label, "Priority"))
}

func parseOptions(config string) []statusOption {
	// Ignore a trailing partial field if the core filled the response buffer.
	fields := strings.Split(config, ";")
	if len(fields) < 4 {
		return nil
	}
	var pages [10]struct {
		title string
		gate  menuGate
	}
	var candidates []statusOption
	var claims [128]int
	for _, raw := range fields[2 : len(fields)-1] {
		entry, gate := splitGate(raw)
		group := "General"
		if len(entry) >= 3 && entry[0] == 'P' && entry[1] >= '1' && entry[1] <= '9' {
			page := &pages[entry[1]-'0']
			if entry[2] == ',' {
				page.title, page.gate = strings.Trim(entry[3:], " "), gate
				continue
			}
			if page.title == "" {
				continue
			}
			group = page.title
			gate.set |= page.gate.set
			gate.clear |= page.gate.clear
			entry = entry[2:]
		}
		code, labels, ok := strings.Cut(entry, ",")
		if !ok || code == "" || strings.IndexByte("OoRrTt", code[0]) < 0 {
			continue
		}
		lo, hi, ok := statusRange(code)
		if !ok {
			continue
		}
		// Never drive reset, a momentary action, or aliased fields. Count
		// claims even for hidden entries, independently of the current mask.
		for bit := lo; bit <= hi; bit++ {
			claims[bit]++
		}
		if lo == 0 || (code[0] != 'O' && code[0] != 'o') || hi-lo >= 8 {
			continue
		}
		parts := strings.Split(labels, ",")
		if end := slices.Index(parts[1:], ""); end >= 0 {
			parts = parts[:end+1]
		}
		if unsupportedOption(fields[0], strings.TrimSpace(parts[0])) || len(parts) < 3 || len(parts)-1 > 1<<(hi-lo+1) || len(parts)-1 > 64 {
			continue
		}
		// Bit numbers alone can be reused by an updated core. Include the
		// label and ordered choices so a changed encoding loses stale picks.
		sum := sha256.Sum256([]byte(labels))
		opt := coreoptions.Option{
			Key:     fmt.Sprintf("status.%d.%d.%x", lo, hi, sum[:8]),
			Label:   strings.Trim(parts[0], " "),
			Group:   group,
			Default: "v0",
		}
		for i, label := range parts[1:] {
			opt.Choices = append(opt.Choices, coreoptions.Choice{
				ID:    "v" + strconv.Itoa(i),
				Label: strings.Trim(label, " "),
				Value: uint16(i),
			})
		}
		schema := coreoptions.Schema{Layout: "fes.mister-shell", Options: []coreoptions.Option{opt}}
		if schema.Validate() != nil {
			continue
		}
		candidates = append(candidates, statusOption{option: opt, low: lo, high: hi, gate: gate, retunes: retunesMemory(fields[0], opt.Label)})
	}
	return slices.DeleteFunc(candidates, func(o statusOption) bool {
		for _, count := range claims[o.low : o.high+1] {
			if count > 1 {
				return true
			}
		}
		return false
	})
}

// Keep the detached schema independent of the driver's writable bindings.
func optionSchema(visible []statusOption) coreoptions.Schema {
	if len(visible) == 0 {
		return coreoptions.Schema{}
	}
	s := coreoptions.Schema{Layout: "fes.mister-shell"}
	for _, binding := range visible {
		opt := binding.option
		opt.Choices = slices.Clone(opt.Choices)
		s.Options = append(s.Options, opt)
	}
	return s
}

func (d *Driver) visibleOptions(ctx context.Context, beforeFile bool) ([]statusOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var visible []statusOption
	var mask uint16
	var readMask bool
	for _, o := range d.options {
		if o.gate != (menuGate{}) {
			// A replacement cartridge must never use its predecessor's DIP mask.
			if !d.running || beforeFile {
				continue
			}
			if !readMask {
				m, err := d.menuMask(ctx, d.opDeadline(ctx, 0))
				if err != nil {
					return nil, err
				}
				mask, readMask = m, true
			}
			if mask&o.gate.set != o.gate.set || mask&o.gate.clear != 0 {
				continue
			}
		}
		visible = append(visible, o)
		if len(visible) == 96 {
			break
		}
	}
	return visible, nil
}

// OptionResolver returns the explicit selections from a detached menu.
type OptionResolver func(coreoptions.Schema) map[string]uint16

// ConfigureOptions resolves and applies a replacement selection against a
// single visibility snapshot. A changing mask cannot invalidate a selection
// between discovery and the write. The resolver must not call the driver.
// Before Start only unconditional fields are eligible and reset stays held.
// A post-load update never pulses reset.
func (d *Driver) ConfigureOptions(ctx context.Context, resolve OptionResolver) error {
	if d == nil || ctx == nil || resolve == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.configureOptions(ctx, resolve, false)
}

// Called with d.mu held after transfer admission or at a launch boundary.
func (d *Driver) configureOptions(ctx context.Context, resolve OptionResolver, beforeFile bool) error {
	visible, err := d.visibleOptions(ctx, beforeFile)
	if err != nil {
		return err
	}
	values := resolve(optionSchema(visible))
	words := d.statusBaseline
	remaining := len(values)
	for _, o := range visible {
		value, ok := values[o.option.Key]
		if !ok {
			continue
		}
		if int(value) >= len(o.option.Choices) {
			return fmt.Errorf("%w: invalid choice for %q", computer.ErrArgument, o.option.Key)
		}
		remaining--
		for bit := o.low; bit <= o.high; bit++ {
			words[bit/16] &^= 1 << (bit % 16)
			words[bit/16] |= (value >> (bit - o.low) & 1) << (bit % 16)
		}
	}
	if remaining != 0 {
		return fmt.Errorf("%w: unknown or unavailable MiSTer option", computer.ErrArgument)
	}
	if d.fileSent {
		// Freeze these bits even if the option has disappeared from the
		// menu. A swap requiring a new clock must start a fresh session.
		for _, o := range d.options {
			if !o.retunes {
				continue
			}
			for bit := o.low; bit <= o.high; bit++ {
				i, mask := bit/16, uint16(1)<<(bit%16)
				if (words[i]^d.statusWords[i])&mask == 0 {
					continue
				}
				if beforeFile {
					return fmt.Errorf("%w: relaunch the core to change %s before loading this cartridge", computer.ErrArgument, o.option.Label)
				}
				words[i] = (words[i] &^ mask) | (d.statusWords[i] & mask)
			}
		}
	}
	if words == d.statusWords {
		return nil
	}
	if err := d.status(ctx, words, !d.running, d.opDeadline(ctx, 0)); err != nil {
		return err
	}
	d.statusWords = words
	return nil
}

func (d *Driver) optionValue(o statusOption) uint {
	var val uint
	for bit := o.low; bit <= o.high; bit++ {
		if (d.statusWords[bit/16]>>(bit%16))&1 != 0 {
			val |= 1 << uint(bit-o.low)
		}
	}
	return val
}

func (d *Driver) coreOptionsLocked(visible []statusOption) []protocol.CoreOption {
	out := make([]protocol.CoreOption, 0, len(visible))
	for _, o := range visible {
		values := make([]string, len(o.option.Choices))
		for i, c := range o.option.Choices {
			values[i] = c.Label
		}
		out = append(out, protocol.CoreOption{
			ID:     uint(o.low),
			Page:   o.option.Group,
			Label:  o.option.Label,
			Values: values,
			Value:  d.optionValue(o),
		})
	}
	return out
}

// CoreOptions returns the currently visible MiSTer shell options and their
// active values without modifying the core's status word.
func (d *Driver) CoreOptions(ctx context.Context) ([]protocol.CoreOption, error) {
	if d == nil || ctx == nil {
		return nil, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	visible, err := d.visibleOptions(ctx, !d.fileSent)
	if err != nil {
		return nil, err
	}
	return d.coreOptionsLocked(visible), nil
}

// SetCoreOption updates one visible MiSTer shell option by ID (its low status
// bit) while preserving all other bits, and returns the refreshed option list.
func (d *Driver) SetCoreOption(ctx context.Context, id, value uint) ([]protocol.CoreOption, error) {
	if d == nil || ctx == nil || id < 1 || id > 127 {
		return nil, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	visible, err := d.visibleOptions(ctx, !d.fileSent)
	if err != nil {
		return nil, err
	}
	var target *statusOption
	for i := range visible {
		if uint(visible[i].low) == id {
			target = &visible[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%w: unknown or unavailable MiSTer option %d", computer.ErrArgument, id)
	}
	if value >= uint(len(target.option.Choices)) {
		return nil, fmt.Errorf("%w: invalid choice %d for %q", computer.ErrArgument, value, target.option.Label)
	}
	if d.fileSent && target.retunes && value != d.optionValue(*target) {
		return nil, fmt.Errorf("%w: relaunch the core to change %s", computer.ErrArgument, target.option.Label)
	}
	words := d.statusWords
	for bit := target.low; bit <= target.high; bit++ {
		i, mask := bit/16, uint16(1)<<uint(bit%16)
		if (value>>uint(bit-target.low))&1 != 0 {
			words[i] |= mask
		} else {
			words[i] &^= mask
		}
	}
	if words != d.statusWords {
		if err := d.status(ctx, words, !d.running, d.opDeadline(ctx, 0)); err != nil {
			return nil, err
		}
		d.statusWords = words
	}
	return d.coreOptionsLocked(visible), nil
}
