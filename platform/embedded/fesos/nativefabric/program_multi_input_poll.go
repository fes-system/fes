// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"errors"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	rag "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func isTransientPRShellInputErr(prActive bool, err error) bool {
	return prActive && (errors.Is(err, ErrProgramBusy) || errors.Is(err, ErrProgramSession))
}

func (p *ProgramMultiInputPlatform) serviceMenuInput(ctx context.Context) error {
	if !p.operation.TryLock() {
		return ErrProgramBusy
	}
	defer p.operation.Unlock()
	if p.fault != nil {
		return p.fault
	}
	_, err := p.poll(ctx, true)
	if err != nil {
		p.resetProgrammingKeys()
		p.fault = err
	}
	return err
}

func (p *ProgramMultiInputPlatform) runGameplayFastPath(ctx context.Context) (tenfoot.PlatformInput, bool, error) {
	timer := time.NewTimer(gameplayHousekeepingWindow)
	defer timer.Stop()
	for {
		events, err := p.poll(ctx, false)
		if err != nil {
			frame, faultErr := p.handleInputFault(err)
			return frame, true, faultErr
		}
		if len(events) > 0 || p.returnRequested {
			frame, err := p.applyEvents(ctx, tenfoot.PlatformInput{At: time.Now()}, events)
			return frame, true, err
		}
		prRunning, _, _, _ := p.backend.service.PRShellInputState()
		if p.backend.service.Status().State != ProgramRunning && !prRunning {
			return tenfoot.PlatformInput{}, false, nil
		}
		select {
		case <-ctx.Done():
			return tenfoot.PlatformInput{}, true, ctx.Err()
		case <-p.inputReady:
			continue
		case <-p.uartReady:
			if w, ok := p.base.(interface{ wakeNext() }); ok {
				w.wakeNext()
			}
			return tenfoot.PlatformInput{}, false, nil
		case <-timer.C:
			return tenfoot.PlatformInput{}, false, nil
		}
	}
}

func (p *ProgramMultiInputPlatform) handleInputFault(err error) (tenfoot.PlatformInput, error) {
	p.resetProgrammingKeys()
	p.fault = err
	if p.session.Generation() != 0 && p.backend.service.Status().State == ProgramRunning {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		p.fault = errors.Join(err, p.park(cleanup))
		cancel()
	}
	return tenfoot.PlatformInput{}, p.fault
}

func (p *ProgramMultiInputPlatform) applyEvents(ctx context.Context, frame tenfoot.PlatformInput, events []input.Event) (tenfoot.PlatformInput, error) {
	var commands []tenfoot.Command
	for _, event := range events {
		if command := tenfoot.CommandFromKey(event.Key); command != tenfoot.CmdNone {
			commands = append(commands, command)
		}
		frame.Text += event.Text
	}
	if observer, ok := p.base.(interface {
		observeProgramCommands(context.Context, string, []tenfoot.Command) error
	}); ok {
		if err := observer.observeProgramCommands(ctx, "usb-multi", commands); err != nil {
			p.fault = err
			return tenfoot.PlatformInput{}, err
		}
	}
	frame.Commands = append(frame.Commands, commands...)
	return frame, nil
}

func (p *ProgramMultiInputPlatform) poll(ctx context.Context, buffer bool) ([]input.Event, error) {
	b := p.backend
	unlock, ok := b.tryLockPoll()
	if !ok {
		return nil, nil
	}
	defer unlock()
	if b.inputFault != nil {
		return nil, b.inputFault
	}
	v := b.service.Status()
	if v.State != ProgramReady && v.State != ProgramRunning {
		p.resetProgrammingKeys()
		return nil, nil
	}
	if b.service.PRShellBusy() {
		return nil, nil
	}
	prRunning, prGen, prABI, prCaps := b.service.PRShellInputState()
	prevPRActive, prevPRGen := p.prActive, p.prGen
	gameplay := v.State == ProgramRunning || prRunning
	boundaryChanged := p.boundary != b.inputBoundary || p.mode != v.State || p.generation != v.Generation || p.prActive != prRunning || p.prGen != prGen
	if boundaryChanged {
		p.resetProgrammingKeys()
		p.pending = nil
		p.returnRequested = false
		p.pendingTogglePairing = false
		p.kbRows = [9]uint16{}
		p.padRows = [9]uint16{}
		p.rawCtrlPorts = [usbhub.MaxPlayerPorts]uint8{}
		p.ctrlPorts = [usbhub.MaxPlayerPorts]uint16{}
		p.nativeControllers = false
		p.misterShell = false
		p.analogShell = false
		clear(p.axes[:])
		p.dreamcast = false
		p.stick = [2]int8{}
		p.misterSticks = [usbhub.MaxPlayerPorts][2]int8{}
		p.nativeMouse = false
		p.multiMedia = false
		p.sessionDisplayCapable = false
		p.overlayFocused = false
		p.prUseKeyEvents = false
		p.prRetryKB = nil
		p.prRetryPad = nil
		p.prRetryMouse = nil
		p.mouseButtons = 0
		p.prevHome = false
		p.menuKB = usb.BootKeyboard{}
		p.coreKB = usb.BootKeyboard{}
		p.menuPadPressed = [11]bool{}
		// No source service has run since the boundary drained the queues,
		// so the live state is the state at the boundary. Inputs held (or
		// not yet reported) across it keep the fence closed until a queued
		// all-up snapshot; released ones let the first fresh press through.
		p.kbArmed = p.source.KeyboardNeutral()
		p.padArmed = p.source.GamepadNeutral()
		p.mouseArmed = p.source.MouseNeutral()
	}
	wantGameplay := gameplay
	if !buffer && (!p.gameplaySynced || p.gameplayActive != wantGameplay) {
		if err := p.source.SetGameplayActive(wantGameplay); err == nil {
			p.gameplaySynced = true
			p.gameplayActive = wantGameplay
			if wantGameplay {
				p.refreshBluetoothStatus(false)
			}
		}
	}
	var inputTarget *protocol.CorePackageStatus
	if prRunning {
		p.prActive = true
		p.prGen = prGen
		p.nativeControllers = (prABI == cg.FesComputerABIID && prCaps&cg.FesComputerCapabilityGamepadPorts != 0) ||
			(prABI == rag.FesApplicationABIID && prCaps&(rag.FesApplicationCapabilityGamepadPorts|rag.FesApplicationCapabilityGamepad) != 0) ||
			(prABI == rag.FesGpABIID && prCaps&rag.FesGpCapabilityGamepad != 0)
		p.nativeMouse = prABI == cg.FesComputerABIID && prCaps&cg.FesComputerCapabilityMouseRelative != 0
		p.prUseKeyEvents = prABI == cg.FesComputerABIID && prCaps&cg.FesComputerCapabilityKeyboardEvents != 0
		if prDesc, prPkgID, _, prStatusGen, prOK := b.service.prShellCoreStatus(); prOK {
			inputTarget = buildPRShellCorePackageStatus(prDesc, prPkgID, prStatusGen)
		}
		if boundaryChanged {
			if err := b.service.PRShellNeutralizeInput(ctx); err != nil {
				if isTransientPRShellInputErr(true, err) {
					p.prActive, p.prGen = prevPRActive, prevPRGen
					return nil, nil
				}
				b.inputFault = err
				return nil, err
			}
		}
	} else {
		p.prActive = false
		p.prGen = prGen
		p.prUseKeyEvents = false
	}
	if v.State == ProgramRunning {
		p.session = b.session
		boundNew := false
		if p.keyboard.state == nil || p.keyboard.state.session.Generation() != v.Generation {
			var err error
			p.keyboard, err = b.bindKeyboard(ctx, v.Generation)
			if err != nil {
				b.inputFault = err
				return nil, err
			}
			boundNew = true
		}
		p.nativeControllers = b.service.GamepadCapable(b.session)
		p.misterShell = b.service.IsMisterShell(b.session)
		if boundNew {
			p.analogShell = p.misterShell && protocol.GamepadAnalog(buildCorePackageStatus(b.service, v))
		}
		p.dreamcast = v.Identity.CoreID == protocol.DreamcastCore
		p.nativeMouse = b.service.PointerCapable(b.session)
		p.multiMedia = b.c64Disks != nil || b.service.HasMultiMedia(b.session)
		inputTarget = buildCorePackageStatus(b.service, v)
		if boundNew || boundaryChanged {
			if err := p.neutralizeControllerPorts(ctx); err != nil {
				b.inputFault = err
				return nil, err
			}
			if err := p.neutralizeMouse(ctx); err != nil {
				b.inputFault = err
				return nil, err
			}
		}
	}
	p.sessionDisplayCapable = protocol.SessionDisplayCapable(inputTarget)
	p.mode, p.generation, p.boundary = v.State, v.Generation, b.inputBoundary

	var serviceErr error
	if buffer {
		if fast, ok := p.source.(interface{ ServiceFast() error }); ok {
			serviceErr = fast.ServiceFast()
		} else {
			serviceErr = p.source.Service()
		}
	} else {
		serviceErr = p.source.Service()
	}
	if serviceErr != nil {
		b.inputFault = serviceErr
		return nil, serviceErr
	}
	if p.cfg.App != nil {
		p.syncTenfootPadTopology(false)
	}

	events := p.pending
	p.pending = nil
	var edgeBuf [28]usb.KeyEvent

	focused := gameplay && (!p.prActive || p.sessionDisplayCapable) && b.service.SessionDisplayFocused()
	if boundaryChanged || focused != p.overlayFocused {
		for _, pad := range p.pads {
			pad.selectSince = time.Time{}
		}
	}
	if focused != p.overlayFocused {
		if focused {
			if err := p.neutralizeCore(ctx); err != nil {
				if isTransientPRShellInputErr(p.prActive, err) {
					return events, nil
				}
				b.inputFault = err
				return nil, err
			}
			p.kbRows = [9]uint16{}
			p.padRows = [9]uint16{}
			p.menuKB = usb.BootKeyboard{}
			p.menuPadPressed = [11]bool{}
			p.kbArmed = p.source.KeyboardNeutral()
			p.padArmed = p.source.GamepadNeutral()
		} else {
			p.kbRows = [9]uint16{}
			p.padRows = [9]uint16{}
			p.coreKB = usb.BootKeyboard{}
			p.kbArmed = false
			p.padArmed = false
			p.mouseArmed = false
		}
		p.overlayFocused = focused
	}

	kbDrained := false
	for n := 0; n < 8; n++ {
		if gameplay && p.returnRequested {
			break
		}
		if err := ctx.Err(); err != nil {
			b.inputFault = err
			return nil, err
		}
		var rep [8]byte
		var ok bool
		fromRetry := false
		if p.prRetryKB != nil {
			rep = *p.prRetryKB
			p.prRetryKB = nil
			ok = true
			fromRetry = true
		} else {
			rep, ok = p.source.NextKeyboardReport()
		}
		if !ok {
			kbDrained = true
			break
		}
		if p.traceKeyboard != nil && !fromRetry {
			p.traceKeyboard(ctx, v, rep[:], p.kbArmed)
		}
		if gameplay && !p.overlayFocused {
			p.backend.service.state.feedAppCoreKeyboard(rep)
			next := p.coreKB
			edgeCount, err := next.FeedInto(rep[:], edgeBuf[:])
			if errors.Is(err, usb.ErrKeyboardRollover) {
				continue
			}
			if err != nil {
				b.inputFault = err
				return nil, err
			}
			if !p.kbArmed {
				p.coreKB = next
				p.kbArmed = rep == ([8]byte{})
				continue
			}
			mediaPickerRequested := false
			for _, edge := range edgeBuf[:edgeCount] {
				if edge.Pressed && edge.Usage == 0x29 && edge.Modifiers&0x11 != 0 && edge.Modifiers&0x44 != 0 {
					if err := p.neutralizeCore(ctx); err != nil {
						if isTransientPRShellInputErr(p.prActive, err) {
							r := rep
							p.prRetryKB = &r
							return events, nil
						}
						b.inputFault = err
						return nil, err
					}
					p.coreKB = next
					p.returnRequested = true
					events = append(events, input.Event{Key: "s"})
					break
				}
				if (p.multiMedia || p.sessionDisplayCapable) && edge.Pressed && (edge.Usage == 0x45 || (edge.Usage == 0x10 && edge.Modifiers&0x11 != 0 && edge.Modifiers&0x44 != 0)) {
					if err := p.neutralizeCore(ctx); err != nil {
						if isTransientPRShellInputErr(p.prActive, err) {
							r := rep
							p.prRetryKB = &r
							return events, nil
						}
						b.inputFault = err
						return nil, err
					}
					p.coreKB = next
					mediaPickerRequested = true
					if p.cfg.App != nil {
						p.cfg.App.NoteInput(tenfoot.InputKeyboard, 0)
						if edge.Usage == 0x45 && edge.Modifiers&0x11 != 0 && edge.Modifiers&0x44 != 0 && p.cfg.App.ToggleRunningProgramming() {
							p.kbRows = [9]uint16{}
							p.kbArmed = false
							break
						}
					}
					key := "home"
					if edge.Usage == 0x45 && edge.Modifiers&0x22 != 0 {
						key = "shift-f12"
					}
					events = append(events, input.Event{Key: key})
					break
				}
			}
			if p.returnRequested || mediaPickerRequested {
				continue
			}
			nextKBRows := bootReportToRows(rep)
			if err := p.writeCoreRows(ctx, combineRows(nextKBRows, p.padRows)); err != nil {
				if isTransientPRShellInputErr(p.prActive, err) {
					r := rep
					p.prRetryKB = &r
					return events, nil
				}
				b.inputFault = err
				return nil, err
			}
			p.kbRows = nextKBRows
			if p.sessionDisplayCapable && guestKeyboardCapable(inputTarget) {
				p.recordProgrammingKeys(inputTarget.PackageID, inputTarget.Generation, nextKBRows)
			}
			p.coreKB = next
			continue
		}

		// ProgramReady menu keyboard handling.
		edgeCount, err := p.menuKB.FeedInto(rep[:], edgeBuf[:])
		if errors.Is(err, usb.ErrKeyboardRollover) {
			continue
		}
		if err != nil {
			b.inputFault = err
			return nil, err
		}
		if !p.kbArmed {
			p.kbArmed = rep == ([8]byte{})
			continue
		}
		for _, edge := range edgeBuf[:edgeCount] {
			if p.cfg.App != nil && p.cfg.App.ConsoleOpen() {
				if edge.Pressed {
					switch {
					case edge.Usage == 0x30 && edge.Modifiers&0x11 != 0:
						p.cfg.App.CloseConsole(time.Now())
						continue
					case edge.Usage == 0x29:
						p.cfg.App.HandleDesktopEscape(time.Now())
						continue
					case edge.Usage == 0x2b && edge.Modifiers&0x44 != 0:
						p.cfg.App.CycleDesktopWindow(time.Now())
						continue
					}
				}
				if raw, ok := input.USBKeyToTerminalBytes(edge); ok {
					p.cfg.App.FeedConsoleBytes(raw, time.Now())
				}
				continue
			}
			if edge.Pressed && edge.Usage == 0x13 && edge.Modifiers&0x11 != 0 && edge.Modifiers&0x44 != 0 {
				if buffer {
					p.pendingTogglePairing = true
				} else {
					p.togglePairing()
				}
				continue
			}
			if edge.Pressed && edge.Usage == 0x17 && edge.Modifiers&0x11 != 0 && edge.Modifiers&0x44 != 0 {
				if p.cfg.App != nil {
					p.cfg.App.OpenConsole(time.Now())
				}
				continue
			}
			if ev, ok := input.USBKeyPress(edge); ok {
				// RunPlatform exits on Quit before the app can stop the guest.
				// The focused overlay still has a live session behind it.
				if focused && tenfoot.CommandFromKey(ev.Key) == tenfoot.CmdQuit {
					continue
				}
				if p.cfg.App != nil {
					p.cfg.App.NoteInput(tenfoot.InputKeyboard, 0)
				}
				events = append(events, ev)
			}
		}
		if len(events) > maxProgramMenuEvents {
			b.inputFault = errors.New("native input: menu event queue exhausted")
			return nil, b.inputFault
		}
	}
	// With the queue drained the live state is the newest snapshot. Startup
	// arms here: devices reporting all-up change nothing, so queue nothing.
	if !p.kbArmed && kbDrained {
		p.kbArmed = p.source.KeyboardNeutral()
	}

	padDrained := false
	usedQueuedPads := false
	pollNow := time.Now()
	var liveBuf [usbhub.MaxGamepadDevices]usbhub.GamepadPadState
	for n := 0; n < 8; n++ {
		if gameplay && p.returnRequested {
			break
		}
		if err := ctx.Err(); err != nil {
			b.inputFault = err
			return nil, err
		}
		var upd usbhub.GamepadUpdate
		var ok bool
		if p.prRetryPad != nil {
			upd = *p.prRetryPad
			p.prRetryPad = nil
			ok = true
		} else {
			upd, ok = p.source.NextGamepadUpdate()
		}
		if !ok {
			padDrained = true
			break
		}
		if gameplay && !p.overlayFocused {
			if p.cfg.App != nil && upd.PadCount > 0 {
				usedQueuedPads = true
				p.processPadStates(upd.Pads[:upd.PadCount], pollNow)
			}
			states := upd.Pads[:upd.PadCount]
			if upd.PadCount == 0 && p.cfg.App != nil {
				states = p.livePadStatesInto(liveBuf[:])
			}
			homeOrCombo := upd.HomePressed || p.settingsComboPressed(states)
			if !p.padArmed {
				p.padArmed = input.GamepadNeutral(upd.State) && !homeOrCombo && upd.Ports == ([usbhub.MaxPlayerPorts]uint8{})
				p.prevHome = homeOrCombo
				continue
			}
			if homeOrCombo && !p.prevHome {
				if err := p.neutralizeCore(ctx); err != nil {
					if isTransientPRShellInputErr(p.prActive, err) {
						u := upd
						p.prRetryPad = &u
						return events, nil
					}
					b.inputFault = err
					return nil, err
				}
				p.prevHome = true
				p.returnRequested = true
				events = append(events, input.Event{Key: "s"})
				continue
			}
			prevPrevHome := p.prevHome
			prevRawCtrlPorts := p.rawCtrlPorts
			p.prevHome = homeOrCombo
			p.rawCtrlPorts = upd.Ports
			if p.nativeControllers {
				if err := p.writeControllerPorts(ctx, states); err != nil {
					if isTransientPRShellInputErr(p.prActive, err) {
						p.prevHome = prevPrevHome
						p.rawCtrlPorts = prevRawCtrlPorts
						u := upd
						p.prRetryPad = &u
						return events, nil
					}
					b.inputFault = err
					return nil, err
				}
				continue
			}
			nextPadRows := p.effectiveCoreRowsFromStates(upd.State, states)
			if err := p.writeCoreRows(ctx, combineRows(p.kbRows, nextPadRows)); err != nil {
				if isTransientPRShellInputErr(p.prActive, err) {
					p.prevHome = prevPrevHome
					p.rawCtrlPorts = prevRawCtrlPorts
					u := upd
					p.prRetryPad = &u
					return events, nil
				}
				b.inputFault = err
				return nil, err
			}
			p.padRows = nextPadRows
			continue
		}

		// Launcher menu or focused gameplay overlay (including a PR persona).
		if p.cfg.App != nil && upd.PadCount > 0 {
			usedQueuedPads = true
			p.processPadStates(upd.Pads[:upd.PadCount], pollNow)
		}
		if !p.padArmed {
			p.padArmed = input.GamepadNeutral(upd.State) && !upd.HomePressed && upd.Ports == ([usbhub.MaxPlayerPorts]uint8{})
			p.prevHome = upd.HomePressed
			p.menuPadPressed = [11]bool{}
			continue
		}
		if upd.HomePressed && !p.prevHome {
			if gameplay {
				events = append(events, input.Event{Key: "home"})
			} else {
				events = append(events, input.Event{Key: "o"})
			}
		}
		p.prevHome = upd.HomePressed
		if p.cfg.App != nil && upd.PadCount > 0 {
			events, p.menuPadPressed = appendPadMenuEdges(events, p.menuPadPressed, p.menuControlsFromPadStates(upd.Pads[:upd.PadCount]))
			if len(events) > maxProgramMenuEvents {
				b.inputFault = errors.New("native input: menu event queue exhausted")
				return nil, b.inputFault
			}
			continue
		}
		if p.cfg.App != nil && p.padCount > 0 {
			continue
		}
		nextPressed := [11]bool{}
		dirs := input.GamepadDirections(upd.State)
		copy(nextPressed[:4], dirs[:])
		nextPressed[4] = upd.State.Buttons&(uint32(1)<<(p.cfg.MenuButtons.Confirm-1)) != 0
		nextPressed[5] = upd.State.Buttons&(uint32(1)<<(p.cfg.MenuButtons.Back-1)) != 0
		events, p.menuPadPressed = appendPadMenuEdges(events, p.menuPadPressed, nextPressed)
		if len(events) > maxProgramMenuEvents {
			b.inputFault = errors.New("native input: menu event queue exhausted")
			return nil, b.inputFault
		}
	}
	if !p.padArmed && padDrained {
		p.padArmed = p.source.GamepadNeutral()
	}
	if p.cfg.App != nil && !usedQueuedPads && (p.padCount > 0 || len(p.pads) > 0) {
		live := p.livePadStatesInto(liveBuf[:])
		p.processPadStates(live, pollNow)
		if gameplay && !p.overlayFocused && p.padArmed && !p.returnRequested && len(live) > 0 {
			if p.nativeControllers {
				if err := p.writeControllerPorts(ctx, live); err != nil {
					if isTransientPRShellInputErr(p.prActive, err) {
						return events, nil
					}
					b.inputFault = err
					return nil, err
				}
			} else if p.hasActivePadProfile(live) {
				nextRows := p.effectiveCoreRowsFromStates(usb.GamepadState{Hat: -1}, live)
				if nextRows != p.padRows {
					if err := p.writeCoreRows(ctx, combineRows(p.kbRows, nextRows)); err != nil {
						if isTransientPRShellInputErr(p.prActive, err) {
							return events, nil
						}
						b.inputFault = err
						return nil, err
					}
					p.padRows = nextRows
				}
			}
		}
		if (!gameplay || p.overlayFocused) && p.padArmed && len(live) > 0 {
			events, p.menuPadPressed = appendPadMenuEdges(events, p.menuPadPressed, p.menuControlsFromPadStates(live))
			if len(events) > maxProgramMenuEvents {
				b.inputFault = errors.New("native input: menu event queue exhausted")
				return nil, b.inputFault
			}
		}
	}

	// Only act once the whole pad queue has drained. A late release, Home
	// or Select+Start in this poll must win over the hold.
	if gameplay && p.sessionDisplayCapable && !p.overlayFocused && !p.returnRequested && p.padArmed && padDrained {
		for _, pad := range p.pads {
			if pad.selectSince.IsZero() || pollNow.Sub(pad.selectSince) < time.Second {
				continue
			}
			if err := p.neutralizeCore(ctx); err != nil {
				if isTransientPRShellInputErr(p.prActive, err) {
					return events, nil
				}
				b.inputFault = err
				return nil, err
			}
			p.padRows = [9]uint16{}
			p.padArmed = false
			pad.selectSince = time.Time{}
			events = append(events, input.Event{Key: "home"})
			break
		}
	}

	mouseDrained := false
	for n := 0; n < 16; n++ {
		if gameplay && p.returnRequested {
			break
		}
		if err := ctx.Err(); err != nil {
			b.inputFault = err
			return nil, err
		}
		var upd usbhub.MouseUpdate
		var ok bool
		if p.prRetryMouse != nil {
			upd = *p.prRetryMouse
			p.prRetryMouse = nil
			ok = true
		} else {
			upd, ok = p.source.NextMouseUpdate()
		}
		if !ok {
			mouseDrained = true
			break
		}
		if gameplay {
			if p.overlayFocused {
				continue
			}
			if !p.mouseArmed {
				p.mouseArmed = upd.Buttons == 0
				continue
			}
			if p.nativeMouse {
				if upd.DX == 0 && upd.DY == 0 && upd.Buttons == p.mouseButtons {
					continue
				}
				var err error
				if p.prActive {
					err = b.service.PRShellMouseRelative(ctx, upd.DX, upd.DY, upd.Buttons)
				} else {
					err = b.service.MouseRelative(ctx, p.session, upd.DX, upd.DY, upd.Buttons)
				}
				if err != nil {
					if isTransientPRShellInputErr(p.prActive, err) {
						m := upd
						p.prRetryMouse = &m
						return events, nil
					}
					b.inputFault = err
					return nil, err
				}
				p.mouseButtons = upd.Buttons
			}
			continue
		}
		if !p.mouseArmed {
			p.mouseArmed = upd.Buttons == 0
			continue
		}
		if p.cfg.App != nil && p.cfg.App.ConsoleOpen() {
			p.desktopMouseOpen = true
			p.mouseButtons = upd.Buttons
			p.cfg.App.FeedDesktopMouseDelta(int(upd.DX), int(upd.DY), upd.Buttons, pollNow)
			continue
		}
	}
	if p.desktopMouseOpen && (p.cfg.App == nil || !p.cfg.App.ConsoleOpen()) {
		p.desktopMouseOpen = false
		p.mouseButtons = 0
	}
	if !p.mouseArmed && mouseDrained {
		p.mouseArmed = p.source.MouseNeutral()
	}

	if p.prActive && p.prUseKeyEvents && !p.overlayFocused && !p.returnRequested {
		if _, err := b.service.PRShellServiceKeyboard(ctx); err != nil {
			if isTransientPRShellInputErr(true, err) {
				return events, nil
			}
			b.inputFault = err
			return nil, err
		}
	}
	if p.misterShell && !p.overlayFocused && !p.returnRequested && b.service.MisterKeyboardPending() {
		if _, err := b.service.ServiceKeyboard(ctx, p.session); err != nil && !errors.Is(err, ErrProgramSession) && !errors.Is(err, ErrProgramBusy) {
			b.inputFault = err
			return nil, err
		}
	}
	// Control-plane pairing toggles and bond writes run between frames from
	// Next, never from serviceMenuInput while menu copies scanout rows.
	if !gameplay && !buffer {
		if p.pendingTogglePairing {
			p.pendingTogglePairing = false
			p.togglePairing()
		}
		if saved, err := p.source.SaveBondsIfDirty(ctx); (saved || err != nil) && p.cfg.OnBondsSaved != nil {
			p.cfg.OnBondsSaved(err)
		}
		p.refreshBluetoothStatus(false)
	}

	if buffer {
		p.pending = events
		return nil, nil
	}
	return events, nil
}

func (p *ProgramMultiInputPlatform) togglePairing() {
	if p.source.PairingActive() {
		err := p.source.StopPairing()
		if p.cfg.OnPairingEvent != nil {
			p.cfg.OnPairingEvent(false, err)
		}
		return
	}
	err := p.source.StartPairing(p.cfg.PairingDuration)
	if p.cfg.OnPairingEvent != nil {
		p.cfg.OnPairingEvent(err == nil && p.source.PairingActive(), err)
	}
}

func (p *ProgramMultiInputPlatform) park(ctx context.Context) error {
	b := p.backend
	if !b.operation.TryLock() {
		return ErrProgramBusy
	}
	defer b.operation.Unlock()
	if b.service.Status().State != ProgramRunning || b.session != p.session || p.session.Generation() == 0 {
		return ErrProgramSession
	}
	defer b.publish()
	_, err := b.service.Park(ctx, p.session)
	if err == nil {
		if p.keyboard.state != nil {
			p.keyboard.state.closed = true
		}
		b.session, b.play = ProgramSession{}, programPlay{}
	}
	return err
}
