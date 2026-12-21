// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/dreamcast"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

// The CPU-HDMI Dreamcast places GD-ROM after the HPS window CSR. Reads
// and writes at the same offset select different hardware registers.
const (
	dreamcastBase = 0x20010440
	dreamcastSpan = 0x40
	dcDriveStatus = 0x04
	dcBootID      = 0x10
	dcBootRead    = 0x18
	dcCursor      = 0x34
	dcData        = 0x38
	dcPad         = 0x3c
	dcStatus      = 4
	dcCommand     = 8
	dcClearStatus = 24
	dcFirmware    = 0x00800000
	dcReady       = 1
	dcRunning     = 2
	dcFault       = 4
	dcClaim       = 0x434c414d
	dcClear       = 0x434c5221
	dcCleared     = 0x57524102
	dcRun         = 0x52554e21
	dcStop        = 0x53544f50
)

type dreamcastBatchPlatform interface {
	WithDreamcastBatch(uint64, func(computer.IO) error) error
}

// Keep the signed stick in the circular range of a Maple pad. The FPGA
// applies the active-low conversion when handling the guest's GETCOND.
func dreamcastInput(mask uint16, stick [2]int8) uint32 {
	x, y := int(stick[0]), int(stick[1])
	if radius := math.Sqrt(float64(x*x + y*y)); radius > 128 {
		x = int(math.Round(float64(x) * 128 / radius))
		y = int(math.Round(float64(y) * 128 / radius))
	}
	var keys uint32
	for bit, maple := range [...]uint32{16, 32, 64, 128, 4, 2, 0, 8, 1024, 512} {
		if mask&(1<<bit) != 0 {
			keys |= maple
		}
	}
	return keys | uint32(uint8(x))<<16 | uint32(uint8(y))<<24
}

// All access to the shared boot cursor, pad and GD-ROM interface is
// serialized by computerIO. Lost ownership or uncertain MMIO retires it.
// A media/protocol fault still permits an independently checked STOP.
type dreamcastSession struct {
	batch       func(func(computer.IO) error) error
	progress    dreamcastProgress
	physicalPad uint32 // pad fields are serialized by batch
	tapPad      uint32
	releaseAt   time.Time
	claimed     bool
	cancel      context.CancelFunc
	done        chan struct{}
	closeTracks func() error
	stopOnce    sync.Once
	stopErr     error
	fault       error // readable only after done
}

func identifyDreamcast(port *computerIO, buildID string) (*dreamcastSession, error) {
	words, err := BuildWords(buildID)
	if err != nil {
		return nil, err
	}
	if !port.standardScanout || port.base != dreamcastBase {
		return nil, errors.New("Dreamcast requires the fixed DE25 CPU HDMI aperture")
	}
	run := func(base uint64, use func(computer.IO) error) error {
		return use(scanoutCPUIO{cpu: port.cpu, base: base})
	}
	if board, ok := port.cpu.(dreamcastBatchPlatform); ok {
		run = board.WithDreamcastBatch
	}
	d := &dreamcastSession{batch: func(use func(computer.IO) error) error {
		return port.withBatch(false, use, run)
	}}
	err = d.batch(func(bus computer.IO) error {
		if err := scanout.CheckSessionIdentity(scanoutCPUIO{cpu: port.cpu, base: uploadShellScanoutCPUBase}, words); err != nil {
			return err
		}
		// EL3 opens the data bridge before the loader is claimed. At this
		// boundary the capture writer must already be held and drained,
		// with no outstanding window grant or drive request.
		window := scanoutCPUIO{cpu: port.cpu, base: dreamcastBase - uint64(cg.FesDe25HpsWindowControlSpan)}
		if err := dcExpect(window, cg.FesDe25HpsWindowIdOffset, cg.FesDe25HpsWindowIdentity); err != nil {
			return err
		}
		if err := dcExpect(window, cg.FesDe25HpsWindowVersionOffset, cg.FesDe25HpsWindowVersion); err != nil {
			return err
		}
		if err := dcExpect(window, cg.FesDe25HpsWindowStatusOffset, cg.FesDe25HpsWindowStatusHeld|cg.FesDe25HpsWindowStatusDrained); err != nil {
			return err
		}
		if err := dcExpect(window, cg.FesDe25HpsWindowFaultOffset, 0); err != nil {
			return err
		}
		if err := dcExpect(bus, 0, 0x44434731); err != nil {
			return err
		}
		status, err := bus.Read32(dcDriveStatus)
		if err != nil {
			return err
		}
		if status&15 != 8 { // native AICA, no DMA, request or RUN
			return fmt.Errorf("Dreamcast drive not held with native AICA, status %#x", status)
		}
		return dcExpect(bus, dcBootID, 0x44434231)
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

func dcExpect(bus computer.IO, offset, want uint32) error {
	v, err := bus.Read32(offset)
	if err != nil {
		return err
	}
	if v != want {
		return fmt.Errorf("Dreamcast mailbox %#x got %#x want %#x", offset, v, want)
	}
	return nil
}

func (d *dreamcastSession) write(offset, value uint32) error {
	return d.batch(func(bus computer.IO) error { return bus.Write32(offset, value) })
}

// A local UART tap is a short-lived addition to the live pad. Its release
// runs on the media loop so it cannot outlive this core or replace newer
// controller input.
func (d *dreamcastSession) pad(value uint32, tap *dreamcastProgress) error {
	return d.batch(func(bus computer.IO) error {
		if tap != nil {
			*tap = d.progress
			d.tapPad = value
			d.releaseAt = time.Now().Add(300 * time.Millisecond)
		} else {
			d.physicalPad = value
		}
		return bus.Write32(dcPad, d.physicalPad|d.tapPad)
	})
}

func (d *dreamcastSession) command(value uint32) error {
	return d.batch(func(bus computer.IO) error {
		if err := bus.Write32(dcCursor, dcCommand); err != nil {
			return err
		}
		return bus.Write32(dcData, value)
	})
}

// STOP may retire a held core with a sticky memory fault. A new boot,
// CLEAR, RUN and all live status probes require a healthy memory system.
func (d *dreamcastSession) wait(ctx context.Context, address, want uint32, stopping bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.write(dcCursor, address); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var status uint32
		if err := d.batch(func(bus computer.IO) error {
			v, err := bus.Read32(dcBootRead)
			status = v
			return err
		}); err != nil {
			return err
		}
		if stopping {
			status &^= dcFault
		}
		if status == want {
			return nil
		}
		if status == 0xffffffff || address == dcStatus && (status&dcFault != 0 || stopping && status != dcReady|dcRunning) || address == dcClearStatus && status == 0x57524103 {
			return fmt.Errorf("Dreamcast loader fault at %#x, status %#x", address, status)
		}
		time.Sleep(time.Millisecond)
	}
}

func (d *dreamcastSession) install(ctx context.Context, firmware []byte) error {
	if d.claimed || len(firmware) != dc.BIOSSize+dc.FlashSize {
		return errors.New("invalid Dreamcast boot image or already claimed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.batch(func(bus computer.IO) error {
		if err := bus.Write32(dcCursor, dcClaim); err != nil {
			return err
		}
		return dcExpect(bus, dcBootID, 0xc4434231)
	}); err != nil {
		return err
	}
	d.claimed = true
	if err := d.wait(ctx, dcStatus, dcReady, false); err != nil {
		return err
	}
	if err := d.command(dcClear); err != nil {
		return err
	}
	if err := d.wait(ctx, dcClearStatus, dcCleared, false); err != nil {
		return err
	}
	for _, verify := range []bool{false, true} {
		if err := d.write(dcCursor, dcFirmware); err != nil {
			return err
		}
		// The loader auto-increments this cursor only for firmware.
		for start := 0; start < len(firmware); start += 4096 {
			if err := ctx.Err(); err != nil {
				return err
			}
			var mismatch error
			err := d.batch(func(bus computer.IO) error {
				for at := start; at < start+4096; at += 4 {
					word := binary.LittleEndian.Uint32(firmware[at:])
					if !verify {
						if err := bus.Write32(dcData, word); err != nil {
							return err
						}
					} else {
						got, err := bus.Read32(dcBootRead)
						if err != nil {
							return err
						}
						if got != word {
							mismatch = fmt.Errorf("Dreamcast firmware readback mismatch at %#x", at)
							break
						}
					}
				}
				return nil
			})
			if err != nil || mismatch != nil {
				return errors.Join(err, mismatch)
			}
		}
	}
	return d.wait(ctx, dcStatus, dcReady, false)
}

func (d *dreamcastSession) start(ctx context.Context, drive *dreamcast.Drive) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !d.claimed || drive == nil || d.done != nil {
		return errors.New("Dreamcast drive is not prepared")
	}
	if err := d.write(dcPad, 0); err != nil {
		return err
	}
	if err := d.command(dcRun); err != nil {
		return err
	}
	if err := d.wait(ctx, dcStatus, dcReady|dcRunning, false); err != nil {
		return err
	}
	worker, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.done = make(chan struct{})
	go func() {
		defer close(d.done)
		d.fault = d.serve(worker, drive)
	}()
	return nil
}

// Updated and copied only under the mailbox batch lock. Serial reporting
// uses the last completed batch and never makes a second drive request.
type dreamcastProgress struct {
	dreamcast.Progress
	maxBatch, maxGap     time.Duration
	batches, expired     uint64
	work, between, yield time.Duration
	storage              dreamcastStorageStats
}

func (d *dreamcastSession) serve(ctx context.Context, drive *dreamcast.Drive) error {
	start := time.Now()
	next, end := start, start
	var fault error
	var yielded time.Duration

	// Use a single callback for the entire session. Each batch still opens
	// and verifies its own mapping and bridge ownership at both ends.
	poll := func(bus computer.IO) error {
		begin := time.Now()
		p := &d.progress
		gap := begin.Sub(end)
		p.maxGap = max(p.maxGap, gap)
		p.between += gap
		p.yield += yielded

		// During a long read the guest consumes one 32-bit word per
		// handshake. Keep servicing it for up to eight 2 KiB sectors
		// or one half of a 60 Hz field. A blocked or idle drive hands
		// the CPU back much earlier. Check Stop before each new poll.
		for i := 0; i < 4096 && ctx.Err() == nil; i++ {
			now := time.Now()
			if i != 0 && now.Sub(begin) >= 8*time.Millisecond {
				p.expired++
				break
			}
			if !now.Before(next) {
				if d.tapPad != 0 && !now.Before(d.releaseAt) {
					if err := bus.Write32(dcPad, d.physicalPad); err != nil {
						return err
					}
					d.tapPad = 0
				}
				if err := bus.Write32(dcCursor, dcStatus); err != nil {
					return err
				}
				status, err := bus.Read32(dcBootRead)
				if err != nil {
					return err
				}
				if status != dcReady|dcRunning {
					fault = fmt.Errorf("Dreamcast stopped, status %#x", status)
					break
				}
				next = now.Add(5 * time.Millisecond)
			}
			if fault = drive.Poll(bus, uint64(now.Sub(start))/5); fault != nil {
				break
			}
			if i == 127 {
				state := drive.Progress()
				if state.Consumed == p.Consumed && state.Transactions == p.Transactions {
					break
				}
			}
		}
		end = time.Now()
		p.batches++
		p.maxBatch = max(p.maxBatch, end.Sub(begin))
		p.work += end.Sub(begin)
		p.Progress = drive.Progress()
		return nil
	}
	for ctx.Err() == nil {
		if err := d.batch(poll); err != nil || fault != nil {
			return errors.Join(err, fault)
		}
		before := time.Now()
		runtime.Gosched()
		yielded = time.Since(before)
	}
	return nil
}

func (d *dreamcastSession) stop(ctx context.Context) error {
	d.stopOnce.Do(func() {
		if d.cancel != nil {
			d.cancel()
			select {
			case <-d.done:
			case <-ctx.Done():
				d.stopErr = ctx.Err()
				return
			}
		}
		if d.claimed {
			d.stopErr = d.write(dcPad, 0)
			if d.stopErr == nil {
				d.stopErr = d.command(dcStop)
			}
			if d.stopErr == nil {
				d.stopErr = d.wait(ctx, dcStatus, dcReady, true)
			}
		}
		if d.closeTracks != nil {
			d.stopErr = errors.Join(d.stopErr, d.closeTracks())
		}
	})
	return d.stopErr
}

func (p *programService) startDreamcast(ctx context.Context, view ProgramServiceStatus, program *selectedProgram, o ProgramFetchObservation) (ProgramFetchObservation, error) {
	start := p.limits.Now()
	d := p.computer.dreamcast
	if d == nil || program.disc == nil || !program.hasHPSWindow {
		return o, errors.New("Dreamcast preflight incomplete")
	}
	drive, closeTracks, err := program.disc.open(ctx, p.store, &d.progress.storage)
	if err != nil {
		return o, err
	}
	d.closeTracks = closeTracks
	if err = d.install(ctx, program.firmware); err != nil {
		return o, err
	}
	program.firmware = nil
	p.window, err = p.hpsWindowOpen(ctx, o.Generation, uint64(cg.FesDe25HpsWindowSpan))
	if err != nil {
		return o, err
	}
	slots, err := p.window.GrantSlice(cpuhdmi.CaptureWindowOffset, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes)
	if err != nil {
		return o, err
	}
	clear(slots)
	p.window.Barrier()
	p.cpuHdmi.mu.Lock()
	err = p.startCpuHdmiLocked(ctx, view, false, cpuhdmi.DefaultConfig())
	p.cpuHdmi.mu.Unlock()
	if err != nil {
		return o, err
	}
	if err = d.start(ctx, drive); err != nil {
		return o, err
	}
	// The DCB1 loader confirms RUN. It does not expose a fetch counter.
	o.Scope = "nano-dreamcast-run-v1"
	o.ElapsedNS = int64(p.limits.Now().Sub(start))
	o.LimitNS = int64(30 * time.Second)
	return o, nil
}
