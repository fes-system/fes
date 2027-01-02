// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/internal/dualboot"
)

func unescapeMountField(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if val, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(val))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func hasBootSelector(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "u-boot.itb"))
	return err == nil && info.Mode().IsRegular()
}

// DetectBootDir resolves the DE25-Nano FAT boot directory using FES_BOOT_DIR,
// standard mount points, or vfat entries in mountsPath (/proc/mounts).
func DetectBootDir(getenv func(string) string, mountsPath string) (string, error) {
	if getenv != nil {
		if dir := strings.TrimSpace(getenv("FES_BOOT_DIR")); dir != "" {
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				return "", fmt.Errorf("FES_BOOT_DIR %q is not an accessible directory", dir)
			}
			return dir, nil
		}
	}
	for _, candidate := range []string{"/boot", "/mnt/boot", "/media/fat", "/run/fes/boot"} {
		if hasBootSelector(candidate) {
			return candidate, nil
		}
	}
	if mountsPath != "" {
		f, err := os.Open(mountsPath)
		if err == nil {
			defer f.Close()
			scanner := bufio.NewScanner(f)
			for scanner.Scan() {
				fields := strings.Fields(scanner.Text())
				if len(fields) < 3 {
					continue
				}
				if fields[2] == "vfat" || fields[2] == "msdos" {
					mp := unescapeMountField(fields[1])
					if hasBootSelector(mp) {
						return mp, nil
					}
				}
			}
		}
	}
	return "", errors.New("could not auto-detect DE25 FAT boot directory; pass --boot-dir")
}

func resolveBootDir(explicit string, getenv func(string) string, mountsPath string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return explicit, nil
	}
	return DetectBootDir(getenv, mountsPath)
}

type AckResult struct {
	BootDir string `json:"boot_dir"`
	Target  string `json:"target"`
	Cleared bool   `json:"cleared"`
	// SeedCreated is true when this call gave the card its FesOS boot seed.
	SeedCreated bool `json:"seed_created"`
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string, mountsPath string, rebootFn func() error) error {
	if len(args) == 0 {
		return errors.New("usage: fes-os-select <status|select|ack|rollback|fsck> [options]")
	}
	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "status":
		fs := flag.NewFlagSet("status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		st, err := dualboot.Status(bootDir)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		nextStr := st.Next
		if nextStr == "" {
			nextStr = "(none)"
		}
		fmt.Fprintf(stdout, "boot_dir: %s\ndefault: %s\nnext: %s\nconfig_source: %s\nselector_present: %t\nlinux_available: %t\nfesos_available: %t\n",
			st.BootDir, st.Default, nextStr, st.ConfigSource, st.SelectorPresent, st.LinuxAvailable, st.FesOSAvailable)
		if st.ConfigError != "" {
			fmt.Fprintf(stdout, "config_error: %s\n", st.ConfigError)
		}
		if st.LinuxError != "" {
			fmt.Fprintf(stdout, "linux_error: %s\n", st.LinuxError)
		}
		if st.FesOSError != "" {
			fmt.Fprintf(stdout, "fesos_error: %s\n", st.FesOSError)
		}
		if st.BackupAvailable {
			fmt.Fprintf(stdout, "backup_available: true\n")
		}
		if st.Trial != nil {
			if st.Trial.Error != "" {
				fmt.Fprintf(stdout, "trial_error: %s\n", st.Trial.Error)
			} else {
				fmt.Fprintf(stdout, "trial_state: %s (attempts=%d sha256=%s)\n", st.Trial.State, st.Trial.Attempts, st.Trial.SHA256)
			}
		}
		return nil

	case "select":
		var targetPos string
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			targetPos = rest[0]
			rest = rest[1:]
		}
		fs := flag.NewFlagSet("select", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		persist := fs.Bool("persist", false, "update persistent default OS instead of one-shot next boot")
		reboot := fs.Bool("reboot", false, "reboot immediately after writing boot configuration")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		target := targetPos
		if target == "" {
			if fs.NArg() != 1 {
				return errors.New("usage: fes-os-select select <linux|fesos> [--persist] [--reboot] [--boot-dir <dir>] [--json]")
			}
			target = fs.Arg(0)
		} else if fs.NArg() != 0 {
			return fmt.Errorf("unexpected extra arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		res, err := dualboot.Select(bootDir, target, *persist)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(res); err != nil {
				return err
			}
		} else {
			mode := "next-boot"
			if res.Persist {
				mode = "persistent-default"
			}
			fmt.Fprintf(stdout, "selected: %s (%s)\ndefault: %s\nnext: %s\n",
				res.Selected, mode, res.Default, res.Next)
		}
		if *reboot {
			return rebootFn()
		}
		return nil

	case "ack":
		fs := flag.NewFlagSet("ack", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		cleared, err := dualboot.ClearNextIfTarget(bootDir, dualboot.OSLinux)
		if err != nil {
			return err
		}
		// ack runs at every Linux start, so a new card has its own seed before
		// FesOS first needs it, whichever way FesOS is then started.
		seeded, err := dualboot.EnsureBootSeed(bootDir)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(AckResult{
				BootDir:     bootDir,
				Target:      dualboot.OSLinux,
				Cleared:     cleared,
				SeedCreated: seeded,
			})
		}
		fmt.Fprintf(stdout, "boot_dir: %s\ntarget: %s\ncleared: %t\nseed_created: %t\n", bootDir, dualboot.OSLinux, cleared, seeded)
		return nil

	case "rollback":
		fs := flag.NewFlagSet("rollback", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		st, err := dualboot.Rollback(bootDir)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		fmt.Fprintf(stdout, "rolled_back: true\nboot_dir: %s\nfesos_available: %t\nbackup_available: %t\n",
			st.BootDir, st.FesOSAvailable, st.BackupAvailable)
		return nil

	case "fsck":
		return runFSCheck(rest, stdout, stderr, getenv, mountsPath, rebootFn)

	default:
		return fmt.Errorf("unknown subcommand %q (expected status, select, ack, rollback, or fsck)", cmd)
	}
}

func runFSCheck(args []string, stdout, stderr io.Writer, getenv func(string) string, mountsPath string, rebootFn func() error) error {
	sub := "schedule"
	rest := args
	if len(args) > 0 {
		switch args[0] {
		case "status", "cancel", "log":
			sub = args[0]
			rest = args[1:]
		}
	}
	switch sub {
	case "status":
		fs := flag.NewFlagSet("fsck status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		st, err := dualboot.ReadFSCheckStatus(bootDir)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		switch {
		case st.Pending && st.PendingError != "":
			fmt.Fprintf(stdout, "pending: invalid (%s)\n", st.PendingError)
		case st.Pending:
			fmt.Fprintf(stdout, "pending: yes (target=%s return=%s)\n", st.PendingTarget, st.PendingReturn)
		default:
			fmt.Fprintln(stdout, "pending: none")
		}
		if !st.HasLastLog {
			fmt.Fprintln(stdout, "last_log: none")
			return nil
		}
		fmt.Fprintln(stdout, "last_log: /FES/FSCK.LOG")
		for _, line := range strings.Split(strings.TrimSpace(st.LastLog), "\n") {
			if line != "" {
				fmt.Fprintf(stdout, "  %s\n", line)
			}
		}
		return nil

	case "cancel":
		fs := flag.NewFlagSet("fsck cancel", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		cleared, err := dualboot.ClearFSCheckRequestFile(bootDir)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]any{"boot_dir": bootDir, "cancelled": cleared})
		}
		if cleared {
			fmt.Fprintln(stdout, "cancelled pending offline repair (FES/FSCK.REQ removed)")
		} else {
			fmt.Fprintln(stdout, "no pending offline repair request")
		}
		return nil

	case "log":
		fs := flag.NewFlagSet("fsck log", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		text, present, err := dualboot.ReadFSCheckLogFile(bootDir)
		if err != nil {
			return err
		}
		if !present {
			fmt.Fprintln(stdout, "no offline repair log found at FES/FSCK.LOG")
			return nil
		}
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		_, err = io.WriteString(stdout, text)
		return err

	default:
		fs := flag.NewFlagSet("fsck", flag.ContinueOnError)
		fs.SetOutput(stderr)
		bootDirFlag := fs.String("boot-dir", "", "mounted DE25 FAT boot partition")
		target := fs.String("target", dualboot.FSCheckTargetFAT, "offline repair scope (fat or all)")
		returnOS := fs.String("return", dualboot.OSLinux, "OS to boot after repair (linux or fesos)")
		reboot := fs.Bool("reboot", false, "reboot immediately after scheduling repair")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected arguments: %v", fs.Args())
		}
		bootDir, err := resolveBootDir(*bootDirFlag, getenv, mountsPath)
		if err != nil {
			return err
		}
		res, err := dualboot.ScheduleFSCheck(bootDir, *target, *returnOS)
		if err != nil {
			return err
		}
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(res); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(stdout, "scheduled: offline fsck (target=%s return=%s)\ndefault: %s\nnext: %s\n",
				res.Target, res.Return, res.Default, res.Next)
		}
		if *reboot {
			return rebootFn()
		}
		return nil
	}
}

func defaultReboot() error {
	return exec.Command("reboot").Run()
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, "/proc/mounts", defaultReboot); err != nil {
		fmt.Fprintf(os.Stderr, "fes-os-select: %v\n", err)
		os.Exit(1)
	}
}
