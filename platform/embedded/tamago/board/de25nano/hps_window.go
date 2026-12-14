//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/hpswindow"
)

// HPSWindowConfig selects the bounded physical HPS DDR range exposed to FPGA
// DMA masters via the DE25 window controller. Zero Base/Span leaves the window
// disabled for existing non-window builds.
type HPSWindowConfig struct {
	Base       uint64
	Span       uint64
	Generation uint64
}

type hpsWindowIO struct {
	base uint64
}

func (io hpsWindowIO) Read32(offset uint32) uint32 {
	addr := io.base + uint64(offset)
	v, err := arm64map.WithStableMapping(
		func() (arm64map.Observation, error) { return deviceMapping(addr) },
		func() uint32 { return load32(uintptr(addr)) },
	)
	if err != nil {
		return 0
	}
	return v
}

func (io hpsWindowIO) Write32(offset uint32, value uint32) {
	addr := io.base + uint64(offset)
	_, _ = arm64map.WithStableMapping(
		func() (arm64map.Observation, error) { return deviceMapping(addr) },
		func() struct{} { store32(uintptr(addr), value); return struct{}{} },
	)
}

type hpsWindowMemory struct {
	base uint64
	span uint64
	buf  []byte
}

func (m *hpsWindowMemory) Slice(offset, length uint64) ([]byte, error) {
	if length == 0 || offset > m.span || length > m.span-offset {
		return nil, errors.New("DE25: HPS window slice out of range")
	}
	return m.buf[offset : offset+length], nil
}

func (m *hpsWindowMemory) Barrier() {
	memoryBarrier()
}

var (
	hpsWindowMapMu      sync.Mutex
	hpsWindowMappedBase uint64
	hpsWindowMappedSpan uint64
)

// OpenHPSWindow validates the LWHPS2FPGA window peripheral mapping and the
// uncached HPS DDR backing range, then opens and grants the bounded window.
func OpenHPSWindow(cfg HPSWindowConfig) (*hpswindow.Window, error) {
	mmioBase := uint64(profileFabricControlBase)
	if mmioBase == 0 {
		mmioBase = 0x20000000 + uint64(cg.FesDe25HpsWindowPeripheralOffset)
	}
	return OpenHPSWindowAt(mmioBase, cfg)
}

// OpenHPSWindowAt opens the bounded HPS window controller at mmioBase,
// promoting the backing DDR range to Normal Non-Cacheable once on first use.
func OpenHPSWindowAt(mmioBase uint64, cfg HPSWindowConfig) (*hpswindow.Window, error) {
	if mmioBase == 0 || cfg.Base == 0 || cfg.Span == 0 || cfg.Span > uint64(cg.FesDe25HpsWindowSpan) || cfg.Base+cfg.Span < cfg.Base {
		return nil, errors.New("DE25: HPS window base and span must be configured")
	}
	if err := InitDevices(); err != nil {
		return nil, err
	}
	hpsWindowMapMu.Lock()
	if hpsWindowMappedBase == 0 {
		if err := arm64map.NormalUncached(cfg.Base, cfg.Span, profileRAMStart, profileRAMSize); err != nil {
			hpsWindowMapMu.Unlock()
			return nil, err
		}
		hpsWindowMappedBase = cfg.Base
		hpsWindowMappedSpan = cfg.Span
	} else if cfg.Base != hpsWindowMappedBase || cfg.Span != hpsWindowMappedSpan {
		hpsWindowMapMu.Unlock()
		return nil, errors.New("DE25: HPS window base/span cannot change after initial mapping")
	}
	hpsWindowMapMu.Unlock()
	ranges := []arm64map.Range{
		{Base: mmioBase, Bytes: uint64(cg.FesDe25HpsWindowControlSpan), Kind: arm64map.Device},
		{Base: cfg.Base, Bytes: cfg.Span, Kind: arm64map.Uncached},
	}
	if _, err := arm64map.Verify(profileRAMStart, profileRAMSize, ranges); err != nil {
		return nil, err
	}
	backing := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(cfg.Base))), int(cfg.Span))
	return hpswindow.Open(
		hpsWindowIO{base: mmioBase},
		&hpsWindowMemory{base: cfg.Base, span: cfg.Span, buf: backing},
		hpswindow.GrantConfig{
			Base:       cfg.Base,
			Span:       cfg.Span,
			Generation: cfg.Generation,
		},
	)
}
