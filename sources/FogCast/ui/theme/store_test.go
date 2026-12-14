package theme

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestThemeStoreInstallListResolveAndRemove(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "themes")

	list, err := ListInstalled(dir)
	if err != nil || len(list) != 0 {
		t.Fatalf("ListInstalled(empty) = %#v, %v", list, err)
	}

	// Reject invalid ID, extension, or malformed TOML.
	if _, err := InstallTheme(dir, "../bad", []byte(`name = "x"`), ".toml"); err == nil {
		t.Fatal("expected invalid theme id error")
	}
	if _, err := InstallTheme(dir, "amber", []byte(`name = "x"`), ".yaml"); err == nil {
		t.Fatal("expected unsupported extension error")
	}
	if _, err := InstallTheme(dir, "amber", []byte(`unknown_field = true`), ".toml"); err == nil {
		t.Fatal("expected decode error for unknown field")
	}

	tomlData := []byte("name = \"CRT Amber\"\nbackground = \"#1a1004\"\nhighlight = \"#ffb000\"\n")
	installed, err := InstallTheme(dir, "crt-amber", tomlData, ".toml")
	if err != nil {
		t.Fatalf("InstallTheme(toml): %v", err)
	}
	if installed.ID != "crt-amber" || installed.Name != "CRT Amber" || installed.Theme.Highlight != gfx.RGB(0xff, 0xb0, 0x00) {
		t.Fatalf("unexpected installed theme: %+v", installed)
	}

	// Switching extension for same ID replaces previous file cleanly.
	jsonData := []byte(`{"name":"CRT Amber JSON","background":"#111111","highlight":"#ffcc00"}`)
	installed2, err := InstallTheme(dir, "crt-amber", jsonData, ".json")
	if err != nil {
		t.Fatalf("InstallTheme(json): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "crt-amber.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected old .toml to be removed, err=%v", err)
	}

	list, err = ListInstalled(dir)
	if err != nil || len(list) != 1 || list[0].SHA256 != installed2.SHA256 {
		t.Fatalf("ListInstalled = %#v, %v", list, err)
	}

	// ResolveWithDir resolves builtin, installed ID, and explicit path.
	if resolved, err := ResolveWithDir(dir, "neon"); err != nil || resolved.Name != NameArcade {
		t.Fatalf("ResolveWithDir(builtin) = %+v, %v", resolved.Name, err)
	}
	installedBuiltin, err := InstallTheme(dir, "neon", []byte(`{"name":"Installed Neon","background":"#111111","highlight":"#00ff00"}`), ".json")
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := ResolveWithDir(dir, "neon"); err != nil || resolved.Name != installedBuiltin.Name || resolved.Highlight != gfx.RGB(0x00, 0xff, 0x00) {
		t.Fatalf("ResolveWithDir(installed builtin ID) = %+v, %v", resolved, err)
	}
	if resolved, err := ResolveWithDir(dir, "crt-amber"); err != nil || resolved.Highlight != gfx.RGB(0xff, 0xcc, 0x00) {
		t.Fatalf("ResolveWithDir(installed) = %+v, %v", resolved, err)
	}
	explicitPath := filepath.Join(t.TempDir(), "custom.toml")
	if err := os.WriteFile(explicitPath, tomlData, 0o600); err != nil {
		t.Fatal(err)
	}
	if resolved, err := ResolveWithDir(dir, explicitPath); err != nil || resolved.Name != "CRT Amber" {
		t.Fatalf("ResolveWithDir(path) = %+v, %v", resolved.Name, err)
	}

	if err := RemoveInstalled(dir, "crt-amber"); err != nil {
		t.Fatalf("RemoveInstalled: %v", err)
	}
	if err := RemoveInstalled(dir, "crt-amber"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second RemoveInstalled = %v", err)
	}
	if _, err := ResolveWithDir(dir, "crt-amber"); err == nil {
		t.Fatal("expected removed theme resolution to fail")
	}
}
