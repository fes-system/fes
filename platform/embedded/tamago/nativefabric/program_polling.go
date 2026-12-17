// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/usbcontrol"
)

type programInputPolling interface {
	PausePolling(context.Context) error
	ResumePolling(context.Context) error
}

// All calls hold backend.operation. Frontend polling cannot enter while a
// transition drains the source, and the source retains its own driver lock.
func (b *ProgramBackend) withInputPaused(ctx context.Context, perform func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.inputPolling == nil {
		return perform()
	}
	if b.inputBoundary == ^uint64(0) {
		return errors.New("native input: transition boundary exhausted")
	}
	b.inputBoundary++
	if err := waitProgramInput(ctx, b.inputPolling.PausePolling); err != nil {
		b.inputFault = err
		return errors.Join(err, b.parkInputFault())
	}
	err := perform()
	state := b.service.Status().State
	if state != ProgramReady && state != ProgramRunning {
		// An uncertain core stays contained; USB stays drained and reserved.
		b.inputFault = errors.Join(ErrProgramRetired, err)
		return b.inputFault
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if resumeErr := waitProgramInput(cleanup, b.inputPolling.ResumePolling); resumeErr != nil {
		b.inputFault = resumeErr
		return errors.Join(err, resumeErr, b.parkInputFault())
	}
	return err
}
func waitProgramInput(parent context.Context, call func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := call(ctx)
		if !errors.Is(err, usbcontrol.ErrBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

// ParkMenu drains input before the final firmware/menu closure. Unlike a core
// launch or return, shutdown never resumes polling: the caller must next close
// the same retained USB source and verify its firmware Stop receipt.
func (b *ProgramBackend) ParkMenu(ctx context.Context) error {
	return b.ParkMenuWithStorage(ctx, nil)
}

// ParkMenuWithStorage drains input and calls ProgramService.ParkMenuWithStorage
// so optional storage work runs while SD is safely active before final quiesce.
func (b *ProgramBackend) ParkMenuWithStorage(ctx context.Context, action func(context.Context) error) error {
	if b == nil || b.service == nil || ctx == nil {
		return ErrProgramSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.lockOperation(ctx); err != nil {
		return err
	}
	defer b.operation.Unlock()
	if b.inputFault != nil || b.service.Status().State != ProgramReady {
		return errors.Join(ErrProgramRetired, b.inputFault)
	}
	if b.inputBoundary == ^uint64(0) {
		return ErrProgramSession
	}
	b.inputBoundary++
	if b.inputPolling != nil {
		if err := waitProgramInput(ctx, b.inputPolling.PausePolling); err != nil {
			b.inputFault = err
			return err
		}
	}
	// Even a failed or cancelled Park cannot authorize input to restart.
	b.inputFault = ErrProgramRetired
	err := b.service.ParkMenuWithStorage(ctx, action)
	b.inputFault = errors.Join(b.inputFault, err)
	b.publish()
	return err
}

func (b *ProgramBackend) parkInputFault() error {
	if b.service.Status().State != ProgramRunning {
		return nil
	}
	if b.session.Generation() == 0 {
		return ErrProgramSession
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := b.service.Park(cleanup, b.session)
	if err == nil {
		b.session, b.play = ProgramSession{}, programPlay{}
	}
	return err
}
