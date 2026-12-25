package tenfoot

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// failSetupStep arms the open setup step (failingHomeScript) and ticks once,
// so it fails on its budget at the fake now. The input also ends the
// startup grace, so only the root-room recovery can bring it back.
func (f *homeRecoverFixture) failSetupStep(id string) *rooms.Instance {
	f.t.Helper()
	f.app.HandleCommand(CmdSortCycle, f.now)
	f.tick(0)
	inst := f.room()
	if inst == nil || inst.ID() != id || !errors.Is(inst.Err(), rooms.ErrBudget) {
		f.t.Fatalf("setup step did not fail on its budget: %v", inst)
	}
	return inst
}

func (f *homeRecoverFixture) wantFreshSetup(old *rooms.Instance, id, what string) *rooms.Instance {
	f.t.Helper()
	got := f.room()
	if got == nil || got == old || got.ID() != id || got.Err() != nil {
		f.t.Fatalf("%s: want a fresh healthy %s, got %v (old %v)", what, id, got, old)
	}
	if snap := f.app.Snapshot(); snap.Room.Err != "" || !snap.Room.Setup || snap.Room.HomeRetry != 0 {
		f.t.Fatalf("%s: snapshot err=%q setup=%v retry=%d", what, snap.Room.Err, snap.Room.Setup, snap.Room.HomeRetry)
	}
	return got
}

func TestFailedSetupStepReopensAfterBackoff(t *testing.T) {
	const id = "example.setup-controllers"
	f := startupSetup(t, testRoomPack(t, id, failingHomeScript))
	f.tick(0)
	failed := f.failSetupStep(id)
	snap := f.app.Snapshot()
	if snap.Room.Starting || !snap.Room.Setup || snap.Room.HomeRetry != 1 || !strings.Contains(snap.Room.Err, "budget") {
		t.Fatalf("panel: %+v", snap.Room)
	}
	if hint := roomErrorHint(snap.Room, InputGamepad); !strings.HasPrefix(hint, "This step reopens by itself shortly (try 1 of 3).") {
		t.Fatalf("hint = %q", hint)
	}
	f.tick(homeReopenBackoff[0] - time.Millisecond)
	f.wantSame(failed, "before backoff")
	f.tick(time.Millisecond)
	f.wantFreshSetup(failed, id, "after backoff")
	if f.app.setup.step != 0 || f.app.setup.done {
		t.Fatalf("reopen moved setup: step=%d done=%v", f.app.setup.step, f.app.setup.done)
	}
}

// A core being stopped still holds the screen: the reopen waits for it.
func TestFailedSetupStepWaitsForSessionBeforeReopen(t *testing.T) {
	const id = "example.setup-controllers"
	f := startupSetup(t, testRoomPack(t, id, failingHomeScript))
	f.tick(0)
	failed := f.failSetupStep(id)
	f.app.mu.Lock()
	f.app.launch.Phase = "launching"
	f.app.mu.Unlock()
	f.tick(time.Minute)
	f.wantSame(failed, "session busy")
	f.app.mu.Lock()
	f.app.launch.Phase = ""
	f.app.mu.Unlock()
	f.tick(0)
	f.wantFreshSetup(failed, id, "session gone")
}

// Once the automatic reopens are used up, opening Home (as a stopped core
// does) still brings the failed step back instead of leaving its error up.
func TestOpeningHomeReplacesFailedSetupStep(t *testing.T) {
	const id = "example.setup-controllers"
	f := startupSetup(t, testRoomPack(t, id, failingHomeScript))
	f.tick(0)
	f.app.mu.Lock()
	f.app.homeRecovery.reopens = homeAutoReopenMax
	f.app.mu.Unlock()
	failed := f.failSetupStep(id)
	f.tick(time.Hour)
	f.wantSame(failed, "after the cap")
	f.app.mu.Lock()
	ok := f.app.openHomeRoomAsRootLocked()
	f.app.mu.Unlock()
	if !ok {
		t.Fatal("Home did not open")
	}
	f.wantFreshSetup(failed, id, "opening Home")
}
