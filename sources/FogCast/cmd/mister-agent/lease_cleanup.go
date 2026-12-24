package main

import (
	"context"
	"errors"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

const kitLeaseBusyRetryInterval = 25 * time.Millisecond

func kitLeaseStop(ctx context.Context, stop func(context.Context) (protocol.Status, *protocol.APIError)) (protocol.Status, *protocol.APIError) {
	for {
		status, stopErr := stop(ctx)
		if stopErr == nil || stopErr.Code != protocol.CodeBusy || ctx.Err() != nil {
			return status, stopErr
		}
		timer := time.NewTimer(kitLeaseBusyRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return status, stopErr
		case <-timer.C:
		}
	}
}

// kitLeaseCleanup stops the runtime to idle before a lease can be claimed.
// If the runtime socket stays closed for the observe window, the lease is
// freed: there is no live session to clean, and blocking it permanently
// strands the kit after an agent restart.
func kitLeaseCleanup(ctx context.Context, probe func(context.Context) bool, observe time.Duration, peripherals func(context.Context) error, stop func(context.Context) (protocol.Status, *protocol.APIError)) error {
	var cleanupErr error
	if peripherals != nil {
		cleanupErr = peripherals(ctx)
	}
	if probe != nil && !runtimeSocketOpened(ctx, probe, observe) {
		if cleanupErr != nil {
			return cleanupErr
		}
		return kitlease.ErrRuntimeUnreachable
	}
	status, stopErr := kitLeaseStop(ctx, stop)
	if stopErr != nil || status.State != protocol.StateIdle {
		return errors.Join(cleanupErr, errors.New("kit runtime did not become idle"))
	}
	if cleanupErr != nil && peripherals != nil {
		if err := ctx.Err(); err != nil {
			return errors.Join(cleanupErr, err)
		}
		cleanupErr = peripherals(ctx)
		if err := ctx.Err(); err != nil {
			return errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}

func runtimeSocketOpened(ctx context.Context, probe func(context.Context) bool, observe time.Duration) bool {
	deadline := time.Now().Add(observe)
	for {
		if ctx.Err() != nil {
			return false
		}
		probeCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		open := probe(probeCtx)
		cancel()
		if open {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}
