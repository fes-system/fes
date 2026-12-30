// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"fmt"
	"hash/crc32"
	"time"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// CoreV2Identity identifies a live fes.core 2.0 endpoint over the Avalon mailbox.
type CoreV2Identity struct {
	Minor        uint16
	Capabilities uint64
	Build        [16]byte
}

// CoreVideoInfo reports the core-driven scanout geometry reported by opcode 3.
type CoreVideoInfo struct {
	Width      uint16
	Height     uint16
	AspectNum  uint16
	AspectDen  uint16
	Rotation   uint16
	RefreshMhz uint32
	Ready      bool
	Interlaced bool
}

// CoreMediaInfo reports live limits, state, flags and epoch of a fes.core 2.0 media unit (0..7).
type CoreMediaInfo struct {
	Unit       uint8
	Minimum    uint32
	Maximum    uint32
	ChunkBytes uint16
	State      uint16
	Flags      uint16
	Epoch      uint16
}

// CoreV2 controls a fes.core 2.0 endpoint sharing the existing Avalon mailbox framing.
type CoreV2 struct {
	c               *Computer
	caps            uint64
	videoInfo       CoreVideoInfo
	keyboardMode    uint16
	hidRows         [9]uint16
	hidRowsKnown    bool
	keyEvents       KeyboardEvents
	persistLayout   DataLayout
	persistVerified bool
}

// OpenCoreV2 verifies the adapter and the self-describing fes.core 2.0 identity
// (words 0..15 plus capability words 16..16+N-1) and reads VideoInfo.
func OpenCoreV2(ctx context.Context, io IO, limits Limits, want CoreV2Identity) (_ *CoreV2, err error) {
	if io == nil || limits.Now == nil || limits.Yield == nil || limits.Timeout <= 0 || limits.MaxPolls == 0 ||
		want.Build == [16]byte{} || want.Capabilities&g.FesCoreCapabilityVideoScanout == 0 {
		return nil, ErrArgument
	}
	c := &Computer{
		io:        io,
		limits:    limits,
		identity:  Identity{Minor: want.Minor, Capabilities: uint32(want.Capabilities), Build: want.Build},
		resetHeld: true,
	}
	o, err := c.begin(ctx, "open-core-v2")
	if err != nil {
		return nil, err
	}
	defer func() { o.finish(err) }()
	id, err := o.read(g.FesDe25ComputerIdOffset)
	if err != nil {
		return nil, err
	}
	version, err := o.read(g.FesDe25ComputerVersionOffset)
	if err != nil {
		return nil, err
	}
	if id != g.FesDe25ComputerIdentity || version != g.FesDe25ComputerVersion {
		return nil, ErrIdentity
	}
	s, err := o.stable()
	if err != nil {
		return nil, err
	}
	if !acknowledged(s) {
		return nil, ErrProtocol
	}
	c.gpo = s.gpo
	var base [16]uint16
	for i := range base {
		base[i], err = o.exchange(g.FesCoreOpcodeIdentity, uint32(i), 0)
		if err != nil {
			return nil, err
		}
	}
	if base[g.FesCoreIdentityMagic0Index] != uint16(g.FesCoreIdentityMagic0) ||
		base[g.FesCoreIdentityMagic1Index] != uint16(g.FesCoreIdentityMagic1) ||
		base[g.FesCoreIdentityTransportMajorIndex] != uint16(g.FesCoreTransportMajor) ||
		base[g.FesCoreIdentityTransportMinorIndex] != uint16(g.FesCoreTransportMinor) ||
		base[g.FesCoreIdentityAbiTagIndex] != uint16(g.FesCoreAbiTag) ||
		base[g.FesCoreIdentityAbiMajorIndex] != uint16(g.FesCoreAbiMajor) ||
		base[g.FesCoreIdentityAbiMinorIndex] != want.Minor {
		return nil, ErrIdentity
	}
	capWords := base[g.FesCoreIdentityCapWordCountIndex]
	if capWords < 1 || uint32(capWords) > g.FesCoreIdentityMaxCapWords {
		return nil, ErrIdentity
	}
	var build [16]byte
	for i := range 8 {
		w := base[int(g.FesCoreIdentityBuildIDStartIndex)+i]
		build[2*i], build[2*i+1] = byte(w), byte(w>>8)
	}
	if build != want.Build {
		return nil, ErrIdentity
	}
	var caps uint64
	for w := uint16(0); w < capWords; w++ {
		word, err := o.exchange(g.FesCoreOpcodeIdentity, g.FesCoreIdentityCapabilitiesStartIndex+uint32(w), 0)
		if err != nil {
			return nil, err
		}
		if w < 4 {
			caps |= uint64(word) << (w * 16)
		} else if word != 0 {
			return nil, ErrIdentity
		}
	}
	if caps != want.Capabilities {
		return nil, ErrIdentity
	}
	var vw [8]uint16
	for i := range vw {
		vw[i], err = o.exchange(g.FesCoreOpcodeVideoInfo, uint32(i), 0)
		if err != nil {
			return nil, err
		}
	}
	vi := CoreVideoInfo{
		Width:      vw[g.FesCoreVideoInfoWidthIndex],
		Height:     vw[g.FesCoreVideoInfoHeightIndex],
		AspectNum:  vw[g.FesCoreVideoInfoAspectNumIndex],
		AspectDen:  vw[g.FesCoreVideoInfoAspectDenIndex],
		Rotation:   vw[g.FesCoreVideoInfoRotationIndex] & uint16(g.FesCoreVideoRotationMask),
		RefreshMhz: uint32(vw[g.FesCoreVideoInfoRefreshMhzLoIndex]) | uint32(vw[g.FesCoreVideoInfoRefreshMhzHiIndex])<<16,
		Ready:      vw[g.FesCoreVideoInfoStatusFlagsIndex]&uint16(g.FesCoreVideoStatusReadyMask) != 0,
		Interlaced: vw[g.FesCoreVideoInfoStatusFlagsIndex]&uint16(g.FesCoreVideoStatusInterlacedMask) != 0,
	}
	v := &CoreV2{c: c, caps: caps, videoInfo: vi}
	if caps&g.FesCoreCapabilityInputKeyboard != 0 {
		mode, err := o.exchange(g.FesCoreOpcodeKeyboardStatus, g.FesCoreKeyboardStatusModeIndex, 0)
		if err != nil {
			return nil, err
		}
		knownModes := uint16(g.FesCoreKeyboardModeHidRowsMask | g.FesCoreKeyboardModeEventQueueMask)
		if mode == 0 || mode&^knownModes != 0 {
			return nil, ErrIdentity
		}
		v.keyboardMode = mode
	}
	if caps&g.FesCoreCapabilityPersistState != 0 {
		var pw [4]uint16
		for i := range pw {
			pw[i], err = o.exchange(g.FesCoreOpcodePersistInfo, uint32(i), 0)
			if err != nil {
				return nil, err
			}
		}
		wc := pw[g.FesCorePersistInfoWordCountIndex]
		tag := pw[g.FesCorePersistInfoLayoutTagIndex]
		if wc < 1 || uint32(wc) > g.FesCorePersistMaximumWords || tag == 0 {
			return nil, ErrIdentity
		}
		v.persistLayout = DataLayout{
			Tag:       tag,
			Major:     pw[g.FesCorePersistInfoLayoutMajorIndex],
			Minor:     pw[g.FesCorePersistInfoLayoutMinorIndex],
			WordCount: wc,
		}
		v.persistVerified = true
	}
	return v, nil
}

// Capabilities returns the validated 64-bit capability mask of the live endpoint.
func (v *CoreV2) Capabilities() uint64 { return v.caps }

// VideoInfo returns the scanout geometry observed when the session opened.
func (v *CoreV2) VideoInfo() CoreVideoInfo { return v.videoInfo }

// Hold places execution in reset and neutralizes all core inputs.
func (v *CoreV2) Hold(ctx context.Context) error {
	if err := v.c.execution(ctx, uint16(g.FesCoreExecutionHoldReset)); err != nil {
		return err
	}
	v.hidRows = [9]uint16{}
	v.hidRowsKnown = true
	v.keyEvents.Reset()
	v.c.resetHeld = true
	return nil
}

// Run releases execution reset.
func (v *CoreV2) Run(ctx context.Context) error {
	if err := v.c.execution(ctx, uint16(g.FesCoreExecutionRelease)); err != nil {
		return err
	}
	v.c.resetHeld = false
	return nil
}

// KeyboardUsesEvents reports whether this endpoint accepts keyboard input solely
// via the event queue (mode bit 1 set, HID rows bit 0 clear).
func (v *CoreV2) KeyboardUsesEvents() bool {
	return v.caps&g.FesCoreCapabilityInputKeyboard != 0 &&
		v.keyboardMode&uint16(g.FesCoreKeyboardModeHidRowsMask) == 0 &&
		v.keyboardMode&uint16(g.FesCoreKeyboardModeEventQueueMask) != 0
}

// GamepadButtons updates one gamepad port (0..3) with a 16-bit button mask.
func (v *CoreV2) GamepadButtons(ctx context.Context, port uint8, mask uint16) (err error) {
	if v.caps&g.FesCoreCapabilityInputGamepad == 0 || uint32(port) >= g.FesCoreGamepadPortCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-gamepad")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesCoreOpcodeGamepadButtons, uint32(port), mask)
}

// GamepadAnalog updates one analog axis (0..3) on one gamepad port (0..3).
func (v *CoreV2) GamepadAnalog(ctx context.Context, port, axis uint8, value int16) (err error) {
	if v.caps&g.FesCoreCapabilityInputGamepad == 0 ||
		uint32(port) >= g.FesCoreGamepadPortCount ||
		uint32(axis) >= g.FesCoreGamepadAxisCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-gamepad-analog")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	idx := uint32(port)*g.FesCoreGamepadAxisCount + uint32(axis)
	return o.mutate(g.FesCoreOpcodeGamepadAnalog, idx, uint16(value))
}

// KeypadState updates one keypad port (0..3) with a 16-bit key mask.
func (v *CoreV2) KeypadState(ctx context.Context, port uint8, mask uint16) (err error) {
	if v.caps&g.FesCoreCapabilityInputKeypad == 0 || uint32(port) >= g.FesCoreKeypadPortCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-keypad")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesCoreOpcodeKeypadState, uint32(port), mask)
}

// Keyboard applies a 9-row HID keyboard snapshot using modifier-safe row
// ordering (releases before modifiers, modifiers before makes).
func (v *CoreV2) Keyboard(ctx context.Context, rows [9]uint16) (err error) {
	if v.caps&g.FesCoreCapabilityInputKeyboard == 0 ||
		v.keyboardMode&uint16(g.FesCoreKeyboardModeHidRowsMask) == 0 ||
		uint32(rows[0])&g.FesCoreKeyboardReservedRow0Mask != 0 ||
		uint32(rows[g.FesCoreKeyboardModifierRow])&^g.FesCoreKeyboardModifierMask != 0 {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-keyboard")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.withInputBatch(func() error {
		known := v.hidRowsKnown
		v.hidRowsKnown = false
		writeRow := func(row uint32, val uint16) error {
			if err := o.mutate(g.FesCoreOpcodeKeyboardHid, row, val); err != nil {
				return err
			}
			v.hidRows[row] = val
			return nil
		}
		mod := g.FesCoreKeyboardModifierRow
		if !known {
			for row := uint32(0); row < g.FesCoreKeyboardRowCount; row++ {
				if err := writeRow(row, 0); err != nil {
					return err
				}
			}
		}
		for row := uint32(0); row < mod; row++ {
			retained := v.hidRows[row] & rows[row]
			if retained != v.hidRows[row] {
				if err := writeRow(row, retained); err != nil {
					return err
				}
			}
		}
		if retainedMod := v.hidRows[mod] & rows[mod]; retainedMod != v.hidRows[mod] {
			if err := writeRow(mod, retainedMod); err != nil {
				return err
			}
		}
		if v.hidRows[mod] != rows[mod] {
			if err := writeRow(mod, rows[mod]); err != nil {
				return err
			}
		}
		for row := uint32(0); row < mod; row++ {
			if v.hidRows[row] != rows[row] {
				if err := writeRow(row, rows[row]); err != nil {
					return err
				}
			}
		}
		v.hidRowsKnown = true
		return nil
	})
}

// KeyboardEvents updates the desired key bitmap and immediately performs one
// event-queue service pass if execution is released.
func (v *CoreV2) KeyboardEvents(ctx context.Context, rows [9]uint16) (err error) {
	if v.caps&g.FesCoreCapabilityInputKeyboard == 0 ||
		v.keyboardMode&uint16(g.FesCoreKeyboardModeEventQueueMask) == 0 ||
		uint32(rows[0])&g.FesCoreKeyboardReservedRow0Mask != 0 ||
		uint32(rows[g.FesCoreKeyboardModifierRow])&^g.FesCoreKeyboardModifierMask != 0 {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-keyboard-events")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	v.keyEvents.SetDesired(rows)
	if v.c.resetHeld {
		return nil
	}
	return o.withInputBatch(func() error {
		return v.keyEvents.ServiceOpcodes(g.FesCoreOpcodeKeyboardEvent, g.FesCoreOpcodeKeyboardStatus, o.exchange)
	})
}

// ServiceKeyboard flushes pending key events and settles queued delivery counts.
func (v *CoreV2) ServiceKeyboard(ctx context.Context) (pending bool, err error) {
	if v.caps&g.FesCoreCapabilityInputKeyboard == 0 ||
		v.keyboardMode&uint16(g.FesCoreKeyboardModeEventQueueMask) == 0 ||
		v.c.resetHeld {
		return false, nil
	}
	o, err := v.c.begin(ctx, "core-service-keyboard")
	if err != nil {
		return false, err
	}
	defer func() { o.finish(err) }()
	err = o.withInputBatch(func() error {
		return v.keyEvents.ServiceOpcodes(g.FesCoreOpcodeKeyboardEvent, g.FesCoreOpcodeKeyboardStatus, o.exchange)
	})
	if err != nil {
		return false, err
	}
	return v.keyEvents.Pending(), nil
}

// PointerRelative sends one relative pointer update on port (0..1).
func (v *CoreV2) PointerRelative(ctx context.Context, port uint8, dx, dy int8, buttons uint8) (err error) {
	if v.caps&g.FesCoreCapabilityInputPointer == 0 ||
		uint32(port) >= g.FesCorePointerPortCount ||
		uint32(buttons) > g.FesCorePointerButtonMask {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-pointer-relative")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	idx := (uint32(port) << g.FesCorePointerPortShift) | uint32(buttons)
	arg := uint16(uint8(dx)) | uint16(uint8(dy))<<8
	return o.mutate(g.FesCoreOpcodePointerRelative, idx, arg)
}

// PointerAbsolute writes X/Y and commits an absolute pointer update on port (0..1).
func (v *CoreV2) PointerAbsolute(ctx context.Context, port uint8, x, y uint16, buttons uint8) (err error) {
	if v.caps&g.FesCoreCapabilityInputPointer == 0 ||
		uint32(port) >= g.FesCorePointerPortCount ||
		uint32(buttons) > g.FesCorePointerButtonMask {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-pointer-absolute")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	base := uint32(port) * g.FesCorePointerAbsStride
	if err := o.mutate(g.FesCoreOpcodePointerAbsolute, base+g.FesCorePointerAbsXField, x); err != nil {
		return err
	}
	if err := o.mutate(g.FesCoreOpcodePointerAbsolute, base+g.FesCorePointerAbsYField, y); err != nil {
		return err
	}
	return o.mutate(g.FesCoreOpcodePointerAbsolute, base+g.FesCorePointerAbsCommitField, uint16(buttons))
}

// Overlay (sessionDisplayEndpoint) methods share opcodes 18..21 with fes.computer.
func (v *CoreV2) ReadSessionDisplayInfo(ctx context.Context) (SessionDisplayInfo, error) {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return SessionDisplayInfo{}, ErrArgument
	}
	return v.c.readSessionDisplayInfoForced(ctx)
}

func (v *CoreV2) ConfigureSessionDisplay(ctx context.Context) error {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return ErrArgument
	}
	return v.c.configureSessionDisplayForced(ctx)
}

func (v *CoreV2) EnableSessionDisplay(ctx context.Context) error {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return ErrArgument
	}
	return v.c.enableSessionDisplayForced(ctx)
}

func (v *CoreV2) SubmitSessionDisplay(ctx context.Context, slot uint8, sequence uint32) error {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return ErrArgument
	}
	return v.c.submitSessionDisplayForced(ctx, slot, sequence)
}

func (v *CoreV2) QuiesceSessionDisplay(ctx context.Context) (SessionDisplayInfo, error) {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return SessionDisplayInfo{}, ErrArgument
	}
	return v.c.quiesceSessionDisplayForced(ctx)
}

func (v *CoreV2) SetSessionDisplayPresenterSuppressed(ctx context.Context, suppressed bool) error {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return ErrArgument
	}
	return v.c.setSessionDisplayPresenterSuppressedForced(ctx, suppressed)
}

func (v *CoreV2) SetSessionDisplayScanoutCrop(ctx context.Context, crop960 bool) error {
	if v.caps&g.FesCoreCapabilityVideoOverlay == 0 {
		return ErrArgument
	}
	return v.c.setSessionDisplayScanoutCropForced(ctx, crop960)
}

// SetWallClock programs fes.rtc.wall-clock (opcode 60) while execution is held.
func (v *CoreV2) SetWallClock(ctx context.Context, local time.Time) (err error) {
	if v.caps&g.FesCoreCapabilityRtcWallClock == 0 || !v.c.resetHeld {
		return ErrArgument
	}
	t := local
	if !WallClockSynced(t) {
		t = WallClockSyncedFloor()
	}
	year := t.Year()
	if year < int(g.FesCoreWallClockMinYear) || year > int(g.FesCoreWallClockMaxYear) {
		return ErrArgument
	}
	sec := min(t.Second(), 59)
	words := [4]uint16{
		uint16(year),
		uint16(int(t.Month()) | (t.Day() << 8)),
		uint16(t.Hour() | (t.Minute() << 8)),
		uint16(sec | ((int(t.Weekday()) + 1) << 8)),
	}
	o, err := v.c.begin(ctx, "core-wall-clock")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	for i, word := range words {
		if err := o.mutate(g.FesCoreOpcodeWallClock, uint32(i), word); err != nil {
			return err
		}
	}
	return nil
}

// PersistLayout returns the live fes.persist.state layout discovered at open time.
func (v *CoreV2) PersistLayout() (DataLayout, bool) {
	return v.persistLayout, v.persistVerified
}

// RestorePersist writes validated persistent state words while execution is held.
func (v *CoreV2) RestorePersist(ctx context.Context, words []uint16) (err error) {
	if !v.persistVerified || !v.c.resetHeld || len(words) != int(v.persistLayout.WordCount) {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-restore-persist")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	if err := o.mutate(g.FesCoreOpcodePersistControl, g.FesCoreControlIndex, uint16(g.FesCorePersistControlBegin)); err != nil {
		return err
	}
	for idx, w := range words {
		if err := o.mutate(g.FesCoreOpcodePersistWrite, uint32(idx), w); err != nil {
			return err
		}
	}
	return o.mutate(g.FesCoreOpcodePersistControl, g.FesCoreControlIndex, uint16(g.FesCorePersistControlCommit))
}

// CapturePersist freezes and reads back persistent state words while running.
func (v *CoreV2) CapturePersist(ctx context.Context) (words []uint16, err error) {
	if !v.persistVerified || v.c.resetHeld {
		return nil, ErrArgument
	}
	o, err := v.c.begin(ctx, "core-capture-persist")
	if err != nil {
		return nil, err
	}
	defer func() { o.finish(err) }()
	if err := o.mutate(g.FesCoreOpcodePersistControl, g.FesCoreControlIndex, uint16(g.FesCorePersistControlFreeze)); err != nil {
		return nil, err
	}
	out := make([]uint16, v.persistLayout.WordCount)
	for i := uint32(0); i < uint32(v.persistLayout.WordCount); i++ {
		w, err := o.exchange(g.FesCoreOpcodePersistRead, i, 0)
		if err != nil {
			return nil, err
		}
		out[i] = w
	}
	return out, nil
}

// ResumePersist unfreezes persistent state after CapturePersist.
func (v *CoreV2) ResumePersist(ctx context.Context) (err error) {
	if !v.persistVerified {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-resume-persist")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesCoreOpcodePersistControl, g.FesCoreControlIndex, uint16(g.FesCorePersistControlResume))
}

// MediaInfo reads the live limits, state, flags and epoch of unit (0..7).
func (v *CoreV2) MediaInfo(ctx context.Context, unit uint8) (info CoreMediaInfo, err error) {
	if v.caps&(g.FesCoreCapabilityStorageRomLoad|g.FesCoreCapabilityStorageRemovable) == 0 ||
		uint32(unit) >= g.FesCoreMediaUnitCount {
		return CoreMediaInfo{}, ErrArgument
	}
	o, err := v.c.begin(ctx, "core-media-info")
	if err != nil {
		return CoreMediaInfo{}, err
	}
	defer func() { o.finish(err) }()
	return o.readCoreMediaInfo(unit)
}

func (o *operation) readCoreMediaInfo(unit uint8) (CoreMediaInfo, error) {
	var words [8]uint16
	base := uint32(unit) * g.FesCoreMediaInfoStride
	for f := uint32(0); f < uint32(len(words)); f++ {
		w, err := o.exchange(g.FesCoreOpcodeMediaInfo, base+f, 0)
		if err != nil {
			return CoreMediaInfo{}, err
		}
		words[f] = w
	}
	return CoreMediaInfo{
		Unit:       unit,
		Minimum:    uint32(words[g.FesCoreMediaInfoMinLoField]) | uint32(words[g.FesCoreMediaInfoMinHiField])<<16,
		Maximum:    uint32(words[g.FesCoreMediaInfoMaxLoField]) | uint32(words[g.FesCoreMediaInfoMaxHiField])<<16,
		ChunkBytes: words[g.FesCoreMediaInfoChunkMaxField],
		State:      words[g.FesCoreMediaInfoStateField],
		Flags:      words[g.FesCoreMediaInfoFlagsField],
		Epoch:      words[g.FesCoreMediaInfoEpochField],
	}, nil
}

// CoreMediaTransferBudget uses the fes.core transport's size and chunk limits.
// Initial admission and the mailbox transfer must budget the same bytes.
func CoreMediaTransferBudget(size int, step time.Duration) (time.Duration, error) {
	return tapeTransferBudget(size, int(g.FesCoreMediaMinBytes), int(g.FesCoreMediaMaxBytes), step)
}

// InsertMedia uploads a CRC-32 verified image to a fes.core 2.0 rom-load or removable unit.
func (v *CoreV2) InsertMedia(ctx context.Context, unit uint8, data []byte, deadline time.Time) (err error) {
	if v.caps&(g.FesCoreCapabilityStorageRomLoad|g.FesCoreCapabilityStorageRemovable) == 0 ||
		uint32(unit) >= g.FesCoreMediaUnitCount {
		return ErrArgument
	}
	budget, err := CoreMediaTransferBudget(len(data), v.c.limits.Timeout)
	if err != nil {
		return err
	}
	o, err := v.c.begin(ctx, "core-insert-media")
	if err != nil {
		return err
	}
	o.timeout = budget
	if !deadline.IsZero() {
		o.timeout = min(budget, deadline.Sub(o.start))
		if o.timeout <= 0 {
			o.finish(nil)
			return ErrLimit
		}
	}
	info, infoErr := o.readCoreMediaInfo(unit)
	if infoErr != nil {
		o.finish(infoErr)
		return infoErr
	}
	if uint32(info.State) < g.FesCoreMediaStateEmpty || uint32(info.State) > g.FesCoreMediaStateReady ||
		uint32(info.ChunkBytes) != g.FesCoreMediaChunkMaxBytes ||
		uint32(len(data)) < info.Minimum || uint32(len(data)) > info.Maximum {
		o.finish(nil)
		return ErrArgument
	}
	crc := crc32.ChecksumIEEE(data)
	headerBase := uint32(unit) * g.FesCoreMediaHeaderStride
	for i, word := range [...]uint16{uint16(len(data)), uint16(len(data) >> 16), uint16(crc), uint16(crc >> 16)} {
		if err = o.mutate(g.FesCoreOpcodeMediaBegin, headerBase+uint32(i), word); err != nil {
			if i == 0 && IsInvalidState(err) {
				o.finish(nil)
				return err
			}
			o.finish(err)
			return err
		}
	}
	defer func() { o.finish(err) }()
	var batch func(func(IO) error) error
	if held, ok := v.c.io.(MediaChunkBatcher); ok && v.c.resetHeld {
		batch = held.WithMediaChunkBatch
	} else if live, ok := v.c.io.(interface{ WithLiveMediaChunkBatch(func(IO) error) error }); ok && !v.c.resetHeld {
		batch = live.WithLiveMediaChunkBatch
	}
	for offset := 0; offset < len(data); {
		length := min(int(g.FesCoreMediaChunkMaxBytes), len(data)-offset)
		send := func(port IO) error {
			o.io = port
			defer func() { o.io = o.c.io }()
			for i, word := range [...]uint16{uint16(offset), uint16(offset >> 16), uint16(length)} {
				if err := o.mutate(g.FesCoreOpcodeMediaChunk, headerBase+uint32(i), word); err != nil {
					return err
				}
			}
			for i := 0; i < length; i += 2 {
				word := uint16(data[offset+i])
				if i+1 < length {
					word |= uint16(data[offset+i+1]) << 8
				}
				if err := o.mutate(g.FesCoreOpcodeMediaData, uint32(i/2), word); err != nil {
					return err
				}
			}
			return nil
		}
		if batch == nil {
			err = send(o.io)
		} else {
			err = batch(send)
		}
		if err != nil {
			return err
		}
		offset += length
	}
	if err := o.mutate(g.FesCoreOpcodeMediaCommit, uint32(unit), 0); err != nil {
		return err
	}
	state, err := o.exchange(g.FesCoreOpcodeMediaInfo, uint32(unit)*g.FesCoreMediaInfoStride+g.FesCoreMediaInfoStateField, 0)
	if err != nil {
		return err
	}
	if uint32(state) != g.FesCoreMediaStateReady {
		return fmt.Errorf("%w: fes.core media unit %d state=%d after commit", ErrProtocol, unit, state)
	}
	return nil
}

// EjectMedia ejects a fes.core 2.0 rom-load or removable unit.
func (v *CoreV2) EjectMedia(ctx context.Context, unit uint8) (err error) {
	if v.caps&(g.FesCoreCapabilityStorageRomLoad|g.FesCoreCapabilityStorageRemovable) == 0 ||
		uint32(unit) >= g.FesCoreMediaUnitCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-eject-media")
	if err != nil {
		return err
	}
	if err = o.mutate(g.FesCoreOpcodeMediaEject, uint32(unit), 0); err != nil {
		if IsInvalidState(err) {
			o.finish(nil)
			return err
		}
		o.finish(err)
		return err
	}
	defer func() { o.finish(err) }()
	state, err := o.exchange(g.FesCoreOpcodeMediaInfo, uint32(unit)*g.FesCoreMediaInfoStride+g.FesCoreMediaInfoStateField, 0)
	if err != nil {
		return err
	}
	if uint32(state) != g.FesCoreMediaStateEmpty {
		return fmt.Errorf("%w: fes.core media unit %d state=%d after eject", ErrProtocol, unit, state)
	}
	return nil
}

func (o *operation) readCoreMediaSnapshotStatus(unit uint8) (MediaSnapshotStatus, error) {
	var words [8]uint16
	base := uint32(unit) * g.FesCoreMediaSnapshotInfoStride
	for f := uint32(0); f < uint32(len(words)); f++ {
		w, err := o.exchange(g.FesCoreOpcodeMediaSnapshotInfo, base+f, 0)
		if err != nil {
			return MediaSnapshotStatus{}, err
		}
		words[f] = w
	}
	return MediaSnapshotStatus{
		Flags:       words[g.FesComputerMediaSnapshotFlagsField],
		LayoutTag:   words[g.FesComputerMediaSnapshotLayoutTagField],
		LayoutMajor: words[g.FesComputerMediaSnapshotLayoutMajorField],
		LayoutMinor: words[g.FesComputerMediaSnapshotLayoutMinorField],
		Size:        uint32(words[g.FesComputerMediaSnapshotSizeLoField]) | uint32(words[g.FesComputerMediaSnapshotSizeHiField])<<16,
		ChunkMax:    words[g.FesComputerMediaSnapshotChunkMaxField],
		Epoch:       words[g.FesComputerMediaSnapshotEpochField],
	}, nil
}

// ResumeMedia resumes a frozen writable removable unit on fes.core 2.0.
func (v *CoreV2) ResumeMedia(ctx context.Context, unit uint8) (err error) {
	if v.caps&g.FesCoreCapabilityStorageRemovable == 0 || uint32(unit) >= g.FesCoreMediaUnitCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-media-snapshot-resume")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesCoreOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesCoreMediaSnapshotResume))
}

// MarkMediaSaved acknowledges a frozen writable removable snapshot as durably saved.
func (v *CoreV2) MarkMediaSaved(ctx context.Context, unit uint8) (err error) {
	if v.caps&g.FesCoreCapabilityStorageRemovable == 0 || uint32(unit) >= g.FesCoreMediaUnitCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-media-snapshot-saved")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesCoreOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesCoreMediaSnapshotSaved))
}

// CaptureWritableMedia captures a dirty writable removable medium on fes.core 2.0.
func (v *CoreV2) CaptureWritableMedia(ctx context.Context, unit uint8) ([]byte, bool, error) {
	data, dirty, _, err := v.captureWritableMedia(ctx, unit, false)
	return data, dirty, err
}

// CaptureWritableMediaFrozen captures a writable removable medium on fes.core 2.0
// and keeps the snapshot frozen on clean units when requested.
func (v *CoreV2) CaptureWritableMediaFrozen(ctx context.Context, unit uint8) ([]byte, bool, bool, error) {
	return v.captureWritableMedia(ctx, unit, true)
}

func (v *CoreV2) captureWritableMedia(ctx context.Context, unit uint8, keepFrozenOnClean bool) (data []byte, dirty bool, frozen bool, err error) {
	if v.caps&g.FesCoreCapabilityStorageRemovable == 0 || uint32(unit) >= g.FesCoreMediaUnitCount {
		return nil, false, false, ErrArgument
	}
	o, err := v.c.begin(ctx, "core-capture-writable-media")
	if err != nil {
		return nil, false, false, err
	}
	unitInfo, infoErr := o.readCoreMediaInfo(unit)
	if infoErr != nil {
		o.finish(infoErr)
		return nil, false, false, infoErr
	}
	if uint32(unitInfo.Flags)&(g.FesCoreMediaFlagHotSwapMask|g.FesCoreMediaFlagWritableMask) !=
		(g.FesCoreMediaFlagHotSwapMask | g.FesCoreMediaFlagWritableMask) {
		o.finish(nil)
		return nil, false, false, ErrArgument
	}
	defer func() { o.finish(err) }()
	knownFlags := uint16(g.FesComputerMediaSnapshotReadyMask | g.FesComputerMediaSnapshotDirtyMask |
		g.FesComputerMediaSnapshotFrozenMask | g.FesComputerMediaSnapshotBusyMask)
	base := uint32(unit) * g.FesCoreMediaSnapshotInfoStride
	flags, err := o.exchange(g.FesCoreOpcodeMediaSnapshotInfo, base, 0)
	if err != nil {
		return nil, false, false, err
	}
	if flags&^knownFlags != 0 {
		return nil, false, false, ErrProtocol
	}
	if flags == 0 {
		return nil, false, false, nil
	}
	if err := o.mutate(g.FesCoreOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesCoreMediaSnapshotFreeze)); err != nil {
		return nil, false, false, err
	}
	info, err := o.readCoreMediaSnapshotStatus(unit)
	if err != nil {
		return nil, false, false, err
	}
	readyFrozen := uint16(g.FesComputerMediaSnapshotReadyMask | g.FesComputerMediaSnapshotFrozenMask)
	if info.Flags&^knownFlags != 0 ||
		info.Flags&(readyFrozen|uint16(g.FesComputerMediaSnapshotBusyMask)) != readyFrozen ||
		uint32(info.ChunkMax) != g.FesCoreMediaChunkMaxBytes ||
		info.Size < unitInfo.Minimum || info.Size > unitInfo.Maximum {
		return nil, false, false, fmt.Errorf("%w: invalid frozen fes.core media snapshot flags=%#x size=%d", ErrProtocol, info.Flags, info.Size)
	}
	if !info.Dirty() {
		if keepFrozenOnClean {
			return nil, false, true, nil
		}
		if err := o.mutate(g.FesCoreOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesCoreMediaSnapshotResume)); err != nil {
			return nil, false, false, err
		}
		return nil, false, false, nil
	}
	budget, err := tapeTransferBudget(int(info.Size), int(unitInfo.Minimum), int(unitInfo.Maximum), v.c.limits.Timeout)
	if err != nil {
		return nil, false, false, err
	}
	o.timeout = budget
	out := make([]byte, 0, info.Size)
	headerBase := uint32(unit) * g.FesCoreMediaHeaderStride
	for offset := uint32(0); offset < info.Size; {
		length := min(g.FesCoreMediaChunkMaxBytes, info.Size-offset)
		if length&1 != 0 && length != 1 {
			length--
		}
		for i, word := range [...]uint16{uint16(offset), uint16(offset >> 16), uint16(length)} {
			if err := o.mutate(g.FesCoreOpcodeMediaSnapshotChunk, headerBase+uint32(i), word); err != nil {
				return nil, false, false, err
			}
		}
		words := length / 2
		if length == 1 {
			words = 1
		}
		for ordinal := uint32(0); ordinal < words; ordinal++ {
			w, err := o.exchange(g.FesCoreOpcodeMediaSnapshotData, ordinal, 0)
			if err != nil {
				return nil, false, false, err
			}
			if length == 1 {
				if w>>8 != 0 {
					return nil, false, false, ErrProtocol
				}
				out = append(out, byte(w))
			} else {
				out = append(out, byte(w), byte(w>>8))
			}
		}
		offset += length
	}
	if uint32(len(out)) != info.Size {
		return nil, false, false, ErrProtocol
	}
	epoch, err := o.exchange(g.FesCoreOpcodeMediaSnapshotInfo, base+g.FesComputerMediaSnapshotEpochField, 0)
	if err != nil {
		return nil, false, false, err
	}
	endFlags, err := o.exchange(g.FesCoreOpcodeMediaSnapshotInfo, base+g.FesComputerMediaSnapshotFlagsField, 0)
	if err != nil {
		return nil, false, false, err
	}
	if epoch != info.Epoch || endFlags != info.Flags {
		return nil, false, false, ErrProtocol
	}
	return out, true, true, nil
}

// BlockInfo reads live geometry, state, flags and epoch for a fes.core 2.0 block unit.
func (v *CoreV2) BlockInfo(ctx context.Context, unit uint8) (info DiskInfo, err error) {
	if v.caps&g.FesCoreCapabilityStorageBlock == 0 || uint32(unit) >= g.FesCoreMediaUnitCount {
		return DiskInfo{}, ErrArgument
	}
	o, err := v.c.begin(ctx, "core-block-info")
	if err != nil {
		return DiskInfo{}, err
	}
	defer func() { o.finish(err) }()
	var words [8]uint16
	base := uint32(unit) * g.FesCoreBlockInfoStride
	for f := uint32(0); f < uint32(len(words)); f++ {
		w, err := o.exchange(g.FesCoreOpcodeBlockInfo, base+f, 0)
		if err != nil {
			return DiskInfo{}, err
		}
		words[f] = w
	}
	return DiskInfo{
		Minimum:      uint32(words[g.FesCoreBlockInfoMinLoField]) | uint32(words[g.FesCoreBlockInfoMinHiField])<<16,
		Maximum:      uint32(words[g.FesCoreBlockInfoMaxLoField]) | uint32(words[g.FesCoreBlockInfoMaxHiField])<<16,
		ChunkSectors: words[g.FesCoreBlockInfoChunkSectorsField],
		State:        words[g.FesCoreBlockInfoStateField],
		Flags:        words[g.FesCoreBlockInfoFlagsField],
		Epoch:        words[g.FesCoreBlockInfoEpochField],
	}, nil
}

// BlockControl sends a BlockControl command (opcode 49) to unit (0..7).
func (v *CoreV2) BlockControl(ctx context.Context, unit uint8, argument uint16) (err error) {
	if v.caps&g.FesCoreCapabilityStorageBlock == 0 || uint32(unit) >= g.FesCoreMediaUnitCount {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-block-control")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesCoreOpcodeBlockControl, uint32(unit), argument)
}

// CommitBlock writes the 8 BlockCommit words for unit, issues Commit, and polls until Ready.
func (v *CoreV2) CommitBlock(ctx context.Context, unit uint8, sectors uint32, cylinders, heads, sectorsPerTrack uint16, crc uint32, flags uint16, deadline time.Time) (err error) {
	if v.caps&g.FesCoreCapabilityStorageBlock == 0 || uint32(unit) >= g.FesCoreMediaUnitCount || sectors == 0 {
		return ErrArgument
	}
	o, err := v.c.begin(ctx, "core-commit-block")
	if err != nil {
		return err
	}
	if !deadline.IsZero() {
		o.timeout = deadline.Sub(o.start)
		if o.timeout <= 0 {
			o.finish(nil)
			return ErrLimit
		}
	}
	defer func() { o.finish(err) }()
	words := [8]uint16{
		uint16(sectors), uint16(sectors >> 16),
		cylinders, heads, sectorsPerTrack,
		uint16(crc), uint16(crc >> 16), flags,
	}
	commitBase := uint32(unit) * g.FesCoreBlockCommitWordCount
	for idx, w := range words {
		if err := o.mutate(g.FesCoreOpcodeBlockCommit, commitBase+uint32(idx), w); err != nil {
			return err
		}
	}
	if err := o.mutate(g.FesCoreOpcodeBlockControl, uint32(unit), uint16(g.FesCoreBlockControlCommit)); err != nil {
		return err
	}
	stateIdx := uint32(unit)*g.FesCoreBlockInfoStride + g.FesCoreBlockInfoStateField
	flagsIdx := uint32(unit)*g.FesCoreBlockInfoStride + g.FesCoreBlockInfoFlagsField
	for {
		state, err := o.exchange(g.FesCoreOpcodeBlockInfo, stateIdx, 0)
		if err != nil {
			return err
		}
		if uint32(state) == g.FesCoreMediaStateReady {
			return nil
		}
		if uint32(state) != g.FesCoreBlockStateVerifying {
			f, err := o.exchange(g.FesCoreOpcodeBlockInfo, flagsIdx, 0)
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: fes.core block commit unit %d ended with state=%d flags=%#x", ErrProtocol, unit, state, f)
		}
		v.c.limits.Yield()
		if err := o.check(); err != nil {
			return err
		}
	}
}

// ReadBlockDirty reads the 128-word dirty chunk bitmap for fes.core 2.0 block unit 0.
func (v *CoreV2) ReadBlockDirty(ctx context.Context, unit uint8) (chunks []uint32, err error) {
	if v.caps&g.FesCoreCapabilityStorageBlock == 0 || unit != 0 {
		return nil, ErrArgument
	}
	o, err := v.c.begin(ctx, "core-read-block-dirty")
	if err != nil {
		return nil, err
	}
	defer func() { o.finish(err) }()
	for word := uint32(0); word < g.FesCoreBlockDirtyWordCount; word++ {
		bits, err := o.exchange(g.FesCoreOpcodeBlockDirty, word, 0)
		if err != nil {
			return nil, err
		}
		for bit := uint32(0); bit < 16; bit++ {
			if bits&(1<<bit) != 0 {
				chunks = append(chunks, word*16+bit)
			}
		}
	}
	return chunks, nil
}
