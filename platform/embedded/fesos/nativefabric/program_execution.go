// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/metrics"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
)

var ErrProgramExecution = errors.New("native program service: instruction-fetch observation failed")

// ProgramFetchObservation records bus fetches, not retired instructions,
// emulation fidelity, video or permission to activate another package.
// All fields are values; callers cannot mutate the service's saved evidence.
type ProgramFetchObservation struct {
	Scope             string                 `json:"scope"`
	Owner             uint64                 `json:"owner"`
	Generation        uint64                 `json:"generation"`
	PackageID         string                 `json:"package_id"`
	BuildID           string                 `json:"build_id"`
	Before            computer.FetchActivity `json:"before"`
	Held              computer.FetchActivity `json:"held"`
	Running           computer.FetchActivity `json:"running"`
	Delta             uint32                 `json:"delta"`
	Polls             uint32                 `json:"polls"`
	ElapsedNS         int64                  `json:"elapsed_ns"`
	LimitNS           int64                  `json:"limit_ns"`
	FirmwareBytes     uint32                 `json:"firmware_bytes,omitempty"`
	FirmwareElapsedNS int64                  `json:"firmware_elapsed_ns,omitempty"`
	FirmwareLimitNS   int64                  `json:"firmware_limit_ns,omitempty"`
	TapeBytes         uint32                 `json:"tape_bytes,omitempty"`
	TapeElapsedNS     int64                  `json:"tape_elapsed_ns,omitempty"`
	TapeLimitNS       int64                  `json:"tape_limit_ns,omitempty"`
	DiskBytes         uint32                 `json:"disk_bytes,omitempty"`
	DiskElapsedNS     int64                  `json:"disk_elapsed_ns,omitempty"`
	DiskLimitNS       int64                  `json:"disk_limit_ns,omitempty"`
	ControlElapsedNS  int64                  `json:"control_elapsed_ns,omitempty"`
}

// FetchObservation returns saved evidence only for this running generation.
// It performs no IO and never substitutes for a live ownership check.
func (s *ProgramService) FetchObservation() (ProgramFetchObservation, bool) {
	if s == nil || s.state == nil {
		return ProgramFetchObservation{}, false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	o, v := p.execution, p.view
	ok := v.State == ProgramRunning && !v.Held && o.Generation == v.Generation && o.Owner == v.Owner &&
		(o.Delta > 0 || (o.Scope == "nano-de25-standard-fetch-v1" && o.Polls > 0)) &&
		o.PackageID == v.Identity.PackageID && o.BuildID == v.Identity.BuildID
	if !ok {
		return ProgramFetchObservation{}, false
	}
	return o, true
}

// Caller holds operation. The entire Hold/two samples/Run/progress sequence
// shares the existing control-time limit, excluding separately bounded standard
// ROM and media transfers. ElapsedNS remains total wall time. Each IO retains live
// CSR/bridge/mapping guards. No uncertain command is replayed.
func (p *programService) startExecution(ctx context.Context, view ProgramServiceStatus, controlDeadline time.Time) (ProgramFetchObservation, error) {
	o := ProgramFetchObservation{Scope: "nano-computer-fetch-v1", Owner: view.Owner, Generation: view.Generation, PackageID: view.Identity.PackageID, BuildID: view.Identity.BuildID, LimitNS: int64(p.limits.Timeout)}
	var program *selectedProgram
	if p.plan != nil && p.plan.state != nil {
		program = p.plan.state.program
	}
	if program != nil && program.dreamcast {
		return p.startDreamcast(ctx, view, program, o)
	}
	upload := program != nil && program.role.isUploadShell()
	misterShell := program != nil && program.misterShell
	standard := program != nil && program.standardCore && !misterShell
	hasFirmware := program != nil && ((!standard && upload) || program.hasFirmware)
	c64 := upload && !standard && program.identity.ProgrammingProfile == c64Profile
	if standard {
		o.Scope = "nano-de25-standard-fetch-v1"
	} else if c64 {
		o.Scope = "nano-c64-fetch-v1"
	} else if upload {
		o.Scope = "nano-spectrum48-fetch-v1"
	}
	if !standard && c64 && len(program.disk) != 0 {
		o.Scope = "nano-c64-fetch-d64-v1"
		o.DiskBytes = uint32(len(program.disk))
		budget, err := computer.C64DiskTransferBudget(len(program.disk), p.limits.Timeout)
		if err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		o.DiskLimitNS = int64(budget)
		o.LimitNS += o.DiskLimitNS
	}
	if !standard && program != nil && len(program.tape) != 0 {
		o.Scope = "nano-computer-fetch-tape-v1"
		tapeBudget := computer.TapeTransferBudget
		if upload {
			o.Scope = "nano-spectrum48-fetch-tape-v1"
			tapeBudget = computer.SpectrumTapeTransferBudget
		}
		o.TapeBytes = uint32(len(program.tape))
		budget, err := tapeBudget(int(o.TapeBytes), p.limits.Timeout)
		if err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		o.TapeLimitNS = int64(budget)
		o.LimitNS += o.TapeLimitNS
	}
	if standard {
		if len(program.tape) != 0 {
			o.TapeBytes = uint32(len(program.tape))
			budget, err := standardMediaTransferBudget(program.media0Format, len(program.tape), p.limits.Timeout)
			if err != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
			}
			o.TapeLimitNS = int64(budget)
			o.LimitNS += o.TapeLimitNS
		}
		if len(program.disk) != 0 {
			o.DiskBytes = uint32(len(program.disk))
			budget, err := standardMediaTransferBudget(program.media1Format, len(program.disk), p.limits.Timeout)
			if err != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
			}
			o.DiskLimitNS = int64(budget)
			o.LimitNS += o.DiskLimitNS
		}
		if program.media0Format == packagestore.C64DiskFormat || program.media1Format == packagestore.C64TapeFormat {
			o.TapeBytes, o.DiskBytes = o.DiskBytes, o.TapeBytes
			o.TapeLimitNS, o.DiskLimitNS = o.DiskLimitNS, o.TapeLimitNS
		}
	}
	start := p.limits.Now()
	last := start
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := p.limits.Now()
		control := now.Sub(start) - time.Duration(o.FirmwareElapsedNS+o.TapeElapsedNS+o.DiskElapsedNS)
		if now.Before(last) || (o.DiskBytes != 0 || o.FirmwareBytes != 0) && !now.Before(controlDeadline) ||
			control >= p.limits.Timeout {
			return fmt.Errorf("%w: elapsed=%s control=%s limit=%s firmware=%s", computer.ErrLimit, now.Sub(start), control, p.limits.Timeout, time.Duration(o.FirmwareElapsedNS))
		}
		last = now
		return nil
	}
	run := func(call func() error) error {
		if err := check(); err != nil {
			return err
		}
		if err := call(); err != nil {
			return err
		}
		return check()
	}
	if m := p.computer.MisterShell(); m != nil {
		return p.startMisterShellExecution(ctx, view, program, m, &o, start, &last)
	}
	if v2 := p.computer.CoreV2(); v2 != nil {
		return p.startCoreV2Execution(ctx, program, v2, &o, start, &last)
	}
	c := p.computer.Computer()
	startStep("hold")
	if err := run(func() error { return c.Hold(ctx) }); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	var sample func(*computer.FetchActivity) error
	if !standard {
		sample = func(dst *computer.FetchActivity) error {
			return run(func() error { var err error; *dst, err = c.Activity(ctx); return err })
		}
		if err := sample(&o.Before); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		p.limits.Yield()
		if err := sample(&o.Held); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		if o.Before != o.Held {
			return ProgramFetchObservation{}, fmt.Errorf("%w: fetches changed while held", ErrProgramExecution)
		}
	}
	if hasFirmware {
		if standard {
			budget, err := computer.StandardFirmwareBudget(len(program.firmware), p.limits.Timeout)
			if err != nil || int64(budget) > math.MaxInt64-o.LimitNS {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, computer.ErrArgument)
			}
			o.FirmwareBytes = uint32(len(program.firmware))
			o.FirmwareLimitNS = int64(budget)
			o.LimitNS += o.FirmwareLimitNS
			if err := check(); err != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
			}
			startStep(fmt.Sprintf("rom-upload bytes=%d", len(program.firmware)))
			if err := c.LoadInitialStandardFirmware(ctx, program.firmware); err != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
			}
			now := p.limits.Now()
			if now.Before(last) || now.Sub(last) >= budget {
				return ProgramFetchObservation{}, fmt.Errorf("%w: %w: firmware elapsed=%s limit=%s", ErrProgramExecution, computer.ErrLimit, now.Sub(last), budget)
			}
			o.FirmwareElapsedNS = int64(now.Sub(last))
			startStep(fmt.Sprintf("rom-uploaded elapsed=%s", now.Sub(last)))
			last = now
		} else if err := run(func() error { return c.LoadInitialFirmware(ctx, program.firmware) }); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		if sample != nil {
			var held computer.FetchActivity
			if err := sample(&held); err != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
			}
			if held != o.Held {
				return ProgramFetchObservation{}, fmt.Errorf("%w: fetches changed during held firmware upload", ErrProgramExecution)
			}
		}
		if o.TapeBytes != 0 || o.DiskBytes != 0 || standard {
			// Bind media/ATA/persistence setup to a fresh Hold acknowledgement after ROM commands.
			if err := run(func() error { return c.Hold(ctx) }); err != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
			}
		}
	}
	if standard {
		if err := p.setupStandardCore(ctx, controlDeadline, c, program, &o, &last, check, sample); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
	} else if o.DiskBytes != 0 || o.TapeBytes != 0 {
		// SD is contained. Only bytes privately retained and admitted before
		// configuration reach the existing CRC/ACK media transport. A failure
		// leaves execution held and retires the owner; no Run or replay follows.
		if err := check(); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		tapeStart := last
		loadTape := c.LoadInitialTape
		if upload {
			loadTape = c.LoadInitialSpectrumTape
		}
		load, image, budget := loadTape, program.tape, o.TapeLimitNS
		var err error
		if o.DiskBytes != 0 {
			budget = o.DiskLimitNS
			err = c.LoadInitialC64Disk(ctx, program.disk, controlDeadline)
		} else {
			err = load(ctx, image)
		}
		if err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		now := p.limits.Now()
		if now.Before(last) || now.Sub(tapeStart) >= time.Duration(budget) {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, computer.ErrLimit)
		}
		if o.DiskBytes != 0 {
			o.DiskElapsedNS = int64(now.Sub(tapeStart))
		} else {
			o.TapeElapsedNS = int64(now.Sub(tapeStart))
		}
		last = now
		if err := check(); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		var held computer.FetchActivity
		if err := sample(&held); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		if held != o.Held {
			return ProgramFetchObservation{}, fmt.Errorf("%w: fetches changed during held tape load", ErrProgramExecution)
		}
	}
	startStep("run")
	if err := run(func() error { return c.Run(ctx) }); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	startStep("running")
	if p.model3Loader != nil {
		saved := p.model3Saved
		p.model3Saved = nil
		if err := p.model3Loader.StartGuest(ctx, saved); err != nil {
			p.model3Loader = nil
			p.model3GameID = ""
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
	}
	if p.ndsLoader != nil {
		if err := p.ndsLoader.StartGuest(ctx); err != nil {
			p.ndsLoader = nil
			p.ndsGameID = ""
			p.ndsCardSHA256 = ""
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		canAutoHDMI := p.cpuHdmiBackendOpen != nil ||
			(p.loader != nil && p.loader.boot != nil && p.loader.boot.readerMemoryRegion != nil &&
				p.computer != nil && p.computer.port != nil && p.computer.port.want.ResetMask&scanoutDataBridgeResetBit == 0)
		if canAutoHDMI {
			cfg := cpuhdmi.DefaultConfig()
			cfg.NDSLayout = cpuhdmi.NDSLayoutStacked
			p.cpuHdmi.mu.Lock()
			hdmiErr := p.startCpuHdmiLocked(ctx, view, false, cfg)
			p.cpuHdmi.mu.Unlock()
			if hdmiErr != nil {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, hdmiErr)
			}
		}
	}
	if standard {
		o.Polls = 1
		o.ElapsedNS = int64(last.Sub(start))
		if o.FirmwareBytes != 0 || o.TapeBytes != 0 || o.DiskBytes != 0 {
			o.ControlElapsedNS = o.ElapsedNS - o.FirmwareElapsedNS - o.TapeElapsedNS - o.DiskElapsedNS
		}
		return o, nil
	}
	for poll := uint32(0); poll < p.limits.MaxPolls; poll++ {
		o.Polls = poll + 1
		if err := sample(&o.Running); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		o.Delta = o.Running.Cycles - o.Held.Cycles
		if o.Delta > math.MaxUint32/2 {
			return ProgramFetchObservation{}, fmt.Errorf("%w: counter moved backwards or reset", ErrProgramExecution)
		}
		if o.Delta != 0 {
			o.ElapsedNS = int64(last.Sub(start))
			if o.TapeBytes != 0 || o.DiskBytes != 0 {
				o.ControlElapsedNS = o.ElapsedNS - o.TapeElapsedNS - o.DiskElapsedNS
			}
			return o, nil
		}
		p.limits.Yield()
	}
	return ProgramFetchObservation{}, fmt.Errorf("%w: no progress after %d observations", ErrProgramExecution, p.limits.MaxPolls)
}

func (p *programService) startMisterShellExecution(
	ctx context.Context,
	view ProgramServiceStatus,
	program *selectedProgram,
	m *mistershell.Driver,
	o *ProgramFetchObservation,
	start time.Time,
	last *time.Time,
) (ProgramFetchObservation, error) {
	if program != nil && program.hasHPSWindow {
		if p.hpsWindowOpen == nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, errors.New("native program service: HPS window opener required for DE25 MiSTer shell"))
		}
		win, err := p.hpsWindowOpen(ctx, o.Generation, uint64(cg.FesDe25HpsWindowSpan))
		if err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		p.window = win
		p.attachAudioPCM1(win)
		span := min(win.Config().Span, uint64(64<<10))
		if err := win.ZeroGuestMemory(0, span); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
	}
	if err := p.openCoherentArenaWhileHeld(ctx, program, o.Generation); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	p.misterLastAnalog = [4][2]int8{}
	p.misterKeyboard.Reset()
	p.misterKeyboardPending.Store(false)
	if err := m.SetButtons(ctx, 0); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	if err := p.applyMisterOptions(ctx, m, view.Identity.PackageID, false); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	if err := m.Start(ctx); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	if err := m.WaitVideoReady(ctx); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	if program != nil && len(program.tape) > 0 {
		mediaStart := p.limits.Now()
		if err := m.LoadMedia(ctx, program.tape); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		now := p.limits.Now()
		if now.Before(mediaStart) {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, computer.ErrLimit)
		}
		o.TapeBytes = uint32(len(program.tape))
		o.TapeElapsedNS = int64(now.Sub(mediaStart))
		*last = now
		p.viewMu.Lock()
		p.mediaUnits[0] = programMediaUnitState{
			mounted:    true,
			bytes:      len(program.tape),
			sha256:     sha256HexBytes(program.tape),
			baseSHA256: program.media0BaseSHA,
		}
		p.viewMu.Unlock()
	}
	if err := p.applyMisterOptions(ctx, m, view.Identity.PackageID, true); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	end := p.limits.Now()
	if end.Before(start) {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, computer.ErrLimit)
	}
	o.Polls = 1
	o.ElapsedNS = int64(end.Sub(start))
	if o.TapeBytes != 0 {
		o.ControlElapsedNS = o.ElapsedNS - o.TapeElapsedNS
	}
	return *o, nil
}

func (p *programService) startCoreV2Execution(
	ctx context.Context,
	program *selectedProgram,
	v2 *computer.CoreV2,
	o *ProgramFetchObservation,
	start time.Time,
	last *time.Time,
) (ProgramFetchObservation, error) {
	if err := v2.Hold(ctx); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	if program != nil && program.hasHPSWindow {
		if p.hpsWindowOpen == nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, errors.New("native program service: HPS window opener required for DE25 fes.core 2.0"))
		}
		win, err := p.hpsWindowOpen(ctx, o.Generation, uint64(cg.FesDe25HpsWindowSpan))
		if err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		p.window = win
		p.attachAudioPCM1(win)
		span := min(win.Config().Span, uint64(64<<10))
		if err := win.ZeroGuestMemory(0, span); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
	}
	if err := p.openCoherentArenaWhileHeld(ctx, program, o.Generation); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	if program != nil && v2.Capabilities()&cg.FesCoreCapabilityPersistState != 0 && !p.skipPersistence && p.store != nil {
		if layout, ok := v2.PersistLayout(); ok {
			saveKey := p.coreV2PersistSaveKey(program.identity.CoreID, layout)
			if words, found, loadErr := p.store.LoadMachineWords(ctx, saveKey, int(layout.WordCount)); loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
				return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, loadErr)
			} else if found {
				if err := v2.RestorePersist(ctx, words); err != nil {
					return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
				}
			}
			p.dataLayout = layout
			p.dataSaveKey = saveKey
		}
	}
	if v2.Capabilities()&cg.FesCoreCapabilityRtcWallClock != 0 {
		now := p.limits.Now()
		if p.wallClockNow != nil {
			now = p.wallClockNow()
		}
		if err := v2.SetWallClock(ctx, now); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
	}
	if v2.Capabilities()&cg.FesCoreCapabilityStorageBlock != 0 && p.window != nil && p.launchOptions != nil && p.launchOptions.ATADisk != nil {
		if _, err := v2.BlockInfo(ctx, 0); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
	}
	if program != nil && len(program.tape) > 0 {
		payload := program.tape
		if !p.skipPersistence && p.store != nil && v2.Capabilities()&cg.FesCoreCapabilityStorageRemovable != 0 {
			if info, infoErr := v2.MediaInfo(ctx, 0); infoErr == nil && uint32(info.Flags)&cg.FesCoreMediaFlagWritableMask != 0 {
				saveKey := p.coreV2MediaSaveKey(program.identity.CoreID, 0, program.media0BaseSHA)
				if saved, found, loadErr := p.store.LoadSavedMedia(ctx, saveKey, packagestore.MaxSavedMediaBytes); loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
					return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, loadErr)
				} else if found {
					payload = saved
				}
			}
		}
		mediaStart := p.limits.Now()
		if err := v2.InsertMedia(ctx, 0, payload, time.Time{}); err != nil {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
		}
		now := p.limits.Now()
		if now.Before(mediaStart) {
			return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, computer.ErrLimit)
		}
		o.TapeBytes = uint32(len(payload))
		o.TapeElapsedNS = int64(now.Sub(mediaStart))
		*last = now
		p.viewMu.Lock()
		p.mediaUnits[0] = programMediaUnitState{
			mounted:    true,
			bytes:      len(payload),
			sha256:     sha256HexBytes(payload),
			baseSHA256: program.media0BaseSHA,
		}
		p.viewMu.Unlock()
	}
	if err := v2.Run(ctx); err != nil {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, err)
	}
	end := p.limits.Now()
	if end.Before(start) {
		return ProgramFetchObservation{}, errors.Join(ErrProgramExecution, computer.ErrLimit)
	}
	o.Polls = 1
	o.ElapsedNS = int64(end.Sub(start))
	if o.TapeBytes != 0 {
		o.ControlElapsedNS = o.ElapsedNS - o.TapeElapsedNS
	}
	return *o, nil
}

// startStep names each start step on the serial console. Diagnostic only.
func startStep(step string) {
	fmt.Printf("FES_START_STEP %s %s\n", step, heapNumbers())
	time.Sleep(8 * time.Millisecond)
	if step == "running" {
		go func() {
			for range 600 {
				time.Sleep(2 * time.Second)
				fmt.Printf("FES_HEAP %s\n", heapNumbers())
			}
		}()
	}
}

// heapNumbers reads metrics that need no stop of the world. All in KiB.
func heapNumbers() string {
	m := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"}, {Name: "/gc/heap/goal:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"}, {Name: "/gc/heap/allocs:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(m)
	k := func(i int) uint64 { return m[i].Value.Uint64() >> 10 }
	return fmt.Sprintf("live=%d goal=%d objects=%d total=%d released=%d allocated=%d cycles=%d",
		k(0), k(1), k(2), k(3), k(4), k(5), m[6].Value.Uint64())
}
