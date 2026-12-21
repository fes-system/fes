// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/sources/software/coreoptions"
)

// Keep hardware bindings private. A caller may supply a choice from the core's
// own CONF_STR, never a status address or a raw 128-bit word.
type statusOption struct {
	option    coreoptions.Option
	low, high int
	gate      menuGate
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
		if lo == 0 || (code[0] != 'O' && code[0] != 'o') || hi-lo >= 16 {
			continue
		}
		parts := strings.Split(labels, ",")
		if len(parts) < 3 || len(parts)-1 > 1<<(hi-lo+1) || len(parts)-1 > 64 {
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
		candidates = append(candidates, statusOption{option: opt, low: lo, high: hi, gate: gate})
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

func (d *Driver) visibleOptions(ctx context.Context) ([]statusOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var visible []statusOption
	var mask uint16
	var readMask bool
	for _, o := range d.options {
		if o.gate != (menuGate{}) {
			if !d.running {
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

// ConfigureOptions resolves and applies a replacement selection against a
// single visibility snapshot. A changing mask cannot invalidate a selection
// between discovery and the write. The resolver must not call the driver.
// Before Start only unconditional fields are eligible and reset stays held.
// A post-load update never pulses reset.
func (d *Driver) ConfigureOptions(ctx context.Context, resolve func(coreoptions.Schema) map[string]uint16) error {
	if d == nil || ctx == nil || resolve == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	visible, err := d.visibleOptions(ctx)
	if err != nil {
		return err
	}
	values := resolve(optionSchema(visible))
	var words [8]uint16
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
			words[bit/16] |= (value >> (bit - o.low) & 1) << (bit % 16)
		}
	}
	if remaining != 0 {
		return fmt.Errorf("%w: unknown or unavailable MiSTer option", computer.ErrArgument)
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
