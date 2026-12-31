// SPDX-License-Identifier: GPL-3.0-or-later
package appcore

import (
	"encoding/binary"
	"strings"
	"testing"
	"unsafe"
)

func TestMediaRingOffsetsAndRoundTrip(t *testing.T) {
	var r MediaRing
	if unsafe.Offsetof(r.ReqHead) != 0x00 ||
		unsafe.Offsetof(r.ReqTail) != 0x40 ||
		unsafe.Offsetof(r.RespHead) != 0x80 ||
		unsafe.Offsetof(r.RespTail) != 0xc0 ||
		unsafe.Offsetof(r.Reqs) != 0x100 ||
		unsafe.Offsetof(r.Resps) != 0x300 ||
		unsafe.Sizeof(r) != MediaRingSize {
		t.Fatalf("MediaRing layout mismatch: size=%#x", unsafe.Sizeof(r))
	}

	req := MediaReq{Unit: 1, Op: MediaOpRead, LBAOrOffset: 42, Len: 512, SharedBufOffset: 0x400, Tag: 99}
	if r.TrySubmit(MediaReq{Len: 100, SharedBufOffset: 900}, 950) {
		t.Fatal("expected out-of-bounds media req rejected")
	}
	if !r.TrySubmit(req, 4096) {
		t.Fatal("TrySubmit failed")
	}
	n := r.Service(4096, func(got MediaReq) MediaResp {
		if got != req {
			t.Fatalf("Service got %+v, want %+v", got, req)
		}
		return MediaResp{Status: 0, BytesTransferred: got.Len}
	})
	if n != 1 {
		t.Fatalf("Service handled=%d, want 1", n)
	}
	resp, ok := r.TryPoll()
	if !ok || resp.Tag != 99 || resp.Status != 0 || resp.BytesTransferred != 512 {
		t.Fatalf("unexpected TryPoll response: (%+v, %v)", resp, ok)
	}
}

func TestValidateAndRelocateValidAndNegativeELFs(t *testing.T) {
	valid := BuildTestELF(FixtureOptions{
		Routines: []FixtureRoutineSpec{
			{Name: "coproc_run", Init: []uint32{InsnRet0, InsnRET}, Run: []uint32{InsnRET}, Quiesce: []uint32{InsnRET}},
			{Name: "io_step", Step: []uint32{InsnRet0, InsnRET}},
		},
	})
	parsed, err := ValidateELF(valid)
	if err != nil {
		t.Fatalf("ValidateELF valid: %v", err)
	}
	if len(parsed.Exports) != 2 {
		t.Fatalf("exports=%d, want 2", len(parsed.Exports))
	}
	const loadBase = uint64(0x10020000)
	dst := make([]byte, parsed.MemSpan)
	reloc, err := RelocateELF(parsed, loadBase, dst)
	if err != nil {
		t.Fatalf("RelocateELF: %v", err)
	}
	if len(reloc.Pages) != 3 || reloc.Pages[0].Perm != PageRX || reloc.Pages[1].Perm != PageRO || reloc.Pages[2].Perm != PageRW {
		t.Fatalf("unexpected W^X page spans: %+v", reloc.Pages)
	}
	rt := reloc.Routines["coproc_run"]
	if rt.Init != loadBase+4 || rt.Run != loadBase+12 {
		t.Fatalf("unexpected relocated addresses: %+v", rt)
	}
	if got := binary.LittleEndian.Uint32(dst[4:8]); got != InsnRet0 {
		t.Fatalf("relocated text word=%#x, want %#x", got, InsnRet0)
	}

	negCases := []struct {
		name string
		opts FixtureOptions
		want string
	}{
		{"WX", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, MakeWX: true}, "W^X"},
		{"PT_INTERP", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, AddInterp: true}, "PT_INTERP"},
		{"DT_NEEDED", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, AddNeeded: true}, "DT_NEEDED"},
		{"SHN_UNDEF", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, AddUndef: true}, "undefined"},
		{"BadReloc", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, BadReloc: true}, "relocation type"},
		{"TextWrite", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, TextWrite: true}, "writable"},
		{"MissingExports", FixtureOptions{Routines: []FixtureRoutineSpec{{Name: "a", Run: []uint32{InsnRET}}}, DropExport: true}, "missing"},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			elf := BuildTestELF(tc.opts)
			_, err := ValidateELF(elf)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}
