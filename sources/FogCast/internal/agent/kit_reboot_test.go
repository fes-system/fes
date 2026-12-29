package agent_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestPrepareKitRebootRunsOnceAfterFinishWhenIdle(t *testing.T) {
	prepareCalls, runCalls := 0, 0
	c := agent.New(&fakeRuntime{health: protocol.Health{Ready: true}}, time.Second, time.Second,
		agent.WithKitReboot(
			func(context.Context) error { prepareCalls++; return nil },
			func(context.Context) error { runCalls++; return nil },
		),
	)
	finish, apiErr := c.PrepareKitReboot(context.Background())
	if apiErr != nil {
		t.Fatalf("PrepareKitReboot err = %v", apiErr)
	}
	if prepareCalls != 1 || runCalls != 0 {
		t.Fatalf("after PrepareKitReboot: prepare=%d run=%d", prepareCalls, runCalls)
	}
	if err := finish(context.Background()); err != nil {
		t.Fatalf("first finish err = %v", err)
	}
	if err := finish(context.Background()); err != nil {
		t.Fatalf("second finish err = %v", err)
	}
	if runCalls != 1 {
		t.Fatalf("runCalls = %d, want 1", runCalls)
	}
}

func TestPrepareKitRebootRejectionsAndLockRelease(t *testing.T) {
	t.Run("requires idle state", func(t *testing.T) {
		r := &fakeRuntime{
			health:     protocol.Health{Ready: true},
			reconciled: protocol.Status{State: protocol.StateActive},
		}
		c := agent.New(r, time.Second, time.Second, agent.WithKitReboot(
			func(context.Context) error { t.Fatal("prepare called while active"); return nil },
			func(context.Context) error { t.Fatal("run called while active"); return nil },
		))
		c.Initialize(context.Background())
		if _, apiErr := c.PrepareKitReboot(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeBusy {
			t.Fatalf("apiErr = %v, want BUSY", apiErr)
		}
		// Lock must have been released so Stop can proceed.
		if _, stopErr := c.Stop(context.Background()); stopErr != nil {
			t.Fatalf("Stop after rejected reboot failed: %v", stopErr)
		}
	})

	t.Run("releases lock on prepare error and canceled finish and run error", func(t *testing.T) {
		shouldFailPrepare := true
		shouldFailRun := true
		c := agent.New(&fakeRuntime{health: protocol.Health{Ready: true}}, time.Second, time.Second,
			agent.WithKitReboot(
				func(context.Context) error {
					if shouldFailPrepare {
						return errors.New("missing reboot binary")
					}
					return nil
				},
				func(context.Context) error {
					if shouldFailRun {
						return errors.New("reboot failed")
					}
					return nil
				},
			),
		)

		if _, apiErr := c.PrepareKitReboot(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeMiSTerUnavailable {
			t.Fatalf("prepare failure apiErr = %v", apiErr)
		}
		shouldFailPrepare = false

		finish, apiErr := c.PrepareKitReboot(context.Background())
		if apiErr != nil {
			t.Fatalf("second PrepareKitReboot err = %v", apiErr)
		}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if err := finish(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled finish err = %v", err)
		}

		finish, apiErr = c.PrepareKitReboot(context.Background())
		if apiErr != nil {
			t.Fatalf("third PrepareKitReboot err = %v", apiErr)
		}
		if err := finish(context.Background()); err == nil {
			t.Fatal("expected run error")
		}

		// Lock still free for normal operations after all error paths.
		status, devErr := c.LoadDevelopmentRBF(context.Background(), 3, io.NopCloser(strings.NewReader("rbf")))
		if devErr != nil || status.State != protocol.StateActive {
			t.Fatalf("coordinator remained wedged: status=%+v err=%v", status, devErr)
		}
	})
}

func TestPrepareKitShutdownRunsItsOwnCommandOnlyWhenIdle(t *testing.T) {
	active := &fakeRuntime{health: protocol.Health{Ready: true}, reconciled: protocol.Status{State: protocol.StateActive}}
	ran := ""
	hook := func(name string) func(context.Context) error {
		return func(context.Context) error { ran += name; return nil }
	}
	c := agent.New(active, time.Second, time.Second,
		agent.WithKitReboot(hook("check reboot "), hook("reboot ")),
		agent.WithKitShutdown(hook("check poweroff "), hook("poweroff ")))
	c.Initialize(context.Background())
	if _, apiErr := c.PrepareKitShutdown(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeBusy || ran != "" {
		t.Fatalf("with a game running: err = %v, ran %q", apiErr, ran)
	}
	if _, err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	finish, apiErr := c.PrepareKitShutdown(context.Background())
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if err := finish(context.Background()); err != nil || ran != "check poweroff poweroff " {
		t.Fatalf("finish = %v, ran %q", err, ran)
	}
	// Nothing may start while the kit shuts down.
	if _, apiErr := c.PrepareKitReboot(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("reboot during a shutdown: %v", apiErr)
	}
}
