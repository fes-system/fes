//go:build linux

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/bits"
	"strconv"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

type guestBank [sst1.GuestCounterCount]uint32
type guestCounters [sst1.GuestCounterCount - sst1.CounterCount]uint32

var guestNames = [...]string{
	"guest_swaps", "cpu_cycles", "instructions", "decode_misses", "cache_misses",
	"fp_wait", "bus_wait", "post_wait", "posts",
}

func guestDelta(a, b guestBank) (map[string]uint32, error) {
	frame, err := delta(bank(a[:sst1.CounterCount]), bank(b[:sst1.CounterCount]))
	if err != nil {
		return nil, err
	}
	for i, name := range guestNames {
		frame[name] = b[23+i] - a[23+i]
	}
	if frame["swaps"] != 1 || frame["guest_swaps"] != 1 || frame["posts"] != frame["records"] ||
		frame["instructions"] == 0 || frame["instructions"] > frame["cpu_cycles"] ||
		frame["post_wait"] > frame["cpu_cycles"] {
		return nil, fmt.Errorf("inconsistent CPU and graphics counters at swap %d", b[22])
	}
	return frame, nil
}

// Check the count and both signatures of each CPU frame against a separate
// FD3 recording. The FPGA never receives this part of the recording.
func checkReference(r io.Reader, skip int, markers [][3]uint32) error {
	var record [12]byte
	var count, a, b uint32
	for i := 0; i < len(markers); {
		if _, err := io.ReadFull(r, record[:]); err != nil {
			return fmt.Errorf("reference before guest swap %d: %w", i+1, err)
		}
		addr := binary.LittleEndian.Uint32(record[:])
		if skip > 0 {
			if isSwap(addr) {
				skip--
			}
			continue
		}
		if addr >= 1<<24 || addr&3 != 0 || binary.LittleEndian.Uint32(record[8:]) != 0xffffffff {
			return fmt.Errorf("unsupported reference write at guest swap %d", i+1)
		}
		value := binary.LittleEndian.Uint32(record[4:])
		count++
		a = bits.RotateLeft32(a, 5) ^ addr ^ value
		b = bits.RotateLeft32(b, 11) + (value ^ bits.RotateLeft32(addr, 16))
		if isSwap(addr) {
			if markers[i] != [3]uint32{count, a, b} {
				return fmt.Errorf("reference count or checksum mismatch at guest swap %d", i+1)
			}
			i++
			count, a, b = 0, 0, 0
		}
	}
	return nil
}

// Parse the binary stdout of either sst1-receive implementation off the kit.
// The card commits a snapshot at presentation. CPU counters refer to the
// corresponding swap write, which can run ahead through the posted FIFO.
func reportGuest(in io.Reader, out io.Writer, reference io.Reader, start int) error {
	const bytes = sst1.GuestCounterCount * 4
	const limit = sst1.MaxSwaps*bytes + 11 // decimal uint32 receipt and newline
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	n := len(raw) / bytes
	if n < 3 || len(raw) > limit {
		return fmt.Errorf("invalid FES4 receipt size")
	}
	var prev, cur guestBank
	var frames []map[string]uint32
	var markers [][3]uint32
	var total, cpu, instructions uint64
	intervals := make(map[uint32]int)
	const cpuPerMS = 125000
	var posted, presented uint64
	var sumDelay, peakDelay float64
	var peakFrame int
	var peakCPU uint32
	var setup int
	for i := 0; i < n; i++ {
		for j := range cur {
			cur[j] = binary.LittleEndian.Uint32(raw[4*j:])
		}
		raw = raw[bytes:]
		if cur[22] != uint32(i+1) || cur[21] <= prev[21] {
			return fmt.Errorf("invalid presentation sequence at swap %d", i+1)
		}
		if cur[23] == 0 {
			if prev[23] != 0 || guestCounters(cur[sst1.CounterCount:]) != (guestCounters{}) {
				return fmt.Errorf("unexpected setup at swap %d", i+1)
			}
			setup++
			prev = cur
			continue
		}
		if setup == 0 {
			return fmt.Errorf("no setup swaps")
		}
		frame, err := guestDelta(prev, cur)
		if err != nil {
			return err
		}
		markers = append(markers, [3]uint32{frame["posts"], cur[32], cur[33]})
		// Both markers count from the last setup swap. Include the
		// untimed draw in the position, but exclude it from statistics.
		// The CPU starts after the setup swap, so this estimate also
		// includes launch delay and any drift between the two clocks.
		posted += uint64(frame["cpu_cycles"])
		presented += uint64(frame["cycles"])
		if cur[23] > 1 {
			delay := float64(presented*machineDiv)/machineKHz - float64(posted)/cpuPerMS
			sumDelay += delay
			if len(frames) == 0 || delay > peakDelay {
				peakFrame, peakDelay = len(frames)+1, delay
			}
			// Sum the modular differences. The CPU clock wraps in 34.36 s.
			total += uint64(frame["cycles"])
			intervals[frame["cycles"]]++
			cpu += uint64(frame["cpu_cycles"])
			instructions += uint64(frame["instructions"])
			peakCPU = max(peakCPU, frame["cpu_cycles"])
			frames = append(frames, frame)
		}
		prev = cur
	}
	if len(frames) == 0 || string(raw) != strconv.FormatUint(uint64(cur[21]), 10)+"\n" {
		return fmt.Errorf("missing timed frames or wrong receipt")
	}

	if reference != nil {
		if err := checkReference(reference, start, markers); err != nil {
			return err
		}
	}
	return json.NewEncoder(out).Encode(map[string]any{
		"reference_checked": reference != nil,
		"post_to_swap_estimate": map[string]any{
			"mean_ms": sumDelay / float64(len(frames)), "peak_ms": peakDelay, "peak_frame": peakFrame,
		},
		"setup_swaps": setup, "steady_frames": len(frames), "steady_writes": cur[31] - markers[0][0],
		"steady_instructions": instructions, "interval_cycles": intervals,
		"fps": float64(len(frames)) * (machineKHz * 1000) / (float64(total) * machineDiv), "dma_work": dmaWork(frames),
		"cpu_mean_ms": float64(cpu) / (float64(len(frames)) * cpuPerMS), "cpu_peak_ms": float64(peakCPU) / cpuPerMS,
		"cpu_without_post_wait": summarizeWork(frames, "cpu_cycles", "post_wait", cpuPerMS, 1),
		"samples":               frames, "guest_markers": markers,
	})
}
