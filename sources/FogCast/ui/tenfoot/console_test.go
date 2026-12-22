package tenfoot

import (
	"bufio"
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestTermScreenVT100Basics(t *testing.T) {
	s := newTermScreen(10, 4, 20)
	_, _ = s.Write([]byte("hello\r\nworld\x1b[2D!\x1b[K"))
	lines, crow, ccol, scroll := s.snapshot(0)
	if len(lines) != 2 || lines[0] != "hello" || lines[1] != "wor!" {
		t.Fatalf("unexpected lines=%q crow=%d ccol=%d scroll=%d", lines, crow, ccol, scroll)
	}
	if crow != 1 || ccol != 4 {
		t.Fatalf("unexpected cursor row=%d col=%d", crow, ccol)
	}
	// Clear screen via CSI 2J + H.
	_, _ = s.Write([]byte("\x1b[2J\x1b[Hok"))
	lines, crow, ccol, _ = s.snapshot(0)
	if len(lines) != 1 || lines[0] != "ok" || crow != 0 || ccol != 2 {
		t.Fatalf("after clear got lines=%q crow=%d ccol=%d", lines, crow, ccol)
	}
	// Scrollback clamping.
	for i := 0; i < 10; i++ {
		_, _ = s.Write([]byte("\r\nline"))
	}
	lines, _, _, scroll = s.snapshot(999)
	if scroll != s.maxScroll() || len(lines) != 4 || lines[0] != "ok" {
		t.Fatalf("scroll clamp got scroll=%d max=%d lines=%q", scroll, s.maxScroll(), lines)
	}
}

func TestAppConsoleLifecycleAndDrawing(t *testing.T) {
	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720, 100)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		_, _ = io.WriteString(rw, "READY\r\n")
		r := bufio.NewReader(rw)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return 0
			}
			line = strings.TrimSpace(line)
			if line == "exit" {
				return 0
			}
			_, _ = io.WriteString(rw, "ECHO:"+line+"\r\n")
		}
	})

	now := time.Now()
	app.OpenConsole(now)
	if !app.ConsoleOpen() {
		t.Fatal("expected console open")
	}
	// Non-back commands must not quit or leave console.
	app.HandleCommand(CmdQuit, now)
	if !app.ConsoleOpen() {
		t.Fatal("CmdQuit closed console")
	}
	waitFor(t, app, "console banner", func(s Snapshot) bool {
		return s.Console.Open && len(s.Console.Lines) > 0 && s.Console.Lines[0] == "READY"
	})
	app.FeedConsoleBytes([]byte("ping\n"), now)
	snap := waitFor(t, app, "console echo", func(s Snapshot) bool {
		for _, ln := range s.Console.Lines {
			if ln == "ECHO:ping" {
				return true
			}
		}
		return false
	})

	dev, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	p, err := NewPresenter(dev)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Draw(snap); err != nil {
		t.Fatalf("Draw console failed: %v", err)
	}

	// Typing exit auto-closes the overlay.
	app.FeedConsoleBytes([]byte("exit\n"), now)
	waitFor(t, app, "console auto-close", func(s Snapshot) bool {
		return !s.Console.Open
	})

	// Re-open and close with CmdBack.
	app.OpenConsole(now)
	if !app.ConsoleOpen() {
		t.Fatal("expected console reopened")
	}
	app.HandleCommand(CmdBack, now)
	if app.ConsoleOpen() {
		t.Fatal("expected CmdBack to close console")
	}
}

func TestHomeUtilitiesAndDiagnosticsShellTriggers(t *testing.T) {
	dir := t.TempDir()
	host := newRoomHost(t)
	host.games = newHomeGames()
	app := startHomeLoungeOn(t, host, dir, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	var shellCalls atomic.Int32
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		shellCalls.Add(1)
		<-ctx.Done()
		return 0
	})

	app.mu.Lock()
	app.openRoomLocked("example.home")
	app.mu.Unlock()
	waitFor(t, app, "games tab", func(s Snapshot) bool { return s.Room.ID == "example.home" && roomTextHas(s, "Favourites") })
	app.HandleCommand(CmdFilterNext, time.Now())
	waitFor(t, app, "systems tab utilities count", func(s Snapshot) bool {
		return roomTextHas(s, "Utilities  1")
	})

	// Also verify Settings -> About -> Diagnostics exposes System shell.
	now := time.Now()
	app.mu.Lock()
	app.openSettingsLocked()
	app.openSettingsSectionLocked(settingsSectionDiagnostics)
	app.mu.Unlock()
	row := settingsRowByID(t, app, "local-shell")
	if row.Label != "FesOS Workbench" {
		t.Fatalf("unexpected row: %+v", row)
	}
	focusSettingsRow(t, app, "local-shell", now)
	app.HandleCommand(CmdSelect, now)
	if !app.ConsoleOpen() {
		t.Fatal("expected Diagnostics System shell row to open console")
	}
	if app.Snapshot().Settings.Open {
		t.Fatal("expected Settings to close when console opens")
	}
	app.CloseConsole(now)
	waitFor(t, app, "shell ran", func(s Snapshot) bool { return !s.Console.Open && shellCalls.Load() == 1 })
}

func TestHomeGamesRailWorkbenchTrigger(t *testing.T) {
	t.Run("hidden without local shell", func(t *testing.T) {
		dir := t.TempDir()
		host := newRoomHost(t)
		host.games = newHomeGames()
		app := startHomeLoungeOn(t, host, dir, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
		app.mu.Lock()
		app.openRoomLocked("example.home")
		app.mu.Unlock()
		snap := waitFor(t, app, "games tab", func(s Snapshot) bool {
			return s.Room.ID == "example.home" && roomTextHas(s, "Arcade")
		})
		if roomTextHas(snap, "Workbench") {
			t.Fatal("expected Workbench rail entry to be hidden without SetLocalShell")
		}
		for _, h := range snap.Room.Frame.Hits {
			if h.ID == "filter:9" {
				t.Fatalf("unexpected filter:9 hit without SetLocalShell: %+v", h)
			}
		}
	})

	t.Run("keyboard and pointer open Workbench", func(t *testing.T) {
		dir := t.TempDir()
		host := newRoomHost(t)
		host.games = newHomeGames()
		app := startHomeLoungeOn(t, host, dir, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
		var shellCalls atomic.Int32
		app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int {
			shellCalls.Add(1)
			<-ctx.Done()
			return 0
		})

		app.mu.Lock()
		app.openRoomLocked("example.home")
		app.mu.Unlock()
		waitFor(t, app, "games rail Workbench", func(s Snapshot) bool {
			return s.Room.ID == "example.home" && roomTextHas(s, "Arcade") && roomTextHas(s, "Workbench")
		})

		now := time.Now()
		app.HandleCommand(CmdLeft, now) // to filter rail (All)
		for i := 0; i < 7; i++ {        // All (2) -> Workbench (9)
			app.HandleCommand(CmdDown, now)
		}
		snap := waitFor(t, app, "Workbench destination published", func(s Snapshot) bool {
			return s.Room.Destination.Kind == "action" &&
				s.Room.Destination.LauncherAction == "local_shell" &&
				roomTextHas(s, "A Open Workbench")
		})
		app.HandleCommand(CmdSelect, now)
		if !app.ConsoleOpen() {
			t.Fatal("expected Select on Workbench rail entry to open FesOS Workbench")
		}
		app.CloseConsole(now)
		waitFor(t, app, "returned to Home GAMES after closing Workbench", func(s Snapshot) bool {
			return !s.Console.Open && s.Room.ID == "example.home" && roomTextHas(s, "Workbench") && shellCalls.Load() == 1
		})

		// Return to All (filter:2), click Workbench (filter:9) directly, close
		// it, and confirm returning to the shelf keeps All active (pagination
		// and on_resume still refresh the shelf instead of sticking on action).
		clickRoomHit(t, app, snap, "filter:2")
		snap = waitFor(t, app, "All filter games ready", func(s Snapshot) bool {
			return s.Room.Destination.Kind != "action" && roomTextHas(s, "Ready")
		})
		clickRoomHit(t, app, snap, "filter:9")
		if !app.ConsoleOpen() {
			t.Fatal("expected clicking filter:9 to open FesOS Workbench")
		}
		app.CloseConsole(now)
		waitFor(t, app, "second shell run finished", func(s Snapshot) bool {
			return !s.Console.Open && shellCalls.Load() == 2
		})

		app.HandleCommand(CmdRight, now)
		snap = waitFor(t, app, "returned to All shelf with game ready", func(s Snapshot) bool {
			return s.Room.Destination.Kind != "action" && roomTextHas(s, "Ready")
		})

		// Clicking Workbench while Search is the active library filter must
		// open Workbench rather than re-activating Search typing.
		clickRoomHit(t, app, snap, "filter:1")
		snap = waitFor(t, app, "Search typing open", func(s Snapshot) bool {
			return roomTextHas(s, "DONE")
		})
		app.HandleCommand(CmdBack, now)
		waitFor(t, app, "Search typing closed", func(s Snapshot) bool {
			return !roomTextHas(s, "DONE") && s.Room.Destination.Label == "Search"
		})
		clickRoomHit(t, app, snap, "filter:9")
		if !app.ConsoleOpen() {
			t.Fatal("expected clicking filter:9 with Search active to open FesOS Workbench")
		}
		app.CloseConsole(now)
		waitFor(t, app, "third shell run finished", func(s Snapshot) bool {
			return !s.Console.Open && shellCalls.Load() == 3
		})
	})
}
