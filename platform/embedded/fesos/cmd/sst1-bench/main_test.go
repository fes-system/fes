//go:build linux

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"testing"
	"testing/iotest"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

func TestGuestPostingDelay(t *testing.T) {
	// Start close to the card-counter wrap. Presentation takes 30 ms
	// per draw while CPU posts take 10 ms, 20 ms, then 40 ms.
	// Timed swaps are therefore 30 ms and 20 ms behind their posts.
	cur := guestBank{0: 0xffffff00, 1: 0xffffff00, 21: 1, 22: 1}
	rows := []guestBank{cur}
	for _, cpuMS := range []uint32{10, 20, 40} {
		cur[0] += 30 * machineKHz / machineDiv
		cur[1] = cur[0]
		cur[21]++
		cur[22]++
		cur[23]++
		cur[24] += 125000 * cpuMS
		cur[25]++
		cur[31]++
		rows = append(rows, cur)
	}
	var in, out bytes.Buffer
	if err := binary.Write(&in, binary.LittleEndian, rows); err != nil {
		t.Fatal(err)
	}
	in.WriteString("4\n")
	if err := reportGuest(&in, &out, nil, 0); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Delay map[string]float64 `json:"post_to_swap_estimate"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	d := report.Delay
	if d["mean_ms"] != 25 || d["peak_ms"] != 30 || d["peak_frame"] != 1 {
		t.Fatal(d)
	}
}

func TestGuestReceipt(t *testing.T) {
	setup := guestBank{21: 73, 22: 1}
	warm := guestBank{0: 800, 1: 800, 21: 85, 22: 2, 23: 1, 24: 0xfffffff0, 25: 3, 31: 12, 32: 7, 33: 10}
	end := guestBank{0: 1045244, 1: 800800, 3: 244444, 21: 120, 22: 3, 23: 2, 24: 1875000 - 16, 25: 13, 31: 47, 32: 5, 33: 20}
	warm[30], end[30] = 0xffffffe0, 125000-32
	wire := func(last guestBank) []byte {
		var b bytes.Buffer
		if err := binary.Write(&b, binary.LittleEndian, []guestBank{setup, warm, last}); err != nil {
			t.Fatal(err)
		}
		b.WriteString("120\n")
		return b.Bytes()
	}
	var b bytes.Buffer
	data := wire(end)
	if err := reportGuest(bytes.NewReader(data), &b, nil, 0); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["steady_writes"] != float64(35) || got["steady_frames"] != float64(1) ||
		got["steady_instructions"] != float64(10) || got["interval_cycles"].(map[string]any)["1044444"] != float64(1) ||
		got["cpu_without_post_wait"].(map[string]any)["peak_ms"] != 14.0 ||
		got["cpu_peak_ms"] != 15.0 || math.Abs(got["fps"].(float64)-60) > 0.0001 ||
		got["dma_work"].(map[string]any)["peak_cycles"] != float64(800000) ||
		len(got["guest_markers"].([]any)) != 2 {
		t.Fatal(got)
	}
	for _, k := range []int{0, 2, 21, 22, 23, 31} {
		bad := end
		bad[k]++
		if reportGuest(bytes.NewReader(wire(bad)), io.Discard, nil, 0) == nil {
			t.Fatalf("bad counter %d accepted", k)
		}
	}
	for _, bad := range [][]byte{nil, data[:len(data)-1], data[4*sst1.GuestCounterCount:], append(data, 0)} {
		if reportGuest(bytes.NewReader(bad), io.Discard, nil, 0) == nil {
			t.Fatal("bad receipt accepted")
		}
	}
}

func TestReference(t *testing.T) {
	var buf bytes.Buffer
	for _, w := range [][2]uint32{
		{0x128, 1}, {0x928, 1}, {0x128, 1}, // two setup swaps, one TMU-only write
		{0x400128, 0x1234}, {0x928, 0x5678}, {0x528, 1},
		{0x128, 1}, {0x128, 0}, // second guest swap and unused tail
	} {
		if err := binary.Write(&buf, binary.LittleEndian, [3]uint32{w[0], w[1], 0xffffffff}); err != nil {
			t.Fatal(err)
		}
	}
	data := buf.Bytes()
	markers := [][3]uint32{{3, 0x479f28, 0xe4dc0a4e}, {1, 0x129, 0x1280001}}
	if err := checkReference(bytes.NewReader(data), 2, markers); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{36, 40, 44, 64, 76} {
		corrupt := bytes.Clone(data)
		corrupt[n] ^= 1
		if checkReference(bytes.NewReader(corrupt), 2, markers) == nil {
			t.Fatal("damaged reference accepted", n)
		}
	}
	if checkReference(bytes.NewReader(data[:83]), 2, markers) == nil ||
		checkReference(bytes.NewReader(data), 1, markers) == nil {
		t.Fatal("wrong reference extent accepted")
	}
}

func TestCPUPostPressure(t *testing.T) {
	got := summarizeWork([]map[string]uint32{
		{"cpu_cycles": 4000000, "post_wait": 2000001},
		{"cpu_cycles": 2000000},
		{"cpu_cycles": 2000003, "post_wait": 2},
	}, "cpu_cycles", "post_wait", 125000, 1)
	if got.MeanMS != 16 || got.PeakCycles != 2000001 || got.PeakFrame != 3 || got.AtLeast16MS != 2 {
		t.Fatal(got)
	}
}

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
	b[2] = ^uint32(0)
	b[3] = 1
	if _, err := delta(a, b); err == nil {
		t.Fatal("overflowing partition accepted")
	}
}

func TestDMAWork(t *testing.T) {
	// At 188/3 MHz the 16 ms boundary lies between 1002666 and 1002667.
	got := dmaWork([]map[string]uint32{
		{"cycles": 1044445, "retrace": 41779},
		{"cycles": 1044444, "retrace": 41777, "empty": 1},
		{"cycles": 1044445, "retrace": 41778},
	})
	if got.PeakFrame != 2 || got.PeakCycles != 1002667 || got.AtLeast16MS != 2 ||
		got.PeakMS <= 16 || got.PeakMS >= 16.00001 {
		t.Fatal(got)
	}
}

func TestReadCapture(t *testing.T) {
	const limit = 12 * 256
	if captureLimit != 96<<20 {
		t.Fatal("wire limit", captureLimit)
	}
	data := bytes.Repeat([]byte{0x10, 0x28, 0x31}, limit/3)
	for _, n := range []int{0, 1, 12, limit - 1, limit} {
		r := iotest.DataErrReader(iotest.OneByteReader(bytes.NewReader(data[:n])))
		got, err := readCapture(r, limit)
		if err != nil || !bytes.Equal(got, data[:n]) {
			t.Fatalf("read %d bytes, got %d: %v", n, len(got), err)
		}
	}
	tooBig := bytes.NewReader(append(data, 0, 1))
	if got, err := readCapture(tooBig, limit); err == nil || got != nil || tooBig.Len() != 1 {
		t.Fatal("did not stop at first excess byte")
	}
	broken := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(io.ErrUnexpectedEOF))
	if got, err := readCapture(broken, limit); err != io.ErrUnexpectedEOF || got != nil {
		t.Fatal("lost error following a complete record", err)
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
	last, err := split(trace, 1)
	if err != nil || len(last) != 2 || last[0] != len(trace)-36 || last[1] != len(trace) {
		t.Fatal("earlier swaps leaked into final interval", last, err)
	}
	for _, bad := range []int{-1, 0, len(trace) / 12} {
		if _, err := split(trace, bad); err == nil {
			t.Fatal("invalid frame count accepted", bad)
		}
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
