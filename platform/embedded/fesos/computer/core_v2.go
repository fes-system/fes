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
	c         *Computer
	caps      uint64
	videoInfo CoreVideoInfo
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
	return &CoreV2{c: c, caps: caps, videoInfo: vi}, nil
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

// InsertMedia uploads a CRC-32 verified image to a fes.core 2.0 rom-load or removable unit.
func (v *CoreV2) InsertMedia(ctx context.Context, unit uint8, data []byte, deadline time.Time) (err error) {
	if v.caps&(g.FesCoreCapabilityStorageRomLoad|g.FesCoreCapabilityStorageRemovable) == 0 ||
		uint32(unit) >= g.FesCoreMediaUnitCount ||
		len(data) < int(g.FesCoreMediaMinBytes) || len(data) > int(g.FesCoreMediaMaxBytes) {
		return ErrArgument
	}
	budget, err := tapeTransferBudget(len(data), int(g.FesCoreMediaMinBytes), int(g.FesCoreMediaMaxBytes), v.c.limits.Timeout)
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
