// SPDX-License-Identifier: GPL-3.0-or-later

// Package mistershell implements the DE25-Nano MiSTer shell (fes.mister-shell 1.x)
// GP SPI and display-plane transport protocol.
package mistershell

import (
	"slices"
	"strings"
)

// FES gamepad button bit positions mapped by fes.gamepad 1.0 onto the shell's
// User I/O joystick command (0x02).
const (
	PadUp     uint16 = 1 << 0
	PadDown   uint16 = 1 << 1
	PadLeft   uint16 = 1 << 2
	PadRight  uint16 = 1 << 3
	PadA      uint16 = 1 << 4
	PadB      uint16 = 1 << 5
	PadSelect uint16 = 1 << 6
	PadStart  uint16 = 1 << 7
	PadX      uint16 = 1 << 8
	PadY      uint16 = 1 << 9
	PadL      uint16 = 1 << 10
	PadR      uint16 = 1 << 11
	// A pad with sticks (fes.gamepad.analog) has four more buttons.
	PadL2 uint16 = 1 << 12
	PadR2 uint16 = 1 << 13
	PadL3 uint16 = 1 << 14
	PadR3 uint16 = 1 << 15
)

// The right stick as four controls: pushed past half way. They are derived from
// the stick, so they sit above the sixteen button bits.
const (
	padRightStickUp uint32 = 1 << (16 + iota)
	padRightStickRight
	padRightStickDown
	padRightStickLeft
)

// FileEntry identifies a core file slot and primary extension parsed from a
// MiSTer configuration string.
type FileEntry struct {
	Slot      uint8
	Extension string
}

// JoystickEntry binds one FES gamepad bit to one upstream MiSTer 32-bit
// joystick word bit.
type JoystickEntry struct {
	PadBit  uint32
	CoreBit uint32
}

var padButtonNames = []struct {
	name string
	bit  uint32
}{
	{name: "a", bit: uint32(PadA)},
	{name: "b", bit: uint32(PadB)},
	{name: "x", bit: uint32(PadX)},
	{name: "y", bit: uint32(PadY)},
	{name: "l", bit: uint32(PadL)},
	{name: "r", bit: uint32(PadR)},
	{name: "select", bit: uint32(PadSelect)},
	{name: "start", bit: uint32(PadStart)},
	{name: "l2", bit: uint32(PadL2)},
	{name: "r2", bit: uint32(PadR2)},
	{name: "l3", bit: uint32(PadL3)},
	{name: "r3", bit: uint32(PadR3)},
	{name: "rs up", bit: padRightStickUp},
	{name: "rs right", bit: padRightStickRight},
	{name: "rs down", bit: padRightStickDown},
	{name: "rs left", bit: padRightStickLeft},
}

// ConfigString decodes the User I/O 0x14 configuration string response. The first
// word echoes the command opcode; each subsequent word holds one ASCII byte up
// to the first NUL terminator.
func ConfigString(words []uint16) string {
	if len(words) <= 1 {
		return ""
	}
	buf := make([]byte, 0, len(words)-1)
	for _, w := range words[1:] {
		b := byte(w & 0xff)
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}

// CoreName returns the first semicolon-delimited field of a MiSTer
// configuration string.
func CoreName(config string) string {
	if idx := strings.IndexByte(config, ';'); idx >= 0 {
		return config[:idx]
	}
	return config
}

func statusBit(name byte) int {
	switch {
	case name >= '0' && name <= '9':
		return int(name - '0')
	case name >= 'A' && name <= 'V':
		return int(name-'A') + 10
	default:
		return -1
	}
}

// FirstFileEntry resolves the slot and primary extension of the core's first
// visible F... menu entry under hideMask (from UIO 0x2E).
func FirstFileEntry(config string, hideMask uint32) (FileEntry, bool) {
	return firstFileEntry(config, hideMask, "")
}

// The low six FileIO index bits name a slot. The next two select one of
// the core's three-byte file types (e.g. NES, FDS, NSF). As in Main_MiSTer,
// an absent or unknown extension selects the primary type.
func firstFileEntry(config string, hideMask uint32, extension string) (FileEntry, bool) {
	fields := strings.Split(config, ";")
	var positions [10]uint
	for i := 2; i < len(fields); i++ {
		entry := fields[i]
		if entry == "DIP" || strings.HasPrefix(entry, "DEFMRA,") {
			continue
		}
		hidden := false
		for len(entry) > 2 && (entry[0] == 'H' || entry[0] == 'h' || entry[0] == 'D' || entry[0] == 'd') {
			bit := statusBit(entry[1])
			set := bit >= 0 && ((hideMask>>uint(bit))&1) != 0
			if entry[0] == 'H' && set {
				hidden = true
			}
			if entry[0] == 'h' && !set {
				hidden = true
			}
			entry = entry[2:]
		}
		var page uint
		if len(entry) > 2 && entry[0] == 'P' && entry[1] >= '1' && entry[1] <= '9' && entry[2] != ',' {
			page = uint(entry[1] - '0')
			entry = entry[2:]
		}
		if hidden || len(entry) == 0 || entry[0] < 'A' || entry[0] == 'f' {
			continue
		}
		if entry[0] == 'F' {
			at := 1
			if at < len(entry) && entry[at] == 'S' {
				at++
			}
			if at < len(entry) && entry[at] == 'C' {
				at++
			}
			digit := at < len(entry) && entry[at] >= '0' && entry[at] <= '9'
			comma := strings.IndexByte(entry, ',')
			if comma < 0 {
				return FileEntry{}, false
			}
			slot := uint(positions[page] + 1)
			if digit {
				slot = uint(entry[at] - '0')
			}
			if slot >= 64 {
				return FileEntry{}, false
			}
			list, _, _ := strings.Cut(entry[comma+1:], ",")
			var primary FileEntry
			for i := 0; i < 4 && len(list) > 0; i++ {
				n := min(3, len(list))
				ext := strings.TrimRight(list[:n], " ")
				list = list[n:]
				if ext == "" || strings.ContainsAny(ext, "*?") {
					break
				}
				if i == 0 {
					primary = FileEntry{Slot: uint8(slot), Extension: ext}
				}
				if strings.EqualFold(ext, extension[:min(3, len(extension))]) {
					return FileEntry{Slot: uint8(slot) | uint8(i<<6), Extension: ext}, true
				}
			}
			return primary, primary.Extension != ""
		}
		positions[page]++
	}
	return FileEntry{}, false
}

func splitButtons(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if pipe := strings.IndexByte(p, '|'); pipe >= 0 {
			p = p[:pipe]
		}
		out = append(out, strings.ToLower(strings.TrimSpace(p)))
	}
	return out
}

func controlNames(entry string) []string {
	if entry == "" {
		return nil
	}
	parts := strings.Split(entry, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "lt" || p == "rt" {
			p = p[:1]
		}
		out = append(out, p)
	}
	return out
}

// JoystickMap maps FES gamepad bits onto upstream MiSTer joystick 0 bits using
// the configuration string's jn,/J1,/J, definitions.
func JoystickMap(config string) []JoystickEntry {
	return JoystickMapWithMRA(config, "", "")
}

// JoystickMapWithMRA maps FES gamepad bits onto upstream MiSTer joystick 0 bits,
// letting MRA buttonNames and buttonDefaults override CONF_STR definitions just
// like De25MisterShellCoreDriver::LoadArcade in libmister-runtime.
func JoystickMapWithMRA(config, buttonNames, buttonDefaults string) []JoystickEntry {
	entries, _ := joystickBindings(config, buttonNames, buttonDefaults)
	return entries
}

// Build the guide and the hardware table together. MRA labels are game
// actions, while defaults select the FES controls which actually send them.
func joystickBindings(config, buttonNames, buttonDefaults string) ([]JoystickEntry, map[string]string) {
	entries := []JoystickEntry{
		{PadBit: uint32(PadRight), CoreBit: 1 << 0},
		{PadBit: uint32(PadLeft), CoreBit: 1 << 1},
		{PadBit: uint32(PadDown), CoreBit: 1 << 2},
		{PadBit: uint32(PadUp), CoreBit: 1 << 3},
	}
	fields := strings.Split(config, ";")
	findField := func(prefix string) string {
		for _, item := range fields {
			if strings.HasPrefix(item, prefix) {
				return item[len(prefix):]
			}
		}
		return ""
	}
	rawNames := buttonNames
	if rawNames == "" {
		rawNames = findField("J1,")
	}
	if rawNames == "" {
		rawNames = findField("J,")
	}
	rawDefaults := buttonDefaults
	if rawDefaults == "" {
		rawDefaults = findField("jn,")
	}
	names := splitButtons(rawNames)
	defaults := splitButtons(rawDefaults)
	count := len(names)
	if count == 0 {
		count = len(defaults)
	}
	if count > 28 {
		count = 28
	}
	actions := make(map[string]string)
	given := 0
	for button := 0; button < count; button++ {
		if len(names) > 0 && names[button] == "-" {
			continue
		}
		var name string
		if len(defaults) == 0 {
			name = names[button]
		} else if given < len(defaults) {
			name = defaults[given]
		}
		label := name
		if button < len(names) {
			label = names[button]
		}
		given++
		for _, control := range controlNames(name) {
			// Main_MiSTer maps C/D aliases onto X/Y.
			switch control {
			case "c":
				control = "x"
			case "d":
				control = "y"
			}
			for _, pb := range padButtonNames {
				used := slices.ContainsFunc(entries, func(e JoystickEntry) bool { return e.PadBit == pb.bit })
				if control == pb.name && !used {
					actions[pb.name] = strings.ToUpper(label)
					entries = append(entries, JoystickEntry{PadBit: pb.bit, CoreBit: 1 << (4 + button)})
				}
			}
		}
	}
	return entries, actions
}
