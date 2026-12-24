package kitstarting

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waitOver(t *testing.T, starting func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); starting(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the start never ended")
		}
	}
}

func TestStartEndsWithSteadyReadiness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready.json")
	starting := watch(t.Context(), path, time.Millisecond, 300*time.Millisecond, time.Hour)
	// A launcher that is ready only now and then has not started.
	for range 5 {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !starting() {
		t.Fatal("broken readiness ended the start")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitOver(t, starting)
	// A game pauses the launcher later on. That is not a new start.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if starting() {
		t.Fatal("the start began again")
	}
}

func TestStartIsGivenUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "never.json")
	waitOver(t, watch(t.Context(), path, time.Millisecond, time.Hour, 50*time.Millisecond))
}

func TestUnmanagedSoftwareIsNotStarting(t *testing.T) {
	t.Setenv("FES_SOFTWARE_READY_FILE", "")
	if Watch(t.Context())() {
		t.Fatal("software without a supervisor counts as starting")
	}
}
