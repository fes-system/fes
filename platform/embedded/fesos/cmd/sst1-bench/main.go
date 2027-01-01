//go:build linux

// SPDX-License-Identifier: GPL-3.0-or-later
// sst1-bench times the final swaps of a private capture already in RAM.
// It uses the same generation-bound receiver and wire protocol as live input.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

var names = [sst1.CounterCount]string{
	"cycles", "command_memory", "empty", "retrace", "front", "command", "clear", "drain", "setup",
	"writer", "z_miss", "filter", "sample", "scan", "texture_reads", "writes_pending",
	"request_stall", "write_beats", "read_beats", "read_busy", "scan_conflict", "records", "swaps",
}

type bank [sst1.CounterCount]uint32

func delta(start, end bank) (map[string]uint32, error) {
	values := make(map[string]uint32, len(names))
	var sum uint64
	for i, name := range names {
		v := end[i] - start[i]
		values[name] = v
		if i >= 1 && i <= 13 {
			sum += uint64(v)
		}
	}
	if sum != uint64(values["cycles"]) || sum == 0 {
		return nil, fmt.Errorf("invalid cycle partition")
	}
	return values, nil
}

const (
	defaultFrames = 40
	// Each 8-byte staged command arrives as a 12-byte BAR record.
	captureLimit = sst1.DMABytes / 8 * 12
	// Exact renderer frequency in kHz, shared by DMA and guest reports.
	machineKHz = 188000
	machineDiv = 3
)

type workSummary struct {
	MeanMS      float64 `json:"mean_ms"`
	PeakFrame   int     `json:"peak_frame"`
	PeakCycles  uint32  `json:"peak_cycles"`
	PeakMS      float64 `json:"peak_ms"`
	AtLeast16MS int     `json:"at_least_16_ms"`
}

// DMA snapshots bracket commits. Keep FIFO starvation and all memory
// stalls in the budget. Only the wait for the requested retrace is idle.
func dmaWork(samples []map[string]uint32) workSummary {
	return summarizeWork(samples, "cycles", "retrace", machineKHz, machineDiv)
}

// Keep the clock ratio exact at the 16 ms boundary for both processors.
func summarizeWork(samples []map[string]uint32, elapsed, idle string, clockKHz, divisor uint64) workSummary {
	var result workSummary
	var sum uint64
	for i, s := range samples {
		cycles := s[elapsed] - s[idle]
		sum += uint64(cycles)
		if i == 0 || cycles > result.PeakCycles {
			result.PeakFrame = i + 1
			result.PeakCycles = cycles
		}
		if uint64(cycles)*divisor >= 16*clockKHz {
			result.AtLeast16MS++
		}
	}
	result.PeakMS = float64(result.PeakCycles) * float64(divisor) / float64(clockKHz)
	if len(samples) != 0 {
		result.MeanMS = float64(sum*divisor) / float64(clockKHz*uint64(len(samples)))
	}
	return result
}

func isSwap(a uint32) bool {
	return a < 0x400000 && a&1023 == 0x128 && (a&0x3c00 == 0 || a&0x400 != 0)
}

// At maximum size the receiver and its sealed staging object already
// need 64 MiB apiece. Read directly into one buffer. Leave enough room
// for ReadFrom's final read and one byte to detect an oversized input.
func readCapture(r io.Reader, limit int) ([]byte, error) {
	var data bytes.Buffer
	data.Grow(limit + 1 + bytes.MinRead)
	if _, err := data.ReadFrom(io.LimitReader(r, int64(limit)+1)); err != nil {
		return nil, err
	}
	if data.Len() > limit {
		return nil, fmt.Errorf("capture exceeds %d bytes", limit)
	}
	return data.Bytes(), nil
}

func split(data []byte, frames int) ([]int, error) {
	if len(data)%12 != 0 {
		return nil, fmt.Errorf("truncated capture")
	}
	if frames <= 0 || frames >= len(data)/12 {
		return nil, fmt.Errorf("need at least %d swaps ending at EOF", frames+1)
	}
	// The receiver validates the full stream. We only need the start
	// and end offsets of the last requested intervals.
	ends := make([]int, frames+1)
	left := len(ends)
	for i := len(data) - 12; i >= 0 && left > 0; i -= 12 {
		if isSwap(binary.LittleEndian.Uint32(data[i:])) {
			left--
			ends[left] = i + 12
		}
	}
	if left != 0 || ends[frames] != len(data) {
		return nil, fmt.Errorf("need at least %d swaps ending at EOF", frames+1)
	}
	return ends, nil
}

func post(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n := min(len(b), sst1.Capacity*12)
		if err := binary.Write(w, binary.LittleEndian, uint32(n/12)); err != nil {
			return err
		}
		if _, err := w.Write(b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "guest" {
		if len(args) == 1 {
			return reportGuest(os.Stdin, os.Stdout, nil, 0)
		}
		if len(args) != 3 {
			return fmt.Errorf("usage: sst1-bench guest [REFERENCE.bar CHECKPOINT_SWAP] < receipt.bin")
		}
		start, err := strconv.Atoi(args[2])
		if err != nil || start < 2 {
			return fmt.Errorf("invalid checkpoint swap")
		}
		ref, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer ref.Close()
		return reportGuest(os.Stdin, os.Stdout, bufio.NewReaderSize(ref, 128*1024), start)
	}
	dma := len(args) >= 3 && args[2] == "dma"
	frames := defaultFrames
	if dma && len(args) == 4 {
		n, err := strconv.Atoi(args[3])
		if err != nil || n < 1 || n >= sst1.MaxSwaps {
			return fmt.Errorf("invalid DMA interval")
		}
		frames = n
	} else if len(args) != 2 && !(len(args) == 3 && (args[2] == "profile" || dma)) {
		return fmt.Errorf("usage: sst1-bench RECEIVER GENERATION [profile | dma [FRAMES]] < capture.bar\n       sst1-bench guest [REFERENCE.bar CHECKPOINT_SWAP] < receipt.bin")
	}
	data, err := readCapture(os.Stdin, captureLimit)
	if err != nil {
		return err
	}
	ends, err := split(data, frames)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1])
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	cut := ends[0]
	if dma {
		if _, err = io.WriteString(in, "FES3"); err != nil {
			return err
		}
		if err = binary.Write(in, binary.LittleEndian, uint32(len(data)/12)); err != nil {
			return err
		}
		if _, err = in.Write(data); err != nil {
			return err
		}
	} else {
		if _, err = io.WriteString(in, "FES2"); err != nil {
			return err
		}
		if err = post(in, data[:cut]); err != nil {
			return err
		}
	}
	snapshots := 0
	snapshot := func() (bank, error) {
		var b bank
		if !dma {
			if err := binary.Write(in, binary.LittleEndian, uint32(sst1.SnapshotRequest)); err != nil {
				return b, err
			}
		}
		if err := binary.Read(out, binary.LittleEndian, &b); err != nil {
			return b, fmt.Errorf("read receiver snapshot %d: %w", snapshots+1, err)
		}
		snapshots++
		return b, nil
	}
	before, err := snapshot()
	if err != nil {
		return err
	}
	if dma {
		// Skip all setup swaps before the timed interval. The receiver
		// checks the exact record boundary of every sample, including setup.
		for before[21] < uint32(cut/12) {
			before, err = snapshot()
			if err != nil {
				return err
			}
		}
		if before[21] != uint32(cut/12) {
			return fmt.Errorf("missing start snapshot")
		}
	}
	mark := time.Now()
	var samples []map[string]uint32
	var after bank
	if dma || len(args) == 3 {
		prev := before
		for i, end := range ends[1:] {
			if !dma {
				if err = post(in, data[ends[i]:end]); err != nil {
					return err
				}
			}
			next, e := snapshot()
			if e != nil {
				return e
			}
			d, e := delta(prev, next)
			if e != nil {
				return e
			}
			if d["swaps"] != 1 || d["records"] != uint32((end-ends[i])/12) {
				return fmt.Errorf("wrong frame %d counts", i)
			}
			samples = append(samples, d)
			prev = next
		}
		after = prev
	} else {
		if err = post(in, data[cut:]); err != nil {
			return err
		}
		after, err = snapshot()
		if err != nil {
			return err
		}
	}
	elapsed := time.Since(mark)
	// At 188/3 MHz a full 32-bit revolution takes over 68 seconds.
	if elapsed >= 65*time.Second {
		return fmt.Errorf("counter interval too long")
	}
	totals, err := delta(before, after)
	if err != nil {
		return err
	}
	if totals["swaps"] != uint32(frames) || totals["records"] != uint32((len(data)-cut)/12) {
		return fmt.Errorf("wrong interval counts")
	}
	if !dma {
		if err = binary.Write(in, binary.LittleEndian, uint32(0)); err != nil {
			return err
		}
	}
	if err = in.Close(); err != nil {
		return err
	}
	receipt, err := bufio.NewReader(io.LimitReader(out, 32)).ReadString('\n')
	if err != nil {
		return fmt.Errorf("read receiver receipt after %d snapshots: %w", snapshots, err)
	}
	if err = cmd.Wait(); err != nil {
		return err
	}
	if receipt != strconv.Itoa(len(data)/12)+"\n" {
		return fmt.Errorf("wrong receipt")
	}
	report := map[string]any{
		"writes": len(data) / 12, "steady_writes": totals["records"], "steady_frames": frames,
		"dma": dma, "steady_s": elapsed.Seconds(), "totals": totals, "samples": samples,
	}
	if dma {
		report["dma_work"] = dmaWork(samples)
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
