//go:build linux

package tenfoot

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"golang.org/x/sys/unix"
)

// publishPads tells the app each real pad's identity and controller port
// and keeps hardware player-port LEDs synchronized with assigned ports.
func (ins *nativeInputs) publishPads(app *App) {
	for _, in := range ins.devices {
		player := 0
		if in.player != noLocalPlayer {
			player = int(in.player) + 1
		}
		if in.kind == InputGamepad && (!in.ledSynced || in.ledPlayer != player) {
			ins.syncPadLED(in, player)
			in.ledSynced = true
			in.ledPlayer = player
		}
		if in.info.GUID == "" {
			continue
		}
		in.info.Player = player
		app.SetPadInfo(in.fd, in.info)
	}
}

func (ins *nativeInputs) syncPadLED(in *nativeInput, player int) {
	syncEvdevPlayerLEDs(ins.sysClassInput, in.path, player)
}

// syncProfiles reloads the pads' saved profiles after Settings › Controllers
// changes one. A pad with a button down waits until it is released, so the
// button comes up as the control it went down as.
func (ins *nativeInputs) syncProfiles(app *App) {
	gen := app.PadProfileGeneration()
	if gen == ins.profileGen || ins.padProfile == nil {
		return
	}
	waiting := false
	for _, in := range ins.devices {
		if in.info.GUID == "" || in.profileGen == gen {
			continue
		}
		if len(in.padHeld) > 0 || len(in.controls) > 0 {
			waiting = true
			continue
		}
		profile, err := ins.padProfile(in.info.GUID)
		if err != nil {
			profile = inputmap.Profile{}
		}
		noGuideChanged := false
		if profile.Mapping != in.mapping {
			in.mapper, in.mapping, _ = compilePadMapping(in.device, profile.Mapping)
			noGuide := !in.mapper.HasGuide()
			if noGuide != in.info.NoGuide {
				in.info.NoGuide = noGuide
				noGuideChanged = true
			}
		}
		in.remap, _ = profileRemap(profile)
		in.settingsCombo = padSettingsComboEnabled(in.info, profile)
		if !in.settingsCombo {
			in.menuSelectDown = false
			in.menuSelectPending = false
			in.menuStartDown = false
			in.menuStartPending = false
			in.menuChordFired = false
			in.menuDeferred = nil
		}
		if noGuideChanged && app != nil {
			app.SetPadInfo(in.fd, in.info)
		}
		in.profileGen = gen
	}
	if !waiting {
		ins.profileGen = gen
	}
}

func (ins *nativeInputs) deviceKind(fd int) (InputKind, bool) {
	if ins != nil && ins.kindOf != nil {
		return ins.kindOf(fd), true
	}
	return nativeDeviceKind(fd)
}

// freePlayer is the lowest controller port no connected pad holds. Ports
// follow the order pads are opened (path order at startup, then hotplug); placePad
// says when a pad gives its port up.
func (ins *nativeInputs) freePlayer() int8 {
	var taken [localControllerPorts]bool
	for _, in := range ins.devices {
		if in.player != noLocalPlayer && int(in.player) < len(taken) {
			taken[in.player] = true
		}
	}
	for player, held := range taken {
		if !held {
			return int8(player)
		}
	}
	return noLocalPlayer
}

func (ins *nativeInputs) hasPath(path string) bool {
	for _, in := range ins.devices {
		if in.path == path {
			return true
		}
	}
	return false
}

// The kernel can reuse an event number and device number on hotplug.
// Compare the node itself to the one we classified, including inode reuse.
type nativeNode struct {
	dev, ino, rdev uint64
	changed        unix.Timespec
}

func nodeIdentity(st *unix.Stat_t) nativeNode {
	return nativeNode{uint64(st.Dev), uint64(st.Ino), uint64(st.Rdev), st.Ctim}
}

// maybeRescan opens new nodes and retries incomplete probes. Reopening and
// closing unsupported devices can block a display tick even with O_NONBLOCK.
func (ins *nativeInputs) maybeRescan(app *App, now time.Time) {
	if ins == nil || !ins.automatic || ins.dir == "" {
		return
	}
	every := ins.scanEvery
	if every <= 0 {
		every = time.Second
	}
	if !ins.lastScan.IsZero() && now.Sub(ins.lastScan) < every {
		return
	}
	ins.lastScan = now
	paths, err := filepath.Glob(filepath.Join(ins.dir, "event*"))
	if err != nil {
		return
	}
	for path, previous := range ins.rejected {
		var st unix.Stat_t
		if unix.Stat(path, &st) != nil || nodeIdentity(&st) != previous {
			delete(ins.rejected, path)
		}
	}
	for _, path := range paths {
		if _, known := ins.rejected[path]; known {
			continue
		}
		_ = ins.openPath(app, path)
	}
}

func (ins *nativeInputs) close() {
	for _, in := range ins.devices {
		unix.Close(in.fd)
	}
}

// retireNativeKeyboards fences every source before the App/worker is stopped.
// It does not infer that a guest release or neutral operation has completed.
func (ins *nativeInputs) retireNativeKeyboards() error {
	if ins.localKeyboardGate == nil {
		return nil
	}
	var result error
	for _, in := range ins.devices {
		if in.kind != InputKeyboard {
			continue
		}
		if in.localKeyboardID == (localhid.DeviceID{}) {
			result = errors.Join(result, errors.New("unregistered native keyboard at shutdown"))
			continue
		}
		if err := ins.localKeyboardGate.retire(in.localKeyboardID); err != nil {
			result = errors.Join(result, err)
		}
		in.localKeyboardID = localhid.DeviceID{}
	}
	return result
}

// await may return nil only after the exact source has confirmed neutral or
// retired; it must honor ctx. The sequence closes/stops even on failure, but
// never interprets timeout, missing worker or a close as proof of neutral.
func shutdownNativeInputSequence(ctx context.Context, gated bool, retire func() error, await func(context.Context) error, stop, closeInputs func()) error {
	var result error
	if gated {
		if retire == nil {
			result = errors.New("native retirement unavailable")
		} else {
			result = retire()
		}
		if await == nil {
			result = errors.Join(result, errors.New("native neutral confirmation unavailable"))
		} else {
			result = errors.Join(result, await(ctx))
			if err := ctx.Err(); err != nil {
				result = errors.Join(result, err)
			}
		}
	}
	stop()
	closeInputs()
	return result
}

func (ins *nativeInputs) seed(app *App) {
	ins.publishPads(app)
	for _, in := range ins.devices {
		app.SeedInput(in.kind, in.fd)
	}
	app.FinishInputSeed()
}

func (ins *nativeInputs) drop(app *App, lost *nativeInput) {
	gatedKeyboard := ins.localKeyboardGate != nil && lost.kind == InputKeyboard
	if gatedKeyboard && lost.localKeyboardID != (localhid.DeviceID{}) {
		_ = ins.localKeyboardGate.retire(lost.localKeyboardID)
	}
	if lost.kind == InputMouse {
		app.ReleasePlayMouse(lost.fd)
	}
	unix.Close(lost.fd)
	for i, in := range ins.devices {
		if in == lost {
			ins.devices = append(ins.devices[:i], ins.devices[i+1:]...)
			break
		}
	}
	// Cancel lost holds without synthesizing a short press on disconnect.
	remaining := map[Command]bool{}
	for _, in := range ins.devices {
		for _, cmd := range in.controls {
			remaining[cmd] = true
		}
	}
	for cmd := range ins.held {
		if !remaining[cmd] {
			app.hold.Cancel(cmd)
			app.Release(cmd)
			delete(ins.held, cmd)
		}
	}
	if !gatedKeyboard {
		for _, cmd := range lost.commands {
			app.Release(cmd)
		}
		ins.releaseLostPlayInput(app, lost)
	}
	app.DetachInput(InputKeyboard, lost.fd)
	app.DetachInput(InputMouse, lost.fd)
	app.DetachInput(InputGamepad, lost.fd)
	ins.publishPads(app)
}

func (ins *nativeInputs) releaseLostPlayInput(app *App, lost *nativeInput) {
	app.mu.Lock()
	// Only an admitted contribution can keep a shared core key down. Use
	// its original mapping rather than reinterpreting it after a mode change.
	remainingCore := map[playHIDKey]bool{}
	for _, in := range ins.devices {
		for code, name := range in.keysHeld {
			key := physicalPlayKey{source: in.fd, key: playHeldKey(name, nativeHIDUsage(code))}
			if coreKey, admitted := app.playKeyAdmitted[key]; admitted && !app.playKeySuppressed[key] {
				remainingCore[coreKey] = true
			}
		}
	}
	padEvents := releasePortLocked(app, lost)
	forward := localPadForwardLocked(app)
	_, delegatedKeyboard := app.localKeyboardBindingLocked()
	keyForward := (forward || delegatedKeyboard) && app.playHIDRouteReadyLocked()
	var keyEvents []remoteinput.Event
	for code, name := range lost.keysHeld {
		key := physicalPlayKey{source: lost.fd, key: playHeldKey(name, nativeHIDUsage(code))}
		coreKey, admitted := app.playKeyAdmitted[key]
		delete(app.playKeyHeld, key)
		delete(app.playKeySuppressed, key)
		delete(app.playKeyAdmitted, key)
		if !admitted {
			continue
		}
		if _, held := app.playHIDHeld[coreKey]; held && !remainingCore[coreKey] {
			if !keyForward && app.session.State == "active" {
				if app.playKeyPendingRelease == nil {
					app.playKeyPendingRelease = make(map[physicalPlayKey]playHIDKey)
				}
				app.playKeyPendingRelease[key] = coreKey
				continue
			}
			delete(app.playHIDHeld, coreKey)
			keyEvents = append(keyEvents, remoteinput.Event{Player: coreKey.player, Device: coreKey.device, Kind: coreKey.kind, Code: coreKey.code, Action: remoteinput.ActionRelease})
		}
	}
	feed := app.localFeed
	if keyForward {
		if len(keyEvents) != 0 {
			app.traceKeyRouteLocked("disconnect-neutral", lost.fd)
		}
		for _, event := range keyEvents {
			app.queuePhysicalKeyboardLocked(event)
		}
	}
	app.mu.Unlock()
	if forward && feed != nil {
		for _, event := range padEvents {
			_ = feed.Send(event, time.Now())
		}
	}
}

// releasePort takes a still-connected pad off its controller port as an
// unplug would: what it held comes up and its player departs. The caller
// gives the port to another pad.
func (ins *nativeInputs) releasePort(app *App, in *nativeInput) {
	if app == nil {
		in.padHeld = nil
		in.padSent = nil
		return
	}
	app.mu.Lock()
	padEvents := releasePortLocked(app, in)
	feed := app.localFeed
	forward := localPadForwardLocked(app)
	app.mu.Unlock()
	if forward && feed != nil {
		for _, event := range padEvents {
			_ = feed.Send(event, time.Now())
		}
	}
}

// releasePortLocked forgets what in held on its port and returns the
// releases and departure to send for it. in keeps its player; the caller
// reassigns it.
func releasePortLocked(app *App, in *nativeInput) []remoteinput.Event {
	var padEvents []remoteinput.Event
	if in.player != noLocalPlayer {
		// The port was this pad's alone, so everything held on it comes up.
		player := uint8(in.player)
		for _, event := range in.padHeld {
			if app.amigaMouseShoulderLocked(event) {
				// forgetPadLocked releases the mouse source for this port.
				continue
			}
			// A held stick goes back to rest; a held button comes up.
			if event.Kind != remoteinput.KindAxis {
				event.Action = remoteinput.ActionRelease
			}
			event.Value = 0
			padEvents = append(padEvents, event)
		}
		in.padHeld = nil
		in.padSent = nil
		in.stickSent = [4]int32{}
		app.forgetPadLocked(player, time.Now())
		// After its releases, the pad gives its port back. mister-agent
		// drops that player's claim and leaves the other pad alone.
		padEvents = append(padEvents, remoteinput.LocalPlayerDeparture(player))
	}
	if !app.playPadPair.anyHeld() {
		app.playPadChordSince = time.Time{}
		app.playPadChordFired = false
	}
	return padEvents
}

func localPadForwardLocked(app *App) bool {
	return (app.session.State == "active") && !app.playHIDFailClosedLocked()
}

func menuQueuedSeq(dev gfx.Device) uint64 {
	if display, ok := dev.(*gfx.MenuDisplay); ok {
		return display.QueuedSeq()
	}
	return 0
}
