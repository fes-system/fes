package flashsetup

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
)

var watchdogControl = regexp.MustCompile(`(?m)^cr = 0x([0-9a-f]{8})$`)

// NoWatchdog returns an error if any hardware watchdog runs, or if that can't be
// told: a reset by one during a write could leave the board unable to start.
// It never opens a watchdog's device, because opening starts it. The kernel's
// debug files show the registers without changing them. They are mounted at
// scratch for the moment of the look, unless scratch is empty: then debug holds
// them already.
func NoWatchdog(class, debug, scratch string) (err error) {
	if scratch != "" {
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			return err
		}
		if err := syscall.Mount("debugfs", scratch, "debugfs", syscall.MS_RDONLY, ""); err != nil {
			return fmt.Errorf("look at the watchdogs: %w", err)
		}
		defer func() { _ = syscall.Unmount(scratch, syscall.MNT_DETACH) }()
		debug = scratch
	}
	found, err := os.ReadDir(class)
	if err != nil {
		return fmt.Errorf("look for watchdogs: %w", err)
	}
	for _, entry := range found {
		device, err := filepath.EvalSymlinks(filepath.Join(class, entry.Name(), "device"))
		if err != nil {
			return fmt.Errorf("look at %s: %w", entry.Name(), err)
		}
		registers, err := os.ReadFile(filepath.Join(debug, filepath.Base(device), "registers"))
		if err != nil {
			return fmt.Errorf("look at %s: %w", entry.Name(), err)
		}
		control := watchdogControl.FindSubmatch(registers)
		if control == nil {
			return fmt.Errorf("%s does not say whether it runs", entry.Name())
		}
		if value, err := strconv.ParseUint(string(control[1]), 16, 32); err != nil || value&1 != 0 {
			return fmt.Errorf("%s is running and could reset the board during the change", entry.Name())
		}
	}
	return nil
}
