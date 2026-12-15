// SPDX-License-Identifier: GPL-3.0-or-later
package dualboot

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type fdtNodeSpec struct {
	name     string
	props    [][2]any // []byte or uint32
	children []fdtNodeSpec
}

func buildTestFDT(t *testing.T, root fdtNodeSpec) []byte {
	t.Helper()
	var structBuf bytes.Buffer
	var stringsBuf bytes.Buffer
	strOffsets := map[string]uint32{}

	intern := func(s string) uint32 {
		if off, ok := strOffsets[s]; ok {
			return off
		}
		off := uint32(stringsBuf.Len())
		stringsBuf.WriteString(s)
		stringsBuf.WriteByte(0)
		strOffsets[s] = off
		return off
	}
	pad4 := func(b *bytes.Buffer) {
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	writeU32 := func(b *bytes.Buffer, v uint32) {
		var tmp [4]byte
		binary.BigEndian.PutUint32(tmp[:], v)
		b.Write(tmp[:])
	}
	var emit func(node fdtNodeSpec)
	emit = func(node fdtNodeSpec) {
		writeU32(&structBuf, fdtBeginNode)
		structBuf.WriteString(node.name)
		structBuf.WriteByte(0)
		pad4(&structBuf)
		for _, prop := range node.props {
			key := prop[0].(string)
			var val []byte
			switch v := prop[1].(type) {
			case []byte:
				val = v
			case uint32:
				var tmp [4]byte
				binary.BigEndian.PutUint32(tmp[:], v)
				val = tmp[:]
			default:
				t.Fatalf("unsupported prop value %T", prop[1])
			}
			writeU32(&structBuf, fdtProp)
			writeU32(&structBuf, uint32(len(val)))
			writeU32(&structBuf, intern(key))
			structBuf.Write(val)
			pad4(&structBuf)
		}
		for _, child := range node.children {
			emit(child)
		}
		writeU32(&structBuf, fdtEndNode)
	}
	emit(root)
	writeU32(&structBuf, fdtEnd)

	const headerSize = 40
	offStruct := uint32(headerSize)
	sizeStruct := uint32(structBuf.Len())
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(stringsBuf.Len())
	totalSize := offStrings + sizeStrings

	var out bytes.Buffer
	writeU32(&out, fdtMagic)
	writeU32(&out, totalSize)
	writeU32(&out, offStruct)
	writeU32(&out, offStrings)
	writeU32(&out, headerSize)
	writeU32(&out, 17)
	writeU32(&out, 16)
	writeU32(&out, 0)
	writeU32(&out, sizeStrings)
	writeU32(&out, sizeStruct)
	out.Write(structBuf.Bytes())
	out.Write(stringsBuf.Bytes())
	return out.Bytes()
}

func validTamagoFITBytes(t *testing.T) []byte {
	t.Helper()
	chain := bytes.Repeat([]byte{0x33}, 32)
	atfSHA := bytes.Repeat([]byte{0x11}, 32)
	entrySHA := bytes.Repeat([]byte{0x22}, 32)
	return buildTestFDT(t, fdtNodeSpec{
		name: "",
		children: []fdtNodeSpec{
			{
				name: "images",
				children: []fdtNodeSpec{
					{name: "atf"},
				},
			},
			{
				name: "configurations",
				children: []fdtNodeSpec{
					{
						name: "board-0",
						props: [][2]any{
							{"fes,cold-chain", chain},
							{"fes,atf-sha256", atfSHA},
							{"fes,atf-size", uint32(4096)},
							{"fes,entry-sha256", entrySHA},
							{"fes,entry-size", uint32(8192)},
							{"fes,firmware-ocram", uint32(1)},
						},
					},
				},
			},
		},
	})
}

func validLinuxFITBytes(t *testing.T) []byte {
	t.Helper()
	return buildTestFDT(t, fdtNodeSpec{
		name: "",
		children: []fdtNodeSpec{
			{name: "images", children: []fdtNodeSpec{{name: "uboot"}}},
			{name: "configurations", children: []fdtNodeSpec{{name: "board-0"}}},
		},
	})
}

func selectorFITBytes(t *testing.T) []byte {
	t.Helper()
	return buildTestFDT(t, fdtNodeSpec{
		name: "",
		children: []fdtNodeSpec{
			{
				name: "images",
				children: []fdtNodeSpec{
					{name: "atf"},
					{name: "uboot"},
				},
			},
			{
				name: "configurations",
				children: []fdtNodeSpec{
					{
						name: "board-0",
						props: [][2]any{
							{"fes,dualboot-selector", uint32(1)},
						},
					},
				},
			},
		},
	})
}

func TestBootConfigParseEncodeAndAtomicWrite(t *testing.T) {
	cfg, err := Parse([]byte("# header comment\r\n\r\nformat=1\r\ndefault = tamago\r\nnext = linux\r\n"))
	if err != nil || cfg != (Config{Default: OSTamago, Next: OSLinux}) {
		t.Fatalf("Parse CRLF = (%+v, %v)", cfg, err)
	}
	encoded, err := Encode(cfg)
	if err != nil || string(encoded) != "format=1\ndefault=tamago\nnext=linux\n" {
		t.Fatalf("Encode = (%q, %v)", encoded, err)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"empty", []byte("")},
		{"oversized", bytes.Repeat([]byte("a"), MaxConfigBytes+1)},
		{"control", []byte("format=1\ndefault=linux\x01\n")},
		{"duplicate", []byte("format=1\ndefault=linux\ndefault=linux\n")},
		{"unknown", []byte("format=1\ndefault=linux\nfoo=bar\n")},
		{"bad-format", []byte("format=2\ndefault=linux\n")},
	} {
		if _, err := Parse(tc.raw); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("%s expected ErrInvalidConfig, got %v", tc.name, err)
		}
	}

	dir := t.TempDir()
	cfg, src, err := ReadFile(dir)
	if err != nil || src != "default" || cfg != (Config{Default: OSLinux}) {
		t.Fatalf("missing ReadFile = (%+v, %q, %v)", cfg, src, err)
	}
	if err := WriteFileAtomic(dir, Config{Default: OSTamago, Next: OSLinux}); err != nil {
		t.Fatal(err)
	}
	cfg, src, err = ReadFile(dir)
	if err != nil || src != "file" || cfg != (Config{Default: OSTamago, Next: OSLinux}) {
		t.Fatalf("roundtrip ReadFile = (%+v, %q, %v)", cfg, src, err)
	}
}

func TestFITValidationAndSelectRefusals(t *testing.T) {
	tamago := validTamagoFITBytes(t)
	info, err := ValidateTamagoFIT(tamago)
	if err != nil {
		t.Fatalf("ValidateTamagoFIT: %v", err)
	}
	wantChain := bytes.Repeat([]byte{0x33}, 32)
	if !bytes.Equal(info.ColdChain[:], wantChain) || info.ATFSize != 4096 || info.EntrySize != 8192 || info.FirmwareOCRAM != 1 {
		t.Fatalf("unexpected info: %+v", info)
	}
	if err := ValidateLinuxFIT(validLinuxFITBytes(t)); err != nil {
		t.Fatalf("ValidateLinuxFIT: %v", err)
	}
	if err := ValidateLinuxFIT(selectorFITBytes(t)); !errors.Is(err, ErrPayloadUnavailable) {
		t.Fatalf("selector FIT accepted as Linux FIT: %v", err)
	}
	if _, err := ValidateTamagoFIT(tamago[:len(tamago)/2]); !errors.Is(err, ErrPayloadUnavailable) {
		t.Fatalf("truncated FIT accepted: %v", err)
	}
	// TamaGo FIT missing fes,cold-chain fails.
	badTamago := buildTestFDT(t, fdtNodeSpec{
		name:     "",
		children: []fdtNodeSpec{{name: "images"}, {name: "configurations", children: []fdtNodeSpec{{name: "board-0"}}}},
	})
	if _, err := ValidateTamagoFIT(badTamago); !errors.Is(err, ErrPayloadUnavailable) {
		t.Fatalf("incomplete TamaGo FIT accepted: %v", err)
	}

	// Select refuses tamago when FES/UPLOAD.BIN is absent or corrupt without modifying BOOT.CFG.
	bootDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bootDir, "u-boot.itb"), selectorFITBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bootDir, "FES"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "FES", "LINUX.ITB"), validLinuxFITBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Select(bootDir, OSTamago, false); !errors.Is(err, ErrPayloadUnavailable) {
		t.Fatalf("missing UPLOAD.BIN allowed switch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bootDir, "FES", "BOOT.CFG")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed Select created BOOT.CFG")
	}

	// Installing valid UPLOAD.BIN allows one-shot and persistent switches.
	if err := os.WriteFile(filepath.Join(bootDir, "FES", "UPLOAD.BIN"), tamago, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Select(bootDir, OSTamago, false)
	if err != nil || !res.LinuxAvailable || !res.TamagoAvailable || !res.SelectorPresent {
		t.Fatalf("Select tamago failed: res=%+v err=%v", res, err)
	}
	if res.Default != OSLinux || res.Next != OSTamago || res.Persist {
		t.Fatalf("unexpected one-shot result: %+v", res)
	}
	res, err = Select(bootDir, OSTamago, true)
	if err != nil || res.Default != OSTamago || res.Next != "" || !res.Persist {
		t.Fatalf("unexpected persist result: %+v err=%v", res, err)
	}
	if _, err := Select(bootDir, "bsd", false); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("invalid target accepted: %v", err)
	}
}

func TestClearNextIfTarget(t *testing.T) {
	// 1. Matching next=linux with default=tamago is cleared while keeping default=tamago.
	bootDir := t.TempDir()
	if err := WriteFileAtomic(bootDir, Config{Default: OSTamago, Next: OSLinux}); err != nil {
		t.Fatal(err)
	}
	cleared, err := ClearNextIfTarget(bootDir, OSLinux)
	if err != nil || !cleared {
		t.Fatalf("ClearNextIfTarget matching override: cleared=%v err=%v", cleared, err)
	}
	cfg, source, err := ReadFile(bootDir)
	if err != nil || source != "file" || cfg.Default != OSTamago || cfg.Next != "" {
		t.Fatalf("unexpected config after clear: cfg=%+v source=%q err=%v", cfg, source, err)
	}
	cleared, err = ClearNextIfTarget(bootDir, OSLinux)
	if err != nil || cleared {
		t.Fatalf("second ClearNextIfTarget should be a no-op: cleared=%v err=%v", cleared, err)
	}

	// 2. Non-matching next=tamago is preserved when acking linux.
	if err := WriteFileAtomic(bootDir, Config{Default: OSLinux, Next: OSTamago}); err != nil {
		t.Fatal(err)
	}
	cleared, err = ClearNextIfTarget(bootDir, OSLinux)
	if err != nil || cleared {
		t.Fatalf("ClearNextIfTarget must not clear other target: cleared=%v err=%v", cleared, err)
	}
	cfg, source, err = ReadFile(bootDir)
	if err != nil || source != "file" || cfg.Default != OSLinux || cfg.Next != OSTamago {
		t.Fatalf("non-matching config mutated: cfg=%+v source=%q err=%v", cfg, source, err)
	}

	// 3. Missing FES/BOOT.CFG is a safe no-op that does not create FES/.
	emptyDir := t.TempDir()
	cleared, err = ClearNextIfTarget(emptyDir, OSLinux)
	if err != nil || cleared {
		t.Fatalf("missing config should be a no-op: cleared=%v err=%v", cleared, err)
	}
	if _, err := os.Stat(filepath.Join(emptyDir, "FES")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ClearNextIfTarget created FES dir when missing: err=%v", err)
	}

	// 4. Corrupt FES/BOOT.CFG is left untouched without error.
	corruptDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(corruptDir, "FES"), 0o755); err != nil {
		t.Fatal(err)
	}
	corruptBytes := []byte("corrupt-boot-cfg\n")
	if err := os.WriteFile(filepath.Join(corruptDir, "FES", "BOOT.CFG"), corruptBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	cleared, err = ClearNextIfTarget(corruptDir, OSLinux)
	if err != nil || cleared {
		t.Fatalf("corrupt config should be left untouched: cleared=%v err=%v", cleared, err)
	}
	gotCorrupt, err := os.ReadFile(filepath.Join(corruptDir, "FES", "BOOT.CFG"))
	if err != nil || !bytes.Equal(gotCorrupt, corruptBytes) {
		t.Fatalf("corrupt config modified: got=%q err=%v", gotCorrupt, err)
	}

	// 5. Invalid target fails closed.
	if _, err := ClearNextIfTarget(bootDir, "other"); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget, got: %v", err)
	}
}

func TestTrialStatusAndRollback(t *testing.T) {
	bootDir := t.TempDir()
	fesDir := filepath.Join(bootDir, "FES")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bootDir, "u-boot.itb"), selectorFITBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "LINUX.ITB"), validLinuxFITBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}

	// Rollback refuses when FES/UPLOAD.BAK is absent.
	if _, err := Rollback(bootDir); !errors.Is(err, ErrPayloadUnavailable) {
		t.Fatalf("Rollback without backup = %v, want ErrPayloadUnavailable", err)
	}

	tamago := validTamagoFITBytes(t)
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BIN"), []byte("corrupt-trial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fesDir, "UPLOAD.BAK"), tamago, 0o644); err != nil {
		t.Fatal(err)
	}
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	trialRaw := []byte("format=1\nstate=rolled_back\nattempts=0\nsha256=" + sha + "\n")
	if err := os.WriteFile(filepath.Join(fesDir, "TRIAL.CFG"), trialRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := Status(bootDir)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.BackupAvailable || st.TamagoAvailable || st.Trial == nil || st.Trial.State != TrialStateRolledBack || st.Trial.SHA256 != sha {
		t.Fatalf("unexpected pre-rollback status: %+v", st)
	}

	rbSt, err := Rollback(bootDir)
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if !rbSt.TamagoAvailable || !rbSt.BackupAvailable || rbSt.Trial != nil {
		t.Fatalf("unexpected post-rollback status: %+v", rbSt)
	}
	gotUpload, err := os.ReadFile(filepath.Join(fesDir, "UPLOAD.BIN"))
	if err != nil || !bytes.Equal(gotUpload, tamago) {
		t.Fatalf("UPLOAD.BIN not restored from backup")
	}
	if _, err := os.Stat(filepath.Join(fesDir, "TRIAL.CFG")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("TRIAL.CFG not removed on Rollback: %v", err)
	}

	// Corrupt TRIAL.CFG surfaces Trial.Error in Status and invalid strings fail ParseTrial.
	if err := os.WriteFile(filepath.Join(fesDir, "TRIAL.CFG"), []byte("bad-trial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptSt, err := Status(bootDir)
	if err != nil || corruptSt.Trial == nil || corruptSt.Trial.Error == "" {
		t.Fatalf("corrupt trial not reported in Status: st=%+v err=%v", corruptSt, err)
	}
	if _, err := ParseTrial([]byte("format=1\nstate=pending\nattempts=0\nsha256=" + sha + "\n")); !errors.Is(err, ErrInvalidTrial) {
		t.Fatalf("pending attempts=0 should fail ParseTrial")
	}
}
