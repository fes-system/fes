package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
)

func TestChooseDeadline(t *testing.T) {
	cases := []struct {
		action         string
		explicit       bool
		supplied, want time.Duration
		size           int64
	}{
		{action: "update", size: 128 << 20, want: 21 * time.Minute},
		{action: "update", explicit: true, supplied: 2 * time.Minute, size: 128 << 20, want: 2 * time.Minute},
		{action: "rollback", want: 10 * time.Minute},
		{action: "status", want: time.Minute},
		{action: "images", want: time.Minute},
		{action: "keep", want: time.Minute},
		{action: "unkeep", want: time.Minute},
		{action: "delete", want: time.Minute},
		{action: "confirm", want: 15 * time.Minute},
	}
	for _, tc := range cases {
		got, _ := chooseDeadline(tc.action, tc.explicit, tc.supplied, tc.size)
		if got != tc.want {
			t.Errorf("%s explicit=%t: got %s, want %s", tc.action, tc.explicit, got, tc.want)
		}
	}
}

func TestValidateActionFlags(t *testing.T) {
	hash := strings.Repeat("a", 64)
	cases := []struct {
		action, release, hash, keep string
		ok                          bool
	}{
		{action: "status", ok: true},
		{action: "status", hash: hash, ok: false},
		{action: "status", keep: hash, ok: false},
		{action: "images", ok: true},
		{action: "images", hash: hash, ok: false},
		{action: "images", keep: hash, ok: false},
		{action: "update", release: "dir", ok: true},
		{action: "update", release: "dir", keep: hash, ok: true},
		{action: "update", release: "dir", keep: "bad", ok: false},
		{action: "update", ok: false},
		{action: "rollback", ok: true},
		{action: "rollback", keep: hash, ok: false},
		{action: "confirm", ok: false},
		{action: "confirm", release: "dir", ok: true},
		{action: "confirm", hash: hash, ok: true},
		{action: "confirm", release: "dir", hash: hash, ok: false},
		{action: "confirm", hash: strings.Repeat("A", 64), ok: false},
		{action: "confirm", hash: strings.Repeat("a", 63), ok: false},
		{action: "keep", hash: hash, ok: true},
		{action: "keep", release: "dir", ok: true},
		{action: "keep", ok: false},
		{action: "keep", release: "dir", hash: hash, ok: false},
		{action: "unkeep", hash: hash, ok: true},
		{action: "unkeep", release: "dir", ok: true},
		{action: "unkeep", ok: false},
		{action: "delete", hash: hash, ok: true},
		{action: "delete", release: "dir", ok: true},
		{action: "delete", ok: false},
		{action: "delete", hash: hash, keep: hash, ok: false},
	}
	for _, tc := range cases {
		err := validateActionFlags(tc.action, tc.release, tc.hash, tc.keep)
		if (err == nil) != tc.ok {
			t.Errorf("%+v: err=%v", tc, err)
		}
	}
}

func releaseJSON(formatField, extra string) string {
	body := `{"format":1,"board":"de10-nano","boot_abi":"fes-bootstrap-v1","version":"v1","kernel_sha256":"` + strings.Repeat("a", 64) + `","image_sha256":"` + strings.Repeat("b", 64) + `","image_size":4096,"fes_revision":"` + strings.Repeat("c", 40) + `","fogcast_revision":"` + strings.Repeat("d", 40) + `","runtime_revision":"` + strings.Repeat("e", 40) + `"}`
	if formatField == "" && extra == "" {
		return body
	}
	insert := ""
	if formatField != "" {
		insert = `"manifest_format":"` + formatField + `"`
	}
	if extra != "" {
		if insert != "" {
			insert += ","
		}
		insert += extra
	}
	return strings.Replace(body, `"format":1`, `"format":1,`+insert, 1)
}

func writeRelease(t *testing.T, raw string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "release.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadReleaseManifestFormat(t *testing.T) {
	var log bytes.Buffer
	dir := writeRelease(t, releaseJSON("1.1", `"future_field":{"keep":true}`))
	manifest, err := readReleaseManifest(dir, &log)
	if err != nil || manifest.ManifestFormat != "1.1" || manifest.Version != "v1" {
		t.Fatalf("higher minor: %+v %v", manifest, err)
	}
	if !bytes.Contains(log.Bytes(), []byte("future_field")) {
		t.Fatalf("ignored field was not logged: %s", log.String())
	}
	log.Reset()
	legacy, err := readReleaseManifest(writeRelease(t, releaseJSON("", "")), &log)
	if err != nil || legacy.ManifestFormat != "" || log.Len() != 0 {
		t.Fatalf("legacy manifest: %+v log %q err %v", legacy, log.String(), err)
	}
	if _, err = readReleaseManifest(writeRelease(t, releaseJSON("2.0", `"future_field":1`)), &log); err == nil {
		t.Fatal("accepted unknown major")
	}
	missing := strings.Replace(releaseJSON("1.1", `"future_field":1`), `"version":"v1",`, "", 1)
	if _, err = readReleaseManifest(writeRelease(t, missing), &log); err == nil {
		t.Fatal("accepted missing version")
	}
	if legacy.Board != appliance.Board {
		t.Fatalf("board %s", legacy.Board)
	}
}

func softwareRelease(t *testing.T, baseContract string, interfaces map[string]string) software.Release {
	t.Helper()
	m := software.Manifest{Format: 1, Board: "de10-nano", Architecture: "armv7", BaseContract: baseContract, Version: "v1",
		Interfaces: interfaces, Provenance: map[string]string{"fogcast": strings.Repeat("d", 40)}}
	for _, name := range software.RequiredExecutables {
		m.Files = append(m.Files, software.File{Path: name, SHA256: strings.Repeat("a", 64), Size: 1, Mode: 0555})
	}
	id, err := m.ID()
	if err != nil {
		t.Fatal(err)
	}
	return software.Release{ID: id, Manifest: m}
}

func TestSelectedSoftwareMustRunTheImage(t *testing.T) {
	base := software.Compatibility{Board: "de10-nano", Architecture: "armv7", BaseContract: "base",
		Interfaces: map[string]string{"runtime-protocol": "2"},
		Requires:   map[string]string{"menu.fes.video.menu-display": "1.0", "menu.fes.video.menu-blitter": "1.0"}}
	current := softwareRelease(t, "base", map[string]string{"runtime-protocol": "2", "menu.fes.video.menu-display": "1.0", "menu.fes.video.menu-blitter": "1.1"})
	older := softwareRelease(t, "base", map[string]string{"runtime-protocol": "2", "menu.fes.video.menu-display": "1.0"})
	other := softwareRelease(t, "other-base", map[string]string{"runtime-protocol": "2"})
	releases := []software.Release{older, current, other}
	selected := func(id string) softwarecontrol.Status {
		return softwarecontrol.Status{State: softwarecontrol.State{Selected: id}}
	}
	if notice, err := selectedSoftwareRuns(base, selected(current.ID), releases); err != nil || notice != "" {
		t.Fatal("a selection that runs the image was refused", notice, err)
	}
	_, err := selectedSoftwareRuns(base, selected(older.ID), releases)
	if err == nil || !strings.Contains(err.Error(), "menu.fes.video.menu-blitter 1.0") || !strings.Contains(err.Error(), "install and activate") {
		t.Fatal("a selection the image would hold back was admitted", err)
	}
	// No bundle can be activated before an image with another base contract.
	if notice, err := selectedSoftwareRuns(base, selected(other.ID), releases); err != nil || !strings.Contains(notice, "built for another base") {
		t.Fatal("base contract change not reported as a hold-back", notice, err)
	}
	if notice, err := selectedSoftwareRuns(base, softwarecontrol.Status{}, releases); err != nil || !strings.Contains(notice, "no software selection") {
		t.Fatal("kit without a selection", notice, err)
	}
	if _, err := selectedSoftwareRuns(base, selected(strings.Repeat("e", 64)), releases); err == nil {
		t.Fatal("unknown selection admitted")
	}
	base.Requires = nil
	if notice, err := selectedSoftwareRuns(base, selected(older.ID), releases); err != nil || notice != "" {
		t.Fatal("an image that records no menu requirement refused a matching bundle", notice, err)
	}
}
