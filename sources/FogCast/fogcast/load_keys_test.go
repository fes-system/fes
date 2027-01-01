package fogcast

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/protocol"
)

// keyNames spells a load command the way a player reads the keys.
func keyNames(t *testing.T, keys []LoadKey) string {
	t.Helper()
	names := map[uint8]string{usageEnter: "ENTER", usageRunStop: "STOP", 0x1e: "1", 0x1f: "2", 0x25: "8", 0x30: "*", 0x34: ":", 0x36: ","}
	var out []string
	for _, key := range keys {
		name := names[key.Usage]
		if name == "" {
			name = string(rune('A' + key.Usage - 4))
		}
		if _, ok := hidkeys.Code(key.Usage); !ok {
			t.Fatalf("usage %#x has no key", key.Usage)
		}
		out = append(out, strings.Repeat("ctrl+", int(key.Modifiers&holdControl))+strings.Repeat("shift+", int(key.Modifiers&holdShift)/holdShift)+name)
	}
	return strings.Join(out, " ")
}

func TestLoadKeysTypeEachComputersLoadCommand(t *testing.T) {
	tape := func(name string) []catalog.SlotMedia {
		return []catalog.SlotMedia{{Unit: 0, Role: protocol.CassetteRole, MediaID: "m", Name: name}}
	}
	spectrum := []protocol.RuntimeContract{protocol.SpectrumTapeInterface(), protocol.SpectrumDiskInterface()}
	zx81 := []protocol.RuntimeContract{protocol.Zx81TapeInterface()}
	c64 := []protocol.RuntimeContract{protocol.C64DiskInterface(), protocol.C64TapeInterface()}
	for _, tc := range []struct {
		name       string
		interfaces []protocol.RuntimeContract
		media      []catalog.SlotMedia
		model      uint16
		want       string
	}{
		{"zx81", zx81, tape("maze.p"), 0, "J shift+P shift+P ENTER"},
		{"zx80", zx81, tape("maze.o"), 0, "W ENTER R ENTER"},
		{"zx81 unnamed", zx81, tape(""), 0, ""},
		{"spectrum 48K", spectrum, tape("maze.tzx"), 0, "J ctrl+P ctrl+P ENTER"},
		{"spectrum 128K", spectrum, tape("maze.tap"), spectrum128Model, "ENTER"},
		{"spectrum +3", spectrum, tape("maze.tap"), spectrumPlus3Model, "ENTER"},
		{"spectrum snapshot", spectrum, tape("maze.z80"), 0, ""},
		{"spectrum disk", spectrum, append(tape("maze.tap"), catalog.SlotMedia{Unit: protocol.SpectrumDiskUnit, Role: protocol.DiskRole, Name: "maze.dsk"}), spectrumPlus3Model, ""},
		{"c64 disk", c64, []catalog.SlotMedia{{Unit: protocol.C64DiskUnit, Role: protocol.DiskRole, Name: "maze.d64"}}, 0, "L O A D shift+2 * shift+2 , 8 , 1 : shift+STOP"},
		{"c64 tape", c64, []catalog.SlotMedia{{Unit: protocol.C64TapeUnit, Role: protocol.CassetteRole, Name: "maze.tap"}}, 0, "L O A D : shift+STOP"},
		{"c64 alone", c64, nil, 0, ""},
		{"another computer", nil, tape("maze.st"), 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := loadKeysFor(catalog.CoreEntry{Media: tc.media}, computerDescriptor(tc.interfaces), tc.model)
			if keys := keyNames(t, got.Keys); keys != tc.want || (got.Boot > 0) != (tc.want != "") {
				t.Fatalf("typed %q after %v, want %q", keys, got.Boot, tc.want)
			}
		})
	}
}

func computerDescriptor(interfaces []protocol.RuntimeContract) corepackage.Descriptor {
	var d corepackage.Descriptor
	d.ABI.ID, d.ABI.Major, d.ABI.Minor = "fes.computer", 1, 1
	for _, i := range interfaces {
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: i.ID, Major: int64(i.Major), Minor: int64(i.Minor), Required: true})
	}
	return d
}
