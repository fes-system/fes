package protocol

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestMachineModelSettings(t *testing.T) {
	for value, want := range map[string]MachineModelSettings{"0,0": {}, "3,1": {Model: 3, Memory: 1}, "15,15": {Model: 15, Memory: 15}} {
		got, ok := ParseMachineModelSettings(value)
		if !ok || got != want || !got.Valid() || got.String() != value {
			t.Errorf("%q = %+v, %v", value, got, ok)
		}
	}
	for _, value := range []string{"", "1", "1,2,3", "01,0", "-1,0", "a,0", "65536,0", "1,"} {
		if _, ok := ParseMachineModelSettings(value); ok {
			t.Errorf("%q accepted", value)
		}
	}
	if (MachineModelSettings{Model: 16}).Valid() || (MachineModelSettings{Memory: 16}).Valid() {
		t.Error("value past the layout accepted")
	}
}

func TestMachineModelRecord(t *testing.T) {
	d := pcxtDescriptor()
	d.Interfaces[len(d.Interfaces)-1].ID = MachineModelInterface().ID
	if !DeclaresMachineModel(d) || !DeclaresPerGameMachine(d) || DeclaresPcxtMachine(d) || DeclaresPc386Machine(d) {
		t.Fatal("descriptor classification mismatch")
	}
	d.Interfaces = append([]corepackage.Interface(nil), d.Interfaces...)
	d.Interfaces[len(d.Interfaces)-1].Required = false
	if DeclaresMachineModel(d) {
		t.Fatal("optional machine model admitted")
	}
	settings, layout := MachineModelSettings{Model: 1}, MachineModelInterface()
	id := strings.Repeat("a", 64)
	data := CoreData{PackageID: id, CoreID: "fes.zx81", Layout: &layout, Mode: "persistent", Revision: strings.Repeat("b", 64),
		GameID: "maze-game", MachineModel: &settings}
	update := CoreSettingsUpdate{ExpectedPackageID: id, ExpectedRevision: "absent", GameID: "maze-game", MachineModel: &settings}
	if !data.Valid() || !update.Valid() || !update.MachineRecord() || !update.Applied(data) {
		t.Fatal("valid record or update rejected")
	}
	other := data
	other.MachineModel = &MachineModelSettings{Model: 2}
	if update.Applied(other) {
		t.Fatal("another model reported as applied")
	}
	wrong := PcxtMachineInterface()
	other = data
	other.Layout = &wrong
	if other.Valid() {
		t.Fatal("record under another layout accepted")
	}
	both := update
	both.PcxtMachine = &PcxtMachineSettings{}
	if both.Valid() {
		t.Fatal("two machine layouts accepted")
	}
	paddle := CoreSettingsUpdate{ExpectedPackageID: id, ExpectedRevision: "absent"}
	if paddle.MachineRecord() || paddle.Applied(data) {
		t.Fatal("paddle update matched a machine record")
	}
}
