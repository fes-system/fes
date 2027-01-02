// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"errors"
	stdimage "image"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/ndsloader"
	"github.com/fes-system/fes/sources/software/protocol"
)

const ndsBase = uint64(0x20000000) + uint64(cg.FesDe25NdsLoaderPeripheralOffset)

// StagedNDSLaunch describes an admitted staged DS card and optional system files.
type StagedNDSLaunch struct {
	CardPath   string
	CardSHA256 string
	CardSize   int64
	SaveBytes  uint32
	Firmware   []byte
	BIOS7      []byte
	BIOS9      []byte
}

type ndsBatchPlatform interface {
	WithNDSBatch(uint64, func(computer.IO) error) error
}

func openNDSLoader(port *computerIO, kick func(), now func() time.Time) (*ndsloader.Loader, error) {
	if port == nil {
		return nil, errors.New("native program service: DS requires an open computer port")
	}
	if !port.standardScanout {
		return nil, errors.New("native program service: DS requires the fixed DE25 CPU HDMI aperture")
	}
	run := func(_ uint64, use func(computer.IO) error) error {
		return use(scanoutCPUIO{cpu: port.cpu, base: ndsBase})
	}
	if board, ok := port.cpu.(ndsBatchPlatform); ok {
		run = func(_ uint64, use func(computer.IO) error) error {
			return board.WithNDSBatch(ndsBase, use)
		}
	}
	return ndsloader.New(func(use func(ndsloader.IO) error) error {
		return port.withBatch(false, func(bus computer.IO) error {
			return use(bus)
		}, run)
	}, kick, now), nil
}

type pendingNDSCapture struct {
	gameID     string
	cardSHA256 string
	data       []byte
}

func (p *programService) enqueuePendingNDSCapture(gameID, cardSHA256 string, data []byte) {
	cp := pendingNDSCapture{
		gameID:     gameID,
		cardSHA256: cardSHA256,
		data:       bytes.Clone(data),
	}
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for i, existing := range p.pendingNDSCaptures {
		if existing.gameID == gameID && existing.cardSHA256 == cardSHA256 {
			p.pendingNDSCaptures[i] = cp
			return
		}
	}
	p.pendingNDSCaptures = append(p.pendingNDSCaptures, cp)
}

func (p *programService) stopNDS(ctx context.Context, persist bool) (string, string, []byte, error) {
	if p.ndsLoader == nil {
		return "", "", nil, nil
	}
	loader := p.ndsLoader
	gameID := p.ndsGameID
	cardSHA := p.ndsCardSHA256
	wantPersist := persist && !p.skipPersistence && p.store != nil && gameID != "" && cardSHA != ""
	p.ndsLoader = nil
	p.ndsGameID = ""
	p.ndsCardSHA256 = ""

	backup, changed, stopErr := loader.StopAndSave(ctx, wantPersist)
	if stopErr != nil {
		return "", "", nil, stopErr
	}
	if wantPersist && changed && len(backup) > 0 {
		return gameID, cardSHA, backup, nil
	}
	return "", "", nil, nil
}

// SetNDSTouch writes a physical 1280x720 HDMI stylus coordinate onto the active DS session.
// Explicit pen-up releases succeed even if CPU-HDMI has stopped.
func (s *ProgramService) SetNDSTouch(ctx context.Context, target protocol.RuntimeInputIdentity, x, y int, down bool) error {
	if s == nil || s.state == nil {
		return ErrProgramSession
	}
	if target.Kind != protocol.RuntimeInputDescribed || target.Validate() != nil || x < 0 || x >= cpuhdmi.OutWidth || y < 0 || y >= cpuhdmi.OutHeight {
		return errors.New("native program service: invalid DS stylus report")
	}
	p := s.state
	if ctx == nil {
		ctx = context.Background()
	}
	p.operation.Lock()
	defer p.operation.Unlock()
	view := s.Status()
	if view.State != ProgramRunning || view.Identity.PackageID != target.PackageID || view.Generation != target.Generation {
		return ErrProgramSession
	}
	if p.ndsLoader == nil {
		return errors.New("native program service: DS stylus requires the native loader")
	}
	if down && s.SessionDisplayFocused() {
		return nil
	}
	var px, py uint16
	if down {
		s.state.cpuHdmi.mu.Lock()
		presSess := s.state.cpuHdmi.slotSess
		s.state.cpuHdmi.mu.Unlock()
		if presSess != nil && presSess.HasCustomPresenter() {
			rx, ry, rw, rh, ok := presSess.PresenterTouchBottomRect()
			if ok {
				px, py, ok = ndsloader.TouchPixelInBottomRect(stdimage.Rect(rx, ry, rx+rw, ry+rh), x, y)
			}
			down = ok
		} else {
			w := s.activeCpuHdmiWorker()
			if w == nil || w.Status().State != "running" {
				return errors.New("native program service: DS picture is unavailable")
			}
			var ok bool
			px, py, ok = ndsloader.TouchPixel(w.Picture(), x, y)
			down = ok
		}
	}
	return p.ndsLoader.SetTouch(px, py, down)
}
