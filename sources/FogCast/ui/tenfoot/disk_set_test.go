package tenfoot

import (
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func TestDiskSetMembersFindsTheSetInItsFolder(t *testing.T) {
	file := func(name string) FirmwarePickerRow {
		return FirmwarePickerRow{Name: name, Path: "/m/" + name, Kind: firmwarePickerKindFile}
	}
	rows := []FirmwarePickerRow{
		{Name: "..", Path: "/", Kind: firmwarePickerKindParent},
		file("Copper Canyon (Disk 2 of 3).d64"),
		file("Copper Canyon (Disk 1 of 3).d64"),
		file("Copper Canyon (Disk 3 of 3).d64"),
		file("Copper Canyon (Disk 1 of 2).st"),
		file("Other Game (Disk 1 of 2).d64"),
		file("Copper Canyon.d64"),
	}
	got := diskSetMembers(rows, "/m/Copper Canyon (Disk 2 of 3).d64")
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if want := []string{"Copper Canyon (Disk 1 of 3).d64", "Copper Canyon (Disk 2 of 3).d64", "Copper Canyon (Disk 3 of 3).d64"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("set %v, want %v", names, want)
	}
	for name, path := range map[string]string{
		"untagged":          "/m/Copper Canyon.d64",
		"alone in folder":   "/m/Copper Canyon (Disk 1 of 2).st",
		"not in the folder": "/elsewhere/Copper Canyon (Disk 1 of 3).d64",
	} {
		if got := diskSetMembers(rows, path); got != nil {
			t.Errorf("%s: %v", name, got)
		}
	}
	twice := append(append([]FirmwarePickerRow(nil), rows...), file("copper canyon (disk 2 of 3).D64"))
	if got := diskSetMembers(twice, "/m/Copper Canyon (Disk 1 of 3).d64"); got != nil {
		t.Errorf("two files for disk 2 made a set: %v", got)
	}
}

func TestSetDiskRowsMarkTheDriveAndFocusTheNext(t *testing.T) {
	entry := hostclient.CoreEntry{Media: []hostclient.SlotMedia{{
		Unit: 0, Role: "cassette", MediaID: "1", Name: "Game (Tape 1 of 3).tap",
		More: []hostclient.SetMedia{{MediaID: "2", MediaName: "Game (Tape 2 of 3).tap"}, {MediaID: "3", MediaName: "Game (Tape 3 of 3).tap"}},
	}}}
	for _, tc := range []struct {
		inDrive string
		next    int
		marked  int
	}{
		{"", 1, 0},
		{"Game (Tape 2 of 3).tap", 2, 1},
		{"Game (Tape 3 of 3).tap", 0, 2},
		{"something else.tap", -1, -1},
	} {
		rows, next := setDiskRows(entry, 0, "", tc.inDrive)
		if len(rows) != 3 || next != tc.next || rows[0].Name != "Tape 1 of 3 · Game (Tape 1 of 3).tap"+map[bool]string{true: " · In the drive", false: ""}[tc.marked == 0] {
			t.Fatalf("in drive %q: next=%d rows=%+v", tc.inDrive, next, rows)
		}
		for i, r := range rows {
			if strings.HasSuffix(r.Name, "In the drive") != (i == tc.marked) || r.SetMediaID != []string{"1", "2", "3"}[i] {
				t.Fatalf("in drive %q: row %d %+v", tc.inDrive, i, r)
			}
		}
	}
	if rows, _ := setDiskRows(hostclient.CoreEntry{Media: []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: "1"}}}, 0, "", ""); rows != nil {
		t.Fatalf("a single disk made rows: %+v", rows)
	}
	// A disk 1 with no file name cannot be put back by name.
	noName := hostclient.CoreEntry{Media: []hostclient.SlotMedia{{
		Unit: 0, Role: "cassette", MediaID: "1", More: entry.Media[0].More,
	}}}
	if rows, next := setDiskRows(noName, 0, "", ""); len(rows) != 2 || next != 0 || rows[0].SetMediaID != "2" {
		t.Fatalf("unnamed disk 1: next=%d rows=%+v", next, rows)
	}
}

// A floppy drive reports the disk it holds by ID, with no file name.
func TestSetDiskRowsKnowAFloppyByItsID(t *testing.T) {
	entry := hostclient.CoreEntry{Media: []hostclient.SlotMedia{{
		Unit: 1, Role: "floppy", MediaID: "1", Name: "Game (Disk 1 of 3).adf",
		More: []hostclient.SetMedia{{MediaID: "2", MediaName: "Game (Disk 2 of 3).adf"}, {MediaID: "3", MediaName: "Game (Disk 3 of 3).adf"}},
	}}}
	for id, want := range map[string]int{"1": 1, "2": 2, "3": 0, "other": -1} {
		rows, next := setDiskRows(entry, 1, id, "")
		if len(rows) != 3 || next != want || rows[1].Unit != 1 {
			t.Fatalf("disk %s in the drive: next=%d rows=%+v", id, next, rows)
		}
		for i, r := range rows {
			if strings.HasSuffix(r.Name, "In the drive") != (r.SetMediaID == id) {
				t.Fatalf("disk %s in the drive: row %d %+v", id, i, r)
			}
		}
	}
}
