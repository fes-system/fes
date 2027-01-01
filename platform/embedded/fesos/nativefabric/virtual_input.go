// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// VirtualGamepadBaseID is the first device ID reserved for synthetic gamepads
	// injected over /v1/development/input/gamepad, well above wired (1..4) and
	// Bluetooth (101..104) IDs.
	VirtualGamepadBaseID = 1000

	// MaxVirtualGamepads is the maximum number of concurrent virtual gamepads.
	MaxVirtualGamepads = 4

	maxVirtualQueue     = 64
	defaultKeyboardHold = 60 * time.Millisecond
	defaultGamepadHold  = 80 * time.Millisecond
	defaultMouseHold    = 60 * time.Millisecond
	minHoldDuration     = 10 * time.Millisecond
	maxHoldDuration     = 2000 * time.Millisecond
)

type virtualGamepad struct {
	id         int
	name       string
	vendor     uint16
	product    uint16
	version    uint16
	kind       controllers.Kind
	bluetooth  bool
	player     int
	buttons    controllers.Button
	leftX      int16
	leftY      int16
	rawButtons uint32
	rawAxes    [6]int16
	stateSeq   uint64
}

func (g *virtualGamepad) padState() usbhub.GamepadPadState {
	return usbhub.GamepadPadState{
		ID:         g.id,
		Player:     uint8(g.player),
		Buttons:    g.buttons,
		LeftX:      g.leftX,
		LeftY:      g.leftY,
		RawButtons: g.rawButtons,
		RawAxes:    g.rawAxes,
	}
}

func (g *virtualGamepad) neutral() bool {
	return g.buttons == 0 && g.leftX == 0 && g.leftY == 0 && g.rawButtons == 0 && g.rawAxes == ([6]int16{})
}

func (g *virtualGamepad) snapshot() agentapi.DevVirtualGamepad {
	var vendor, product string
	if g.vendor != 0 || g.product != 0 {
		vendor = fmt.Sprintf("%04x", g.vendor)
		product = fmt.Sprintf("%04x", g.product)
	}
	return agentapi.DevVirtualGamepad{
		ID:         g.id,
		Name:       g.name,
		Kind:       g.kind.String(),
		Vendor:     vendor,
		Product:    product,
		Bluetooth:  g.bluetooth,
		Player:     g.player,
		Buttons:    buttonNames(g.buttons),
		LeftX:      g.leftX,
		LeftY:      g.leftY,
		RawButtons: g.rawButtons,
		RawAxes:    g.rawAxes,
	}
}

// VirtualMultiSource wraps an optional physical ProgramMultiSource and merges
// synthetic keyboard, gamepad, and mouse input injected through /v1/development/input*.
type VirtualMultiSource struct {
	base  ProgramMultiSource
	ready chan struct{}

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	mu sync.Mutex

	physKB        [8]byte
	virtKB        [8]byte
	lastMergedKB  [8]byte
	kbQueue       [][8]byte
	virtTokenSeq  uint64
	virtKeyOwner  [256]uint64
	virtModHeld   uint8
	virtModTapRef [8]int
	virtModBitSeq [8]uint64

	physPadValid         bool
	physPad              usbhub.GamepadUpdate
	virtPads             map[int]*virtualGamepad
	virtPadGen           uint64
	lastMergedPadValid   bool
	lastMergedPad        usb.GamepadState
	lastMergedHome       bool
	lastMergedPorts      [usbhub.MaxPlayerPorts]uint8
	lastMergedActiveCnt  uint8
	lastMergedActivePads [usbhub.MaxGamepadDevices]usbhub.GamepadPadState
	padQueue             []usbhub.GamepadUpdate

	physMouseButtons       uint8
	virtMouseButtons       uint8
	remoteMouseButtons     uint8
	lastMergedMouseButtons uint8
	mouseQueue             []usbhub.MouseUpdate
	virtMouseSeq           uint64

	remoteKBHeld map[uint8]bool
	remotePads   [usbhub.MaxPlayerPorts]remoteGamepadState
}

type remoteGamepadState struct {
	buttons controllers.Button
	leftX   int16
	leftY   int16
	rightX  int16
	rightY  int16
}

func (g remoteGamepadState) neutral() bool {
	return g.buttons == 0 && g.leftX == 0 && g.leftY == 0 && g.rightX == 0 && g.rightY == 0
}

var (
	_ ProgramMultiSource                = (*VirtualMultiSource)(nil)
	_ agentapi.DevelopmentInputController = (*VirtualMultiSource)(nil)
)

// NewVirtualMultiSource constructs a VirtualMultiSource over base (which may be
// nil in unit tests). Call Close when the owning platform shuts down.
func NewVirtualMultiSource(base ProgramMultiSource) *VirtualMultiSource {
	v := &VirtualMultiSource{
		base:     base,
		ready:    make(chan struct{}, 1),
		done:     make(chan struct{}),
		virtPads: map[int]*virtualGamepad{},
		physPad:  usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1}},
	}
	if base != nil {
		if ch := base.Ready(); ch != nil {
			v.wg.Add(1)
			go func() {
				defer v.wg.Done()
				for {
					select {
					case <-v.done:
						return
					case _, ok := <-ch:
						if !ok {
							return
						}
						v.signalReady()
					}
				}
			}()
		}
	}
	return v
}

// Close stops any background readiness forwarder attached to base.
func (v *VirtualMultiSource) Close() {
	if v == nil {
		return
	}
	v.closeOnce.Do(func() {
		close(v.done)
		v.wg.Wait()
	})
}

func (v *VirtualMultiSource) signalReady() {
	select {
	case v.ready <- struct{}{}:
	default:
	}
}

func (v *VirtualMultiSource) Ready() <-chan struct{} {
	if v == nil {
		return nil
	}
	return v.ready
}

func (v *VirtualMultiSource) Service() error {
	return v.serviceInternal(false)
}

func (v *VirtualMultiSource) ServiceFast() error {
	return v.serviceInternal(true)
}

func (v *VirtualMultiSource) serviceInternal(fast bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.base == nil {
		return nil
	}
	var err error
	if fast {
		if f, ok := v.base.(interface{ ServiceFast() error }); ok {
			err = f.ServiceFast()
		} else {
			err = v.base.Service()
		}
	} else {
		err = v.base.Service()
	}
	if err != nil {
		return err
	}
	v.drainPhysicalLocked()
	return nil
}

func (v *VirtualMultiSource) drainPhysicalLocked() {
	if v.base == nil {
		return
	}
	for {
		rep, ok := v.base.NextKeyboardReport()
		if !ok {
			break
		}
		v.physKB = rep
		v.recomputeKeyboardLocked()
	}
	for {
		upd, ok := v.base.NextGamepadUpdate()
		if !ok {
			break
		}
		v.physPadValid = true
		v.physPad = upd
		v.recomputeGamepadLocked(false)
	}
	for {
		m, ok := v.base.NextMouseUpdate()
		if !ok {
			break
		}
		v.physMouseButtons = m.Buttons
		v.enqueueMouseLocked(m.DX, m.DY)
	}
}

func (v *VirtualMultiSource) NextKeyboardReport() ([8]byte, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.kbQueue) == 0 {
		return [8]byte{}, false
	}
	rep := v.kbQueue[0]
	v.kbQueue = v.kbQueue[1:]
	return rep, true
}

func (v *VirtualMultiSource) NextGamepadUpdate() (usbhub.GamepadUpdate, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.padQueue) == 0 {
		return usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1}}, false
	}
	upd := v.padQueue[0]
	v.padQueue = v.padQueue[1:]
	return upd, true
}

func (v *VirtualMultiSource) NextMouseUpdate() (usbhub.MouseUpdate, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.mouseQueue) == 0 {
		return usbhub.MouseUpdate{}, false
	}
	upd := v.mouseQueue[0]
	v.mouseQueue = v.mouseQueue[1:]
	return upd, true
}

func (v *VirtualMultiSource) GamepadGeneration() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	var baseGen uint64
	if v.base != nil {
		baseGen = v.base.GamepadGeneration()
	}
	return baseGen + v.virtPadGen
}

func (v *VirtualMultiSource) sortedVirtualPadsLocked() []*virtualGamepad {
	if len(v.virtPads) == 0 {
		return nil
	}
	out := make([]*virtualGamepad, 0, len(v.virtPads))
	for _, vp := range v.virtPads {
		out = append(out, vp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func (v *VirtualMultiSource) GamepadDevicesInto(dst []usbhub.GamepadDevice) int {
	if len(dst) == 0 {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	count := 0
	if v.base != nil {
		count = v.base.GamepadDevicesInto(dst)
	}
	for _, vp := range v.sortedVirtualPadsLocked() {
		if count >= len(dst) {
			break
		}
		dst[count] = usbhub.GamepadDevice{
			ID:           vp.id,
			Name:         vp.name,
			IdentityName: vp.name,
			Vendor:       vp.vendor,
			Product:      vp.product,
			Version:      vp.version,
			Kind:         vp.kind,
			Bluetooth:    vp.bluetooth,
			Player:       vp.player,
			Buttons:      vp.buttons,
			LeftX:        vp.leftX,
			LeftY:        vp.leftY,
			RawButtons:   vp.rawButtons,
			RawAxes:      vp.rawAxes,
		}
		count++
	}
	return count
}

func (v *VirtualMultiSource) KeyboardNeutral() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.virtKB != ([8]byte{}) || len(v.remoteKBHeld) != 0 {
		return false
	}
	return v.base == nil || v.base.KeyboardNeutral()
}

func (v *VirtualMultiSource) GamepadNeutral() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, vp := range v.virtPads {
		if !vp.neutral() {
			return false
		}
	}
	for _, rp := range v.remotePads {
		if !rp.neutral() {
			return false
		}
	}
	return v.base == nil || v.base.GamepadNeutral()
}

func (v *VirtualMultiSource) MouseNeutral() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.virtMouseButtons != 0 || v.remoteMouseButtons != 0 {
		return false
	}
	return v.base == nil || v.base.MouseNeutral()
}

func (v *VirtualMultiSource) SetGameplayActive(active bool) error {
	if v.base == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.SetGameplayActive(active)
}

func (v *VirtualMultiSource) StartPairing(d time.Duration) error {
	if v.base == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.StartPairing(d)
}

func (v *VirtualMultiSource) StopPairing() error {
	if v.base == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.StopPairing()
}

func (v *VirtualMultiSource) PairingActive() bool {
	if v.base == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.PairingActive()
}

func (v *VirtualMultiSource) PairingRemaining() time.Duration {
	if v.base == nil {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.PairingRemaining()
}

func (v *VirtualMultiSource) BluetoothSnapshot() usbhub.BluetoothSnapshot {
	if v.base == nil {
		return usbhub.BluetoothSnapshot{}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.BluetoothSnapshot()
}

func (v *VirtualMultiSource) BluetoothGeneration() uint64 {
	if v.base == nil {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.BluetoothGeneration()
}

func (v *VirtualMultiSource) ForgetBluetoothDevice(addr string) error {
	if v.base == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.ForgetBluetoothDevice(addr)
}

func (v *VirtualMultiSource) syncPhysicalPadPlayersLocked() {
	if v.base == nil || !v.physPadValid {
		return
	}
	var phys [usbhub.MaxGamepadDevices]usbhub.GamepadDevice
	n := v.base.GamepadDevicesInto(phys[:])
	for i := 0; i < int(v.physPad.PadCount) && i < len(v.physPad.Pads); i++ {
		for j := 0; j < n; j++ {
			if phys[j].ID == v.physPad.Pads[i].ID {
				v.physPad.Pads[i].Player = uint8(phys[j].Player)
				break
			}
		}
	}
}

func (v *VirtualMultiSource) SetPlayerPort(padID int, player int) error {
	if player < 1 || player > usbhub.MaxPlayerPorts {
		return errors.New("virtual input: invalid player port")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	var phys [usbhub.MaxGamepadDevices]usbhub.GamepadDevice
	physCount := 0
	if v.base != nil {
		physCount = v.base.GamepadDevicesInto(phys[:])
	}
	findPhysByID := func(id int) (usbhub.GamepadDevice, bool) {
		for i := 0; i < physCount; i++ {
			if phys[i].ID == id {
				return phys[i], true
			}
		}
		return usbhub.GamepadDevice{}, false
	}
	findPhysByPlayer := func(p int) (usbhub.GamepadDevice, bool) {
		for i := 0; i < physCount; i++ {
			if phys[i].Player == p {
				return phys[i], true
			}
		}
		return usbhub.GamepadDevice{}, false
	}
	findVirtByPlayer := func(p int, excludeID int) *virtualGamepad {
		for oid, other := range v.virtPads {
			if oid != excludeID && other.player == p {
				return other
			}
		}
		return nil
	}

	if vp, ok := v.virtPads[padID]; ok {
		oldPlayer := vp.player
		virtOwner := findVirtByPlayer(player, padID)
		physOwner, physOwnerFound := findPhysByPlayer(player)
		if oldPlayer == player && virtOwner == nil && !physOwnerFound {
			return nil
		}
		if physOwnerFound {
			if oldPlayer >= 1 && oldPlayer <= usbhub.MaxPlayerPorts {
				if err := v.base.SetPlayerPort(physOwner.ID, oldPlayer); err != nil {
					return err
				}
			} else {
				clearer, ok := v.base.(interface{ ClearPlayerPort(int) error })
				if !ok {
					return errors.New("virtual input: cannot displace physical controller without a target port")
				}
				if err := clearer.ClearPlayerPort(physOwner.ID); err != nil {
					return err
				}
			}
			v.drainPhysicalLocked()
			v.syncPhysicalPadPlayersLocked()
		}
		if virtOwner != nil {
			virtOwner.player = oldPlayer
		}
		vp.player = player
		v.virtPadGen++
		v.recomputeGamepadLocked(false)
		return nil
	}

	if v.base == nil {
		return errors.New("virtual input: gamepad not connected")
	}
	physTarget, found := findPhysByID(padID)
	if !found {
		return errors.New("virtual input: gamepad not connected")
	}
	oldPlayer := physTarget.Player
	virtOwner := findVirtByPlayer(player, -1)
	if oldPlayer == player && virtOwner == nil {
		return nil
	}
	if err := v.base.SetPlayerPort(padID, player); err != nil {
		return err
	}
	if virtOwner != nil {
		virtOwner.player = oldPlayer
		v.virtPadGen++
	}
	v.drainPhysicalLocked()
	v.syncPhysicalPadPlayersLocked()
	v.recomputeGamepadLocked(false)
	return nil
}

func (v *VirtualMultiSource) SaveBondsIfDirty(ctx context.Context) (bool, error) {
	if v.base == nil {
		return false, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.SaveBondsIfDirty(ctx)
}

func (v *VirtualMultiSource) PausePolling(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.kbQueue = nil
	v.padQueue = nil
	v.mouseQueue = nil
	if v.base == nil {
		return nil
	}
	return v.base.PausePolling(ctx)
}

func (v *VirtualMultiSource) ResumePolling(ctx context.Context) error {
	if v.base == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.base.ResumePolling(ctx)
}

func (v *VirtualMultiSource) recomputeKeyboardLocked() {
	var next [8]byte
	next[0] = v.physKB[0] | v.virtKB[0]
	n := 0
	addUsage := func(usage uint8) {
		if usage >= 0xe0 && usage <= 0xe7 {
			next[0] |= 1 << (usage - 0xe0)
			return
		}
		if usage < 4 || usage > 0xdf {
			return
		}
		for i := 0; i < n; i++ {
			if next[2+i] == usage {
				return
			}
		}
		if n < 6 {
			next[2+n] = usage
			n++
		}
	}
	addKeys := func(src [8]byte) {
		for _, usage := range src[2:] {
			addUsage(usage)
		}
	}
	addKeys(v.physKB)
	addKeys(v.virtKB)
	if len(v.remoteKBHeld) > 0 {
		remoteUsages := make([]uint8, 0, len(v.remoteKBHeld))
		for usage, down := range v.remoteKBHeld {
			if down {
				remoteUsages = append(remoteUsages, usage)
			}
		}
		sort.Slice(remoteUsages, func(i, j int) bool { return remoteUsages[i] < remoteUsages[j] })
		for _, usage := range remoteUsages {
			addUsage(usage)
		}
	}
	if next != v.lastMergedKB {
		v.lastMergedKB = next
		if len(v.kbQueue) == maxVirtualQueue {
			copy(v.kbQueue, v.kbQueue[1:])
			v.kbQueue[len(v.kbQueue)-1] = next
		} else {
			v.kbQueue = append(v.kbQueue, next)
		}
	}
}

func mergeUSBStates(base, add usb.GamepadState) usb.GamepadState {
	out := base
	out.Buttons |= add.Buttons
	dBase := input.GamepadDirections(base)
	dAdd := input.GamepadDirections(add)
	var dirs [4]bool
	for i := range dirs {
		dirs[i] = dBase[i] || dAdd[i]
	}
	for i := 0; i < 4; i++ {
		if absInt16(add.Axes[i]) > absInt16(out.Axes[i]) {
			out.Axes[i] = add.Axes[i]
		}
	}
	for i := 4; i < 6; i++ {
		if add.Axes[i] > out.Axes[i] {
			out.Axes[i] = add.Axes[i]
		}
	}
	out.Hat = packHatDirections(dirs)
	return out
}

func absInt16(v int16) int {
	if v < 0 {
		return -int(v)
	}
	return int(v)
}

func packHatDirections(d [4]bool) int8 {
	up, down, left, right := d[0], d[1], d[2], d[3]
	if up && down {
		up, down = false, false
	}
	if left && right {
		left, right = false, false
	}
	switch {
	case up && right:
		return 1
	case down && right:
		return 3
	case down && left:
		return 5
	case up && left:
		return 7
	case up:
		return 0
	case right:
		return 2
	case down:
		return 4
	case left:
		return 6
	default:
		return -1
	}
}

func (v *VirtualMultiSource) recomputeGamepadLocked(force bool) {
	merged := usb.GamepadState{Hat: -1}
	home := false
	var ports [usbhub.MaxPlayerPorts]uint8
	var pads [usbhub.MaxGamepadDevices]usbhub.GamepadPadState
	var padCount uint8
	var nonNeutral [usbhub.MaxGamepadDevices]usbhub.GamepadPadState
	var nonNeutralCount uint8

	recordNonNeutral := func(snap usbhub.GamepadPadState) {
		if (snap.Buttons != 0 || snap.LeftX != 0 || snap.LeftY != 0 || snap.RightX != 0 || snap.RightY != 0 || snap.RawButtons != 0 || snap.RawAxes != ([6]int16{})) && int(nonNeutralCount) < len(nonNeutral) {
			nonNeutral[nonNeutralCount] = snap
			nonNeutralCount++
		}
	}

	if v.physPadValid {
		merged = mergeUSBStates(merged, v.physPad.State)
		home = v.physPad.HomePressed
		ports = v.physPad.Ports
		n := int(v.physPad.PadCount)
		if n > len(pads) {
			n = len(pads)
		}
		for i := 0; i < n; i++ {
			pads[padCount] = v.physPad.Pads[i]
			padCount++
			recordNonNeutral(v.physPad.Pads[i])
		}
	}

	for _, vp := range v.sortedVirtualPadsLocked() {
		st := controllers.State{
			Buttons: vp.buttons,
			LeftX:   vp.leftX,
			LeftY:   vp.leftY,
		}
		merged = mergeUSBStates(merged, st.ToUSBGamepadState())
		if vp.buttons&controllers.ButtonHome != 0 {
			home = true
		}
		if vp.player >= 1 && vp.player <= usbhub.MaxPlayerPorts {
			ports[vp.player-1] |= st.ToComputerMask()
		}
		snap := vp.padState()
		if int(padCount) < len(pads) {
			pads[padCount] = snap
			padCount++
		}
		recordNonNeutral(snap)
	}

	for playerIdx, rp := range v.remotePads {
		if rp.neutral() {
			continue
		}
		st := controllers.State{
			Buttons: rp.buttons,
			LeftX:   rp.leftX,
			LeftY:   rp.leftY,
		}
		merged = mergeUSBStates(merged, st.ToUSBGamepadState())
		ports[playerIdx] |= st.ToComputerMask()
		snap := usbhub.GamepadPadState{
			ID:      RemoteGamepadBaseID + playerIdx,
			Player:  uint8(playerIdx + 1),
			Buttons: rp.buttons,
			LeftX:   rp.leftX,
			LeftY:   rp.leftY,
			RightX:  rp.rightX,
			RightY:  rp.rightY,
		}
		if int(padCount) < len(pads) {
			pads[padCount] = snap
			padCount++
		}
		recordNonNeutral(snap)
	}

	if force || !v.lastMergedPadValid || merged != v.lastMergedPad || home != v.lastMergedHome ||
		ports != v.lastMergedPorts || nonNeutralCount != v.lastMergedActiveCnt || nonNeutral != v.lastMergedActivePads {
		v.lastMergedPadValid = true
		v.lastMergedPad = merged
		v.lastMergedHome = home
		v.lastMergedPorts = ports
		v.lastMergedActiveCnt = nonNeutralCount
		v.lastMergedActivePads = nonNeutral
		upd := usbhub.GamepadUpdate{
			State:       merged,
			HomePressed: home,
			Ports:       ports,
			PadCount:    padCount,
			Pads:        pads,
		}
		if len(v.padQueue) == maxVirtualQueue {
			copy(v.padQueue, v.padQueue[1:])
			v.padQueue[len(v.padQueue)-1] = upd
		} else {
			v.padQueue = append(v.padQueue, upd)
		}
	}
}

func (v *VirtualMultiSource) enqueueMouseLocked(dx, dy int8) {
	buttons := (v.physMouseButtons | v.virtMouseButtons | v.remoteMouseButtons) & 0x07
	if dx == 0 && dy == 0 && buttons == v.lastMergedMouseButtons {
		return
	}
	v.lastMergedMouseButtons = buttons
	upd := usbhub.MouseUpdate{DX: dx, DY: dy, Buttons: buttons}
	if len(v.mouseQueue) == maxVirtualQueue {
		tail := &v.mouseQueue[len(v.mouseQueue)-1]
		if tail.Buttons == upd.Buttons {
			sx := int(tail.DX) + int(upd.DX)
			sy := int(tail.DY) + int(upd.DY)
			if sx >= -128 && sx <= 127 && sy >= -128 && sy <= 127 {
				tail.DX = int8(sx)
				tail.DY = int8(sy)
				return
			}
		}
		copy(v.mouseQueue, v.mouseQueue[1:])
		v.mouseQueue[len(v.mouseQueue)-1] = upd
	} else {
		v.mouseQueue = append(v.mouseQueue, upd)
	}
}

func (v *VirtualMultiSource) statusLocked() agentapi.DevInputStatus {
	var keys []uint8
	for _, u := range v.virtKB[2:] {
		if u != 0 {
			keys = append(keys, u)
		}
	}
	sorted := v.sortedVirtualPadsLocked()
	var gamepads []agentapi.DevVirtualGamepad
	if len(sorted) > 0 {
		gamepads = make([]agentapi.DevVirtualGamepad, 0, len(sorted))
		for _, vp := range sorted {
			gamepads = append(gamepads, vp.snapshot())
		}
	}
	return agentapi.DevInputStatus{
		Available:         true,
		KeyboardModifiers: v.virtKB[0],
		KeyboardKeys:      keys,
		MouseButtons:      v.virtMouseButtons,
		Gamepads:          gamepads,
	}
}

// DevInputStatus returns the live synthetic input state for GET /v1/development/input.
func (v *VirtualMultiSource) DevInputStatus(context.Context) (agentapi.DevInputStatus, *protocol.APIError) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.statusLocked(), nil
}

func clampHoldDuration(ms int, fallback time.Duration) time.Duration {
	if ms <= 0 {
		return fallback
	}
	d := time.Duration(ms) * time.Millisecond
	if d < minHoldDuration {
		return minHoldDuration
	}
	if d > maxHoldDuration {
		return maxHoldDuration
	}
	return d
}

func sleepHold(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

var keyNameToUSBUsage = map[string]uint8{
	"a": 0x04, "b": 0x05, "c": 0x06, "d": 0x07, "e": 0x08, "f": 0x09, "g": 0x0a,
	"h": 0x0b, "i": 0x0c, "j": 0x0d, "k": 0x0e, "l": 0x0f, "m": 0x10, "n": 0x11,
	"o": 0x12, "p": 0x13, "q": 0x14, "r": 0x15, "s": 0x16, "t": 0x17, "u": 0x18,
	"v": 0x19, "w": 0x1a, "x": 0x1b, "y": 0x1c, "z": 0x1d,
	"1": 0x1e, "2": 0x1f, "3": 0x20, "4": 0x21, "5": 0x22,
	"6": 0x23, "7": 0x24, "8": 0x25, "9": 0x26, "0": 0x27,
	"enter": 0x28, "return": 0x28, "esc": 0x29, "escape": 0x29,
	"backspace": 0x2a, "tab": 0x2b, "space": 0x2c,
	"-": 0x2d, "minus": 0x2d, "=": 0x2e, "equals": 0x2e,
	"[": 0x2f, "leftbracket": 0x2f, "]": 0x30, "rightbracket": 0x30,
	"\\": 0x31, "backslash": 0x31, ";": 0x33, "semicolon": 0x33,
	"'": 0x34, "apostrophe": 0x34, "quote": 0x34,
	"`": 0x35, "grave": 0x35, ",": 0x36, "comma": 0x36,
	".": 0x37, "period": 0x37, "/": 0x38, "slash": 0x38,
	"f1": 0x3a, "f2": 0x3b, "f3": 0x3c, "f4": 0x3d, "f5": 0x3e, "f6": 0x3f,
	"f7": 0x40, "f8": 0x41, "f9": 0x42, "f10": 0x43, "f11": 0x44, "f12": 0x45,
	"insert": 0x49, "home": 0x4a, "pageup": 0x4b, "delete": 0x4c, "end": 0x4d, "pagedown": 0x4e,
	"right": 0x4f, "left": 0x50, "down": 0x51, "up": 0x52,
}

func resolveKeyboardUsage(req agentapi.DevKeyboardRequest) (uint8, *protocol.APIError) {
	if req.Usage != 0 {
		if req.Usage < 0x04 || req.Usage > 0xdf {
			return 0, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "keyboard usage out of range"}
		}
		return req.Usage, nil
	}
	key := strings.ToLower(strings.TrimSpace(req.Key))
	if key == "" {
		return 0, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "keyboard action requires key or usage"}
	}
	u, ok := keyNameToUSBUsage[key]
	if !ok {
		return 0, &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("unknown key %q", req.Key)}
	}
	return u, nil
}

func (v *VirtualMultiSource) addVirtKeyLocked(usage uint8) {
	for i := 2; i < 8; i++ {
		if v.virtKB[i] == usage {
			return
		}
	}
	for i := 2; i < 8; i++ {
		if v.virtKB[i] == 0 {
			v.virtKB[i] = usage
			return
		}
	}
}

func (v *VirtualMultiSource) removeVirtKeyLocked(usage uint8) {
	for i := 2; i < 8; i++ {
		if v.virtKB[i] == usage {
			v.virtKB[i] = 0
		}
	}
}

func (v *VirtualMultiSource) recomputeVirtModifiersLocked() {
	mods := v.virtModHeld
	for b := 0; b < 8; b++ {
		if v.virtModTapRef[b] > 0 {
			mods |= 1 << b
		}
	}
	v.virtKB[0] = mods
}

func (v *VirtualMultiSource) clearVirtKeyboardStateLocked() {
	v.virtKB = [8]byte{}
	v.virtKeyOwner = [256]uint64{}
	v.virtModHeld = 0
	for b := 0; b < 8; b++ {
		v.virtModTapRef[b] = 0
		v.virtModBitSeq[b]++
	}
}

// DevInputKeyboard applies synthetic keyboard presses, releases, taps, full boot
// reports, or clears for POST /v1/development/input/keyboard.
func (v *VirtualMultiSource) DevInputKeyboard(ctx context.Context, req agentapi.DevKeyboardRequest) (agentapi.DevInputStatus, *protocol.APIError) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "clear":
		v.mu.Lock()
		v.clearVirtKeyboardStateLocked()
		v.recomputeKeyboardLocked()
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "report":
		if len(req.Keys) > 6 {
			return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "keyboard report accepts at most 6 keys"}
		}
		var rep [8]byte
		rep[0] = req.Modifiers
		for i, u := range req.Keys {
			if u != 0 && (u < 0x04 || u > 0xdf) {
				return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "keyboard usage out of range"}
			}
			rep[2+i] = u
		}
		v.mu.Lock()
		v.clearVirtKeyboardStateLocked()
		v.virtTokenSeq++
		tok := v.virtTokenSeq
		v.virtModHeld = rep[0]
		for _, u := range rep[2:] {
			if u != 0 {
				v.virtKeyOwner[u] = tok
			}
		}
		v.virtKB = rep
		v.recomputeKeyboardLocked()
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "press":
		usage, apiErr := resolveKeyboardUsage(req)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		v.mu.Lock()
		v.virtTokenSeq++
		v.virtKeyOwner[usage] = v.virtTokenSeq
		v.virtModHeld |= req.Modifiers
		v.recomputeVirtModifiersLocked()
		v.addVirtKeyLocked(usage)
		v.recomputeKeyboardLocked()
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "release":
		usage, apiErr := resolveKeyboardUsage(req)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		v.mu.Lock()
		v.virtKeyOwner[usage] = 0
		v.virtModHeld &^= req.Modifiers
		for b := 0; b < 8; b++ {
			if req.Modifiers&(1<<b) != 0 {
				v.virtModTapRef[b] = 0
				v.virtModBitSeq[b]++
			}
		}
		v.recomputeVirtModifiersLocked()
		v.removeVirtKeyLocked(usage)
		v.recomputeKeyboardLocked()
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "tap":
		usage, apiErr := resolveKeyboardUsage(req)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		hold := clampHoldDuration(req.HoldMS, defaultKeyboardHold)
		v.mu.Lock()
		v.virtTokenSeq++
		tapTok := v.virtTokenSeq
		v.virtKeyOwner[usage] = tapTok
		var tapModSeq [8]uint64
		for b := 0; b < 8; b++ {
			if req.Modifiers&(1<<b) != 0 {
				v.virtModTapRef[b]++
				tapModSeq[b] = v.virtModBitSeq[b]
			}
		}
		v.recomputeVirtModifiersLocked()
		v.addVirtKeyLocked(usage)
		v.recomputeKeyboardLocked()
		v.signalReady()
		v.mu.Unlock()

		sleepHold(ctx, hold)

		v.mu.Lock()
		changed := false
		if v.virtKeyOwner[usage] == tapTok {
			v.virtKeyOwner[usage] = 0
			v.removeVirtKeyLocked(usage)
			changed = true
		}
		for b := 0; b < 8; b++ {
			if req.Modifiers&(1<<b) != 0 && v.virtModBitSeq[b] == tapModSeq[b] && v.virtModTapRef[b] > 0 {
				v.virtModTapRef[b]--
				changed = true
			}
		}
		if changed {
			v.recomputeVirtModifiersLocked()
			v.recomputeKeyboardLocked()
			v.signalReady()
		}
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	default:
		return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("unsupported keyboard action %q", req.Action)}
	}
}

type buttonAlias struct {
	name string
	bit  controllers.Button
}

var gamepadButtonTable = []buttonAlias{
	{"south", controllers.ButtonSouth},
	{"a", controllers.ButtonSouth},
	{"east", controllers.ButtonEast},
	{"b", controllers.ButtonEast},
	{"west", controllers.ButtonWest},
	{"x", controllers.ButtonWest},
	{"north", controllers.ButtonNorth},
	{"y", controllers.ButtonNorth},
	{"l1", controllers.ButtonL1},
	{"l", controllers.ButtonL1},
	{"r1", controllers.ButtonR1},
	{"r", controllers.ButtonR1},
	{"l2", controllers.ButtonL2},
	{"r2", controllers.ButtonR2},
	{"select", controllers.ButtonSelect},
	{"back", controllers.ButtonSelect},
	{"start", controllers.ButtonStart},
	{"home", controllers.ButtonHome},
	{"guide", controllers.ButtonHome},
	{"l3", controllers.ButtonL3},
	{"r3", controllers.ButtonR3},
	{"up", controllers.ButtonDPadUp},
	{"dpad_up", controllers.ButtonDPadUp},
	{"down", controllers.ButtonDPadDown},
	{"dpad_down", controllers.ButtonDPadDown},
	{"left", controllers.ButtonDPadLeft},
	{"dpad_left", controllers.ButtonDPadLeft},
	{"right", controllers.ButtonDPadRight},
	{"dpad_right", controllers.ButtonDPadRight},
}

func parseGamepadButtons(names []string) (controllers.Button, *protocol.APIError) {
	var mask controllers.Button
	for _, raw := range names {
		norm := strings.ToLower(strings.TrimSpace(raw))
		matched := false
		for _, alias := range gamepadButtonTable {
			if alias.name == norm {
				mask |= alias.bit
				matched = true
				break
			}
		}
		if !matched {
			return 0, &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("unknown gamepad button %q", raw)}
		}
	}
	return mask, nil
}

func buttonNames(mask controllers.Button) []string {
	var out []string
	ordered := []buttonAlias{
		{"south", controllers.ButtonSouth},
		{"east", controllers.ButtonEast},
		{"west", controllers.ButtonWest},
		{"north", controllers.ButtonNorth},
		{"l1", controllers.ButtonL1},
		{"r1", controllers.ButtonR1},
		{"l2", controllers.ButtonL2},
		{"r2", controllers.ButtonR2},
		{"select", controllers.ButtonSelect},
		{"start", controllers.ButtonStart},
		{"l3", controllers.ButtonL3},
		{"r3", controllers.ButtonR3},
		{"home", controllers.ButtonHome},
		{"up", controllers.ButtonDPadUp},
		{"down", controllers.ButtonDPadDown},
		{"left", controllers.ButtonDPadLeft},
		{"right", controllers.ButtonDPadRight},
	}
	for _, item := range ordered {
		if mask&item.bit != 0 {
			out = append(out, item.name)
		}
	}
	return out
}

func parseGamepadKind(kind string) (controllers.Kind, string, uint16, uint16, uint16, *protocol.APIError) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "hid", "generic":
		return controllers.KindGenericHID, "Virtual USB Gamepad", 0x1209, 0x4647, 0x0100, nil
	case "dualsense":
		return controllers.KindDualSense, "DualSense Wireless Controller", 0x054c, 0x0ce6, 0x0100, nil
	case "dualshock4", "ds4":
		return controllers.KindDualShock4, "DualShock 4 Wireless Controller", 0x054c, 0x09cc, 0x0100, nil
	case "switchpro", "switch-pro":
		return controllers.KindSwitchPro, "Nintendo Switch Pro Controller", 0x057e, 0x2009, 0x0100, nil
	case "xinput":
		return controllers.KindXInput, "Xbox 360 Controller", 0x045e, 0x028e, 0x0114, nil
	case "xboxgip", "xbox-gip":
		return controllers.KindXboxGIP, "Xbox Wireless Controller", 0x045e, 0x0b12, 0x050f, nil
	default:
		return controllers.KindUnknown, "", 0, 0, 0, &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("unknown gamepad kind %q", kind)}
	}
}

func resolveVirtualGamepadID(id int) (int, *protocol.APIError) {
	if id == 0 {
		return VirtualGamepadBaseID, nil
	}
	if id < VirtualGamepadBaseID || id >= VirtualGamepadBaseID+MaxVirtualGamepads {
		return 0, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: fmt.Sprintf("virtual gamepad id must be between %d and %d", VirtualGamepadBaseID, VirtualGamepadBaseID+MaxVirtualGamepads-1),
		}
	}
	return id, nil
}

func (v *VirtualMultiSource) nextFreePlayerSlotLocked() int {
	var used [usbhub.MaxPlayerPorts + 1]bool
	if v.base != nil {
		var phys [usbhub.MaxGamepadDevices]usbhub.GamepadDevice
		n := v.base.GamepadDevicesInto(phys[:])
		for i := 0; i < n; i++ {
			if phys[i].Player >= 1 && phys[i].Player <= usbhub.MaxPlayerPorts {
				used[phys[i].Player] = true
			}
		}
	}
	for _, vp := range v.virtPads {
		if vp.player >= 1 && vp.player <= usbhub.MaxPlayerPorts {
			used[vp.player] = true
		}
	}
	for slot := 1; slot <= usbhub.MaxPlayerPorts; slot++ {
		if !used[slot] {
			return slot
		}
	}
	return 0
}

// DevInputGamepad attaches, detaches, or drives virtual gamepads for POST /v1/development/input/gamepad.
func (v *VirtualMultiSource) DevInputGamepad(ctx context.Context, req agentapi.DevGamepadRequest) (agentapi.DevInputStatus, *protocol.APIError) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "clear":
		v.mu.Lock()
		if len(v.virtPads) > 0 {
			clear(v.virtPads)
			v.virtPadGen++
			v.recomputeGamepadLocked(true)
			v.signalReady()
		}
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "attach":
		id, apiErr := resolveVirtualGamepadID(req.ID)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		if req.Player < 0 || req.Player > usbhub.MaxPlayerPorts {
			return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "gamepad player must be 0..4"}
		}
		kind, defName, defVid, defPid, defVer, apiErr := parseGamepadKind(req.Kind)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = defName
		}
		vid := req.Vendor
		pid := req.Product
		ver := req.Version
		if vid == 0 && pid == 0 {
			vid, pid, ver = defVid, defPid, defVer
		} else if ver == 0 {
			ver = 0x0100
		}

		v.mu.Lock()
		player := req.Player
		if player == 0 {
			if existing, ok := v.virtPads[id]; ok {
				player = existing.player
			} else {
				player = v.nextFreePlayerSlotLocked()
			}
		}
		v.virtPads[id] = &virtualGamepad{
			id:        id,
			name:      name,
			vendor:    vid,
			product:   pid,
			version:   ver,
			kind:      kind,
			bluetooth: req.Bluetooth,
			player:    player,
		}
		v.virtPadGen++
		v.recomputeGamepadLocked(true)
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "detach":
		id, apiErr := resolveVirtualGamepadID(req.ID)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		v.mu.Lock()
		if _, ok := v.virtPads[id]; !ok {
			v.mu.Unlock()
			return agentapi.DevInputStatus{}, &protocol.APIError{StatusCode: 404, Code: protocol.CodeTargetNotFound, Message: fmt.Sprintf("virtual gamepad %d is not attached", id)}
		}
		delete(v.virtPads, id)
		v.virtPadGen++
		v.recomputeGamepadLocked(true)
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "state", "tap":
		id, apiErr := resolveVirtualGamepadID(req.ID)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}
		buttons, apiErr := parseGamepadButtons(req.Buttons)
		if apiErr != nil {
			return agentapi.DevInputStatus{}, apiErr
		}

		v.mu.Lock()
		vp, ok := v.virtPads[id]
		if !ok {
			v.mu.Unlock()
			return agentapi.DevInputStatus{}, &protocol.APIError{StatusCode: 404, Code: protocol.CodeTargetNotFound, Message: fmt.Sprintf("virtual gamepad %d is not attached", id)}
		}
		vp.buttons = buttons
		vp.leftX = req.LeftX
		vp.leftY = req.LeftY
		vp.rawButtons = req.RawButtons
		vp.rawAxes = req.RawAxes
		vp.stateSeq++
		tapSeq := vp.stateSeq
		v.virtPadGen++
		v.recomputeGamepadLocked(false)
		v.signalReady()
		if action == "state" {
			st := v.statusLocked()
			v.mu.Unlock()
			return st, nil
		}
		v.mu.Unlock()

		hold := clampHoldDuration(req.HoldMS, defaultGamepadHold)
		sleepHold(ctx, hold)

		v.mu.Lock()
		if cur, still := v.virtPads[id]; still && cur == vp && cur.stateSeq == tapSeq {
			cur.buttons = 0
			cur.leftX = 0
			cur.leftY = 0
			cur.rawButtons = 0
			cur.rawAxes = [6]int16{}
			cur.stateSeq++
			v.virtPadGen++
			v.recomputeGamepadLocked(false)
			v.signalReady()
		}
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	default:
		return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("unsupported gamepad action %q", req.Action)}
	}
}

// DevInputMouse applies synthetic relative motion and button state for POST /v1/development/input/mouse.
func (v *VirtualMultiSource) DevInputMouse(ctx context.Context, req agentapi.DevMouseRequest) (agentapi.DevInputStatus, *protocol.APIError) {
	if req.Buttons > 0x07 {
		return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "mouse buttons mask must fit 0..7"}
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "clear":
		v.mu.Lock()
		v.virtMouseSeq++
		v.virtMouseButtons = 0
		v.enqueueMouseLocked(0, 0)
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "move", "state":
		v.mu.Lock()
		v.virtMouseSeq++
		v.virtMouseButtons = req.Buttons
		v.enqueueMouseLocked(req.DX, req.DY)
		v.signalReady()
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	case "click":
		buttons := req.Buttons
		if buttons == 0 {
			buttons = 1
		}
		hold := clampHoldDuration(req.HoldMS, defaultMouseHold)
		v.mu.Lock()
		v.virtMouseSeq++
		clickSeq := v.virtMouseSeq
		v.virtMouseButtons = buttons
		v.enqueueMouseLocked(req.DX, req.DY)
		v.signalReady()
		v.mu.Unlock()

		sleepHold(ctx, hold)

		v.mu.Lock()
		if v.virtMouseSeq == clickSeq {
			v.virtMouseSeq++
			v.virtMouseButtons = 0
			v.enqueueMouseLocked(0, 0)
			v.signalReady()
		}
		st := v.statusLocked()
		v.mu.Unlock()
		return st, nil

	default:
		return agentapi.DevInputStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("unsupported mouse action %q", req.Action)}
	}
}

// DevInputReset clears all synthetic keyboard, gamepad, and mouse state for POST /v1/development/input/reset.
func (v *VirtualMultiSource) DevInputReset(context.Context) (agentapi.DevInputStatus, *protocol.APIError) {
	v.mu.Lock()
	defer v.mu.Unlock()
	hadPads := len(v.virtPads) > 0
	v.clearVirtKeyboardStateLocked()
	v.recomputeKeyboardLocked()
	clear(v.virtPads)
	if hadPads {
		v.virtPadGen++
		v.recomputeGamepadLocked(true)
	}
	v.virtMouseSeq++
	v.virtMouseButtons = 0
	v.enqueueMouseLocked(0, 0)
	v.signalReady()
	return v.statusLocked(), nil
}
