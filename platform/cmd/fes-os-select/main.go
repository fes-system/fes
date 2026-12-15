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
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string, mountsPath string, rebootFn func() error) error {
	if len(args) == 0 {
		return errors.New("usage: fes-os-select <status|select|ack|rollback> [options]")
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
		fmt.Fprintf(stdout, "boot_dir: %s\ndefault: %s\nnext: %s\nconfig_source: %s\nselector_present: %t\nlinux_available: %t\ntamago_available: %t\n",
			st.BootDir, st.Default, nextStr, st.ConfigSource, st.SelectorPresent, st.LinuxAvailable, st.TamagoAvailable)
		if st.ConfigError != "" {
			fmt.Fprintf(stdout, "config_error: %s\n", st.ConfigError)
		}
		if st.LinuxError != "" {
			fmt.Fprintf(stdout, "linux_error: %s\n", st.LinuxError)
		}
		if st.TamagoError != "" {
			fmt.Fprintf(stdout, "tamago_error: %s\n", st.TamagoError)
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
				return errors.New("usage: fes-os-select select <linux|tamago> [--persist] [--reboot] [--boot-dir <dir>] [--json]")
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
		if *jsonOut {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(AckResult{
				BootDir: bootDir,
				Target:  dualboot.OSLinux,
				Cleared: cleared,
			})
		}
		fmt.Fprintf(stdout, "boot_dir: %s\ntarget: %s\ncleared: %t\n", bootDir, dualboot.OSLinux, cleared)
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
		fmt.Fprintf(stdout, "rolled_back: true\nboot_dir: %s\ntamago_available: %t\nbackup_available: %t\n",
			st.BootDir, st.TamagoAvailable, st.BackupAvailable)
		return nil

	default:
		return fmt.Errorf("unknown subcommand %q (expected status, select, ack, or rollback)", cmd)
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
