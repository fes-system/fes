//go:build linux

// SPDX-License-Identifier: GPL-3.0-or-later
// sst1-bench times the last 40 swaps of a private capture already in RAM.
// It uses the same generation-bound receiver and wire protocol as live input.
package main

import (
	"bufio"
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
	var sum uint32
	for i, name := range names {
		v := end[i] - start[i]
		values[name] = v
		if i >= 1 && i <= 13 {
			sum += v
		}
	}
	if sum != values["cycles"] || sum == 0 {
		return nil, fmt.Errorf("invalid cycle partition")
	}
	return values, nil
}

const frames = 40

func split(data []byte) ([]int, error) {
	if len(data)%12 != 0 {
		return nil, fmt.Errorf("truncated capture")
	}
	var ends []int
	for i := 0; i < len(data); i += 12 {
		a := binary.LittleEndian.Uint32(data[i:])
		if a < 0x400000 && a&1023 == 0x128 && (a&0x3c00 == 0 || a&0x400 != 0) {
			ends = append(ends, i+12)
		}
	}
	if len(ends) <= frames || ends[len(ends)-1] != len(data) {
		return nil, fmt.Errorf("need at least 41 swaps ending at EOF")
	}
	return ends[len(ends)-frames-1:], nil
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
	if len(args) != 2 && !(len(args) == 3 && args[2] == "profile") {
		return fmt.Errorf("usage: sst1-bench RECEIVER GENERATION [profile] < capture.bar")
	}
	const limit = 96 << 20
	data, err := io.ReadAll(io.LimitReader(os.Stdin, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return fmt.Errorf("capture exceeds 96 MiB")
	}
	ends, err := split(data)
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
	if _, err = io.WriteString(in, "FES2"); err != nil {
		return err
	}
	cut := ends[0]
	if err = post(in, data[:cut]); err != nil {
		return err
	}
	snapshot := func() (bank, error) {
		var b bank
		if err := binary.Write(in, binary.LittleEndian, uint32(sst1.SnapshotRequest)); err != nil {
			return b, err
		}
		err := binary.Read(out, binary.LittleEndian, &b)
		return b, err
	}
	before, err := snapshot()
	if err != nil {
		return err
	}
	mark := time.Now()
	var samples []map[string]uint32
	var after bank
	if len(args) == 3 {
		prev := before
		for i, end := range ends[1:] {
			if err = post(in, data[ends[i]:end]); err != nil {
				return err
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
	// At 470/9 MHz a full 32-bit revolution takes over 82 seconds.
	if elapsed >= 80*time.Second {
		return fmt.Errorf("counter interval too long")
	}
	totals, err := delta(before, after)
	if err != nil {
		return err
	}
	if totals["swaps"] != frames || totals["records"] != uint32((len(data)-cut)/12) {
		return fmt.Errorf("wrong interval counts")
	}
	if err = binary.Write(in, binary.LittleEndian, uint32(0)); err != nil {
		return err
	}
	if err = in.Close(); err != nil {
		return err
	}
	receipt, err := bufio.NewReader(io.LimitReader(out, 32)).ReadString('\n')
	if err != nil {
		return err
	}
	if err = cmd.Wait(); err != nil {
		return err
	}
	if receipt != strconv.Itoa(len(data)/12)+"\n" {
		return fmt.Errorf("wrong receipt")
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"writes": len(data) / 12, "steady_writes": totals["records"], "steady_frames": frames,
		"steady_s": elapsed.Seconds(), "totals": totals, "samples": samples,
	})
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
