// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// RemoteGamepadBaseID is the device ID base reserved for network-attached
	// remote gamepads merged into VirtualMultiSource.
	RemoteGamepadBaseID = 2000

	remoteStreamHandshakeMaxBytes = 4096
	remoteStreamFrameMaxBytes     = 4096
	remoteStreamHeartbeatDefault  = 750 * time.Millisecond
)

var errRejectedRemoteFrame = errors.New("nativefabric: rejected remote input frame")

// InputAgentInstanceID derives the deterministic 32-hex target instance ID
// exposed on GET /v1/status and POST /v1/input/local-keyboard grants.
func InputAgentInstanceID(bootID string) string {
	bootID = strings.TrimSpace(bootID)
	if bootID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("fesos-input-agent:" + bootID))
	return hex.EncodeToString(sum[:16])
}

func validHIDUsage(u uint8) bool {
	return (u >= 0x04 && u <= 0x7f) || (u >= 0xe0 && u <= 0xe7)
}

func remoteKeyboardUsage(code uint16) (uint8, bool) {
	if code >= 0x1000 && code <= 0x10ff {
		u := uint8(code - 0x1000)
		return u, validHIDUsage(u)
	}
	switch code {
	case 1:
		return 0x29, true // Escape
	case 2:
		return 0x04, true // A
	case 3:
		return 0x50, true // Left
	case 4:
		return 0x4f, true // Right
	case 5:
		return 0x52, true // Up
	case 6:
		return 0x51, true // Down
	default:
		return 0, false
	}
}

func remoteGamepadButtonBit(code uint16) (controllers.Button, bool) {
	switch code {
	case 100:
		return controllers.ButtonDPadUp, true
	case 101:
		return controllers.ButtonDPadDown, true
	case 102:
		return controllers.ButtonDPadLeft, true
	case 103:
		return controllers.ButtonDPadRight, true
	case 104:
		return controllers.ButtonSouth, true
	case 105:
		return controllers.ButtonEast, true
	case 106:
		return controllers.ButtonStart, true
	case 107:
		return controllers.ButtonSelect, true
	case protocol.InputCodeButtonL2:
		return controllers.ButtonL2, true
	case protocol.InputCodeButtonR2:
		return controllers.ButtonR2, true
	case protocol.InputCodeButtonL3:
		return controllers.ButtonL3, true
	case protocol.InputCodeButtonR3:
		return controllers.ButtonR3, true
	case protocol.InputCodeButtonC:
		return controllers.ButtonR2, true
	case protocol.InputCodeButtonX:
		return controllers.ButtonWest, true
	case protocol.InputCodeButtonY:
		return controllers.ButtonNorth, true
	case protocol.InputCodeButtonL:
		return controllers.ButtonL1, true
	case protocol.InputCodeButtonR:
		return controllers.ButtonR1, true
	default:
		return 0, false
	}
}

func clampInt8Step(remaining int32) int8 {
	if remaining > 127 {
		return 127
	}
	if remaining < -128 {
		return -128
	}
	return int8(remaining)
}

func clampAxis16(value int32) int16 {
	if value > 32767 {
		return 32767
	}
	if value < -32768 {
		return -32768
	}
	return int16(value)
}

// ApplyRemoteFrame applies one decoded remoteinput frame from the attached
// network stream onto VirtualMultiSource without disturbing physical or dev holds.
func (v *VirtualMultiSource) ApplyRemoteFrame(_ context.Context, f protocol.InputFrame) error {
	if v == nil || f.Header.Type != protocol.InputTypeInput {
		return errRejectedRemoteFrame
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	switch f.Device {
	case 0: // Keyboard
		if f.Player != 0 || f.Kind != 0 || (f.Action != 0 && f.Action != 1) {
			return errRejectedRemoteFrame
		}
		usage, ok := remoteKeyboardUsage(f.Code)
		if !ok {
			return errRejectedRemoteFrame
		}
		if v.remoteKBHeld == nil {
			v.remoteKBHeld = make(map[uint8]bool)
		}
		if f.Action == 1 {
			v.remoteKBHeld[usage] = true
		} else {
			delete(v.remoteKBHeld, usage)
		}
		v.recomputeKeyboardLocked()
		v.signalReady()
		return nil

	case 1: // Gamepad
		if int(f.Player) >= len(v.remotePads) {
			return errRejectedRemoteFrame
		}
		rp := &v.remotePads[f.Player]
		switch f.Kind {
		case 1: // Button
			if f.Action != 0 && f.Action != 1 {
				return errRejectedRemoteFrame
			}
			bit, ok := remoteGamepadButtonBit(f.Code)
			if !ok {
				return errRejectedRemoteFrame
			}
			if f.Action == 1 {
				rp.buttons |= bit
			} else {
				rp.buttons &^= bit
			}
			v.recomputeGamepadLocked(false)
			v.signalReady()
			return nil

		case 2: // Axis
			if f.Action != 2 {
				return errRejectedRemoteFrame
			}
			val := clampAxis16(f.Value)
			switch f.Code {
			case 200:
				rp.leftX = val
			case 201:
				rp.leftY = val
			case 202:
				rp.rightX = val
			case 203:
				rp.rightY = val
			default:
				return errRejectedRemoteFrame
			}
			v.recomputeGamepadLocked(false)
			v.signalReady()
			return nil

		default:
			return errRejectedRemoteFrame
		}

	case 2: // Relative mouse
		if f.Player != 0 || f.Kind != 4 || f.Action != 3 || f.Code > 3 {
			return errRejectedRemoteFrame
		}
		dx := int32(int16(f.Value))
		dy := int32(int16(uint32(f.Value) >> 16))
		v.remoteMouseButtons = uint8(f.Code) & 0x07
		if dx == 0 && dy == 0 {
			v.enqueueMouseLocked(0, 0)
		} else {
			for dx != 0 || dy != 0 {
				sx := clampInt8Step(dx)
				sy := clampInt8Step(dy)
				v.enqueueMouseLocked(sx, sy)
				dx -= int32(sx)
				dy -= int32(sy)
			}
		}
		v.signalReady()
		return nil

	default:
		return errRejectedRemoteFrame
	}
}

// TapRemoteKey performs one bounded press-hold-release sequence for InputTypeTap
// or InputTypeTapChord frames and guarantees release on context cancellation.
func (v *VirtualMultiSource) TapRemoteKey(ctx context.Context, usage uint8, modifiers uint8, hold time.Duration) error {
	if v == nil || !validHIDUsage(usage) {
		return errRejectedRemoteFrame
	}
	usages := make([]uint8, 0, 9)
	for b := uint8(0); b < 8; b++ {
		if modifiers&(1<<b) != 0 {
			usages = append(usages, 0xe0+b)
		}
	}
	usages = append(usages, usage)

	v.mu.Lock()
	if v.remoteKBHeld[usage] {
		v.mu.Unlock()
		return errRejectedRemoteFrame
	}
	if v.remoteKBHeld == nil {
		v.remoteKBHeld = make(map[uint8]bool)
	}
	added := make([]uint8, 0, len(usages))
	for _, u := range usages {
		if !v.remoteKBHeld[u] {
			v.remoteKBHeld[u] = true
			added = append(added, u)
		}
	}
	v.recomputeKeyboardLocked()
	v.signalReady()
	v.mu.Unlock()

	defer func() {
		if len(added) == 0 {
			return
		}
		v.mu.Lock()
		changed := false
		for _, u := range added {
			if v.remoteKBHeld[u] {
				delete(v.remoteKBHeld, u)
				changed = true
			}
		}
		if changed {
			v.recomputeKeyboardLocked()
			v.signalReady()
		}
		v.mu.Unlock()
	}()

	if hold > 0 {
		sleepHold(ctx, hold)
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

// ReleaseRemoteInput clears all remote network input state (keyboard, gamepads,
// and mouse buttons) cleanly while leaving physical USB/BT and dev input untouched.
func (v *VirtualMultiSource) ReleaseRemoteInput() {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.remoteKBHeld) == 0 && v.remoteMouseButtons == 0 && v.remotePadsNeutralLocked() {
		return
	}
	clear(v.remoteKBHeld)
	v.remotePads = [usbhub.MaxPlayerPorts]remoteGamepadState{}
	v.remoteMouseButtons = 0
	v.recomputeKeyboardLocked()
	v.recomputeGamepadLocked(false)
	v.enqueueMouseLocked(0, 0)
	v.signalReady()
}

func (v *VirtualMultiSource) remotePadsNeutralLocked() bool {
	for _, rp := range v.remotePads {
		if !rp.neutral() {
			return false
		}
	}
	return true
}

func validBridgeCoreName(core string) bool {
	if len(core) == 0 || len(core) > 64 {
		return false
	}
	for i := 0; i < len(core); i++ {
		c := core[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

type remoteStreamHello struct {
	Version uint8  `json:"version"`
	Session uint64 `json:"session"`
	Core    string `json:"core"`
	Proof   string `json:"proof"`
}

type remoteInputSession struct {
	session  uint64
	token    []byte
	core     string
	ndsTouch protocol.RuntimeInputIdentity
}

// RemoteInputBridge implements agentapi.RemoteInputController against a
// VirtualMultiSource and optional ProgramService.
type RemoteInputBridge struct {
	src              *VirtualMultiSource
	service          *ProgramService
	bootID           string
	heartbeatTimeout time.Duration

	mu           sync.Mutex
	attached     *remoteInputSession
	localGrant   *agentapi.LocalKeyboardBinding
	activeStream net.Conn
	streamDone   chan struct{}
}

var _ agentapi.RemoteInputController = (*RemoteInputBridge)(nil)

// NewRemoteInputBridge constructs a RemoteInputBridge feeding frames into src.
func NewRemoteInputBridge(src *VirtualMultiSource, service *ProgramService, bootID string) *RemoteInputBridge {
	return &RemoteInputBridge{
		src:              src,
		service:          service,
		bootID:           strings.TrimSpace(bootID),
		heartbeatTimeout: remoteStreamHeartbeatDefault,
	}
}

// AgentInstance returns the local input agent instance identifier for bootID.
func (b *RemoteInputBridge) AgentInstance() string {
	if b == nil {
		return ""
	}
	return InputAgentInstanceID(b.bootID)
}

func (b *RemoteInputBridge) activeLocalHIDTarget() (pkgID string, gen uint64, ok bool) {
	if b == nil || b.service == nil {
		return "", 0, false
	}
	v := b.service.Status()
	if v.State == ProgramRunning {
		if v.Identity.PackageID == "" || v.Generation == 0 {
			return "", 0, false
		}
		cps := buildCorePackageStatus(b.service, v)
		if cps == nil || !hasProtocolInterface(cps.ActiveInterfaces, protocol.KeyboardHIDInterface().ID) {
			return "", 0, false
		}
		return v.Identity.PackageID, v.Generation, true
	}
	desc, prPkgID, _, prGen, prOK := b.service.prShellCoreStatus()
	if !prOK || prPkgID == "" || prGen == 0 {
		return "", 0, false
	}
	cps := buildPRShellCorePackageStatus(desc, prPkgID, prGen)
	if cps == nil || !hasProtocolInterface(cps.ActiveInterfaces, protocol.KeyboardHIDInterface().ID) {
		return "", 0, false
	}
	return prPkgID, prGen, true
}

func (b *RemoteInputBridge) currentLocalBinding() *agentapi.LocalKeyboardBinding {
	if b == nil || b.service == nil {
		return nil
	}
	instance := b.AgentInstance()
	if instance == "" {
		return nil
	}
	pkgID, gen, ok := b.activeLocalHIDTarget()
	if !ok {
		return nil
	}
	return &agentapi.LocalKeyboardBinding{
		RuntimeInstance: instance,
		PackageID:       pkgID,
		Generation:      gen,
	}
}

func (b *RemoteInputBridge) stopActiveStreamLocked() {
	for b.streamDone != nil {
		conn := b.activeStream
		done := b.streamDone
		if conn != nil {
			_ = conn.Close()
		}
		b.mu.Unlock()
		<-done
		b.mu.Lock()
	}
}

// Attach replaces any active remote input lease with spec and returns an
// optional local keyboard admission hint if a controllable HID core is active.
func (b *RemoteInputBridge) Attach(ctx context.Context, spec agentapi.RemoteInputSpec) (*agentapi.LocalKeyboardBinding, error) {
	if b == nil || b.src == nil || spec.Session == 0 || len(spec.Token) < 16 || !validBridgeCoreName(spec.Core) {
		return nil, errors.New("invalid remote input attach specification")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	b.mu.Lock()
	b.stopActiveStreamLocked()
	var prevNDSTouch protocol.RuntimeInputIdentity
	if b.attached != nil {
		prevNDSTouch = b.attached.ndsTouch
	}
	var ndsTouch protocol.RuntimeInputIdentity
	if spec.NDSTouch != nil {
		ndsTouch = *spec.NDSTouch
	}
	b.attached = &remoteInputSession{
		session:  spec.Session,
		token:    bytes.Clone(spec.Token),
		core:     spec.Core,
		ndsTouch: ndsTouch,
	}
	b.localGrant = nil
	b.mu.Unlock()

	if b.service != nil && prevNDSTouch.Generation != 0 {
		_ = b.service.SetNDSTouch(ctx, prevNDSTouch, 0, 0, false)
	}
	b.src.ReleaseRemoteInput()
	return b.currentLocalBinding(), nil
}

// GrantLocalKeyboard binds local-keyboard delegation to the attached session.
func (b *RemoteInputBridge) GrantLocalKeyboard(ctx context.Context, session uint64, binding agentapi.LocalKeyboardBinding) error {
	if b == nil || session == 0 || !protocol.ValidInputAgentInstance(binding.RuntimeInstance) ||
		binding.PackageID == "" || binding.Generation == 0 {
		return errors.New("invalid local keyboard grant")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.attached == nil || b.attached.session != session {
		return errors.New("local keyboard input session is unavailable")
	}
	if expected := b.AgentInstance(); expected != "" && binding.RuntimeInstance != expected {
		return errors.New("local keyboard runtime instance mismatch")
	}
	if b.service != nil {
		pkgID, gen, ok := b.activeLocalHIDTarget()
		if !ok || pkgID != binding.PackageID || gen != binding.Generation {
			return errors.New("local HID core generation mismatch")
		}
	}
	cp := binding
	b.localGrant = &cp
	return nil
}

// Detach closes any active stream for session and releases all held remote inputs.
func (b *RemoteInputBridge) Detach(_ context.Context, session uint64) error {
	if b == nil || session == 0 {
		return errors.New("invalid input detach session")
	}
	b.mu.Lock()
	if b.attached == nil || b.attached.session != session {
		b.mu.Unlock()
		return nil
	}
	ndsTouch := b.attached.ndsTouch
	b.attached = nil
	b.localGrant = nil
	b.stopActiveStreamLocked()
	b.mu.Unlock()
	if b.service != nil && ndsTouch.Generation != 0 {
		_ = b.service.SetNDSTouch(context.Background(), ndsTouch, 0, 0, false)
	}
	b.src.ReleaseRemoteInput()
	return nil
}

// ValidateStream confirms session is attached before HTTP CONNECT hijack occurs.
func (b *RemoteInputBridge) ValidateStream(session uint64) error {
	if b == nil || b.src == nil || session == 0 {
		return errors.New("invalid remote input stream")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.attached == nil || b.attached.session != session {
		return errors.New("remote input session is not attached")
	}
	return nil
}

func readRemoteHandshakeLine(r *bufio.Reader) ([]byte, error) {
	line := make([]byte, 0, 256)
	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > remoteStreamHandshakeMaxBytes {
			return nil, errors.New("remote input handshake too large")
		}
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func writeRemoteStreamBytes(conn net.Conn, data []byte, timeout time.Duration) error {
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	n, err := conn.Write(data)
	_ = conn.SetWriteDeadline(time.Time{})
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

// ServeStream executes the authenticated MSTR stream loop over an already-hijacked
// CONNECT connection until EOF, heartbeat timeout, detach, or protocol violation.
func (b *RemoteInputBridge) ServeStream(ctx context.Context, session uint64, conn net.Conn, buffered *bufio.Reader) error {
	if b == nil || b.src == nil || conn == nil || session == 0 {
		return errors.New("invalid remote input stream")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	b.mu.Lock()
	if b.attached == nil || b.attached.session != session {
		b.mu.Unlock()
		return errors.New("remote input session unavailable")
	}
	expectedCore := b.attached.core
	expectedToken := bytes.Clone(b.attached.token)
	expectedNDSTouch := b.attached.ndsTouch
	b.mu.Unlock()

	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()

	if buffered == nil {
		buffered = bufio.NewReaderSize(conn, remoteStreamHandshakeMaxBytes)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	line, err := readRemoteHandshakeLine(buffered)
	if err != nil {
		return err
	}
	var h remoteStreamHello
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid remote input handshake")
	}
	proof, err := hex.DecodeString(h.Proof)
	if err != nil || h.Version != protocol.InputVersion || h.Session != session ||
		h.Core != expectedCore || len(proof) != len(expectedToken) ||
		subtle.ConstantTimeCompare(proof, expectedToken) != 1 {
		return errors.New("remote input handshake rejected")
	}

	b.mu.Lock()
	if b.attached == nil || b.attached.session != session || b.activeStream != nil {
		b.mu.Unlock()
		return errors.New("remote input session unavailable")
	}
	done := make(chan struct{})
	b.activeStream = conn
	b.streamDone = done
	b.mu.Unlock()

	defer func() {
		if b.service != nil && expectedNDSTouch.Generation != 0 {
			_ = b.service.SetNDSTouch(context.Background(), expectedNDSTouch, 0, 0, false)
		}
		b.src.ReleaseRemoteInput()
		b.mu.Lock()
		if b.streamDone == done {
			b.activeStream = nil
			b.streamDone = nil
		}
		b.mu.Unlock()
		close(done)
	}()

	heartbeat := b.heartbeatTimeout
	if heartbeat <= 0 {
		heartbeat = remoteStreamHeartbeatDefault
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	const welcome = "{\"ok\":true}\n"
	if err := writeRemoteStreamBytes(conn, []byte(welcome), heartbeat); err != nil {
		return err
	}

	tracker := protocol.SequenceTracker{}
	rejectedSinceReceipt := false
	tapProbed := false
	chordProbed := false

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := conn.SetReadDeadline(time.Now().Add(heartbeat)); err != nil {
			return err
		}
		f, err := protocol.DecodeInputFrame(buffered, remoteStreamFrameMaxBytes)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return errors.New("remote input heartbeat timeout")
			}
			return err
		}

		switch f.Header.Type {
		case protocol.InputTypePing:
			if f.Header.Session != session {
				return errors.New("remote input session mismatch")
			}
			probeTap := f.Header.Flags == protocol.InputFlagTapProbe
			probeChord := f.Header.Flags == protocol.InputFlagTapChordProbe
			wantsReceipt := f.Header.Flags == protocol.InputFlagReceiptRequested || probeTap || probeChord
			if wantsReceipt {
				f.Header.Type = protocol.InputTypeReceipt
				f.Header.Flags = 0
				if probeTap {
					tapProbed = true
					f.Header.Flags = protocol.InputFlagTapSupported
				}
				if probeChord {
					chordProbed = true
					f.Header.Flags = protocol.InputFlagTapChordSupported
				}
				if rejectedSinceReceipt {
					f.Header.Flags |= protocol.InputFlagReceiptRejected
				}
			} else {
				f.Header.Type = protocol.InputTypePong
			}
			f.ServerMonoNS = uint64(time.Now().UnixNano())
			wire, encErr := protocol.EncodeInputFrame(f)
			if encErr != nil {
				return encErr
			}
			if wErr := writeRemoteStreamBytes(conn, wire, heartbeat); wErr != nil {
				return wErr
			}
			if wantsReceipt {
				rejectedSinceReceipt = false
			}

		case protocol.InputTypeTap, protocol.InputTypeTapChord:
			isChord := f.Header.Type == protocol.InputTypeTapChord
			if f.Header.Session != session || (!isChord && !tapProbed) || (isChord && !chordProbed) {
				return errors.New("unexpected tap frame")
			}
			accepted, _ := tracker.ObserveTransient(f.Seq)
			if !accepted {
				return errors.New("out-of-order tap frame")
			}
			var tapErr error
			usage, ok := remoteKeyboardUsage(f.Code)
			if !ok || f.ServerMonoNS == 0 || f.Value != protocol.InputTapHoldMS ||
				(!isChord && f.Reserved != 0) ||
				(isChord && (f.Reserved == 0 || f.Reserved > 255 || usage >= 0xe0)) {
				tapErr = errRejectedRemoteFrame
			}
			if tapErr == nil && b.service != nil {
				st := b.service.Status()
				if st.State == ProgramRunning {
					if st.Generation != f.ServerMonoNS || b.service.SessionDisplayFocused() {
						tapErr = errors.New("remote tap generation mismatch")
					}
				} else if _, prGen, prOK := b.activeLocalHIDTarget(); !prOK || prGen != f.ServerMonoNS {
					tapErr = errors.New("remote tap generation mismatch")
				}
			}
			if tapErr == nil {
				var mods uint8
				if isChord {
					mods = uint8(f.Reserved)
				}
				tapErr = b.src.TapRemoteKey(ctx, usage, mods, time.Duration(f.Value)*time.Millisecond)
			}
			reply := protocol.InputFrame{
				Header:       protocol.InputHeader{Type: protocol.InputTypeReceipt, Session: session},
				Seq:          f.Seq,
				ClientMonoNS: f.ClientMonoNS,
				ServerMonoNS: uint64(time.Now().UnixNano()),
			}
			if tapErr != nil {
				reply.Header.Flags = protocol.InputFlagReceiptRejected
			}
			wire, encErr := protocol.EncodeInputFrame(reply)
			if encErr != nil {
				return encErr
			}
			if wErr := writeRemoteStreamBytes(conn, wire, heartbeat); wErr != nil {
				return wErr
			}
			if tapErr != nil {
				return tapErr
			}

		case protocol.InputTypeInput:
			if f.Header.Session != session {
				rejectedSinceReceipt = true
				continue
			}
			if f.Device == protocol.InputDeviceNDSTouch {
				accepted, _ := tracker.ObserveTransient(f.Seq)
				if !accepted {
					rejectedSinceReceipt = true
					continue
				}
				x, y, down, ok := f.NDSTouch()
				if !ok || b.service == nil || expectedNDSTouch.Generation == 0 || f.ServerMonoNS != expectedNDSTouch.Generation {
					rejectedSinceReceipt = true
					continue
				}
				if err := b.service.SetNDSTouch(ctx, expectedNDSTouch, x, y, down); err != nil {
					rejectedSinceReceipt = true
				}
				continue
			}
			var accepted bool
			if f.Device == 2 {
				accepted, _ = tracker.ObserveTransient(f.Seq)
			} else {
				accepted, _ = tracker.Observe(f.Seq)
			}
			if !accepted {
				rejectedSinceReceipt = true
				continue
			}
			if applyErr := b.src.ApplyRemoteFrame(ctx, f); applyErr != nil {
				rejectedSinceReceipt = true
				if errors.Is(applyErr, errRejectedRemoteFrame) {
					continue
				}
				return applyErr
			}

		default:
			return errors.New("unsupported remote input frame type")
		}
	}
}
