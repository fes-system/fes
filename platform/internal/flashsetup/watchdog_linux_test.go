package flashsetup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoWatchdog(t *testing.T) {
	for name, c := range map[string]struct {
		registers string
		ok        bool
	}{
		"off":        {"cr = 0x0000001c\ntorr = 0x000000ff\n", true},
		"running":    {"cr = 0x0000001d\ntorr = 0x000000ff\n", false},
		"no control": {"torr = 0x000000ff\n", false},
		"no file":    {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			class, debug := filepath.Join(root, "class"), filepath.Join(root, "debug")
			// The first one is off, so the look must not end with it.
			for device, registers := range map[string]string{"1.watchdog": "cr = 0x00000000\n", "2.watchdog": c.registers} {
				for _, dir := range []string{filepath.Join(root, "devices", device), filepath.Join(class, device), filepath.Join(debug, device)} {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(filepath.Join(root, "devices", device), filepath.Join(class, device, "device")); err != nil {
					t.Fatal(err)
				}
				if registers == "" {
					continue
				}
				if err := os.WriteFile(filepath.Join(debug, device, "registers"), []byte(registers), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := NoWatchdog(class, debug, ""); (err == nil) != c.ok {
				t.Fatalf("got %v", err)
			}
		})
	}
	if NoWatchdog(filepath.Join(t.TempDir(), "none"), "", "") == nil {
		t.Fatal("a missing watchdog class was taken for no watchdog")
	}
}

func TestInstallAsksFirst(t *testing.T) {
	factory, target, manifest := fixture(t)
	s, err := New(strings.NewReader(manifest), target)
	if err != nil {
		t.Fatal(err)
	}
	flash := &simFlash{image: bytes.Clone(factory)}
	s.Flash, s.Backup = flash, Card{Path: filepath.Join(t.TempDir(), "backup.bin")}
	s.Safe = func() error { return errors.New("a watchdog is running") }
	if state, err := s.Install(); state != Factory || err == nil {
		t.Fatalf("got %s, %v", state, err)
	}
	if !bytes.Equal(flash.image, factory) {
		t.Fatal("the flash was written")
	}
}
