package input

import (
	"context"
	"errors"
	"sort"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/joymatrix"
	"github.com/fes-system/fes/sources/software/internal/playhid"
	"github.com/fes-system/fes/sources/software/internal/zx81keys"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// Apply is the host stream. Local frames enter through applyContext with the
// deadline deliverLocal created while it holds the lifecycle lock. The host
// stream has no such deadline here; mister-agent keeps the 2s controller
// bound when this context has none. set_controller itself runs without mu, so
// a slow host post cannot block kit-local delivery on this lock.
func (s *controllerPortsSink) Apply(f protocol.InputFrame) error {
	return s.apply(sourceRemote, f)
}

func (s *controllerPortsSink) apply(source inputSource, f protocol.InputFrame) error {
	return s.applyContext(context.Background(), source, f)
}

func (s *controllerPortsSink) applyContext(ctx context.Context, source inputSource, f protocol.InputFrame) error {
	return s.applyWithBinding(ctx, source, f, nil, nil, nil, false)
}

func (s *controllerPortsSink) applyWithBinding(ctx context.Context, source inputSource, f protocol.InputFrame, expected *MatrixBinding, expectedHID *KeyboardHIDBinding, validate func(context.Context) error, requireBinding bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Only a generation-bound remote source can send a DS sample.
	if f.Device == protocol.InputDeviceNDSTouch {
		return bridge.RejectInput("DS touch requires the bound launcher")
	}
	if validate == nil {
		validate = matrixGuardFrom(ctx)
	}
	s.mu.Lock()
	if !s.keyboardHID && s.hid != nil && keyboardFrame(f) &&
		(f.Action == uint8(remoteinput.ActionRelease) || remoteinput.Code(f.Code) == zx81keys.KeyShift && f.Action == uint8(remoteinput.ActionPress)) {
		// HID suppression follows the physical source even while another
		// keyboard mode is active. Clear it without posting to the retired
		// HID generation, before shaping can discard or remap the key.
		hid := s.hid
		s.mu.Unlock()
		guard := func() error {
			if validate != nil {
				if err := validate(ctx); err != nil {
					return err
				}
			}
			if requireBinding && (expectedHID == nil || hid.binding == nil || *hid.binding != *expectedHID) {
				return errNoCore
			}
			return nil
		}
		if err := hid.observeOtherKeyboardGuard(ctx, source, f, guard); err != nil {
			return err
		}
		s.mu.Lock()
	}
	if f.Device == uint8(remoteinput.DeviceMouse) {
		if s.displayFocused {
			s.mu.Unlock()
			return nil
		}
		mouse := s.mouse
		s.mu.Unlock()
		if mouse == nil {
			return nil
		}
		return mouse.applyFrom(ctx, source, f)
	}
	if remoteinput.IsLocalPlayerDeparture(frameEvent(f)) {
		defer s.mu.Unlock()
		if source != sourceLocal {
			return bridge.RejectInput("player departure requires the local input socket")
		}
		return s.releaseLocalPlayerLocked(ctx, f.Player)
	}
	shaped, ok := s.shapeLocked(source, f)
	if s.displayFocused && ok && !keyboardFrame(shaped) {
		// The runtime has already released machine controllers. Keep the
		// retained source snapshot in sync with releases received while the
		// launcher owns focus, without publishing navigation input to the core.
		if s.binding != nil && shaped.Device == uint8(remoteinput.DeviceGamepad) {
			event := frameEvent(shaped)
			if validControllerEvent(event, s.binding) &&
				(event.Action == remoteinput.ActionRelease || (event.Kind == remoteinput.KindAxis && event.Value == 0)) {
				_ = s.sources[source].Apply(event)
			}
		}
		s.mu.Unlock()
		return nil
	}
	if ok && s.keyboardHID && keyboardFrame(shaped) {
		// HID key state has its own ordered sink; a slow set_keyboard_hid
		// post must not hold the controller-port lock.
		hid, epoch, focused := s.hid, s.displayFocusEpoch, s.displayFocused
		s.mu.Unlock()
		if requireBinding && expectedHID == nil {
			return errNoCore
		}
		guard := func() error {
			if validate != nil {
				if err := validate(ctx); err != nil {
					return err
				}
			}
			if expectedHID != nil && (hid.binding == nil || *hid.binding != *expectedHID) {
				return errNoCore
			}
			return nil
		}
		return hid.applyFromWithGuard(ctx, source, shaped, &epoch, focused, guard)
	}
	defer s.mu.Unlock()
	if !ok {
		if source == sourceLocal {
			return bridge.RejectInput("unsupported local input")
		}
		return nil
	}
	if s.binding == nil {
		if source == sourceLocal && s.localMatrixRouteLocked() && shaped.Device == uint8(remoteinput.DeviceGamepad) {
			return s.applyLocalMatrixLocked(ctx, shaped)
		}
		if requireBinding && keyboardFrame(shaped) && expected == nil {
			return errNoCore
		}
		return s.applyUnboundLocked(ctx, source, shaped, expected, validate)
	}
	return s.applyPortsLocked(ctx, source, shaped)
}

func (s *controllerPortsSink) releaseLocalPlayerLocked(ctx context.Context, player uint8) error {
	if s.departurePending && (s.binding != nil || !s.localMatrixRouteLocked()) {
		return errMatrixUnconfirmed
	}
	if s.binding == nil {
		if s.localMatrixRouteLocked() {
			// A marker names only a player, not the individual physical
			// contributor. Confirmed preceding releases need no work. If
			// anything remains, neutralize and quarantine those mappings:
			// they may include a different device sharing the same player.
			remaining := s.localMatrixPlayerMappingsLocked(player)
			if s.departurePending && (s.departurePlayer != player || s.departureCore != s.coreID || s.departureGeneration != s.coreGeneration || !sameMatrixBinding(s.departureBinding, s.matrixBinding)) {
				return errMatrixUnconfirmed
			}
			if len(remaining) == 0 {
				if s.departurePending {
					return errMatrixUnconfirmed
				}
				return nil
			}
			if s.localMatrixOrphans == nil {
				s.localMatrixOrphans = make(map[remoteinput.Code]bool)
			}
			for code := range remaining {
				s.localMatrixOrphans[code] = true
			}
			if !s.departurePending {
				s.departurePending = true
				s.departurePlayer, s.departureCore, s.departureGeneration = player, s.coreID, s.coreGeneration
				if s.matrixBinding != nil {
					binding := *s.matrixBinding
					s.departureBinding = &binding
				}
			}
			witness, err := s.keys.quarantineMappedSubset(ctx, remaining, s.departureWitness)
			s.departureWitness = witness
			if err != nil {
				s.localMatrixUnconfirmed = true
				return err
			}
			s.departurePending = false
			s.departureBinding = nil
			s.departureWitness = nil
			s.localMatrixUnconfirmed = false
			s.localKeys = s.localMatrixKeysLocked()
			return nil
		}
		return nil
	}
	// Tenfoot sends this after the departed pad's releases.
	// Keep the remaining source state: a physical keyboard can also contribute
	// shaped controls on this player, and it has not disconnected.
	s.localClaim[player] = false
	return s.publishAllLocked(ctx)
}

// A manager-confirmed cleanup proves the old source neutral. Preserve the
// orphan quarantine, but retire its pending retry before closing the reader.
func (s *controllerPortsSink) retireConfirmedDeparture(ctx context.Context, player uint8) bool {
	if s == nil || lockInputMutex(ctx, &s.mu) != nil {
		return false
	}
	defer s.mu.Unlock()
	if s.departurePending && s.departurePlayer != player {
		return false
	}
	s.departurePending = false
	s.departureBinding = nil
	s.departureWitness = nil
	s.localMatrixUnconfirmed = false
	return true
}

func (s *controllerPortsSink) applyLocalMatrixLocked(ctx context.Context, f protocol.InputFrame) error {
	if err := s.localMatrix.Apply(frameEvent(f)); err != nil {
		return err
	}
	if err := s.keys.reconcileMappedReleases(ctx, s.localMatrixKeysLocked(), s.localMatrixOrphans); err != nil {
		return err
	}
	return s.publishLocalMatrixLocked(ctx)
}

func (s *controllerPortsSink) localMatrixRouteLocked() bool {
	return s.binding == nil && s.coreActive && s.keyboard && s.matrix != joymatrix.None && s.keys != nil
}

// localMatrixKeysLocked is the keys the held pads map to. They are kept as
// physical-hold bookkeeping whether or not the active core declares the
// matrix joystick; with no declaration the route is closed, so nothing is
// posted.
func (s *controllerPortsSink) localMatrixKeysLocked() map[remoteinput.Code]bool {
	desired := make(map[remoteinput.Code]bool)
	for player := uint8(0); player < controllerPortCount; player++ {
		for code := range s.localMatrixPlayerMappingsLocked(player) {
			desired[code] = true
		}
	}
	return desired
}

func (s *controllerPortsSink) localMatrixPlayerMappingsLocked(player uint8) map[remoteinput.Code]bool {
	return joymatrix.Desired(joymatrix.Joystick, s.localMatrix.SnapshotForPlayer(player))
}

func (s *controllerPortsSink) publishLocalMatrixLocked(ctx context.Context) error {
	desired := s.localMatrixKeysLocked()
	if s.localMatrixUnconfirmed {
		quarantined := make(map[remoteinput.Code]bool, len(desired)+len(s.localMatrixOrphans))
		for code := range desired {
			quarantined[code] = true
		}
		for code := range s.localMatrixOrphans {
			quarantined[code] = true
		}
		handled, err := s.keys.neutralUnconfirmedSource(ctx, sourceLocalMatrix, quarantined)
		if err != nil {
			return err
		}
		if handled {
			s.localKeys = desired
			s.localMatrixUnconfirmed = false
			return nil
		}
		allowed := make(map[remoteinput.Code]bool, len(desired))
		for code := range desired {
			if !s.localMatrixOrphans[code] {
				allowed[code] = true
			}
		}
		if err := s.keys.replaceSource(ctx, sourceLocalMatrix, allowed); err != nil {
			return err
		}
		s.localKeys = desired
		s.localMatrixUnconfirmed = false
		return nil
	}
	var removed, added []remoteinput.Code
	for code := range s.localKeys {
		if !desired[code] {
			removed = append(removed, code)
		}
	}
	for code := range desired {
		if !s.localKeys[code] {
			added = append(added, code)
		}
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i] < removed[j] })
	sort.Slice(added, func(i, j int) bool { return added[i] < added[j] })
	for _, transition := range []struct {
		codes  []remoteinput.Code
		action remoteinput.Action
	}{{removed, remoteinput.ActionRelease}, {added, remoteinput.ActionPress}} {
		for _, code := range transition.codes {
			if s.localMatrixOrphans[code] {
				continue
			}
			frame := protocol.InputFrame{Device: uint8(remoteinput.DeviceKeyboard), Kind: uint8(remoteinput.KindKey), Action: uint8(transition.action), Code: uint16(code)}
			if err := s.keys.ApplyFrom(ctx, sourceLocalMatrix, frame); err != nil {
				s.localMatrixUnconfirmed = true
				return err
			}
		}
	}
	s.localKeys = desired
	return nil
}

// shapeLocked rewrites raw frames with the same playhid mapping the host used
// to apply before the stream. Gamepad frames pass through, so a host that
// already shaped its events is unchanged. Local frames always go through it.
// Remote frames do too once a runtime observation has stored the keyboard bit.
func (s *controllerPortsSink) shapeLocked(source inputSource, f protocol.InputFrame) (protocol.InputFrame, bool) {
	if source != sourceLocal && !s.observed {
		return f, true
	}
	event := frameEvent(f)
	// Kit-local pads keep their players on every route: the joystick matrix
	// and the legacy pad merge union them per player.
	if source == sourceLocal && s.binding == nil && event.Device != remoteinput.DeviceGamepad {
		event.Player = 0
	}
	shaped, ok := playhid.StreamEvent(event, s.keyboardModeLocked())
	if !ok {
		return protocol.InputFrame{}, false
	}
	f.Player = shaped.Player
	f.Device = uint8(shaped.Device)
	f.Kind = uint8(shaped.Kind)
	f.Action = uint8(shaped.Action)
	f.Code = uint16(shaped.Code)
	f.Value = shaped.Value
	return f, true
}

func (s *controllerPortsSink) applyUnboundLocked(ctx context.Context, source inputSource, f protocol.InputFrame, expected *MatrixBinding, validate func(context.Context) error) error {
	if keyboardFrame(f) {
		if s.keys != nil && f.Code >= uint16(zx81keys.KeyShift) {
			return s.keys.applyFromBound(ctx, source, f, expected, validate)
		}
		if s.keys != nil {
			return nil
		}
		if s.fallback != nil {
			return s.fallback.Apply(f)
		}
		return nil
	}
	if s.pads != nil {
		return s.pads.ApplyFrom(source, f)
	}
	if s.fallback != nil {
		// Without the merge there is one pad for every kit-local player.
		if source == sourceLocal {
			f.Player = 0
		}
		return s.fallback.Apply(f)
	}
	return nil
}

func (s *controllerPortsSink) applyPortsLocked(ctx context.Context, source inputSource, f protocol.InputFrame) error {
	if f.Player > 1 || f.Device != uint8(remoteinput.DeviceGamepad) {
		return bridge.RejectInput("unsupported controller event")
	}
	event := frameEvent(f)
	if !validControllerEvent(event, s.binding) {
		return bridge.RejectInput("unsupported controller control")
	}
	if s.haltPublish {
		return nil
	}
	if source == sourceLocal {
		before := s.localClaim
		s.localClaim[event.Player] = true
		if err := s.sources[source].Apply(event); err != nil {
			s.localClaim = before
			return err
		}
		if before != s.localClaim {
			return s.publishAllLocked(ctx)
		}
		return s.publishPortLocked(ctx, event.Player, true)
	}
	port, ok := remotePort(event.Player, s.localClaim)
	if !ok {
		// A local claim can temporarily exclude a previously mapped remote
		// player. Its releases still retire retained holds, so reopening a
		// port cannot replay a button or stick the sender already released.
		if event.Action == remoteinput.ActionRelease || (event.Kind == remoteinput.KindAxis && event.Value == 0) {
			if err := s.sources[source].Apply(event); err != nil {
				return err
			}
		}
		return bridge.RejectInput("no free controller port")
	}
	if err := s.sources[source].Apply(event); err != nil {
		return err
	}
	return s.publishPortLocked(ctx, port, true)
}

func validControllerEvent(e remoteinput.Event, binding *ControllerBinding) bool {
	if e.Kind == remoteinput.KindAxis {
		return e.Action == remoteinput.ActionAbsolute && e.Value >= -32768 && e.Value <= 32767 &&
			(e.Code == remoteinput.AxisLeftX || e.Code == remoteinput.AxisLeftY ||
				(binding.Analog && (e.Code == remoteinput.AxisRightX || e.Code == remoteinput.AxisRightY)))
	}
	return e.Kind == remoteinput.KindButton && (e.Action == remoteinput.ActionPress || e.Action == remoteinput.ActionRelease) && e.Value == 0 &&
		((e.Code >= remoteinput.ButtonDPadUp && e.Code <= remoteinput.ButtonSelect) || (binding.Keypad && e.Code >= remoteinput.Keypad0 && e.Code <= remoteinput.KeypadHash) ||
			(binding.XY && (e.Code == remoteinput.ButtonX || e.Code == remoteinput.ButtonY)) ||
			(binding.Shoulders && (e.Code == remoteinput.ButtonL || e.Code == remoteinput.ButtonR)) ||
			(binding.Analog && triggerBit(e.Code) != 0))
}

// Keypad-port cores (Coleco) have no Start or Select on the original
// controller, and a modern pad has no keypad. On those cores Start also
// presses keypad 1 (the usual one-player game select) and Select also presses
// keypad * (the usual replay key). The Start/Select bitmap bits stay set.
const (
	keypadAliasStart  = uint16(1) << 1 // keypad 1
	keypadAliasSelect = uint16(1) << (remoteinput.KeypadStar - remoteinput.Keypad0)
)

func extraButtonBit(code remoteinput.Code) uint16 {
	switch code {
	case remoteinput.ButtonX:
		return 1 << 8
	case remoteinput.ButtonY:
		return 1 << 9
	case remoteinput.ButtonL:
		return 1 << 10
	case remoteinput.ButtonR:
		return 1 << 11
	}
	return 0
}

// triggerBit is the snapshot bit of the four buttons only a pad with sticks
// has (fes.gamepad.analog), or zero.
func triggerBit(code remoteinput.Code) uint16 {
	switch code {
	case remoteinput.ButtonL2:
		return 1 << 12
	case remoteinput.ButtonR2:
		return 1 << 13
	case remoteinput.ButtonL3:
		return 1 << 14
	case remoteinput.ButtonR3:
		return 1 << 15
	}
	return 0
}

// analogSnapshot is a snapshot with sticks: the buttons as they are held, the
// left stick as a stick and not as the D-pad, and both sticks' axes. The
// runtime takes -32767..32767.
func analogSnapshot(snapshot remoteinput.Snapshot) (buttons uint16, axes [4]int16) {
	resting := remoteinput.Snapshot{Pressed: snapshot.Pressed}
	buttons, _ = controllerSnapshot(resting, false)
	for _, code := range snapshot.Pressed {
		buttons |= triggerBit(code)
	}
	for i, code := range stickAxes {
		axes[i] = snapshot.Axes[code]
		if axes[i] == -32768 {
			axes[i] = -32767
		}
	}
	return
}

func controllerSnapshot(snapshot remoteinput.Snapshot, keypadPorts bool) (buttons, keypad uint16) {
	// Shared bitmap is Up,Down,Left,Right,A,B,Select,Start,X,Y,L,R. Events for
	// controls the core's pads lack never reach a source.
	for _, code := range snapshot.Pressed {
		buttons |= extraButtonBit(code)
		if code >= remoteinput.ButtonDPadUp && code <= remoteinput.ButtonB {
			buttons |= 1 << (code - remoteinput.ButtonDPadUp)
		}
		if code == remoteinput.ButtonSelect {
			buttons |= 1 << 6
			if keypadPorts {
				keypad |= keypadAliasSelect
			}
		}
		if code == remoteinput.ButtonStart {
			buttons |= 1 << 7
			if keypadPorts {
				keypad |= keypadAliasStart
			}
		}
		if code >= remoteinput.Keypad0 && code <= remoteinput.KeypadHash {
			keypad |= 1 << (code - remoteinput.Keypad0)
		}
	}
	if x := snapshot.Axes[remoteinput.AxisLeftX]; x < -8000 {
		buttons |= 1 << 2
	} else if x > 8000 {
		buttons |= 1 << 3
	}
	if y := snapshot.Axes[remoteinput.AxisLeftY]; y < -8000 {
		buttons |= 1
	} else if y > 8000 {
		buttons |= 1 << 1
	}
	return
}

func (s *controllerPortsSink) mergedSnapshotLocked(port uint8) remoteinput.Snapshot {
	local := s.sources[sourceLocal].SnapshotForPlayer(port)
	remotePlayer, ok := remotePlayerForPort(port, s.localClaim)
	if !ok {
		return mergeSnapshots(local, remoteinput.Snapshot{})
	}
	return mergeSnapshots(local, s.sources[sourceRemote].SnapshotForPlayer(remotePlayer))
}

func (s *controllerPortsSink) publishAllLocked(ctx context.Context) error {
	var result error
	for port := uint8(0); port < controllerPortCount; port++ {
		if err := s.publishPortLocked(ctx, port, false); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

// publishPortLocked posts one port. The caller holds mu on entry and on
// return. mu is not held across poster: a host set_controller must not block
// kit-local apply on the same lock the local socket needs drained. A post
// that finishes behind a newer decision does not commit, and the last stale
// completion on that port republishes the current snapshot.
func (s *controllerPortsSink) publishPortLocked(ctx context.Context, port uint8, force bool) error {
	s.initPublishLocked()
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if s.haltPublish {
			return nil
		}
		if s.binding == nil || s.poster == nil {
			return errors.New("controller binding is inactive")
		}
		merged := s.mergedSnapshotLocked(port)
		buttons, keypad := controllerSnapshot(merged, s.binding.Keypad)
		var axes [4]int16
		// A core that takes sticks gets them with every snapshot; any other
		// core gets the left stick as its D-pad, as before.
		analog := s.binding.Analog && s.analog != nil
		if analog {
			buttons, axes = analogSnapshot(merged)
			keypad = 0
		}
		rest := buttons == 0 && keypad == 0 && axes == [4]int16{}
		unchanged := s.level[port].known && s.level[port].buttons == buttons && s.level[port].keypad == keypad && s.level[port].axes == axes
		if !force && (unchanged || (!s.level[port].known && rest)) {
			s.level[port].known = true
			s.dirty[port] = !rest
			return nil
		}
		binding := *s.binding
		s.publishSeq[port]++
		seq := s.publishSeq[port]
		s.inflight[port]++
		// A failed request can have applied: release must still attempt zero.
		s.dirty[port] = true
		poster, analogPoster := s.poster, s.analog
		s.mu.Unlock()

		var err error
		if analog {
			err = analogPoster(ctx, binding.PackageID, binding.Generation, port, buttons, axes)
		} else {
			err = poster(ctx, binding.PackageID, binding.Generation, port, buttons, keypad)
		}

		s.mu.Lock()
		s.inflight[port]--
		// ReleaseAll waits until every port is idle. A stale republish below
		// is per port and must not wait for the other port.
		if s.inflight[0] == 0 && s.inflight[1] == 0 {
			s.publish.Broadcast()
		}
		if err != nil {
			return err
		}
		if s.haltPublish || s.binding == nil || !sameBinding(s.binding, &binding) {
			return nil
		}
		if seq == s.publishSeq[port] {
			s.level[port] = portLevel{buttons: buttons, keypad: keypad, axes: axes, known: true}
			s.dirty[port] = !rest
			return nil
		}
		// This post is stale. If it was the last in flight for this port, the
		// runtime may now be showing it. Republish even while the other port
		// still has a post in flight.
		if s.inflight[port] == 0 {
			force = true
			continue
		}
		return nil
	}
}

func (s *controllerPortsSink) initPublishLocked() {
	s.publishOnce.Do(func() { s.publish.L = &s.mu })
}
