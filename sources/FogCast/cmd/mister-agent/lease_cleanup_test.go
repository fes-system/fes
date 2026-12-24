package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

type retainedErrorControl struct {
	response misterruntime.Protocol2Response
}

func (c *retainedErrorControl) Protocol2Status(context.Context) (misterruntime.Protocol2Response, error) {
	return c.response, nil
}

func (c *retainedErrorControl) Protocol2Stop(context.Context) (misterruntime.Protocol2Response, error) {
	c.response.Error = nil
	return c.response, nil
}

func (c *retainedErrorControl) Protocol2LoadDevelopmentRBF(context.Context, string) (misterruntime.Protocol2Response, error) {
	return c.response, nil
}

func TestKitLeaseCleanupFreesWhenRuntimeSocketStaysClosed(t *testing.T) {
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return false }, time.Millisecond,
		func(context.Context) error { return nil },
		func(context.Context) (protocol.Status, *protocol.APIError) {
			t.Fatal("stop called while runtime socket was closed")
			return protocol.Status{}, nil
		})
	if !errors.Is(err, kitlease.ErrRuntimeUnreachable) {
		t.Fatalf("cleanup = %v", err)
	}
}

func TestKitLeaseCleanupKeepsPeripheralFailureWhenSocketIsClosed(t *testing.T) {
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return false }, time.Millisecond,
		func(context.Context) error { return errors.New("input still held") },
		func(context.Context) (protocol.Status, *protocol.APIError) {
			t.Fatal("stop called while runtime socket was closed")
			return protocol.Status{}, nil
		})
	if err == nil || errors.Is(err, kitlease.ErrRuntimeUnreachable) {
		t.Fatalf("cleanup = %v", err)
	}
}

func TestKitLeaseCleanupStopsAfterSocketOpens(t *testing.T) {
	stops := 0
	probes := 0
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool {
		probes++
		return probes >= 2
	}, 200*time.Millisecond,
		func(context.Context) error { return nil },
		func(context.Context) (protocol.Status, *protocol.APIError) {
			stops++
			return protocol.Status{State: protocol.StateIdle}, nil
		})
	if err != nil || stops != 1 || probes < 2 {
		t.Fatalf("cleanup=%v stops=%d probes=%d", err, stops, probes)
	}
}

func TestKitLeaseCleanupBlocksWhenStopDoesNotReachIdle(t *testing.T) {
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error { return nil },
		func(context.Context) (protocol.Status, *protocol.APIError) {
			return protocol.Status{State: protocol.StateFailed, Recovery: protocol.RecoveryRebootRequired}, nil
		})
	if err == nil || errors.Is(err, kitlease.ErrRuntimeUnreachable) {
		t.Fatalf("cleanup = %v", err)
	}
}

func TestKitLeaseCleanupRetriesPeripheralsOnceAfterStopReachesIdle(t *testing.T) {
	peripherals := 0
	stops := 0
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error {
			peripherals++
			if peripherals == 1 {
				return errors.New("keyboard matrix source is unconfirmed")
			}
			return nil
		},
		func(context.Context) (protocol.Status, *protocol.APIError) {
			stops++
			return protocol.Status{State: protocol.StateIdle}, nil
		})
	if err != nil || peripherals != 2 || stops != 1 {
		t.Fatalf("cleanup=%v peripherals=%d stops=%d", err, peripherals, stops)
	}
}

func TestKitLeaseCleanupBlocksWhenRetryAfterIdleStillFails(t *testing.T) {
	peripherals := 0
	retryErr := errors.New("matrix still unconfirmed")
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error {
			peripherals++
			return retryErr
		},
		func(context.Context) (protocol.Status, *protocol.APIError) {
			return protocol.Status{State: protocol.StateIdle}, nil
		})
	if !errors.Is(err, retryErr) || peripherals != 2 {
		t.Fatalf("cleanup=%v peripherals=%d", err, peripherals)
	}
}

func TestKitLeaseCleanupDoesNotRetryPeripheralsWhenStopFails(t *testing.T) {
	peripherals := 0
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error {
			peripherals++
			return errors.New("initial release failed")
		},
		func(context.Context) (protocol.Status, *protocol.APIError) {
			return protocol.Status{State: protocol.StateFailed, Recovery: protocol.RecoveryRebootRequired}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable}
		})
	if err == nil || peripherals != 1 {
		t.Fatalf("cleanup=%v peripherals=%d", err, peripherals)
	}
}

func TestKitLeaseCleanupDoesNotClearErrorWhenContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	peripherals := 0
	err := kitLeaseCleanup(ctx, func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error {
			peripherals++
			if peripherals == 1 {
				return errors.New("initial release failed")
			}
			return nil
		},
		func(context.Context) (protocol.Status, *protocol.APIError) {
			cancel()
			return protocol.Status{State: protocol.StateIdle}, nil
		})
	if !errors.Is(err, context.Canceled) || peripherals != 1 {
		t.Fatalf("cleanup=%v peripherals=%d", err, peripherals)
	}
}

func TestKitLeaseCleanupUnlocksManagerAfterStopClearsRetainedError(t *testing.T) {
	instance := strings.Repeat("a", 32)
	control := &retainedErrorControl{
		response: misterruntime.Protocol2Response{
			Protocol:        2,
			OK:              true,
			State:           "idle",
			Execution:       "none",
			RuntimeInstance: &instance,
			Error:           &misterruntime.Protocol2Error{Code: "io_failed", Message: "deadline exceeded"},
		},
	}
	rt := misterruntime.NewRuntime(control, "", 0, 0)
	var firstObsErr error
	peripherals := 0
	startup := true
	manager := kitlease.New(time.Minute, func(cleanup context.Context) error {
		if startup {
			startup = false
			return nil
		}
		err := kitLeaseCleanup(cleanup, func(context.Context) bool { return true }, time.Millisecond,
			func(ctx context.Context) error {
				peripherals++
				obs, obsErr := observeRuntimeInput(ctx, rt)
				if obsErr != nil {
					return obsErr
				}
				if !obs.IdleConfirmed {
					firstObsErr = errors.New("matrix operation was not dispatched\ninvalid runtime request\nkeyboard matrix source is unconfirmed")
					return firstObsErr
				}
				return nil
			},
			func(ctx context.Context) (protocol.Status, *protocol.APIError) {
				if _, stopErr := control.Protocol2Stop(ctx); stopErr != nil {
					return protocol.Status{State: protocol.StateFailed}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable}
				}
				return protocol.Status{State: protocol.StateIdle}, nil
			})
		if err == nil {
			kitlease.ConfirmInputCleanup(cleanup)
		}
		return err
	})
	t.Cleanup(manager.Close)
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := manager.Settled(waitCtx); err != nil {
		t.Fatal(err)
	}
	grant, err := manager.Claim(kitlease.ClaimRequest{RequestID: strings.Repeat("1", 32), Owner: "test", Purpose: "test"})
	if err != nil {
		t.Fatal(err)
	}
	leaseCtx, done, err := manager.BeginLocalInput(grant.Status.Generation)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if _, err := manager.Release(grant.Token); err != nil {
		t.Fatal(err)
	}
	status, err := manager.Settled(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	if firstObsErr == nil {
		t.Fatal("initial cleanup before Stop unexpectedly observed confirmed idle")
	}
	if peripherals != 2 || status.State != "free" || !kitlease.InputCleanupConfirmed(leaseCtx) {
		t.Fatalf("peripherals=%d status=%+v confirmed=%t", peripherals, status, kitlease.InputCleanupConfirmed(leaseCtx))
	}
	if _, err := manager.Claim(kitlease.ClaimRequest{RequestID: strings.Repeat("2", 32), Owner: "test", Purpose: "reclaim"}); err != nil {
		t.Fatalf("subsequent claim failed: %v", err)
	}
}

func TestKitLeaseCleanupBlocksManagerWhenRetryCannotRetire(t *testing.T) {
	startup := true
	manager := kitlease.New(time.Minute, func(cleanup context.Context) error {
		if startup {
			startup = false
			return nil
		}
		err := kitLeaseCleanup(cleanup, func(context.Context) bool { return true }, time.Millisecond,
			func(context.Context) error {
				return errors.New("keyboard matrix source is unconfirmed")
			},
			func(context.Context) (protocol.Status, *protocol.APIError) {
				return protocol.Status{State: protocol.StateIdle}, nil
			})
		if err == nil {
			kitlease.ConfirmInputCleanup(cleanup)
		}
		return err
	})
	t.Cleanup(manager.Close)
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := manager.Settled(waitCtx); err != nil {
		t.Fatal(err)
	}
	grant, err := manager.Claim(kitlease.ClaimRequest{RequestID: strings.Repeat("3", 32), Owner: "test", Purpose: "test"})
	if err != nil {
		t.Fatal(err)
	}
	leaseCtx, done, err := manager.BeginLocalInput(grant.Status.Generation)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if _, err := manager.Release(grant.Token); err != nil {
		t.Fatal(err)
	}
	status, err := manager.Settled(waitCtx)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "blocked" || kitlease.InputCleanupConfirmed(leaseCtx) {
		t.Fatalf("status=%+v confirmed=%t", status, kitlease.InputCleanupConfirmed(leaseCtx))
	}
	if _, err := manager.Claim(kitlease.ClaimRequest{RequestID: strings.Repeat("4", 32), Owner: "test", Purpose: "reclaim"}); !errors.Is(err, kitlease.ErrBlocked) {
		t.Fatalf("claim after failed cleanup = %v, want ErrBlocked", err)
	}
}

func TestKitLeaseCleanupRetriesStopWhileBusy(t *testing.T) {
	stops := 0
	err := kitLeaseCleanup(context.Background(), func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error { return nil },
		func(context.Context) (protocol.Status, *protocol.APIError) {
			stops++
			if stops < 3 {
				return protocol.Status{State: protocol.StateIdle}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
			}
			return protocol.Status{State: protocol.StateIdle}, nil
		})
	if err != nil || stops != 3 {
		t.Fatalf("cleanup=%v stops=%d, want nil and 3", err, stops)
	}
}

func TestKitLeaseCleanupBlocksWhenBusyExceedsDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	stops := 0
	err := kitLeaseCleanup(ctx, func(context.Context) bool { return true }, time.Millisecond,
		func(context.Context) error { return nil },
		func(context.Context) (protocol.Status, *protocol.APIError) {
			stops++
			return protocol.Status{State: protocol.StateIdle}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
		})
	if err == nil || stops < 2 {
		t.Fatalf("cleanup=%v stops=%d, want error after retries", err, stops)
	}
}
