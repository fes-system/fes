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
	app := newTestApp(nil, 1280, 720)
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

// testEDID lists 720p at 60 Hz, and at 50 Hz when asked.
func testEDID(with50 bool) []byte {
	raw := make([]byte, 256)
	copy(raw, []byte{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0})
	raw[126] = 1
	copy(raw[128:], []byte{2, 3, 7, 0, 2<<5 | 2, 4, 16})
	if with50 {
		raw[134] = 19
	}
	for block := 0; block < 256; block += 128 {
		var sum byte
		for _, b := range raw[block : block+127] {
			sum += b
		}
		raw[block+127] = -sum
	}
	return raw
}

type testDisplay struct {
	mu    sync.Mutex
	raw   []byte
	err   error
	reads int
}

func (d *testDisplay) read(context.Context) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads++
	return d.raw, d.err
}

// show connects a display and waits until Settings has asked about it.
func (d *testDisplay) show(t *testing.T, app *App, now time.Time, raw []byte, err error) {
	t.Helper()
	d.mu.Lock()
	d.raw, d.err = raw, err
	want := d.reads + 1
	d.mu.Unlock()
	app.Tick(now)
	deadline := time.Now().Add(2 * time.Second)
	for {
		d.mu.Lock()
		reads := d.reads
		d.mu.Unlock()
		app.mu.Lock()
		busy := app.displayEDIDBusy
		app.mu.Unlock()
		if reads == want && !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("EDID reads = %d (busy %v), want %d", reads, busy, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDisplayRefreshOffersOnlyWhatTheTVLists(t *testing.T) {
	app, path := refreshTestApp(t)
	out, tv := &refreshOutput{}, &testDisplay{}
	app.SetDisplayModesEnabled(true)
	app.SetDisplayRefreshSetter(out.set)
	app.SetDisplayEDIDReader(tv.read)
	out.want(t, app, 60)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	next := func() time.Time { now = now.Add(displayEDIDInterval); return now }
	value := func() string { return settingsRowByID(t, app, "refresh-rate").Value }

	tv.show(t, app, now, testEDID(false), nil)
	app.HandleCommand(CmdSettings, now)
	// With no host the settings fetch fails, and its status must not land after the TV's.
	for deadline := time.Now().Add(2 * time.Second); app.Snapshot().Settings.Loading; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the settings fetch never ended")
		}
	}
	focusSettingsRow(t, app, "refresh-rate", now)
	app.HandleCommand(CmdRight, now)
	out.want(t, app, 60)
	if !strings.Contains(value(), "no 50 Hz on this TV") || !strings.Contains(app.Snapshot().Status, "does not list") {
		t.Fatalf("row %q status %q", value(), app.Snapshot().Status)
	}

	// No EDID, a damaged one and a TV that lists 50 Hz all offer it.
	damaged := testEDID(false)
	damaged[134]++
	for name, raw := range map[string][]byte{"none": nil, "damaged": damaged, "lists 50 Hz": testEDID(true)} {
		tv.show(t, app, next(), testEDID(false), nil)
		tv.show(t, app, next(), raw, nil)
		if value() != "60 Hz" {
			t.Fatalf("%s: row = %q", name, value())
		}
	}
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	out.want(t, app, 60, 50)

	// Not readable now says nothing about the TV.
	tv.show(t, app, next(), nil, errors.New("not now"))
	out.want(t, app, 60, 50)

	// Another TV: the output follows it, and the saved choice waits.
	tv.show(t, app, next(), testEDID(false), nil)
	out.want(t, app, 60, 50, 60)
	if prefs, _ := loadTenfootPrefs(path); prefs.DisplayRefresh != "50hz" {
		t.Fatalf("saved rate = %q", prefs.DisplayRefresh)
	}
	tv.show(t, app, next(), testEDID(true), nil)
	out.want(t, app, 60, 50, 60, 50)
}

// The TV's answer can arrive while a new rate waits to be kept.
func TestDisplayRefreshRevertsWhenTheTVLacksTheRate(t *testing.T) {
	app, path := refreshTestApp(t)
	out, tv := &refreshOutput{}, &testDisplay{}
	app.SetDisplayModesEnabled(true)
	app.SetDisplayRefreshSetter(out.set)
	out.want(t, app, 60)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	app.Tick(now)
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "refresh-rate", now)
	app.HandleCommand(CmdRight, now)
	out.want(t, app, 60, 50)
	app.SetDisplayEDIDReader(tv.read)
	tv.show(t, app, now.Add(time.Second), testEDID(false), nil)
	out.want(t, app, 60, 50, 60)
	app.HandleCommand(CmdSelect, now.Add(time.Second)) // too late to keep it
	out.want(t, app, 60, 50, 60)
	if prefs, _ := loadTenfootPrefs(path); prefs.DisplayRefresh == "50hz" {
		t.Fatal("a rate the TV lacks was saved")
	}
}

// A game's own 50 Hz follows the TV too, and no game is interrupted to ask.
func TestDisplayRefreshOverrideFollowsTheTV(t *testing.T) {
	app, _ := refreshTestApp(t)
	out, tv := &refreshOutput{}, &testDisplay{}
	app.SetSystemOverride("c64", SettingsOverride{DisplayRefresh: "50hz"})
	app.SetDisplayModesEnabled(true)
	app.SetDisplayRefreshSetter(out.set)
	app.SetDisplayEDIDReader(tv.read)
	out.want(t, app, 60)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	tv.show(t, app, now, testEDID(false), nil)
	setRefreshTestSession(app, "active", "fes.c64", "elite")
	out.want(t, app, 60, 60)
	app.Tick(now.Add(time.Minute))
	time.Sleep(10 * time.Millisecond)
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.reads != 1 {
		t.Fatalf("EDID read %d times, once during a game", tv.reads)
	}
}
