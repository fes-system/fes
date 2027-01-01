// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/internal/dualboot"
)

func buildMinimalFIT(t *testing.T, withFesOSMeta bool) []byte {
	t.Helper()
	var structBuf bytes.Buffer
	var stringsBuf bytes.Buffer
	strOff := map[string]uint32{}
	intern := func(s string) uint32 {
		if o, ok := strOff[s]; ok {
			return o
		}
		o := uint32(stringsBuf.Len())
		stringsBuf.WriteString(s)
		stringsBuf.WriteByte(0)
		strOff[s] = o
		return o
	}
	u32 := func(b *bytes.Buffer, v uint32) {
		var tmp [4]byte
		binary.BigEndian.PutUint32(tmp[:], v)
		b.Write(tmp[:])
	}
	pad4 := func(b *bytes.Buffer) {
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	begin := func(name string) {
		u32(&structBuf, 1)
		structBuf.WriteString(name)
		structBuf.WriteByte(0)
		pad4(&structBuf)
	}
	endNode := func() { u32(&structBuf, 2) }
	prop := func(k string, v []byte) {
		u32(&structBuf, 3)
		u32(&structBuf, uint32(len(v)))
		u32(&structBuf, intern(k))
		structBuf.Write(v)
		pad4(&structBuf)
	}
	u32Bytes := func(v uint32) []byte {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], v)
		return b[:]
	}

	begin("")
	begin("images")
	begin("atf")
	endNode()
	endNode()
	if withFesOSMeta {
		begin("configurations")
		begin("board-0")
		prop("fes,cold-chain", bytes.Repeat([]byte{0x33}, 32))
		prop("fes,atf-sha256", bytes.Repeat([]byte{0x11}, 32))
		prop("fes,atf-size", u32Bytes(4096))
		prop("fes,entry-sha256", bytes.Repeat([]byte{0x22}, 32))
		prop("fes,entry-size", u32Bytes(8192))
		prop("fes,firmware-ocram", u32Bytes(1))
		endNode()
		endNode()
	}
	endNode()
	u32(&structBuf, 9)

	const hdr = 40
	offStruct := uint32(hdr)
	szStruct := uint32(structBuf.Len())
	offStr := offStruct + szStruct
	szStr := uint32(stringsBuf.Len())
	var out bytes.Buffer
	for _, v := range []uint32{0xd00dfeed, offStr + szStr, offStruct, offStr, hdr, 17, 16, 0, szStr, szStruct} {
		u32(&out, v)
	}
	out.Write(structBuf.Bytes())
	out.Write(stringsBuf.Bytes())
	return out.Bytes()
}

func TestCLISubcommandsDetectAndReboot(t *testing.T) {
	dir := t.TempDir()
	bootDir := filepath.Join(dir, "boot")
	if err := os.MkdirAll(filepath.Join(bootDir, "FES"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "u-boot.itb"), buildMinimalFIT(t, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "FES", "LINUX.ITB"), buildMinimalFIT(t, false), 0o644); err != nil {
		t.Fatal(err)
	}
	mounts := filepath.Join(dir, "mounts")
	if err := os.WriteFile(mounts, []byte("/dev/mmcblk0p1 "+bootDir+" vfat rw 0 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	rebootCount := 0
	noopEnv := func(string) string { return "" }
	rebootFn := func() error { rebootCount++; return nil }

	// Auto-detects vfat mountpoint via /proc/mounts and reports status JSON.
	if err := run([]string{"status", "--json"}, &out, &errBuf, noopEnv, mounts, rebootFn); err != nil {
		t.Fatalf("status --json failed: %v", err)
	}
	var st dualboot.BootStatus
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.BootDir != bootDir || st.Default != dualboot.OSLinux || !st.LinuxAvailable || st.FesOSAvailable {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Refuses select tamago when UPLOAD.BIN is missing and never calls rebootFn.
	out.Reset()
	if err := run([]string{"select", "fesos", "--reboot", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err == nil {
		t.Fatal("expected missing UPLOAD.BIN failure")
	}
	if rebootCount != 0 {
		t.Fatalf("rebootFn invoked on failed select")
	}

	if err := os.WriteFile(filepath.Join(bootDir, "FES", "UPLOAD.BIN"), buildMinimalFIT(t, true), 0o644); err != nil {
		t.Fatal(err)
	}

	// Refuses FesOS, without a change or a restart, when it cannot make the seed.
	seedPath := filepath.Join(bootDir, "FES", "BOOTSEED.BIN")
	if err := os.Mkdir(seedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"select", "fesos", "--reboot", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err == nil || rebootCount != 0 {
		t.Fatalf("select without a boot seed: err=%v rebootCount=%d", err, rebootCount)
	}
	if _, source, _ := dualboot.ReadFile(bootDir); source != "default" {
		t.Fatalf("refused select wrote BOOT.CFG (source %q)", source)
	}
	if err := os.Remove(seedPath); err != nil {
		t.Fatal(err)
	}

	// Installing valid UPLOAD.BIN enables select tamago --reboot (both flag orderings).
	out.Reset()
	out.Reset()
	if err := run([]string{"select", "fesos", "--reboot", "--json", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("select tamago failed: %v", err)
	}
	var res dualboot.SelectResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Selected != dualboot.OSFesOS || res.Next != dualboot.OSFesOS || res.Default != dualboot.OSLinux || rebootCount != 1 {
		t.Fatalf("unexpected select result=%+v rebootCount=%d", res, rebootCount)
	}
	if seed, err := os.ReadFile(seedPath); err != nil || len(seed) != 32 {
		t.Fatalf("select fesos left no boot seed: %d bytes, err=%v", len(seed), err)
	}

	// --persist updates default and clears next.
	out.Reset()
	envFn := func(k string) string {
		if k == "FES_BOOT_DIR" {
			return bootDir
		}
		return ""
	}
	if err := run([]string{"select", "--persist", "fesos"}, &out, &errBuf, envFn, "", rebootFn); err != nil {
		t.Fatalf("select --persist failed: %v", err)
	}
	if !strings.Contains(out.String(), "selected: fesos (persistent-default)") || rebootCount != 1 {
		t.Fatalf("unexpected stdout=%q rebootCount=%d", out.String(), rebootCount)
	}
}

func TestCLIAckConsumesLinuxOverrideOnly(t *testing.T) {
	noopEnv := func(string) string { return "" }
	rebootFn := func() error { t.Fatalf("ack must not reboot"); return nil }

	// 1. Consumes one-shot next=linux when default=fesos.
	bootDir := t.TempDir()
	if err := dualboot.WriteFileAtomic(bootDir, dualboot.Config{Default: dualboot.OSFesOS, Next: dualboot.OSLinux}); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if err := run([]string{"ack", "--boot-dir", bootDir, "--json"}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("ack --json failed: %v", err)
	}
	var res AckResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.BootDir != bootDir || res.Target != dualboot.OSLinux || !res.Cleared {
		t.Fatalf("unexpected ack result: %+v", res)
	}
	cfg, source, err := dualboot.ReadFile(bootDir)
	if err != nil || source != "file" || cfg.Default != dualboot.OSFesOS || cfg.Next != "" {
		t.Fatalf("unexpected BOOT.CFG after ack: cfg=%+v source=%q err=%v", cfg, source, err)
	}

	// Second ack is an idempotent no-op.
	out.Reset()
	if err := run([]string{"ack", "--boot-dir", bootDir, "--json"}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("second ack failed: %v", err)
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Cleared {
		t.Fatalf("expected cleared=false on second ack, got %+v", res)
	}

	// A card with FesOS gets its boot seed from the first Linux start.
	if err := os.WriteFile(filepath.Join(bootDir, "FES", "UPLOAD.BIN"), buildMinimalFIT(t, true), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		out.Reset()
		if err := run([]string{"ack", "--boot-dir", bootDir, "--json"}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
			t.Fatalf("ack with FesOS failed: %v", err)
		}
		if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.SeedCreated != want {
			t.Fatalf("seed_created=%v, want %v (err=%v)", res.SeedCreated, want, err)
		}
	}

	// 2. Preserves next=fesos when acknowledging Linux boot.
	if err := dualboot.WriteFileAtomic(bootDir, dualboot.Config{Default: dualboot.OSLinux, Next: dualboot.OSFesOS}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"ack", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("ack failed: %v", err)
	}
	if !strings.Contains(out.String(), "cleared: false") {
		t.Fatalf("expected cleared: false in stdout, got %q", out.String())
	}
	cfg, source, err = dualboot.ReadFile(bootDir)
	if err != nil || source != "file" || cfg.Default != dualboot.OSLinux || cfg.Next != dualboot.OSFesOS {
		t.Fatalf("ack modified non-matching next=fesos: cfg=%+v source=%q err=%v", cfg, source, err)
	}

	// 3. Absent FES/BOOT.CFG returns cleared=false without creating FES/BOOT.CFG.
	absentDir := t.TempDir()
	out.Reset()
	if err := run([]string{"ack", "--boot-dir", absentDir}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("ack on absent BOOT.CFG failed: %v", err)
	}
	if !strings.Contains(out.String(), "cleared: false") {
		t.Fatalf("expected cleared: false on absent config, got %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(absentDir, "FES", "BOOT.CFG")); !os.IsNotExist(err) {
		t.Fatalf("ack created FES/BOOT.CFG unexpectedly: %v", err)
	}
}

func TestCLIRollbackSubcommand(t *testing.T) {
	dir := t.TempDir()
	bootDir := filepath.Join(dir, "boot")
	fesDir := filepath.Join(bootDir, "FES")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tamago := buildMinimalFIT(t, true)
	if err := os.WriteFile(filepath.Join(bootDir, "u-boot.itb"), buildMinimalFIT(t, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "LINUX.ITB"), buildMinimalFIT(t, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BIN"), []byte("bad-fit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BAK"), tamago, 0o644); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("abcdef01", 8)
	if err := os.WriteFile(filepath.Join(fesDir, "TRIAL.CFG"), []byte("format=1\nstate=rolled_back\nattempts=0\nsha256="+sha+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	noopEnv := func(string) string { return "" }
	rebootFn := func() error { t.Fatalf("rollback must not reboot"); return nil }

	if err := run([]string{"status", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("status failed: %v", err)
	}
	if !strings.Contains(out.String(), "backup_available: true") || !strings.Contains(out.String(), "trial_state: rolled_back") {
		t.Fatalf("status output missing backup/trial details: %q", out.String())
	}

	out.Reset()
	if err := run([]string{"rollback", "--boot-dir", bootDir, "--json"}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("rollback --json failed: %v", err)
	}
	var st dualboot.BootStatus
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.FesOSAvailable || !st.BackupAvailable || st.Trial != nil {
		t.Fatalf("unexpected rollback status: %+v", st)
	}
}

func TestCLIFSCheckSubcommand(t *testing.T) {
	dir := t.TempDir()
	bootDir := filepath.Join(dir, "boot")
	fesDir := filepath.Join(bootDir, "FES")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "u-boot.itb"), buildMinimalFIT(t, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "LINUX.ITB"), buildMinimalFIT(t, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BIN"), buildMinimalFIT(t, true), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	noopEnv := func(string) string { return "" }
	reboots := 0
	rebootFn := func() error { reboots++; return nil }

	if err := run([]string{"fsck", "status", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("fsck status failed: %v", err)
	}
	if !strings.Contains(out.String(), "pending: none") {
		t.Fatalf("expected pending: none, got %q", out.String())
	}

	out.Reset()
	if err := run([]string{"fsck", "--target", "all", "--return", "linux", "--reboot", "--boot-dir", bootDir, "--json"}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("fsck schedule failed: %v", err)
	}
	if reboots != 1 {
		t.Fatalf("expected 1 reboot, got %d", reboots)
	}
	var res dualboot.FSCheckScheduleResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Target != "all" || res.Return != "linux" || res.Next != "fesos" {
		t.Fatalf("unexpected schedule result: %+v", res)
	}

	if err := os.WriteFile(filepath.Join(fesDir, "FSCK.LOG"), []byte("result=CLEAN\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"fsck", "log", "--boot-dir", bootDir}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("fsck log failed: %v", err)
	}
	if !strings.Contains(out.String(), "result=CLEAN") {
		t.Fatalf("expected log content, got %q", out.String())
	}

	out.Reset()
	if err := run([]string{"fsck", "cancel", "--boot-dir", bootDir, "--json"}, &out, &errBuf, noopEnv, "", rebootFn); err != nil {
		t.Fatalf("fsck cancel failed: %v", err)
	}
	var cancelled map[string]any
	if err := json.Unmarshal(out.Bytes(), &cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled["cancelled"] != true {
		t.Fatalf("expected cancelled=true, got %+v", cancelled)
	}
}
