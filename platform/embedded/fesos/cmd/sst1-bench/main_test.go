//go:build linux

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

func TestDelta(t *testing.T) {
	var a, b bank
	a[0], b[0] = 0xfffffffe, 5
	b[1], b[13], b[19], b[22] = 2, 5, 4, 1
	d, err := delta(a, b)
	if err != nil || d["cycles"] != 7 || d["read_busy"] != 4 || d["swaps"] != 1 {
		t.Fatal(d, err)
	}
	b[2]++
	if _, err := delta(a, b); err == nil {
		t.Fatal("overcount accepted")
	}
}

func TestSplit(t *testing.T) {
	const frames = defaultFrames
	var trace []byte
	for i := 0; i <= frames; i++ {
		for _, a := range []uint32{0x928, 0x400128, 0x528} {
			for _, w := range []uint32{a, 1, 0xffffffff} {
				trace = binary.LittleEndian.AppendUint32(trace, w)
			}
		}
	}
	ends, err := split(trace, frames)
	if err != nil || len(ends) != frames+1 || ends[0] != 36 || ends[frames] != len(trace) {
		t.Fatal(ends, err)
	}
	for _, bad := range [][]byte{nil, trace[:len(trace)-1], trace[36:], append(trace, make([]byte, 12)...)} {
		if _, err := split(bad, frames); err == nil {
			t.Fatal("invalid interval accepted")
		}
	}
}

func TestBlockBoundary(t *testing.T) {
	var b bytes.Buffer
	n := sst1.Capacity * 12
	if err := post(&b, make([]byte, n+12)); err != nil {
		t.Fatal(err)
	}
	if b.Len() != n+20 || binary.LittleEndian.Uint32(b.Bytes()) != sst1.Capacity || binary.LittleEndian.Uint32(b.Bytes()[4+n:]) != 1 {
		t.Fatal("incorrect block sizing")
	}
}
