// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/model3loader"
	"github.com/fes-system/fes/sources/software/model3"
)

const model3Base = uint64(0x20000000) + uint64(cg.FesDe25Model3LoaderPeripheralOffset)

// StagedModel3Launch describes a validated staged FESM3R1 image bound to a launch.
type StagedModel3Launch struct {
	Path   string
	Size   int64
	SHA256 string
	Header model3.Header
}

type model3BatchPlatform interface {
	WithModel3Batch(uint64, func(computer.IO) error) error
}

func openModel3Loader(port *computerIO, kick func()) (*model3loader.Loader, error) {
	if port == nil {
		return nil, errors.New("native program service: Model 3 requires an open computer port")
	}
	if !port.standardScanout {
		return nil, errors.New("native program service: Model 3 requires the fixed DE25 CPU HDMI aperture")
	}
	run := func(_ uint64, use func(computer.IO) error) error {
		return use(scanoutCPUIO{cpu: port.cpu, base: model3Base})
	}
	if board, ok := port.cpu.(model3BatchPlatform); ok {
		run = func(_ uint64, use func(computer.IO) error) error {
			return board.WithModel3Batch(model3Base, use)
		}
	}
	return model3loader.New(func(use func(model3loader.IO) error) error {
		return port.withBatch(false, func(bus computer.IO) error {
			return use(bus)
		}, run)
	}, kick), nil
}

type pendingModel3Capture struct {
	gameID string
	saved  *model3loader.Persistence
}

func cloneModel3Persistence(src *model3loader.Persistence) *model3loader.Persistence {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func (p *programService) enqueuePendingModel3Capture(gameID string, saved *model3loader.Persistence) {
	cp := pendingModel3Capture{
		gameID: gameID,
		saved:  cloneModel3Persistence(saved),
	}
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for i, existing := range p.pendingModel3Captures {
		if existing.gameID == gameID {
			p.pendingModel3Captures[i] = cp
			return
		}
	}
	p.pendingModel3Captures = append(p.pendingModel3Captures, cp)
}

func (p *programService) stopModel3(ctx context.Context, persist bool) (string, *model3loader.Persistence, error) {
	if p.model3Loader == nil {
		return "", nil, nil
	}
	loader := p.model3Loader
	gameID := p.model3GameID
	wantPersist := persist && !p.skipPersistence && p.store != nil && gameID != ""
	p.model3Loader = nil
	p.model3Saved = nil
	p.model3GameID = ""

	saved, stopErr := loader.StopAndSave(ctx, wantPersist)
	if stopErr != nil {
		return "", nil, stopErr
	}
	if wantPersist && saved != nil && (saved.HasBackupRAM || saved.HasEEPROM) {
		return gameID, saved, nil
	}
	return "", nil, nil
}
