package tenfoot

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

type refreshOutput struct {
	mu   sync.Mutex
	got  []int
	errs []error
}

func (o *refreshOutput) set(_ context.Context, hz int) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.got = append(o.got, hz)
	if len(o.errs) == 0 {
		return nil
	}
	err := o.errs[0]
	o.errs = o.errs[1:]
	return err
}

func (o *refreshOutput) want(t *testing.T, app *App, want ...int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		app.mu.Lock()
		busy := app.displayRefreshBusy
		app.mu.Unlock()
		o.mu.Lock()
		got := slices.Clone(o.got)
		o.mu.Unlock()
		if !busy && slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("output rates = %v (busy %v), want %v", got, busy, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func refreshTestApp(t *testing.T) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := newTestApp(nil, 1280, 720, 4)
	app.SetPrefsPath(path)
	app.SetKitDisplay("kit")
	return app, path
}

func setRefreshTestSession(app *App, state, coreID, gameID string) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.session.State, app.session.GameID, app.session.CorePackage = state, gameID, nil
	if coreID != "" {
		app.session.CorePackage = &hostclient.SessionCorePackage{CoreID: coreID}
	}
	app.syncDisplayRefreshLocked()
}

func TestDisplayRefreshFollowsTheRunningGame(t *testing.T) {
	app, _ := refreshTestApp(t)
	out := &refreshOutput{}
	app.SetDisplayRefreshSetter(out.set)
	app.SetSystemOverride("c64", SettingsOverride{DisplayRefresh: "50hz"})
	out.want(t, app) // the flag is off: the output is left alone

	app.SetDisplayModesEnabled(true)
	out.want(t, app, 60)
	setRefreshTestSession(app, "active", "fes.c64", "elite")
	out.want(t, app, 60, 50)
	app.Tick(time.Now()) // nothing changed, nothing sent
	out.want(t, app, 60, 50)
	setRefreshTestSession(app, "idle", "", "")
	out.want(t, app, 60, 50, 60)
}

func TestDisplayRefreshReportsUnsupportedAndRetriesFailure(t *testing.T) {
	app, _ := refreshTestApp(t)
	out := &refreshOutput{errs: []error{errors.New("runtime restarting"), ErrDisplayRefreshUnsupported}}
	now := time.Now()
	app.Tick(now)
	app.SetDisplayRefresh("50hz")
	app.SetDisplayModesEnabled(true)
	app.SetDisplayRefreshSetter(out.set)
	out.want(t, app, 50)
	app.Tick(now.Add(time.Second)) // too soon
	out.want(t, app, 50)
	app.Tick(now.Add(displayRefreshRetryDelay + time.Second))
	out.want(t, app, 50, 50)
	app.mu.Lock()
	status := app.status
	app.mu.Unlock()
	if !strings.Contains(status, "60 Hz only") {
		t.Fatalf("status = %q", status)
	}
	app.Tick(now.Add(time.Minute)) // a core's answer is final for the session
	out.want(t, app, 50, 50)
}

func TestDisplayRefreshRevertsUnlessKept(t *testing.T) {
	app, path := refreshTestApp(t)
	out := &refreshOutput{}
	app.SetDisplayModesEnabled(true)
	app.SetDisplayRefreshSetter(out.set)
	out.want(t, app, 60)
	saved := func() string {
		prefs, _ := loadTenfootPrefs(path)
		return prefs.DisplayRefresh
	}
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	app.Tick(t0)
	app.HandleCommand(CmdSettings, t0)
	focusSettingsRow(t, app, "refresh-rate", t0)

	// Nobody can see the menu: it comes back by itself, and nothing was saved.
	app.HandleCommand(CmdRight, t0)
	out.want(t, app, 60, 50)
	if val := settingsRowByID(t, app, "refresh-rate").Value; !strings.Contains(val, "A keep / B revert (15s)") {
		t.Fatalf("row = %q", val)
	}
	app.Tick(t0.Add(14 * time.Second))
	if saved() == "50hz" {
		t.Fatal("unkept rate was saved")
	}
	out.want(t, app, 60, 50)
	app.Tick(t0.Add(15 * time.Second))
	out.want(t, app, 60, 50, 60)

	// B reverts at once and stays in Settings.
	t1 := t0.Add(time.Minute)
	app.Tick(t1)
	app.HandleCommand(CmdRight, t1)
	out.want(t, app, 60, 50, 60, 50)
	app.HandleCommand(CmdBack, t1)
	out.want(t, app, 60, 50, 60, 50, 60)
	if !app.Snapshot().Settings.Open || saved() == "50hz" {
		t.Fatalf("back: open=%v saved=%q", app.Snapshot().Settings.Open, saved())
	}

	// A keeps it, past the deadline and in the file.
	t2 := t1.Add(time.Minute)
	app.Tick(t2)
	app.HandleCommand(CmdRight, t2)
	app.HandleCommand(CmdSelect, t2)
	app.Tick(t2.Add(time.Minute))
	out.want(t, app, 60, 50, 60, 50, 60, 50)
	if saved() != "50hz" {
		t.Fatalf("kept rate saved as %q", saved())
	}
	// Leaving a kept 50 Hz needs no guard.
	app.HandleCommand(CmdRight, t2.Add(time.Minute))
	out.want(t, app, 60, 50, 60, 50, 60, 50, 60)
	if saved() != "60hz" {
		t.Fatalf("60 Hz saved as %q", saved())
	}
}

// Rates an older build could save, and never applied, mean 60 Hz.
func TestDisplayRefreshNormalizesRetiredValues(t *testing.T) {
	for _, old := range []string{"", "auto", "70hz", "nonsense"} {
		if got := normalizeDisplayRefresh(old); got != displayRefresh60 {
			t.Fatalf("%q -> %q", old, got)
		}
	}
}

// A request can change the output and still fail (a late reply), so the safety
// revert must send 60 Hz at once even though 60 Hz was the last success.
func TestDisplayRefreshRevertsAfterUncertainFailure(t *testing.T) {
	app, _ := refreshTestApp(t)
	out := &refreshOutput{errs: []error{nil, context.DeadlineExceeded}}
	app.SetDisplayModesEnabled(true)
	app.SetDisplayRefreshSetter(out.set)
	out.want(t, app, 60)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	app.Tick(now)
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "refresh-rate", now)
	app.HandleCommand(CmdRight, now)
	out.want(t, app, 60, 50)
	app.HandleCommand(CmdBack, now.Add(time.Second))
	out.want(t, app, 60, 50, 60)
}
