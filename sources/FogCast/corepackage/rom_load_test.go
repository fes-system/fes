package corepackage

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestROMLoadInput(t *testing.T) {
	ctx := t.Context()
	d := testFormat6Descriptor()
	d.Firmware = nil
	d.ABI = Contract{ID: "fes.core", Major: 2}
	d.Target.ProgrammingProfile = "de25-core-v2"
	d.Core.ID = "fes.test-cart"
	d.Interfaces = []Interface{
		{ID: "fes.video.scanout", Major: 1, Required: true},
		{ID: "fes.storage.rom-load", Major: 1, Required: true},
	}
	d.Media.Slots = d.Media.Slots[:1]
	slot := &d.Media.Slots[0]
	slot.MinBytes, slot.MaxBytes = 8, 65536
	pkg, insp, err := BuildFormat6Archive(d, []byte("sealed-test-payload"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	checkEmpty := func() {
		t.Helper()
		if entries, e := os.ReadDir(root); e != nil || len(entries) != 0 {
			t.Fatalf("left staged inputs %v, %v", entries, e)
		}
	}
	for _, n := range []int{8, 511, 512, 60088, 65536} {
		rom := bytes.Repeat([]byte{0x3e}, n)
		id := romDigest(rom)
		size, r, err := ROMLoadStream(insp, pkg, rom, id)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		if err != nil || int64(len(body)) != size || !IsROMLoadInput(body) {
			t.Fatal("transport size or identity", err)
		}
		archive, retained, err := RetainROMLoadInput(ctx, body)
		if err != nil || archive.Inspection().PackageID != insp.PackageID || !bytes.Equal(rom, retained) {
			t.Fatal("embedded retention", err)
		}
		st, cart, err := StageROMLoadInput(ctx, root, body)
		if err != nil {
			t.Fatal(err)
		}
		m := st.InitialMedia
		if st.PackageID != insp.PackageID || m == nil || m.InterfaceID != "fes.storage.rom-load" || m.BaseMediaID != id || m.Size != int64(n) || m.GameID != "" || m.Unit != 0 {
			t.Fatal("wrong activation identity", m)
		}
		clear(body)
		data, err := os.ReadFile(m.Path)
		if err != nil || !bytes.Equal(rom, data) || !bytes.Equal(retained, data) {
			t.Fatal("retained bytes alias the transport", err)
		}
		if err = cart.Close(); err != nil {
			t.Fatal(err)
		}
		if err = st.Cleanup(); err != nil {
			t.Fatal(err)
		}
		checkEmpty()
	}
	image := bytes.Repeat([]byte{0x7d}, 1024)
	if _, _, err := ROMLoadStream(insp, pkg, image, strings.Repeat("a", 64)); err == nil {
		t.Fatal("wrong selected media digest accepted")
	}
	for _, n := range []int{0, 7, 65537} {
		v := make([]byte, n)
		if _, _, e := ROMLoadStream(insp, pkg, v, romDigest(v)); e == nil {
			t.Fatal("invalid size", n)
		}
	}
	for _, change := range []func(*Descriptor){
		func(d *Descriptor) { d.ABI.Major++ },
		func(d *Descriptor) { d.Interfaces[1].Required = false },
		func(d *Descriptor) { d.Media.Slots[0].TargetIndex = 1 },
		func(d *Descriptor) { d.Media.Slots[0].Transport = "removable" },
		func(d *Descriptor) { d.Media.Slots[0].Writable = true },
		func(d *Descriptor) { d.Media.Slots[0].HotSwap = true },
	} {
		other := insp.Clone()
		change(&other.Descriptor)
		if _, _, e := ROMLoadStream(other, pkg, image, romDigest(image)); e == nil {
			t.Fatal("invalid slot accepted")
		}
	}
	_, r, err := ROMLoadStream(insp, pkg, image, romDigest(image))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{bytes.Index(raw, []byte(insp.PackageID)), bytes.Index(raw, []byte(romDigest(image))), bytes.Index(raw, []byte("sealed-test-payload")), bytes.Index(raw, image), len(raw) - 1, len(raw)} {
		if at < 0 {
			t.Fatal("missing transport member")
		}
		bad := bytes.Clone(raw)
		if at == len(bad) {
			bad = bad[:at-1]
		} else {
			bad[at] ^= 1
		}
		if _, _, err := RetainROMLoadInput(ctx, bad); err == nil {
			t.Fatal("embedded accepted corrupted input", at)
		}
		if _, _, err := StageROMLoadInput(ctx, root, bad); err == nil {
			t.Fatal("Linux accepted corrupted input", at)
		}
		checkEmpty()
	}
}
