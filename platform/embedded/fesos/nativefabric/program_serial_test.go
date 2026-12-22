// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func TestProgramCatalogBoundedNamesCannotChoosePackagePaths(t *testing.T) {
	choices := []packagestore.Request{{Path: "selected", PackageID: strings.Repeat("a", 64)}}
	raw := []byte("{\"entries\":[{\"id\":\"zx81\",\"program\":0,\"title\":\"ZX81\"}],\"format\":1,\"scope\":\"nano-tenfoot-catalog-v1\"}\n")
	read := func(data []byte) ([]ProgramEntry, error) {
		return ReadProgramCatalog(context.Background(), fstest.MapFS{"UI.JSON": &fstest.MapFile{Data: data}}, "UI.JSON", choices)
	}
	entries, err := read(raw)
	if err != nil || len(entries) != 1 || entries[0].Request.Path != "selected" {
		t.Fatal(entries, err)
	}
	for _, bad := range [][]byte{bytes.Replace(raw, []byte(`"program":0`), []byte(`"program":1`), 1), bytes.Replace(raw, []byte(`"program":0`), []byte(`"program":-1`), 1), bytes.Replace(raw, []byte(`"title":"ZX81"`), []byte(`"title":"ZX81","path":"evil"`), 1), bytes.Replace(raw, []byte(`"format":1`), []byte(`"format":1,"format":1`), 1), bytes.Repeat([]byte("x"), 8193)} {
		if _, err := read(bad); err == nil {
			t.Fatal("invalid catalog accepted")
		}
	}
}
func TestSerialQuitWaitsForOwnedTransitionAndBoundsInput(t *testing.T) {
	f := serviceTest(t)
	queue := []byte("q")
	reads := 0
	p, err := NewProgramSerialPlatform(f.s, func() (byte, bool) {
		reads++
		if len(queue) == 0 {
			return 0, false
		}
		v := queue[0]
		queue = queue[1:]
		return v, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	v := f.s.Status()
	v.State = ProgramLoading
	f.s.state.publish(v)
	frame, err := p.Next(context.Background())
	if err != nil || len(frame.Commands) != 0 {
		t.Fatal("quit bypassed pending launch", frame, err)
	}
	v.State = ProgramRunning
	f.s.state.publish(v)
	frame, err = p.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdStop {
		t.Fatal(frame, err)
	}
	frame, err = p.Next(context.Background())
	if err != nil || len(frame.Commands) != 0 {
		t.Fatal("Stop was replayed", frame, err)
	}
	v.State = ProgramReady
	f.s.state.publish(v)
	frame, err = p.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatal(frame, err)
	}
	p, err = NewProgramSerialPlatform(f.s, func() (byte, bool) { reads++; return 'z', true }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	reads = 0
	if _, err = p.Next(context.Background()); err != nil || reads != 64 {
		t.Fatal("unbounded UART read", reads, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reads = 0
	if _, err = p.Next(ctx); !errors.Is(err, context.Canceled) || reads != 0 {
		t.Fatal("cancelled poll read UART")
	}
}
func TestSerialEmitterFailureAndVolatilePreferenceOwnership(t *testing.T) {
	f := serviceTest(t)
	fault := errors.New("serial write lost")
	p, _ := NewProgramSerialPlatform(f.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return fault })
	if err := p.Present(context.Background(), tenfoot.Snapshot{}); !errors.Is(err, fault) {
		t.Fatal(err)
	}
	prefs := &ProgramPreferences{}
	raw := []byte(`{"home":"library"}`)
	if err := prefs.WritePreferences(raw); err != nil {
		t.Fatal(err)
	}
	raw[0] = '!'
	got, _ := prefs.ReadPreferences()
	got[0] = '!'
	again, _ := prefs.ReadPreferences()
	if string(again) != `{"home":"library"}` {
		t.Fatal("preferences retain caller memory")
	}
}

func TestInstallerNavigationIsExplicitAndChangesIndependentlyOfAppStatus(t *testing.T) {
	f := serviceTest(t)
	var records [][]byte
	p, err := NewProgramSerialPlatform(f.s, func() (byte, bool) { return 0, false }, func(_ context.Context, raw []byte) error {
		records = append(records, bytes.Clone(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := tenfoot.Snapshot{Settings: tenfoot.SettingsSnapshot{Open: true, Index: 0, Rows: []tenfoot.SettingsRow{{ID: "layout"}, {ID: "systems"}}}}
	if err = p.Present(context.Background(), snapshot); err != nil || len(records) != 1 || !bytes.HasPrefix(records[0], []byte("FES_NATIVE_TENFOOT_STATE ")) {
		t.Fatal("ordinary serial mode changed", err, records)
	}
	p.EnableInstallerViews()
	for _, index := range []int{0, 1, 1} {
		snapshot.Settings.Index = index
		if err = p.Present(context.Background(), snapshot); err != nil {
			t.Fatal(err)
		}
	}
	if len(records) != 3 {
		t.Fatal("navigation changes were lost or unchanged view was repeated", len(records))
	}
	for i, raw := range records[1:] {
		prefix := []byte("FES_NATIVE_INSTALLER_VIEW ")
		if !bytes.HasPrefix(raw, prefix) {
			t.Fatal("navigation masqueraded as an App transition")
		}
		var view struct {
			Owner      uint64                `json:"owner"`
			Generation uint64                `json:"generation"`
			Settings   programInstallerPanel `json:"settings"`
			Systems    programInstallerPanel `json:"systems"`
		}
		if err = json.Unmarshal(raw[len(prefix):], &view); err != nil || view.Settings.Index != i || view.Owner != f.s.Status().Owner || view.Generation != f.s.Status().Generation || view.Systems.Open || len(view.Systems.Rows) != 0 {
			t.Fatal("navigation lost cached ownership or panel state", view, err)
		}
	}
}

// serialStep is one UART key a test types once ready reports the App is
// showing what the key is for.
type serialStep struct {
	ready func(tenfoot.Snapshot) bool
	key   string
}

func TestFullTenfootSerialNativeLaunchReturnAndFailures(t *testing.T) {
	for _, fault := range []string{"", "launch", "return"} {
		t.Run(fault, func(t *testing.T) {
			// Rooms keep their state (Home's last tab) beside the
			// preferences; keep it out of the user's own config.
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			f, b, _ := backendFixture(t)
			if fault == "launch" {
				f.fault = "identity"
			}
			// Each step types its key over UART once the App shows what the
			// key is for, and the room has had half a second to settle.
			var app *tenfoot.App
			var queue []serialStep
			var pending []byte
			var settle time.Time
			any := func(tenfoot.Snapshot) bool { return true }
			inRoom := func(id string) func(tenfoot.Snapshot) bool {
				return func(s tenfoot.Snapshot) bool { return s.Room.ID == id && s.Session.State == "idle" }
			}
			publishes := func(id string) func(tenfoot.Snapshot) bool {
				return func(s tenfoot.Snapshot) bool { return s.Room.ID == "example.home" && s.Room.Destination.GameID == id }
			}
			stage := 0
			states := 0
			fetches := map[uint64]bool{}
			var actions []string
			emit := func(_ context.Context, raw []byte) error {
				const actionPrefix = "FES_NATIVE_INPUT_ACTION source=uart action="
				if bytes.HasPrefix(raw, []byte(actionPrefix)) {
					action, _, _ := strings.Cut(strings.TrimPrefix(string(raw), actionPrefix), " ")
					v := f.s.Status()
					if (action != "select" && action != "stop" && action != "quit") || string(raw) != fmt.Sprintf(actionPrefix+"%s state=%s owner=%x native_generation=%d\n", action, v.State, v.Owner, v.Generation) {
						return errors.New("unbound serial action observation")
					}
					actions = append(actions, action)
					return nil
				}
				if bytes.HasPrefix(raw, []byte("FES_NATIVE_CORE_FETCH ")) {
					var observation ProgramFetchObservation
					if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("FES_NATIVE_CORE_FETCH ")), &observation); err != nil {
						return err
					}
					expected, ok := f.s.FetchObservation()
					if !ok || observation != expected || fetches[observation.Generation] {
						return errors.New("unbound or duplicate fetch observation")
					}
					fetches[observation.Generation] = true
					return nil
				}
				var view struct {
					Display     string               `json:"display"`
					Loading     bool                 `json:"loading"`
					Titles      []string             `json:"titles"`
					Focus       int                  `json:"focus"`
					Session     string               `json:"session"`
					LaunchError string               `json:"launch_error"`
					Retry       bool                 `json:"retry_stop"`
					Native      ProgramServiceStatus `json:"native"`
				}
				if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("FES_NATIVE_TENFOOT_STATE ")), &view); err != nil {
					return err
				}
				states++
				if view.Display != "serial-state-only" {
					return errors.New("serial output pretended to be display")
				}
				if view.Native.State == ProgramRebootRequired && (view.LaunchError != "" || view.Retry) {
					queue = []serialStep{{any, "q"}}
					stage = 9
					return nil
				}
				switch stage {
				case 0:
					if !view.Loading && len(view.Titles) == 2 && view.Native.State == ProgramReady {
						// SYSTEMS tab, the first machine's core screen, Start.
						queue = []serialStep{{inRoom("example.home"), "]"}, {publishes("native-0"), "\r"}, {inRoom("example.core"), "\r"}}
						stage = 1
					}
				case 1:
					if view.Session == "active" && view.Native.State == ProgramRunning {
						if fault == "return" {
							f.cpu.loseClose = true
						}
						queue = []serialStep{{any, "s"}}
						stage = 2
					}
				case 2:
					if view.Session == "idle" && view.Native.State == ProgramReady {
						// Back to Home's SYSTEMS wall, then the second machine.
						queue = []serialStep{{inRoom("example.core"), "\x1b"}, {publishes("native-0"), "\x1b[C"}}
						stage = 3
					}
				case 3:
					if view.Focus == 1 {
						queue = []serialStep{{publishes("native-1"), "\r"}, {inRoom("example.core"), "\r"}}
						stage = 4
					}
				case 4:
					if view.Session == "active" && view.Native.State == ProgramRunning {
						queue = []serialStep{{any, "q"}}
						stage = 5
					}
				}
				return nil
			}
			platform, err := NewProgramSerialPlatform(f.s, func() (byte, bool) {
				if len(queue) == 0 {
					return 0, false
				}
				if pending == nil {
					if !queue[0].ready(app.Snapshot()) {
						settle = time.Time{}
						return 0, false
					}
					if settle.IsZero() {
						settle = time.Now().Add(500 * time.Millisecond)
					}
					if time.Now().Before(settle) {
						return 0, false
					}
					pending = []byte(queue[0].key)
				}
				v := pending[0]
				if pending = pending[1:]; len(pending) == 0 {
					queue, pending, settle = queue[1:], nil, time.Time{}
				}
				return v, true
			}, emit)
			if err != nil {
				t.Fatal(err)
			}
			device, err := gfx.NewSoftware(640, 480)
			if err != nil {
				t.Fatal(err)
			}
			defer device.Close()
			platform.SetCatalog(b.CatalogGames)
			app = tenfoot.NewApp(tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b, Timeout: 10 * time.Second}), 640, 480, 100)
			if err := app.SetPreferenceStore(&ProgramPreferences{}); err != nil {
				t.Fatal(err)
			}
			app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
			app.SetHomeRooms(true)
			app.EnableNativeLocalCores()
			app.SetAllCores(true)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := tenfoot.RunPlatform(ctx, app, device, platform); err != nil {
				t.Fatalf("%v stage=%d state=%+v", err, stage, f.s.Status())
			}
			if fault == "" {
				if stage != 5 || len(fetches) != 2 || f.s.Status().State != ProgramReady || f.s.Status().Generation != 4 || !f.lease.r.Active || f.cpu.configurations != 2 {
					t.Fatal(stage, f.s.Status())
				}
			} else if stage != 9 || f.s.Status().State != ProgramRebootRequired || f.lease.r.Active {
				t.Fatal("failure escaped containment")
			}
			if states < 2 {
				t.Fatal("App state was not emitted")
			}
			// Each Play is two Confirms: the machine's tile, then Start on
			// its core screen.
			expectedActions := "select,select,stop,select,select,stop,quit"
			if fault == "launch" {
				expectedActions = "select,select,quit"
			} else if fault == "return" {
				expectedActions = "select,select,stop,quit"
			}
			if strings.Join(actions, ",") != expectedActions {
				t.Fatal("lifecycle action origins missing or repeated", actions)
			}
		})
	}
}

func TestSerialReadyWakesBeforeFrameDelay(t *testing.T) {
	f := serviceTest(t)
	ready := make(chan struct{}, 1)
	var queue []byte
	p, err := NewProgramSerialPlatform(f.s, func() (byte, bool) {
		if len(queue) == 0 {
			return 0, false
		}
		b := queue[0]
		queue = queue[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p.SetReady(ready)
	if _, err := p.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	queue = []byte("l")
	ready <- struct{}{}
	start := time.Now()
	frame, err := p.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 40*time.Millisecond {
		t.Fatalf("Next waited %v instead of waking on ready channel", elapsed)
	}
	if len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdLayoutCycle {
		t.Fatalf("commands = %v, want [%v]", frame.Commands, tenfoot.CmdLayoutCycle)
	}
}

func TestSerialBootSwitchCtrlB(t *testing.T) {
	// Ignored when boot-switch shortcut is not armed.
	f1 := serviceTest(t)
	q1 := []byte{0x02}
	p1, err := NewProgramSerialPlatform(f1.s, func() (byte, bool) {
		if len(q1) == 0 {
			return 0, false
		}
		b := q1[0]
		q1 = q1[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	frame, err := p1.Next(context.Background())
	if err != nil || len(frame.Commands) != 0 || p1.BootSwitchRequested() {
		t.Fatalf("unarmed Ctrl-B triggered switch: frame=%+v req=%v err=%v", frame, p1.BootSwitchRequested(), err)
	}

	// Ready state: Ctrl-B immediately sets BootSwitchRequested and quits cleanly.
	f2 := serviceTest(t)
	q2 := []byte{0x02}
	p2, err := NewProgramSerialPlatform(f2.s, func() (byte, bool) {
		if len(q2) == 0 {
			return 0, false
		}
		b := q2[0]
		q2 = q2[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p2.EnableBootSwitch()
	v := f2.s.Status()
	v.State = ProgramReady
	f2.s.state.publish(v)
	frame, err = p2.Next(context.Background())
	if err != nil || !p2.BootSwitchRequested() || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatalf("Ready Ctrl-B got frame=%+v req=%v err=%v", frame, p2.BootSwitchRequested(), err)
	}

	// Running state: Ctrl-B stops active core before quitting.
	f3 := serviceTest(t)
	q3 := []byte{0x02}
	p3, err := NewProgramSerialPlatform(f3.s, func() (byte, bool) {
		if len(q3) == 0 {
			return 0, false
		}
		b := q3[0]
		q3 = q3[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p3.EnableBootSwitch()
	v = f3.s.Status()
	v.State = ProgramRunning
	f3.s.state.publish(v)
	frame, err = p3.Next(context.Background())
	if err != nil || !p3.BootSwitchRequested() || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdStop {
		t.Fatalf("Running Ctrl-B got frame=%+v req=%v err=%v", frame, p3.BootSwitchRequested(), err)
	}
	v.State = ProgramReady
	f3.s.state.publish(v)
	frame, err = p3.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatalf("post-stop Ctrl-B quit got frame=%+v err=%v", frame, err)
	}
}

func TestSerialBootSwitchAsyncRequest(t *testing.T) {
	// Ready state: RequestBootSwitch wakes Next() from another goroutine and emits CmdQuit.
	f1 := serviceTest(t)
	p1, err := NewProgramSerialPlatform(f1.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if p1.RequestBootSwitch("linux", false) {
		t.Fatal("expected RequestBootSwitch to fail before EnableBootSwitch")
	}
	p1.EnableBootSwitch()
	v := f1.s.Status()
	v.State = ProgramReady
	f1.s.state.publish(v)
	if _, err := p1.Next(context.Background()); err != nil {
		t.Fatal(err)
	}

	nextCh := make(chan tenfoot.PlatformInput, 1)
	errCh := make(chan error, 1)
	go func() {
		frame, nextErr := p1.Next(context.Background())
		nextCh <- frame
		errCh <- nextErr
	}()
	time.Sleep(5 * time.Millisecond)
	if !p1.RequestBootSwitch("linux", true) {
		t.Fatal("expected RequestBootSwitch to succeed")
	}
	if p1.RequestBootSwitch("fesos", false) {
		t.Fatal("expected duplicate RequestBootSwitch to be rejected")
	}
	frame := <-nextCh
	if nextErr := <-errCh; nextErr != nil {
		t.Fatal(nextErr)
	}
	if len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatalf("expected CmdQuit from async RequestBootSwitch, got %+v", frame.Commands)
	}
	target, persist, ok := p1.BootSwitchTarget()
	if !ok || target != "linux" || !persist || !p1.BootSwitchRequested() {
		t.Fatalf("unexpected BootSwitchTarget: target=%q persist=%t ok=%t", target, persist, ok)
	}

	// Running state: RequestBootSwitch emits CmdStop then CmdQuit once Ready.
	f2 := serviceTest(t)
	p2, err := NewProgramSerialPlatform(f2.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p2.EnableBootSwitch()
	v = f2.s.Status()
	v.State = ProgramRunning
	f2.s.state.publish(v)
	if !p2.RequestBootSwitch("fesos", false) {
		t.Fatal("expected RequestBootSwitch while Running to succeed")
	}
	frame, err = p2.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdStop {
		t.Fatalf("expected CmdStop while Running, got frame=%+v err=%v", frame, err)
	}
	v.State = ProgramReady
	f2.s.state.publish(v)
	frame, err = p2.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatalf("expected CmdQuit after Ready, got frame=%+v err=%v", frame, err)
	}
}

func TestSerialBootSwitchRetriesStopAfterRetryStop(t *testing.T) {
	f := serviceTest(t)
	p, err := NewProgramSerialPlatform(f.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p.EnableBootSwitch()
	v := f.s.Status()
	v.State = ProgramRunning
	f.s.state.publish(v)

	if !p.RequestBootSwitch("linux", false) {
		t.Fatal("expected RequestBootSwitch while Running to succeed")
	}
	frame, err := p.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdStop {
		t.Fatalf("initial CmdStop frame=%+v err=%v", frame, err)
	}

	// Next call before backoff elapses must not flood CmdStop.
	frame, err = p.Next(context.Background())
	if err != nil || len(frame.Commands) != 0 {
		t.Fatalf("expected no duplicate CmdStop before retry backoff, got %+v err=%v", frame.Commands, err)
	}

	// Simulate transient 409 BUSY stop attempt setting RetryStop after 250ms.
	p.stopQueuedAt = time.Now().Add(-300 * time.Millisecond)
	if err := p.Present(context.Background(), tenfoot.Snapshot{Session: tenfoot.SessionSnapshot{RetryStop: true}}); err != nil {
		t.Fatal(err)
	}
	frame, err = p.Next(context.Background())
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdStop {
		t.Fatalf("expected CmdStop retry after RetryStop, got frame=%+v err=%v", frame, err)
	}
}

func TestProgramSerialPlatformMenuFrameInterval(t *testing.T) {
	f := serviceTest(t)
	p, err := NewProgramSerialPlatform(f.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	v := f.s.Status()
	v.State = ProgramReady
	f.s.state.publish(v)

	p.SetMenuFrameInterval(5 * time.Millisecond)
	if _, err := p.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := p.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 45*time.Millisecond {
		t.Fatalf("expected 5ms menu frame interval during ProgramReady (<45ms for 2 frames), took %v", elapsed)
	}

	// Non-ProgramReady states must retain the default 50ms cadence.
	v.State = ProgramRunning
	f.s.state.publish(v)
	start = time.Now()
	if _, err := p.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("expected default 50ms interval while ProgramRunning, took %v", elapsed)
	}

	// Non-positive interval restores the default 50ms cadence during ProgramReady.
	p.SetMenuFrameInterval(-time.Second)
	v.State = ProgramReady
	f.s.state.publish(v)
	start = time.Now()
	if _, err := p.Next(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("expected restored 50ms interval after SetMenuFrameInterval(-1s), took %v", elapsed)
	}
}

func TestSerialLocalShellTriggerCtrlBracket(t *testing.T) {
	// Ignored when no local shell callback is installed.
	f1 := serviceTest(t)
	q1 := []byte{LocalShellTriggerByte}
	p1, err := NewProgramSerialPlatform(f1.s, func() (byte, bool) {
		if len(q1) == 0 {
			return 0, false
		}
		b := q1[0]
		q1 = q1[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	frame, err := p1.Next(context.Background())
	if err != nil || len(frame.Commands) != 0 {
		t.Fatalf("unarmed Ctrl-] got frame=%+v err=%v", frame, err)
	}

	// Normal entry and exit returns cleanly without quitting Tenfoot.
	f2 := serviceTest(t)
	q2 := []byte{LocalShellTriggerByte}
	p2, err := NewProgramSerialPlatform(f2.s, func() (byte, bool) {
		if len(q2) == 0 {
			return 0, false
		}
		b := q2[0]
		q2 = q2[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	p2.SetLocalShell(func(ctx context.Context) {
		called++
		if ctx.Err() != nil {
			t.Errorf("shell ctx canceled before return: %v", ctx.Err())
		}
	})
	frame, err = p2.Next(context.Background())
	if err != nil || called != 1 || len(frame.Commands) != 0 {
		t.Fatalf("local shell return got called=%d frame=%+v err=%v", called, frame, err)
	}

	// Ctrl-B still takes precedence over local shell when EnableBootSwitch is set.
	f3 := serviceTest(t)
	q3 := []byte{0x02, LocalShellTriggerByte}
	p3, err := NewProgramSerialPlatform(f3.s, func() (byte, bool) {
		if len(q3) == 0 {
			return 0, false
		}
		b := q3[0]
		q3 = q3[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	p3.EnableBootSwitch()
	v := f3.s.Status()
	v.State = ProgramReady
	f3.s.state.publish(v)
	shellCalled := false
	p3.SetLocalShell(func(context.Context) { shellCalled = true })
	frame, err = p3.Next(context.Background())
	if err != nil || shellCalled || !p3.BootSwitchRequested() || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatalf("Ctrl-B precedence broken: shellCalled=%v switch=%v frame=%+v err=%v", shellCalled, p3.BootSwitchRequested(), frame, err)
	}

	// RequestReboot inside local shell cancels shellCtx and triggers CmdQuit.
	f4 := serviceTest(t)
	q4 := []byte{LocalShellTriggerByte}
	p4, err := NewProgramSerialPlatform(f4.s, func() (byte, bool) {
		if len(q4) == 0 {
			return 0, false
		}
		b := q4[0]
		q4 = q4[1:]
		return b, true
	}, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	v = f4.s.Status()
	v.State = ProgramReady
	f4.s.state.publish(v)
	canceled := false
	p4.SetLocalShell(func(ctx context.Context) {
		if !p4.RequestReboot() {
			t.Errorf("RequestReboot returned false inside local shell")
			return
		}
		select {
		case <-ctx.Done():
			canceled = true
		case <-time.After(time.Second):
			t.Errorf("shellCtx was not canceled by RequestReboot")
		}
	})
	frame, err = p4.Next(context.Background())
	if err != nil || !canceled || !p4.RebootRequested() || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatalf("local shell reboot got canceled=%v reboot=%v frame=%+v err=%v", canceled, p4.RebootRequested(), frame, err)
	}
}
