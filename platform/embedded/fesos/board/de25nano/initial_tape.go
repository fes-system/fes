// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"context"
	"errors"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
)

// This private wrapper is selected only by the matched board startup. Its
// accessor supplies the independently pinned tape arena after configuration;
// neither construction nor metadata grants firmware or memory ownership.
type initialTapeCPU struct {
	nativefabric.CPUTransport
	arena func() (*nativefabric.InitialTapeArena, error)
}

type spectrumROMBatcher interface {
	WithSpectrumROMBatch(uint64, func(computer.IO) error) error
}

type heldMediaBatcher interface {
	WithHeldMediaBatch(uint64, func(computer.IO) error) error
}

type inputBatcher interface {
	WithInputBatch(uint64, func(computer.IO) error) error
}

// Optional fixed live apertures available on the same board transport.
type c64LiveBatcher interface {
	WithLiveMediaBatch(uint64, func(computer.IO) error) error
	WithC64SnapshotBatch(uint64, func(computer.IO) error) error
	WithMediaInfoBatch(uint64, func(computer.IO) error) error
	WithCoreV2MediaBatch(uint64, func(computer.IO) error) error
	WithC64PickerBatch(uint64, func(computer.IO) error) error
	WithSessionDisplayBatch(uint64, func(computer.IO) error) error
	WithMisterShellBatch(uint64, func(computer.IO) error) error
	WithDreamcastBatch(uint64, func(computer.IO) error) error
	WithScanoutBatch(uint64, func(scanout.SessionScanoutIO) error) error
}

type menuCSRBatcher interface {
	WithMenuCSRBatch(uint64, func(func(uint32) (uint32, error), func(uint32, uint32) error) error) error
}

type initialTapeC64CPU struct {
	initialTapeFullCPU
	c64LiveBatcher
}

type initialTapeFullCPU struct {
	initialTapeMediaCPU
	inputBatcher
}

type initialTapeMediaCPU struct {
	initialTapeROMCPU
	heldMediaBatcher
}

type initialTapeROMCPU struct {
	initialTapeCPU
	spectrumROMBatcher
}

type initialTapeInputCPU struct {
	initialTapeCPU
	inputBatcher
}

type initialTapeC64MenuCPU struct {
	initialTapeC64CPU
	menuCSRBatcher
}

type initialTapeFullMenuCPU struct {
	initialTapeFullCPU
	menuCSRBatcher
}

type initialTapeMediaMenuCPU struct {
	initialTapeMediaCPU
	menuCSRBatcher
}

type initialTapeROMMenuCPU struct {
	initialTapeROMCPU
	menuCSRBatcher
}

type initialTapeInputMenuCPU struct {
	initialTapeInputCPU
	menuCSRBatcher
}

type initialTapeMenuCPU struct {
	initialTapeCPU
	menuCSRBatcher
}

func wrapMenuCSRBatcher(base nativefabric.CPUTransport, raw nativefabric.CPUTransport) nativefabric.CPUTransport {
	menu, ok := raw.(menuCSRBatcher)
	if !ok {
		return base
	}
	switch v := base.(type) {
	case initialTapeC64CPU:
		return initialTapeC64MenuCPU{v, menu}
	case initialTapeFullCPU:
		return initialTapeFullMenuCPU{v, menu}
	case initialTapeMediaCPU:
		return initialTapeMediaMenuCPU{v, menu}
	case initialTapeROMCPU:
		return initialTapeROMMenuCPU{v, menu}
	case initialTapeInputCPU:
		return initialTapeInputMenuCPU{v, menu}
	case initialTapeCPU:
		return initialTapeMenuCPU{v, menu}
	default:
		return base
	}
}

func selectProgramCPU(cpu nativefabric.CPUTransport, arena func() (*nativefabric.InitialTapeArena, error), selected, compiled bool) (nativefabric.CPUTransport, error) {
	if cpu == nil || selected != compiled || selected && arena == nil {
		return nil, errors.New("DE25: initial tape selection differs from compiled platform")
	}
	if !selected {
		return cpu, nil
	}
	tapeCPU := initialTapeCPU{cpu, arena}
	inp, hasInput := cpu.(inputBatcher)
	if rom, ok := cpu.(spectrumROMBatcher); ok {
		wrapped := initialTapeROMCPU{tapeCPU, rom}
		if media, ok := cpu.(heldMediaBatcher); ok {
			mediaCPU := initialTapeMediaCPU{wrapped, media}
			if hasInput {
				full := initialTapeFullCPU{mediaCPU, inp}
				if live, ok := cpu.(c64LiveBatcher); ok {
					return wrapMenuCSRBatcher(initialTapeC64CPU{full, live}, cpu), nil
				}
				return wrapMenuCSRBatcher(full, cpu), nil
			}
			return wrapMenuCSRBatcher(mediaCPU, cpu), nil
		}
		return wrapMenuCSRBatcher(wrapped, cpu), nil
	}
	if hasInput {
		return wrapMenuCSRBatcher(initialTapeInputCPU{tapeCPU, inp}, cpu), nil
	}
	return wrapMenuCSRBatcher(tapeCPU, cpu), nil
}

func (cpu initialTapeCPU) LoadInitialTape(ctx context.Context, scope nativefabric.BridgeSnapshot, request computer.InitialTapeRequest) (computer.InitialTapeReceipt, error) {
	if cpu.CPUTransport == nil || cpu.arena == nil {
		return computer.InitialTapeReceipt{}, errors.New("DE25: initial tape platform missing")
	}
	arena, err := cpu.arena()
	if err != nil {
		return computer.InitialTapeReceipt{}, err
	}
	return arena.PublishInitialTape(ctx, cpu.CPUTransport, scope, request)
}

var _ nativefabric.InitialTapePlatform = initialTapeCPU{}
