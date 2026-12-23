// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// ReadProgramCatalog binds friendly UI names to the already selected program
// list. Names and indexes never supply package paths or hardware permissions.
// Read this once, before giving ProgramService ownership of SD transitions.
func ReadProgramCatalog(ctx context.Context, files fs.FS, path string, choices []packagestore.Request) ([]ProgramEntry, error) {
	if ctx == nil || files == nil || !fs.ValidPath(path) || len(choices) == 0 || len(choices) > 32 {
		return nil, errors.New("native program UI: bounded catalog and choices required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := files.Open(path)
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, 8193))
	closeErr := f.Close()
	if err := errors.Join(readErr, closeErr, ctx.Err()); err != nil {
		return nil, err
	}
	return decodeProgramCatalog(raw, choices)
}

func decodeProgramCatalog(raw []byte, choices []packagestore.Request) ([]ProgramEntry, error) {
	return decodeProgramCatalogMode(raw, choices, false)
}

func decodeProgramCatalogMode(raw []byte, choices []packagestore.Request, allowEmpty bool) ([]ProgramEntry, error) {
	if !allowEmpty && len(choices) == 0 || len(choices) > 32 {
		return nil, ErrProgramSession
	}
	var catalog struct {
		Format  int    `json:"format"`
		Scope   string `json:"scope"`
		Entries []struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Program int    `json:"program"`
		} `json:"entries"`
	}
	if err := decodeCompleteRecord(raw, 8192, &catalog); err != nil {
		return nil, err
	}
	if catalog.Format != 1 || catalog.Scope != "nano-tenfoot-catalog-v1" || catalog.Entries == nil || len(catalog.Entries) == 0 && (!allowEmpty || len(choices) != 0) || len(catalog.Entries) > 32 {
		return nil, errors.New("native program UI: unsupported catalog")
	}
	var entries []ProgramEntry
	for _, e := range catalog.Entries {
		if e.Program < 0 || e.Program >= len(choices) {
			return nil, errors.New("native program UI: selected program index out of range")
		}
		entries = append(entries, ProgramEntry{ID: e.ID, Title: e.Title, Request: choices[e.Program]})
	}
	return entries, nil
}

// ProgramSerialPlatform is an explicit state-only serial platform for running
// the full App on the native CPU. Its output is not an HDMI/display grant.
// Read must be nonblocking; Emit must honor ctx and return its write failure.
// Keep the service rooted after exit, including uncertain return failures.
// LocalShellTriggerByte is Ctrl-] (GS, 0x1d), which enters the local UART
// rescue/maintenance shell when ProgramSerialPlatform.SetLocalShell is armed.
const LocalShellTriggerByte byte = 0x1d

type ProgramSerialPlatform struct {
	service                *ProgramService
	read                   func() (byte, bool)
	ready                  <-chan struct{}
	inputReady             <-chan struct{}
	emit                   func(context.Context, []byte) error
	decoder                input.Decoder
	last                   time.Time
	menuFrameInterval      time.Duration
	previous               []byte
	hasPrevState           bool
	prevTitles             []string
	prevFocus              int
	prevLoading            bool
	prevLoadErr            string
	prevSession            string
	prevLaunch             string
	prevLaunchErr          string
	prevRetryStop          bool
	prevNative             ProgramServiceStatus
	quit                   bool
	stopQueued             bool
	stopQueuedAt           time.Time
	fetchGeneration        uint64
	installerViews         bool
	previousView           []byte
	hasPrevInstallerClosed bool
	prevInstallerOwner     uint64
	prevInstallerGen       uint64
	prevInstallerState     ProgramServiceState
	wakePending            bool
	lifecycleTrace         bool
	keyboardTrace          lifecycleKeyboardTrace
	traceReports           int
	bootSwitchEnabled      bool
	bootSwitchMu           sync.Mutex
	bootSwitchRequested    bool
	bootSwitchTarget       string
	bootSwitchPersist      bool
	devRebootRequested     bool
	bootSwitchWake         chan struct{}
	localShellMu           sync.Mutex
	localShell             func(context.Context)
	catalog                func() []hostclient.Game
	homeSeen               bool
}

// SetCatalog names the programs the serial state lists. Its focus is the
// program the open room publishes: a title on Home's GAMES shelf or a
// machine on its SYSTEMS wall.
func (p *ProgramSerialPlatform) SetCatalog(catalog func() []hostclient.Game) { p.catalog = catalog }

// homeShelf is the catalog's titles and the one the open room publishes.
// Focus stays on the last published program while the room publishes none,
// such as a core screen or a launch in progress.
func (p *ProgramSerialPlatform) homeShelf(snapshot tenfoot.Snapshot) ([]string, int, bool) {
	var games []hostclient.Game
	if p.catalog != nil {
		games = p.catalog()
	}
	titles := make([]string, len(games))
	focus := -1
	dest := snapshot.Room.Destination
	for i, game := range games {
		titles[i] = game.Title
		if dest.GameID != "" && dest.GameID == game.ID {
			focus = i
		}
	}
	if focus < 0 {
		focus = min(max(p.prevFocus, 0), max(len(titles)-1, 0))
	}
	// The catalog is loading until Home, the root room, has published what
	// Confirm does and the App has read the session.
	if snapshot.Room.Open && len(snapshot.Room.Parents) == 0 && snapshot.Room.Err == "" &&
		dest.Kind != "" && snapshot.Session.State != "" {
		p.homeSeen = true
	}
	return titles, focus, !p.homeSeen
}

func NewProgramSerialPlatform(service *ProgramService, read func() (byte, bool), emit func(context.Context, []byte) error) (*ProgramSerialPlatform, error) {
	if service == nil || service.state == nil || read == nil || emit == nil {
		return nil, errors.New("native serial UI: owned service and explicit serial hooks required")
	}
	return &ProgramSerialPlatform{
		service:        service,
		read:           read,
		emit:           emit,
		bootSwitchWake: make(chan struct{}, 1),
	}, nil
}

// EnableInstallerViews selects read-only navigation diagnostics before the App
// starts. It grants no storage, installation or firmware capability.
func (p *ProgramSerialPlatform) EnableInstallerViews() { p.installerViews = true }

// SetLocalShell installs a callback invoked synchronously on the UART loop
// when LocalShellTriggerByte (Ctrl-], 0x1d) is received. Passing nil disables it.
func (p *ProgramSerialPlatform) SetLocalShell(fn func(context.Context)) {
	p.localShellMu.Lock()
	p.localShell = fn
	p.localShellMu.Unlock()
}

func (p *ProgramSerialPlatform) runLocalShell(ctx context.Context, fn func(context.Context)) {
	shellCtx, cancelShell := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-shellCtx.Done():
		case <-p.bootSwitchWake:
			cancelShell()
			select {
			case p.bootSwitchWake <- struct{}{}:
			default:
			}
		}
	}()
	fn(shellCtx)
	cancelShell()
	<-watchDone
}

// EnableBootSwitch arms the Ctrl-B (0x02) UART shortcut to cleanly stop and
// request switching to Linux on dual-boot cards.
func (p *ProgramSerialPlatform) EnableBootSwitch() {
	p.bootSwitchMu.Lock()
	p.bootSwitchEnabled = true
	p.bootSwitchMu.Unlock()
}

// BootSwitchRequested reports whether a boot-switch quit was requested.
func (p *ProgramSerialPlatform) BootSwitchRequested() bool {
	p.bootSwitchMu.Lock()
	defer p.bootSwitchMu.Unlock()
	return p.bootSwitchRequested
}

// BootSwitchTarget returns the requested boot-switch target and persist flag.
func (p *ProgramSerialPlatform) BootSwitchTarget() (string, bool, bool) {
	p.bootSwitchMu.Lock()
	defer p.bootSwitchMu.Unlock()
	return p.bootSwitchTarget, p.bootSwitchPersist, p.bootSwitchRequested
}

// RequestBootSwitch asynchronously requests exiting Tenfoot cleanly (stopping
// any running core first) to switch to target OS and reboot.
func (p *ProgramSerialPlatform) RequestBootSwitch(target string, persist bool) bool {
	p.bootSwitchMu.Lock()
	defer p.bootSwitchMu.Unlock()
	if !p.bootSwitchEnabled || p.bootSwitchRequested || target == "" {
		return false
	}
	p.bootSwitchRequested = true
	p.bootSwitchTarget = target
	p.bootSwitchPersist = persist
	if p.bootSwitchWake != nil {
		select {
		case p.bootSwitchWake <- struct{}{}:
		default:
		}
	}
	return true
}

// RequestReboot asynchronously exits Tenfoot cleanly (stopping any running core
// and parking MENU) to perform a board reboot without modifying FESBOOT.CFG.
func (p *ProgramSerialPlatform) RequestReboot() bool {
	p.bootSwitchMu.Lock()
	defer p.bootSwitchMu.Unlock()
	if p.bootSwitchRequested || p.devRebootRequested {
		return false
	}
	p.devRebootRequested = true
	if p.bootSwitchWake != nil {
		select {
		case p.bootSwitchWake <- struct{}{}:
		default:
		}
	}
	return true
}

// RebootRequested reports whether an unconditional board reboot was requested.
func (p *ProgramSerialPlatform) RebootRequested() bool {
	p.bootSwitchMu.Lock()
	defer p.bootSwitchMu.Unlock()
	return p.devRebootRequested
}

// SetReady installs an optional interrupt wakeup channel so Next wakes
// immediately on console RX instead of waiting for the 50 ms frame delay.
func (p *ProgramSerialPlatform) SetReady(ready <-chan struct{}) { p.ready = ready }

// Ready returns the installed console RX wakeup channel, if any.
func (p *ProgramSerialPlatform) Ready() <-chan struct{} { return p.ready }

// SetInputReady installs an optional secondary interrupt wakeup channel (for
// example DWC2 USB host IRQ) so Next wakes immediately on local input events
// alongside console RX.
func (p *ProgramSerialPlatform) SetInputReady(ready <-chan struct{}) { p.inputReady = ready }

// SetMenuFrameInterval overrides the idle frame interval used while the native
// service is in ProgramReady (for example, 16ms for 60 Hz scanout pacing).
// Zero or negative restores the default 50ms interval.
func (p *ProgramSerialPlatform) SetMenuFrameInterval(d time.Duration) {
	if d < 0 {
		d = 0
	}
	p.menuFrameInterval = d
}

func (p *ProgramSerialPlatform) wakeNext() { p.wakePending = true }

// Local tenfoot UART keys 0..9 select release, Start, A, B, X, Y, up,
// down, left, right. Only the multi-input loop has the live session handle.
func (p *ProgramSerialPlatform) dreamcastTap(ctx context.Context, session ProgramSession, frame *tenfoot.PlatformInput) error {
	if len(frame.Commands) != 0 || len(frame.Text) != 1 || frame.Text[0] < '0' || frame.Text[0] > '9' {
		return nil
	}
	mask := [...]uint16{0, 1 << 7, 1 << 4, 1 << 5, 1 << 8, 1 << 9, 1, 2, 4, 8}[frame.Text[0]-'0']
	frame.Text = ""
	var drive dreamcastProgress
	var source, presented, races, scaleNS uint64
	err := p.service.controlService(ctx, session, func(state *programService) error {
		if state.computer.dreamcast == nil {
			return computer.ErrArgument
		}
		if err := state.computer.dreamcast.pad(dreamcastInput(mask, [2]int8{}), &drive); err != nil {
			return err
		}
		state.cpuHdmi.mu.Lock()
		if worker := state.cpuHdmi.worker; worker != nil {
			stats := worker.Status()
			source, presented = stats.SourceFramesObserved, stats.FramesPresented
			races, scaleNS = stats.SlotRaces, stats.ScaleWrite.TotalNS
		}
		state.cpuHdmi.mu.Unlock()
		return nil
	}, nil)
	if err != nil {
		return err
	}
	return p.emit(ctx, []byte(fmt.Sprintf("FES_NATIVE_DREAMCAST_PAD generation=%d mask=%d polls=%d transactions=%d dma=%d status=%x last=%x phase=%d command=%x packet=%x fad=%d remaining=%d bytes=%d issued=%t task=%x sense=%x asc=%x errors=%d batch_us=%d gap_us=%d batches=%d expired=%d work_us=%d between_us=%d yield_us=%d reads=%d read_us=%d races=%d scale_us=%d source=%d presented=%d\n",
		session.Generation(), mask, drive.Polls, drive.Transactions, drive.Consumed, drive.Status, drive.LastAddress, drive.Phase, drive.Command, drive.Packet, drive.FAD, drive.Remaining, drive.DataBytes, drive.Issued, drive.TaskStatus, drive.Sense, drive.ASC, drive.ReadFailures, drive.maxBatch.Microseconds(), drive.maxGap.Microseconds(),
		drive.batches, drive.expired, drive.work.Microseconds(), drive.between.Microseconds(), drive.yield.Microseconds(), drive.storage.reads, drive.storage.elapsed.Microseconds(),
		races, scaleNS/1000, source, presented)))
}

func (p *ProgramSerialPlatform) Next(ctx context.Context) (tenfoot.PlatformInput, error) {
	if ctx == nil {
		return tenfoot.PlatformInput{}, errors.New("native serial UI: context required")
	}
	if err := ctx.Err(); err != nil {
		return tenfoot.PlatformInput{}, err
	}
	interval := 50 * time.Millisecond
	if p.menuFrameInterval > 0 && p.service.shouldPaceFastMenu() {
		interval = p.menuFrameInterval
	}
	delay := interval - time.Since(p.last)
	if p.wakePending {
		p.wakePending = false
		delay = 0
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return tenfoot.PlatformInput{}, ctx.Err()
		case <-p.ready:
			timer.Stop()
		case <-p.inputReady:
			timer.Stop()
		case <-p.bootSwitchWake:
			timer.Stop()
		case <-timer.C:
		}
	}
	now := time.Now()
	p.last = now
	frame := tenfoot.PlatformInput{At: now}
	p.bootSwitchMu.Lock()
	asyncBootSwitch := (p.bootSwitchRequested || p.devRebootRequested) && !p.quit
	p.bootSwitchMu.Unlock()
	triggerQuit := func() {
		p.quit = true
		frame.Commands = nil
		switch p.service.Status().State {
		case ProgramRunning:
			frame.Commands = []tenfoot.Command{tenfoot.CmdStop}
			p.stopQueued = true
			p.stopQueuedAt = now
		case ProgramReady, ProgramParked, ProgramRebootRequired:
			frame.Commands = []tenfoot.Command{tenfoot.CmdQuit}
		}
	}
	if asyncBootSwitch {
		triggerQuit()
		return p.observedFrame(ctx, frame)
	}
	if p.quit {
		switch p.service.Status().State {
		case ProgramReady, ProgramParked, ProgramRebootRequired:
			frame.Commands = []tenfoot.Command{tenfoot.CmdQuit}
		case ProgramRunning:
			if !p.stopQueued {
				frame.Commands = []tenfoot.Command{tenfoot.CmdStop}
				p.stopQueued = true
				p.stopQueuedAt = now
			}
		}
		return p.observedFrame(ctx, frame)
	}
	event := func(e input.Event) {
		command := tenfoot.CommandFromKey(e.Key)
		if command == tenfoot.CmdQuit {
			triggerQuit()
			return
		}
		if command != tenfoot.CmdNone {
			frame.Commands = append(frame.Commands, command)
		}
		frame.Text += e.Text
	}
	if e, ok := p.decoder.Flush(now); ok {
		event(e)
	}
	for n := 0; n < 64 && !p.quit; n++ {
		value, ready := p.read()
		if !ready {
			break
		}
		p.bootSwitchMu.Lock()
		armed := p.bootSwitchEnabled
		if armed && value == 0x02 {
			p.bootSwitchRequested = true
			p.bootSwitchTarget = "linux"
			p.bootSwitchPersist = false
			p.bootSwitchMu.Unlock()
			triggerQuit()
			break
		}
		p.bootSwitchMu.Unlock()
		if value == LocalShellTriggerByte {
			p.localShellMu.Lock()
			shellFn := p.localShell
			p.localShellMu.Unlock()
			if shellFn != nil {
				p.runLocalShell(ctx, shellFn)
				p.last = time.Now()
				p.bootSwitchMu.Lock()
				wantQuit := (p.bootSwitchRequested || p.devRebootRequested) && !p.quit
				p.bootSwitchMu.Unlock()
				if wantQuit {
					triggerQuit()
				}
				return p.observedFrame(ctx, frame)
			}
		}
		if e, ok := p.decoder.Feed(value, now); ok {
			event(e)
		}
	}
	return p.observedFrame(ctx, frame)
}

func (p *ProgramSerialPlatform) observedFrame(ctx context.Context, frame tenfoot.PlatformInput) (tenfoot.PlatformInput, error) {
	if err := p.observeProgramCommands(ctx, "uart", frame.Commands); err != nil {
		return tenfoot.PlatformInput{}, err
	}
	return frame, nil
}

// Record only the origin of decoded lifecycle commands, before handing them to
// the App. This is not proof that the App accepted a command or completed a
// transition. No raw report, serial byte, printable text or extra device read is
// included. The existing per-frame input bounds also bound these records.
func (p *ProgramSerialPlatform) observeProgramCommands(ctx context.Context, source string, commands []tenfoot.Command) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, command := range commands {
		var action string
		switch command {
		case tenfoot.CmdSelect:
			action = "select"
		case tenfoot.CmdStop:
			action = "stop"
		case tenfoot.CmdQuit:
			action = "quit"
		default:
			continue
		}
		v := p.service.Status()
		if err := p.emit(ctx, []byte(fmt.Sprintf("FES_NATIVE_INPUT_ACTION source=%s action=%s state=%s owner=%x native_generation=%d\n", source, action, v.State, v.Owner, v.Generation))); err != nil {
			return err
		}
	}
	return nil
}

func (p *ProgramSerialPlatform) Present(ctx context.Context, snapshot tenfoot.Snapshot) error {
	if ctx == nil {
		return errors.New("native serial UI: context required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if observation, ok := p.service.FetchObservation(); ok && observation.Generation != p.fetchGeneration {
		data, err := json.Marshal(observation)
		if err != nil {
			return err
		}
		if err := p.emit(ctx, append(append([]byte("FES_NATIVE_CORE_FETCH "), data...), '\n')); err != nil {
			return err
		}
		p.fetchGeneration = observation.Generation
	}
	serviceView := p.service.Status()
	if p.quit && serviceView.State == ProgramRunning && snapshot.Session.RetryStop &&
		p.stopQueued && time.Since(p.stopQueuedAt) >= 250*time.Millisecond {
		p.stopQueued = false
	}
	titles, focus, loading := p.homeShelf(snapshot)
	sameState := p.hasPrevState &&
		p.prevFocus == focus &&
		p.prevLoading == loading &&
		p.prevLoadErr == snapshot.Room.Err &&
		p.prevSession == snapshot.Session.State &&
		p.prevLaunch == snapshot.Launch.Phase &&
		p.prevLaunchErr == snapshot.Launch.ErrorMessage &&
		p.prevRetryStop == snapshot.Session.RetryStop &&
		p.prevNative == serviceView &&
		slices.Equal(titles, p.prevTitles)
	if !sameState {
		raw, err := json.Marshal(struct {
			Scope       string               `json:"scope"`
			Display     string               `json:"display"`
			Titles      []string             `json:"titles"`
			Focus       int                  `json:"focus"`
			Loading     bool                 `json:"loading"`
			LoadError   string               `json:"load_error"`
			Session     string               `json:"session"`
			Launch      string               `json:"launch"`
			LaunchError string               `json:"launch_error"`
			RetryStop   bool                 `json:"retry_stop"`
			Native      ProgramServiceStatus `json:"native"`
		}{"nano-tenfoot-serial-v1", "serial-state-only", titles, focus, loading, snapshot.Room.Err, snapshot.Session.State, snapshot.Launch.Phase, snapshot.Launch.ErrorMessage, snapshot.Session.RetryStop, serviceView})
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, p.previous) {
			if err := p.emit(ctx, append(append([]byte("FES_NATIVE_TENFOOT_STATE "), raw...), '\n')); err != nil {
				return fmt.Errorf("native serial UI: state output: %w", err)
			}
			p.previous = raw
		}
		p.hasPrevState = true
		p.prevTitles = titles
		p.prevFocus = focus
		p.prevLoading = loading
		p.prevLoadErr = snapshot.Room.Err
		p.prevSession = snapshot.Session.State
		p.prevLaunch = snapshot.Launch.Phase
		p.prevLaunchErr = snapshot.Launch.ErrorMessage
		p.prevRetryStop = snapshot.Session.RetryStop
		p.prevNative = serviceView
	}
	if p.installerViews {
		return p.presentInstallerView(ctx, snapshot, serviceView)
	}
	return nil
}

type programInstallerPanel struct {
	Open   bool     `json:"open"`
	Index  int      `json:"index"`
	Rows   []string `json:"rows"`
	Busy   bool     `json:"busy"`
	Status string   `json:"status"`
}

func (p *ProgramSerialPlatform) presentInstallerView(ctx context.Context, snapshot tenfoot.Snapshot, v ProgramServiceStatus) error {
	closed := !snapshot.Settings.Open && !snapshot.CoreLibrary.Open
	if closed && p.hasPrevInstallerClosed && p.prevInstallerOwner == v.Owner && p.prevInstallerGen == v.Generation && p.prevInstallerState == v.State {
		return nil
	}
	panel := func(open bool, index int, busy bool, status string, rows []string) programInstallerPanel {
		if !open {
			return programInstallerPanel{Rows: []string{}}
		}
		return programInstallerPanel{open, index, rows, busy, status}
	}
	settings := make([]string, len(snapshot.Settings.Rows))
	for i, row := range snapshot.Settings.Rows {
		settings[i] = row.ID
	}
	systems := make([]string, len(snapshot.CoreLibrary.Rows))
	for i, row := range snapshot.CoreLibrary.Rows {
		systems[i] = row.Kind
	}
	record := struct {
		Scope      string                `json:"scope"`
		Owner      uint64                `json:"owner"`
		Generation uint64                `json:"generation"`
		State      ProgramServiceState   `json:"state"`
		Settings   programInstallerPanel `json:"settings"`
		Systems    programInstallerPanel `json:"systems"`
	}{"nano-installer-view-v1", v.Owner, v.Generation, v.State,
		panel(snapshot.Settings.Open, snapshot.Settings.Index, snapshot.Settings.Busy || snapshot.Settings.Loading, snapshot.Settings.Status, settings),
		panel(snapshot.CoreLibrary.Open, snapshot.CoreLibrary.Index, snapshot.CoreLibrary.Busy, snapshot.CoreLibrary.Status, systems)}
	for _, view := range []programInstallerPanel{record.Settings, record.Systems} {
		if len(view.Rows) > 64 || len(view.Status) > 1024 {
			return ErrProgramSession
		}
		for _, key := range view.Rows {
			if len(key) == 0 || len(key) > 128 {
				return ErrProgramSession
			}
		}
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, p.previousView) {
		if err = p.emit(ctx, append(append([]byte("FES_NATIVE_INSTALLER_VIEW "), raw...), '\n')); err != nil {
			return err
		}
		p.previousView = raw
	}
	p.hasPrevInstallerClosed = closed
	p.prevInstallerOwner = v.Owner
	p.prevInstallerGen = v.Generation
	p.prevInstallerState = v.State
	return nil
}

// ObserveProgramGamepad emits only completed changes supplied by the owned
// input loop. UART commands cannot inject USB reports through this method.
func (p *ProgramSerialPlatform) ObserveProgramGamepad(ctx context.Context, observation ProgramGamepadObservation) error {
	if ctx == nil {
		return ErrProgramSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	return p.emit(ctx, append(append([]byte("FES_NATIVE_CORE_GAMEPAD "), raw...), '\n'))
}
