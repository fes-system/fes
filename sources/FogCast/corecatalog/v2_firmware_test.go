package corecatalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func firmwareEntry(id, kind, rom string) map[string]any {
	e := map[string]any{
		"id": id, "kind": kind, "name": "EmuTOS", "version": "1.4", "core_id": "fes.atari-st",
		"licence": "GPL-2.0-only", "licence_name": "GNU General Public License v2",
		"url": "blobs/sha256/" + strings.Repeat("a", 64) + ".tar", "sha256": strings.Repeat("a", 64), "size": 200000,
	}
	if rom != "" {
		e["rom_id"] = rom
	}
	return e
}

func indexWithFirmware(t *testing.T, entries ...map[string]any) ([]byte, error) {
	t.Helper()
	raw, _ := sampleIndexV2JSON(t)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	list := make([]any, len(entries))
	for i, e := range entries {
		list[i] = e
	}
	m["firmware"] = list
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	_, err = DecodeIndexV2(data)
	return data, err
}

func TestDecodeIndexV2ReadsFirmware(t *testing.T) {
	data, err := indexWithFirmware(t,
		firmwareEntry("emutos-192us", "firmware", "atari-st-firmware"),
		firmwareEntry("freedos-xt-360", "disk", ""),
		firmwareEntry("timgm6mb", "soundfont", ""),
	)
	if err != nil {
		t.Fatal(err)
	}
	idx, _ := DecodeIndexV2(data)
	if len(idx.Firmware) != 3 || idx.Firmware[0].ROMID != "atari-st-firmware" || idx.Firmware[1].Kind != FirmwareKindDisk || idx.Firmware[2].Kind != FirmwareKindSoundFont {
		t.Fatalf("firmware = %+v", idx.Firmware)
	}
}

func TestDecodeIndexV2RefusesBadFirmware(t *testing.T) {
	bad := func(edit func(map[string]any)) map[string]any {
		e := firmwareEntry("emutos-192us", "firmware", "atari-st-firmware")
		edit(e)
		return e
	}
	cases := map[string][]map[string]any{
		"kind":            {bad(func(e map[string]any) { e["kind"] = "bios" })},
		"rom on a disk":      {bad(func(e map[string]any) { e["kind"] = "disk" })},
		"rom on a soundfont": {bad(func(e map[string]any) { e["kind"] = "soundfont" })},
		"two soundfonts":     {firmwareEntry("sf-a", "soundfont", ""), firmwareEntry("sf-b", "soundfont", "")},
		"no rom":             {bad(func(e map[string]any) { delete(e, "rom_id") })},
		"core id":         {bad(func(e map[string]any) { e["core_id"] = "atari-st" })},
		"id":              {bad(func(e map[string]any) { e["id"] = "EmuTOS" })},
		"too big":         {bad(func(e map[string]any) { e["size"] = MaxFirmwareArchive + 1 })},
		"no licence":      {bad(func(e map[string]any) { e["licence"] = "" })},
		"unknown field":   {bad(func(e map[string]any) { e["notice"] = "x" })},
		"duplicate id":    {firmwareEntry("emutos-192us", "firmware", "atari-st-firmware"), firmwareEntry("emutos-192us", "firmware", "other-firmware")},
		"two for one rom": {firmwareEntry("emutos-192us", "firmware", "atari-st-firmware"), firmwareEntry("emutos-256uk", "firmware", "atari-st-firmware")},
		"two disks":       {firmwareEntry("disk-a", "disk", ""), firmwareEntry("disk-b", "disk", "")},
	}
	for name, entries := range cases {
		if _, err := indexWithFirmware(t, entries...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An index with no firmware never writes the field, so kits that predate
// it keep accepting the channel.
func TestIndexV2WithoutFirmwareOmitsTheField(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"firmware"`) {
		t.Fatalf("index writes firmware: %s", out)
	}
}
