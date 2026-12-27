// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	stdimage "image"
	"io"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// ProgramMenuPlatform presents the actual software device's completed frame.
// The existing input/state platform stays responsible for input and diagnostics.
type ProgramMenuPlatform struct {
	service       *ProgramService
	inner         tenfoot.Platform
	framebuffer   func() *stdimage.RGBA
	frameRevision func() uint64
	dmaPollAt     time.Time
	dmaNotified   uint64
	dmaArmed      uint64
	c64Picker     *programC64Picker
}

func NewProgramMenuPlatform(service *ProgramService, inner tenfoot.Platform, framebuffer func() *stdimage.RGBA) (*ProgramMenuPlatform, error) {
	if service == nil || service.state == nil || inner == nil || framebuffer == nil {
		return nil, ErrProgramSession
	}
	p := service.state
	p.operation.Lock()
	defer p.operation.Unlock()
	if p.menu == nil || p.menu.presentationClaimed || service.Status().State != ProgramReady {
		return nil, ErrProgramSession
	}
	p.menu.presentationClaimed = true
	return &ProgramMenuPlatform{service: service, inner: inner, framebuffer: framebuffer}, nil
}

func (p *ProgramMenuPlatform) Next(ctx context.Context) (tenfoot.PlatformInput, error) {
	input, err := p.inner.Next(ctx)
	if err != nil && !errors.Is(err, io.EOF) {
		return input, p.service.Retire(err)
	}
	if err != nil {
		return input, err
	}
	now := time.Now()
	if p.dmaArmed != 0 && p.dmaArmed != p.dmaNotified && !now.Before(p.dmaPollAt) {
		p.dmaPollAt = now.Add(25 * time.Millisecond)
		generation, rejected, faultErr := p.service.pollDMAReject(ctx)
		if faultErr != nil {
			return input, p.service.Retire(faultErr)
		}
		if rejected && generation == p.dmaArmed {
			p.dmaNotified = generation
			for _, command := range input.Commands {
				if command == tenfoot.CmdStop || command == tenfoot.CmdQuit {
					return input, nil
				}
			}
			input.Commands = append(input.Commands, tenfoot.CmdStop)
		}
	}
	return input, nil
}

// SetFrameRevision connects the render thread's change counter. Zero means
// the producer has no cache, so every submission must be converted.
func (p *ProgramMenuPlatform) SetFrameRevision(revision func() uint64) { p.frameRevision = revision }

func (p *ProgramMenuPlatform) Present(ctx context.Context, snapshot tenfoot.Snapshot) error {
	p.dmaArmed = 0
	if snapshot.Session.State == "active" {
		if view := p.service.Status(); view.State == ProgramRunning {
			p.dmaArmed = view.Generation
		}
	}
	if err := p.presentC64Picker(ctx, snapshot.TapePicker); err != nil {
		return p.service.Retire(err)
	}
	if err := p.inner.Present(ctx, snapshot); err != nil {
		return p.service.Retire(err)
	}
	view := p.service.Status()
	prDesc, _, _, _, prActive := p.service.prShellCoreStatus()
	if view.State == ProgramRunning || (view.State == ProgramReady && prActive && prshell.DescriptorHasRawCapture(prDesc)) {
		var revision uint64
		if p.frameRevision != nil {
			revision = p.frameRevision()
		}
		if err := p.service.PresentSessionDisplay(ctx, p.framebuffer(), revision, snapshot.Programming); err != nil {
			return p.service.Retire(err)
		}
	}
	var serviceInput func(context.Context) error
	if input, ok := p.inner.(interface{ serviceMenuInput(context.Context) error }); ok {
		// Progress callbacks also run around individual ownership checks.
		// Service USB on a time cadence during the frame, including long
		// arena comparisons, instead of polling hardware at every callback.
		var next time.Time
		now := p.service.state.menu.limits.Now
		serviceInput = func(ctx context.Context) error {
			at := now()
			if at.Before(next) {
				return ctx.Err()
			}
			err := input.serviceMenuInput(ctx)
			// Leave one USB polling interval for frame work even when a
			// synchronous poll itself takes longer than that interval.
			next = now().Add(8 * time.Millisecond)
			return err
		}
	}
	if err := p.service.presentMenu(ctx, p.framebuffer(), serviceInput); err != nil {
		return p.service.Retire(err)
	}
	return nil
}
