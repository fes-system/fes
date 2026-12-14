package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckRebootCommandAndGuardedRebootFor(t *testing.T) {
	calls, canceled := recoveryBackstop(t)

	missing := filepath.Join(t.TempDir(), "missing-reboot")
	if err := checkRebootCommand(context.Background(), missing); err == nil {
		t.Fatal("missing reboot command accepted")
	}
	if *calls != 0 {
		t.Fatalf("arm calls = %d, want 0", *calls)
	}

	nonExec := filepath.Join(t.TempDir(), "nonexec-reboot")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkRebootCommand(context.Background(), nonExec); err == nil {
		t.Fatal("non-executable reboot command accepted")
	}

	failCmd := recoveryCommand(t, "exit 7")
	if err := checkRebootCommand(context.Background(), failCmd); err != nil {
		t.Fatalf("valid reboot command rejected: %v", err)
	}
	if err := guardedRebootFor(context.Background(), failCmd, "kit"); err == nil {
		t.Fatal("expected failing reboot command error")
	}
	if *calls != 1 {
		t.Fatalf("arm calls = %d, want 1", *calls)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("failing kit reboot did not cancel backstop")
	}
}
