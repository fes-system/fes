// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The same C decoder used by the firmware consumes actual arena publications.
// Its context, owner, generation, chunk geometry and role opt-in arrive through
// independent fixture arguments, rather than being adopted from the request.
func decodeRolePublication(t *testing.T, decoder string, raw []byte, source HPSBootObservation, chunk int) ([]byte, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "role-publication.bin")
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return exec.Command(decoder, p, "owned-role", fmt.Sprint(source.Bridges.Generation), hex.EncodeToString(source.Digest[:]), fmt.Sprint(chunk)).CombinedOutput()
}

func TestProgramRoleEncodingAndArenaJoinTheActualSecureDecoder(t *testing.T) {
	decoder := buildProgramDecoder(t)
	source, m := bindingFixture(t)
	m.CoreSize = 132
	memory := make([]byte, ProgramMetadataBytes+(16<<10))
	arena, err := NewProgramArena(0x94800000, memory, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var previous *Region
	for cycle, role := range []programRole{programRoleMenu, programRoleComputer, programRoleMenu, programRoleComputer, programRoleMenu} {
		var rom []byte
		if role == programRoleComputer {
			romBytes := 4096
			if cycle == 3 {
				romBytes = 8192
			}
			rom = bytes.Repeat([]byte{byte(cycle)}, romBytes)
		}
		source.Bridges.Generation = uint64(4 + cycle*6)
		m.PackageID = strings.Repeat(fmt.Sprint(cycle+1), 64)
		header, offset, err := encodeRoleProgramBinding(source, m, role, rom)
		if err != nil || len(header) != 768 {
			t.Fatal(err, len(header))
		}
		r, err := arena.Reserve(bytes.Repeat([]byte{byte(cycle + 1)}, m.CoreSize))
		if err != nil {
			t.Fatal(err)
		}
		if len(rom) != 0 {
			if err := r.StageROM(rom); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.PublishConfiguration(header); err != nil {
			t.Fatal(err)
		}
		publication := bytes.Clone(memory[16<<10 : (16<<10)+len(header)])
		clear(header)
		if previous != nil && (previous.Release() == nil || previous.PublishConfiguration(publication) == nil) {
			t.Fatal("previous personality could alter the current lease")
		}
		out, err := decodeRolePublication(t, decoder, publication, source, m.ChunkBytes)
		want := fmt.Sprintf(" %d %d %08x role=%d abi=%08x\n", offset, len(rom), crc32.ChecksumIEEE(rom), role, role.controlABI())
		if err != nil || !strings.HasPrefix(string(out), "132 1 1 ") || !strings.Contains(string(out), m.PackageID) || !strings.HasSuffix(string(out), want) {
			t.Fatalf("native/secure role publication disagreed: %v %s; expected suffix %q", err, out, want)
		}
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
		previous = r
	}
}

func TestProgramRoleDoesNotOverlapTheNinthChunkDigest(t *testing.T) {
	decoder := buildProgramDecoder(t)
	source, m := bindingFixture(t)
	m.CoreSize, m.ChunkBytes = 9*64, 64
	m.ChunkSHA384 = make([]string, 9)
	for i := range m.ChunkSHA384 {
		m.ChunkSHA384[i] = strings.Repeat(fmt.Sprintf("%02x", i+1), 48)
	}
	raw, _, err := encodeRoleProgramBinding(source, m, programRoleMenu, nil)
	if err != nil {
		t.Fatal(err)
	}
	last, _ := hex.DecodeString(m.ChunkSHA384[8])
	if !bytes.Equal(raw[584:632], last) {
		t.Fatal("role overwrote final digest")
	}
	if out, err := decodeRolePublication(t, decoder, raw, source, m.ChunkBytes); err != nil || !strings.HasPrefix(string(out), "576 9 1 ") {
		t.Fatalf("nine chunks rejected: %v %s", err, out)
	}
}

func TestProgramRoleRejectsUnstagedOrCrossedResources(t *testing.T) {
	for _, fault := range []string{"menu-rom", "computer-no-rom", "abi", "unknown", "extension", "extension-tail", "size"} {
		t.Run(fault, func(t *testing.T) {
			source, m := bindingFixture(t)
			role, image := programRoleMenu, []byte(nil)
			if fault == "computer-no-rom" {
				role, image = programRoleComputer, make([]byte, 4096)
			}
			header, _, err := encodeRoleProgramBinding(source, m, role, image)
			if err != nil {
				t.Fatal(err)
			}
			arena, _ := NewProgramArena(0x94800000, make([]byte, ProgramMetadataBytes+(16<<10)), func() error { return nil })
			r, err := arena.Reserve(make([]byte, m.CoreSize))
			if err != nil {
				t.Fatal(err)
			}
			switch fault {
			case "menu-rom":
				if err := r.StageROM(make([]byte, 4096)); err != nil {
					t.Fatal(err)
				}
			case "abi":
				binary.LittleEndian.PutUint32(header[636:], programRoleComputer.controlABI())
			case "unknown":
				binary.LittleEndian.PutUint32(header[632:], 3)
			case "extension":
				header[640] = 1
			case "extension-tail":
				header[767] = 1
			case "size":
				header[12] ^= 4
			}
			if err := r.PublishConfiguration(header); err == nil || r.Release() == nil {
				t.Fatal("crossed role resources were published or released")
			}
			if _, err := arena.Reserve([]byte{1}); err == nil {
				t.Fatal("failed role publication released the arena")
			}
		})
	}
	for _, role := range []programRole{0, programRoleDreamcast + 1, ^programRole(0)} {
		source, m := bindingFixture(t)
		if raw, _, err := encodeRoleProgramBinding(source, m, role, nil); err == nil || raw != nil {
			t.Fatal("unknown role encoded", role)
		}
	}
	source, m := bindingFixture(t)
	for _, role := range []programRole{programRoleMenu, programRoleComputer, programRoleDreamcast} {
		image := make([]byte, 4096)
		if role == programRoleComputer {
			image = nil
		}
		if raw, _, err := encodeRoleProgramBinding(source, m, role, image); err == nil || raw != nil {
			t.Fatal("role encoded with invalid ROM resources", role)
		}
	}
}

func TestSpectrumPublicationRequiresTrustedProfile(t *testing.T) {
	source, m := bindingFixture(t)
	if _, _, err := encodeRoleProgramBinding(source, m, programRoleUploadShell, make([]byte, 16384)); err == nil {
		t.Fatal("Spectrum ROM was staged in the configuration descriptor")
	}
	header, offset, err := encodeRoleProgramBinding(source, m, programRoleUploadShell, nil)
	if err != nil || offset != 0 {
		t.Fatal("mailbox Spectrum publication requires a zero ROM extension", err)
	}
	arena, err := NewProgramArena(0x94800000, make([]byte, ProgramMetadataBytes+(16<<10)), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	region, err := arena.Reserve(make([]byte, m.CoreSize))
	if err != nil {
		t.Fatal(err)
	}
	if err := region.PublishConfiguration(header); err != nil {
		t.Fatal(err)
	}
	output, err := decodeRolePublication(t, buildProgramDecoder(t), header, source, m.ChunkBytes)
	if err == nil {
		t.Fatalf("unpaired TF-A decoder admitted Spectrum: %s", output)
	}
}

func TestSecureDecoderRejectsUnknownRoleAndOversizedComputerROM(t *testing.T) {
	decoder := buildProgramDecoder(t)
	source, m := bindingFixture(t)
	rom := make([]byte, 8192)
	raw, _, err := encodeRoleProgramBinding(source, m, programRoleComputer, rom)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := decodeRolePublication(t, decoder, raw, source, m.ChunkBytes); err != nil {
		t.Fatalf("secure decoder rejected unmodified publication: %v %s", err, out)
	}
	for _, name := range []string{"unknown-role", "16KiB-ROM"} {
		t.Run(name, func(t *testing.T) {
			publication := bytes.Clone(raw)
			switch name {
			case "unknown-role":
				binary.LittleEndian.PutUint32(publication[programRoleOffset:], 6)
			case "16KiB-ROM":
				binary.LittleEndian.PutUint32(publication[ProgramHeaderBytes+16:], 16384)
			}
			if out, err := decodeRolePublication(t, decoder, publication, source, m.ChunkBytes); err == nil {
				t.Fatalf("secure decoder admitted %s: %s", name, out)
			}
		})
	}
}

func TestStandardRolePublicationRequiresSharedShell(t *testing.T) {
	decoder := buildProgramDecoder(t)
	source, m := bindingFixture(t)
	if _, _, err := encodeRoleProgramBinding(source, m, programRoleStandard, make([]byte, 16384)); err == nil {
		t.Fatal("standard role admitted with ROM extension")
	}
	header, offset, err := encodeRoleProgramBinding(source, m, programRoleStandard, nil)
	if err != nil || offset != 0 {
		t.Fatalf("standard role encoding failed: offset=%d err=%v", offset, err)
	}
	if role := binary.LittleEndian.Uint32(header[programRoleOffset:]); role != 4 {
		t.Fatalf("unexpected standard role=%d", role)
	}
	if abi := binary.LittleEndian.Uint32(header[programRoleOffset+4:]); abi != 0x10203045 {
		t.Fatalf("unexpected standard ABI=0x%x", abi)
	}
	out, err := exec.Command(decoder, func() []string {
		p := filepath.Join(t.TempDir(), "std.bin")
		if err := os.WriteFile(p, header, 0o600); err != nil {
			t.Fatal(err)
		}
		return []string{p, "owned-shared-shell", fmt.Sprint(source.Bridges.Generation),
			hex.EncodeToString(source.Digest[:]), fmt.Sprint(m.ChunkBytes)}
	}()...).CombinedOutput()
	if err != nil || !strings.HasSuffix(string(out), " role=4 abi=10203045\n") {
		t.Fatalf("shared shell decoder rejected standard role: err=%v out=%s", err, out)
	}
	if out, err := decodeRolePublication(t, decoder, header, source, m.ChunkBytes); err == nil {
		t.Fatalf("non-shared-shell decoder admitted standard role: %s", out)
	}
}

func TestPRShellRolePublication(t *testing.T) {
	source, m := bindingFixture(t)
	if _, _, err := encodeRoleProgramBinding(source, m, programRolePRShell, make([]byte, 16384)); err == nil {
		t.Fatal("PR shell role admitted with ROM extension")
	}
	header, offset, err := encodeRoleProgramBinding(source, m, programRolePRShell, nil)
	if err != nil || offset != 0 {
		t.Fatalf("PR shell role encoding failed: offset=%d err=%v", offset, err)
	}
	if role := binary.LittleEndian.Uint32(header[programRoleOffset:]); role != 5 {
		t.Fatalf("unexpected PR shell role=%d", role)
	}
	if abi := binary.LittleEndian.Uint32(header[programRoleOffset+4:]); abi != 0x10203046 {
		t.Fatalf("unexpected PR shell ABI=0x%x", abi)
	}
}

func TestDreamcastPublicationRequiresPRAndSharedShell(t *testing.T) {
	source, m := bindingFixture(t)
	raw, _, err := encodeRoleProgramBinding(source, m, programRoleDreamcast, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "publication.bin")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, pr := range []bool{false, true} {
		decoder := buildProgramDecoderWithPR(t, pr)
		for _, mode := range []string{"owned-role", "owned-shared-shell"} {
			out, err := exec.Command(decoder, path, mode, fmt.Sprint(source.Bridges.Generation),
				hex.EncodeToString(source.Digest[:]), fmt.Sprint(m.ChunkBytes)).CombinedOutput()
			if pr && mode == "owned-shared-shell" {
				if err != nil || !strings.HasSuffix(string(out), " role=4 abi=10203045\n") {
					t.Fatalf("Dreamcast did not select standard scanout resources: %v %s", err, out)
				}
			} else if err == nil || string(out) != "owned ROM descriptor rejected\n" {
				t.Fatalf("PR %t mode %s expected descriptor rejection, got %v %s", pr, mode, err, out)
			}
		}
	}
}
