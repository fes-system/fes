// SPDX-License-Identifier: GPL-3.0-or-later
package bootconfig

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"maps"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
)

type mockWritableFS struct {
	files      map[string][]byte
	openErr    error
	createErr  error
	replaceErr error
}

func (m *mockWritableFS) Open(name string) (fs.File, error) {
	if m.openErr != nil {
		return nil, m.openErr
	}
	mem := fstest.MapFS{}
	for k, v := range m.files {
		mem[k] = &fstest.MapFile{Data: bytes.Clone(v), Mode: 0644}
	}
	return mem.Open(name)
}

func (m *mockWritableFS) CreateFile(_ context.Context, name string, data []byte) error {
	if m.createErr != nil {
		return m.createErr
	}
	if _, ok := m.files[name]; ok {
		return fs.ErrExist
	}
	if m.files == nil {
		m.files = map[string][]byte{}
	}
	m.files[name] = bytes.Clone(data)
	return nil
}

func (m *mockWritableFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	if m.replaceErr != nil {
		return m.replaceErr
	}
	if _, ok := m.files[name]; !ok {
		return fs.ErrNotExist
	}
	m.files[name] = bytes.Clone(data)
	return nil
}

func (m *mockWritableFS) MkdirAll(context.Context, string) error { return nil }

func TestParseAndEncodeContract(t *testing.T) {
	cfg, err := Parse([]byte("# comment\r\n\r\nformat = 1\r\ndefault = tamago\r\nnext = linux\r\n"))
	if err != nil {
		t.Fatalf("Parse CRLF/comments: %v", err)
	}
	if cfg != (Config{Default: OSTamago, Next: OSLinux}) {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	encoded, err := Encode(cfg)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	const want = "format=1\ndefault=tamago\nnext=linux\n"
	if string(encoded) != want {
		t.Fatalf("Encode = %q, want %q", string(encoded), want)
	}
	roundTrip, err := Parse(encoded)
	if err != nil || roundTrip != cfg {
		t.Fatalf("round-trip got %+v err=%v", roundTrip, err)
	}

	// Empty next is valid and optional.
	cfg, err = Parse([]byte("format=1\ndefault=linux\n"))
	if err != nil || cfg != (Config{Default: OSLinux, Next: ""}) {
		t.Fatalf("missing optional next: cfg=%+v err=%v", cfg, err)
	}
	cfg, err = Parse([]byte("format=1\ndefault=linux\nnext=\n"))
	if err != nil || cfg != (Config{Default: OSLinux, Next: ""}) {
		t.Fatalf("empty next: cfg=%+v err=%v", cfg, err)
	}

	invalid := []struct {
		name string
		raw  []byte
	}{
		{"empty", []byte("")},
		{"oversized", bytes.Repeat([]byte("a"), MaxBytes+1)},
		{"control-char", []byte("format=1\ndefault=linux\x00\n")},
		{"non-ascii", []byte("format=1\ndefault=linux\x80\n")},
		{"missing-format", []byte("default=linux\n")},
		{"bad-format", []byte("format=2\ndefault=linux\n")},
		{"missing-default", []byte("format=1\nnext=tamago\n")},
		{"bad-default", []byte("format=1\ndefault=plan9\n")},
		{"bad-next", []byte("format=1\ndefault=linux\nnext=plan9\n")},
		{"duplicate-key", []byte("format=1\ndefault=linux\ndefault=tamago\n")},
		{"unknown-key", []byte("format=1\ndefault=linux\nextra=1\n")},
		{"no-equals", []byte("format=1\ndefault=linux\ngarbage\n")},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.raw); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig for %s, got %v", tc.name, err)
			}
		})
	}
	if _, err := Encode(Config{Default: "bsd"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget on Encode default, got %v", err)
	}
	if _, err := Encode(Config{Default: OSLinux, Next: "bsd"}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget on Encode next, got %v", err)
	}
}

func TestLoadSelectAndClearWithMockFS(t *testing.T) {
	ctx := context.Background()
	fsys := &mockWritableFS{}

	// Missing config falls back cleanly.
	cfg, src, err := Load(fsys)
	if err != nil || src != "default" || cfg != (Config{Default: OSLinux}) {
		t.Fatalf("missing Load = (%+v, %q, %v)", cfg, src, err)
	}

	// Clearing missing config does not create or error.
	cleared, err := ClearNextIfTarget(ctx, fsys, OSTamago)
	if err != nil || cleared {
		t.Fatalf("ClearNextIfTarget on missing = (%v, %v)", cleared, err)
	}
	if _, ok := fsys.files[ConfigPath]; ok {
		t.Fatal("ClearNextIfTarget unexpectedly created file")
	}

	// Corrupt config returns fallback and is not clobbered by ClearNextIfTarget.
	fsys.files = map[string][]byte{ConfigPath: []byte("corrupt=bad\n")}
	before := maps.Clone(fsys.files)
	cfg, src, err = Load(fsys)
	if err == nil || src != "fallback" || cfg != (Config{Default: OSLinux}) {
		t.Fatalf("corrupt Load = (%+v, %q, %v)", cfg, src, err)
	}
	cleared, err = ClearNextIfTarget(ctx, fsys, OSTamago)
	if err != nil || cleared || !bytes.Equal(fsys.files[ConfigPath], before[ConfigPath]) {
		t.Fatalf("ClearNextIfTarget modified corrupt config: cleared=%v err=%v", cleared, err)
	}

	// Non-config I/O errors propagate out of SelectOS without overwriting.
	ioErr := errors.New("sdhci: quiesced")
	fsys.openErr = ioErr
	if _, err := SelectOS(ctx, fsys, OSTamago, false); !errors.Is(err, ioErr) {
		t.Fatalf("expected Open I/O error to propagate, got %v", err)
	}
	fsys.openErr = nil

	// SelectOS recovers from corrupt/missing state for one-shot switch.
	cfg, err = SelectOS(ctx, fsys, OSTamago, false)
	if err != nil || cfg != (Config{Default: OSLinux, Next: OSTamago}) {
		t.Fatalf("SelectOS one-shot = (%+v, %v)", cfg, err)
	}

	// Different target does not clear.
	cleared, err = ClearNextIfTarget(ctx, fsys, OSLinux)
	if err != nil || cleared {
		t.Fatalf("ClearNextIfTarget mismatched target = (%v, %v)", cleared, err)
	}

	// Matching target clears cleanly.
	cleared, err = ClearNextIfTarget(ctx, fsys, OSTamago)
	if err != nil || !cleared {
		t.Fatalf("ClearNextIfTarget matching = (%v, %v)", cleared, err)
	}
	cfg, src, err = Load(fsys)
	if err != nil || src != "file" || cfg != (Config{Default: OSLinux, Next: ""}) {
		t.Fatalf("after clear Load = (%+v, %q, %v)", cfg, src, err)
	}

	// Persistent switch sets Default and clears Next.
	cfg, err = SelectOS(ctx, fsys, OSTamago, true)
	if err != nil || cfg != (Config{Default: OSTamago, Next: ""}) {
		t.Fatalf("SelectOS persist = (%+v, %v)", cfg, err)
	}
	if _, err := SelectOS(ctx, fsys, "bad", false); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget, got %v", err)
	}
}

type fatCard struct {
	id      sdhci.Identity
	sectors uint64
	data    map[uint64][block.SectorSize]byte
}

func newDualBootFATCard(t *testing.T) *fatCard {
	t.Helper()
	const totalSectors = 131072
	const fatStart = 2048
	const fatCount = 66600
	const reserved = 32
	const fatSectors = 516
	const backupSec = 6

	var id sdhci.Identity
	for i := range id.CID {
		id.CID[i] = 0x42
	}
	id.Sectors = totalSectors
	c := &fatCard{id: id, sectors: totalSectors, data: map[uint64][block.SectorSize]byte{}}

	var mbr [block.SectorSize]byte
	row1 := mbr[446:462]
	row1[0], row1[4] = 0x80, 0x0b
	binary.LittleEndian.PutUint32(row1[8:], fatStart)
	binary.LittleEndian.PutUint32(row1[12:], fatCount)
	row2 := mbr[462:478]
	row2[4] = 0x83
	binary.LittleEndian.PutUint32(row2[8:], 70000)
	binary.LittleEndian.PutUint32(row2[12:], 4096)
	mbr[510], mbr[511] = 0x55, 0xaa
	c.data[0] = mbr

	var boot [block.SectorSize]byte
	binary.LittleEndian.PutUint16(boot[11:], block.SectorSize)
	boot[13] = 1
	binary.LittleEndian.PutUint16(boot[14:], reserved)
	boot[16] = 2
	binary.LittleEndian.PutUint32(boot[32:], fatCount)
	binary.LittleEndian.PutUint32(boot[36:], fatSectors)
	binary.LittleEndian.PutUint32(boot[44:], 2)
	binary.LittleEndian.PutUint16(boot[48:], 1)
	binary.LittleEndian.PutUint16(boot[50:], backupSec)
	boot[510], boot[511] = 0x55, 0xaa
	c.data[fatStart] = boot
	c.data[fatStart+backupSec] = boot

	var fsInfo [block.SectorSize]byte
	binary.LittleEndian.PutUint32(fsInfo[0:], 0x41615252)
	binary.LittleEndian.PutUint32(fsInfo[484:], 0x61417272)
	binary.LittleEndian.PutUint32(fsInfo[488:], 0xffffffff)
	binary.LittleEndian.PutUint32(fsInfo[492:], 0xffffffff)
	binary.LittleEndian.PutUint32(fsInfo[508:], 0xaa550000)
	c.data[fatStart+1] = fsInfo

	var fat0 [block.SectorSize]byte
	binary.LittleEndian.PutUint32(fat0[0:], 0x0ffffff8)
	binary.LittleEndian.PutUint32(fat0[4:], 0x0fffffff)
	binary.LittleEndian.PutUint32(fat0[8:], 0x0fffffff)
	c.data[fatStart+reserved] = fat0
	c.data[fatStart+reserved+fatSectors] = fat0
	return c
}

func (c *fatCard) Identity() sdhci.Identity { return c.id }
func (c *fatCard) SectorCount() uint64      { return c.sectors }
func (c *fatCard) Flush() error             { return nil }
func (c *fatCard) ReadSectors(lba uint64, dst []byte) error {
	for i := 0; i < len(dst)/block.SectorSize; i++ {
		sec := c.data[lba+uint64(i)]
		copy(dst[i*block.SectorSize:(i+1)*block.SectorSize], sec[:])
	}
	return nil
}
func (c *fatCard) WriteSectors(lba uint64, src []byte) error {
	for i := 0; i < len(src)/block.SectorSize; i++ {
		var sec [block.SectorSize]byte
		copy(sec[:], src[i*block.SectorSize:(i+1)*block.SectorSize])
		c.data[lba+uint64(i)] = sec
	}
	return nil
}

func TestStoragePolicyFATRoundTrip(t *testing.T) {
	ctx := context.Background()
	card := newDualBootFATCard(t)
	seed, err := storagepolicy.MountAppliance(ctx, card, storagepolicy.AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	if err := seed.CreateFile(ctx, "u-boot.itb", []byte("selector")); err != nil {
		t.Fatal(err)
	}
	if err := seed.CreateFile(ctx, "FES/UPLOAD.BIN", []byte("tamago")); err != nil {
		t.Fatal(err)
	}

	vol, err := storagepolicy.MountAppliance(ctx, card, storagepolicy.DualBootAppliancePolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SelectOS(ctx, vol, OSTamago, false); err != nil {
		t.Fatal(err)
	}
	cleared, err := ClearNextIfTarget(ctx, vol, OSTamago)
	if err != nil || !cleared {
		t.Fatalf("ClearNextIfTarget on storagepolicy.Volume = (%v, %v)", cleared, err)
	}
	if _, err := SelectOS(ctx, vol, OSLinux, true); err != nil {
		t.Fatal(err)
	}

	remounted, err := vol.Remount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg, src, err := Load(remounted)
	if err != nil || src != "file" || cfg != (Config{Default: OSLinux, Next: ""}) {
		t.Fatalf("remounted Load = (%+v, %q, %v)", cfg, src, err)
	}
}
