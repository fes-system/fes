package tenfoot

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// slowLocalCores takes a moment to give up, as a write under way does.
type slowLocalCores struct {
	fakeLocalCores
	asked chan struct{}
	ended atomic.Bool
}

func (s *slowLocalCores) List(ctx context.Context) ([]localcores.Core, error) {
	close(s.asked)
	<-ctx.Done()
	time.Sleep(50 * time.Millisecond)
	s.ended.Store(true)
	return nil, ctx.Err()
}

// The record of installed cores writes beside the preferences, so it must not
// outlive the app.
func TestStoppingTheCoreInfoBackfillWaitsForIt(t *testing.T) {
	app := NewApp(nil, 1280, 720)
	t.Cleanup(app.Stop)
	cores := &slowLocalCores{asked: make(chan struct{})}
	app.localCores = cores
	stop := app.startCoreInfoBackfill(&catalogmanager.RoomsAdapter{}, true)
	<-cores.asked
	stop()
	if !cores.ended.Load() {
		t.Fatal("the backfill still runs after stop")
	}
}
