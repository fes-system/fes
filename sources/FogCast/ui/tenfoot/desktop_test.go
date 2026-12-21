package tenfoot

import (
	"bufio"
	"context"
	"io"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

type fakeDesktopFS struct {
	mu    sync.Mutex
	files map[string][]byte
	dirs  map[string]bool
	execs []string
}

func newFakeDesktopFS() *fakeDesktopFS {
	return &fakeDesktopFS{
		files: map[string][]byte{
			"/FES/BOOT.CFG": []byte("default=linux\nnext=tamago\n"),
			"/FES/RAW.BIN":  {0x89, 0x50, 0x00, 0x01, 0x02, 0x03},
		},
		dirs: map[string]bool{
			"/":         true,
			"/FES":      true,
			"/fesdata3": true,
		},
	}
}

func (f *fakeDesktopFS) services() DesktopServices {
	return DesktopServices{
		Writable: func() bool { return true },
		Exec: func(_ context.Context, cmd string) (string, int) {
			f.mu.Lock()
			f.execs = append(f.execs, cmd)
			f.mu.Unlock()
			switch {
			case strings.HasPrefix(cmd, "fsck"):
				return "FAT32 (/): CLEAN\next4 (/fesdata3): CLEAN\n", 0
			case cmd == "df":
				return "/  fat32  1.0G  100M  900M  rw  FESDATA\n", 0
			case cmd == "sync":
				return "synced\n", 0
			default:
				return "ok: " + cmd + "\n", 0
			}
		},
		ReadDir: func(_ context.Context, p string) ([]DesktopDirEntry, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			clean := path.Clean(p)
			if !f.dirs[clean] {
				return nil, io.EOF
			}
			seen := map[string]bool{}
			var out []DesktopDirEntry
			prefix := clean
			if prefix != "/" {
				prefix += "/"
			}
			for d := range f.dirs {
				if d == clean || !strings.HasPrefix(d, prefix) {
					continue
				}
				rest := strings.TrimPrefix(d, prefix)
				name := strings.SplitN(rest, "/", 2)[0]
				if name != "" && !seen[name] {
					seen[name] = true
					out = append(out, DesktopDirEntry{Name: name, IsDir: true})
				}
			}
			for fp, data := range f.files {
				if !strings.HasPrefix(fp, prefix) {
					continue
				}
				rest := strings.TrimPrefix(fp, prefix)
				if strings.Contains(rest, "/") {
					continue
				}
				if !seen[rest] {
					seen[rest] = true
					out = append(out, DesktopDirEntry{Name: rest, IsDir: false, Size: int64(len(data))})
				}
			}
			return out, nil
		},
		ReadFile: func(_ context.Context, p string, maxBytes int64) ([]byte, bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			data, ok := f.files[path.Clean(p)]
			if !ok {
				return nil, false, io.EOF
			}
			if int64(len(data)) > maxBytes {
				return append([]byte(nil), data[:maxBytes]...), true, nil
			}
			return append([]byte(nil), data...), false, nil
		},
		WriteFile: func(_ context.Context, p string, data []byte) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.files[path.Clean(p)] = append([]byte(nil), data...)
			return nil
		},
		Mkdir: func(_ context.Context, p string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.dirs[path.Clean(p)] = true
			return nil
		},
		Remove: func(_ context.Context, p string, _ bool) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			delete(f.files, path.Clean(p))
			delete(f.dirs, path.Clean(p))
			return nil
		},
		CopyFile: func(_ context.Context, src, dst string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.files[path.Clean(dst)] = append([]byte(nil), f.files[path.Clean(src)]...)
			return nil
		},
	}
}

func TestWorkbenchDesktopWindowManagerAppletsAndRender(t *testing.T) {
	dfs := newFakeDesktopFS()
	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720, 100)
	shellCmds := make(chan string, 16)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		_, _ = io.WriteString(rw, "WB_SHELL_READY\r\n")
		r := bufio.NewReader(rw)
		for {
			ln, err := r.ReadString('\n')
			if err != nil {
				return 0
			}
			ln = strings.TrimSpace(ln)
			shellCmds <- ln
			if ln == "exit" {
				return 0
			}
		}
	})
	app.SetDesktopServices(dfs.services())

	now := time.Now()
	app.OpenConsole(now)
	snap := app.Snapshot()
	if !snap.Console.Desktop.Active || len(snap.Console.Desktop.Windows) != 1 {
		t.Fatalf("expected active Workbench with 1 Shell window, got %+v", snap.Console.Desktop)
	}
	if snap.Console.Desktop.Windows[0].Kind != winShell {
		t.Fatalf("expected winShell open first")
	}

	// Drag Shell window titlebar via relative USB mouse delta.
	sh := snap.Console.Desktop.Windows[0]
	origX, origY := sh.X, sh.Y
	app.mu.Lock()
	app.console.desktop.cursorX = sh.X + 80
	app.console.desktop.cursorY = sh.Y + 10
	app.mu.Unlock()
	app.FeedDesktopMouseDelta(0, 0, 1, now)
	app.FeedDesktopMouseDelta(40, 25, 1, now.Add(10*time.Millisecond))
	app.FeedDesktopMouseDelta(0, 0, 0, now.Add(20*time.Millisecond))
	moved := app.Snapshot().Console.Desktop.Windows[0]
	if moved.X != origX+40 || moved.Y != origY+25 {
		t.Fatalf("drag failed: got (%d,%d) want (%d,%d)", moved.X, moved.Y, origX+40, origY+25)
	}

	// Double-click FES: desktop icon to open File Manager.
	ico := snap.Console.Desktop.Icons[0]
	ix, iy := ico.X+20, ico.Y+20
	app.PointerClick(ix, iy, now)
	app.PointerClick(ix, iy, now.Add(120*time.Millisecond))
	fmSnap := waitFor(t, app, "files loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winFiles && len(w.Entries) > 0 {
				return true
			}
		}
		return false
	})
	if len(fmSnap.Console.Desktop.Windows) != 2 {
		t.Fatalf("expected 2 windows after opening FES:, got %d", len(fmSnap.Console.Desktop.Windows))
	}

	// Cycle windows with Alt+Tab.
	app.CycleDesktopWindow(now)
	top := app.Snapshot().Console.Desktop.Windows[len(app.Snapshot().Console.Desktop.Windows)-1]
	if top.Kind != winShell {
		t.Fatalf("expected Alt+Tab to cycle Shell to top, got kind=%d", top.Kind)
	}

	// Open Text Editor on /FES/BOOT.CFG, edit, and save with Ctrl-S.
	app.mu.Lock()
	ed := app.openDesktopWindowLocked(winEditor, "/FES/BOOT.CFG")
	app.mu.Unlock()
	waitFor(t, app, "editor loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ed.ID && len(w.Lines) >= 2 {
				return true
			}
		}
		return false
	})
	app.FeedConsoleBytes([]byte("#hi"), now)
	app.FeedConsoleBytes([]byte{0x13}, now) // Ctrl-S
	waitFor(t, app, "editor saved", func(s Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		return strings.HasPrefix(string(dfs.files["/FES/BOOT.CFG"]), "#hidefault=linux")
	})

	// Open Disk Check window and run Check All.
	app.mu.Lock()
	ck := app.openDesktopWindowLocked(winFSCheck, "")
	app.runFSCheckLocked(ck.ID, "fsck")
	app.mu.Unlock()
	ckSnap := waitFor(t, app, "fsck clean", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ck.ID && w.CheckTag == "CLEAN" {
				return true
			}
		}
		return false
	})

	// Open System Info window.
	app.mu.Lock()
	sys := app.openDesktopWindowLocked(winSystem, "")
	app.mu.Unlock()
	waitFor(t, app, "system updated", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == sys.ID && len(w.Output) > 0 {
				return true
			}
		}
		return false
	})

	// Open binary file -> auto hex mode.
	app.mu.Lock()
	bin := app.openDesktopWindowLocked(winEditor, "/FES/RAW.BIN")
	app.mu.Unlock()
	finalSnap := waitFor(t, app, "binary hex loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == bin.ID && w.HexMode && len(w.Lines) > 0 && strings.Contains(w.Lines[0], "89 50") {
				return true
			}
		}
		return false
	})

	// Open top menu bar dropdown and verify Escape closes menu FIRST (not Desktop).
	wbMenu := finalSnap.Console.Desktop.Menus[0]
	app.PointerClick(wbMenu.Rect.X+10, wbMenu.Rect.Y+10, now)
	if !app.Snapshot().Console.Desktop.Menus[0].Open {
		t.Fatal("expected Workbench menu open")
	}
	app.HandleDesktopEscape(now)
	if !app.ConsoleOpen() {
		t.Fatal("Escape should close dropdown menu before closing Desktop")
	}
	if app.Snapshot().Console.Desktop.Menus[0].Open {
		t.Fatal("expected dropdown menu closed after Escape")
	}

	// Render full Workbench desktop with Software gfx device.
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
	if err := p.Draw(app.Snapshot()); err != nil {
		t.Fatalf("Draw Workbench desktop failed: %v", err)
	}
	_ = ckSnap

	// Escape again closes Desktop cleanly.
	app.HandleDesktopEscape(now)
	if app.ConsoleOpen() {
		t.Fatal("expected second Escape to close Desktop")
	}
}

func TestWorkbenchEditorLoadGuardSessionIsolationAndSaveSerialization(t *testing.T) {
	t.Run("no edit or save before read succeeds", func(t *testing.T) {
		readStarted := make(chan struct{})
		releaseRead := make(chan struct{})
		var writes atomic.Int32
		var stored string

		app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720, 100)
		app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
		app.SetDesktopServices(DesktopServices{
			Writable: func() bool { return true },
			ReadFile: func(_ context.Context, p string, _ int64) ([]byte, bool, error) {
				if p == "/FES/MISSING.CFG" {
					return nil, false, io.EOF
				}
				close(readStarted)
				<-releaseRead
				return []byte("initial"), false, nil
			},
			WriteFile: func(_ context.Context, _ string, data []byte) error {
				writes.Add(1)
				stored = string(data)
				return nil
			},
		})
		now := time.Now()
		app.OpenConsole(now)
		app.mu.Lock()
		ed := app.openDesktopWindowLocked(winEditor, "/FES/BOOT.CFG")
		app.mu.Unlock()
		<-readStarted

		// Attempt edit + save while initial read is in flight.
		app.FeedConsoleBytes([]byte("X\x13"), now)
		if writes.Load() != 0 {
			t.Fatalf("expected 0 writes while loading, got %d", writes.Load())
		}
		close(releaseRead)
		waitFor(t, app, "initial read completes", func(s Snapshot) bool {
			for _, w := range s.Console.Desktop.Windows {
				if w.ID == ed.ID && !w.Busy && len(w.Lines) == 1 && w.Lines[0] == "initial" {
					return true
				}
			}
			return false
		})
		if writes.Load() != 0 || stored != "" {
			t.Fatalf("expected read to survive rejected save, writes=%d stored=%q", writes.Load(), stored)
		}

		// Failed initial read must also reject saving.
		app.mu.Lock()
		miss := app.openDesktopWindowLocked(winEditor, "/FES/MISSING.CFG")
		app.mu.Unlock()
		waitFor(t, app, "failed read completes", func(s Snapshot) bool {
			for _, w := range s.Console.Desktop.Windows {
				if w.ID == miss.ID && !w.Busy && w.Status == "Error" {
					return true
				}
			}
			return false
		})
		app.FeedConsoleBytes([]byte("Y\x13"), now)
		if writes.Load() != 0 {
			t.Fatalf("expected 0 writes after failed read, got %d", writes.Load())
		}
	})

	t.Run("stale async result rejected across desktop reopen", func(t *testing.T) {
		firstReadStarted := make(chan struct{})
		releaseFirstRead := make(chan struct{})
		var calls atomic.Int32

		app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720, 100)
		app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
		app.SetDesktopServices(DesktopServices{
			Writable: func() bool { return true },
			ReadFile: func(_ context.Context, _ string, _ int64) ([]byte, bool, error) {
				if calls.Add(1) == 1 {
					close(firstReadStarted)
					<-releaseFirstRead
					return []byte("STALE_SESSION_DATA"), false, nil
				}
				return []byte("FRESH_SESSION_DATA"), false, nil
			},
		})
		now := time.Now()
		app.OpenConsole(now)
		app.mu.Lock()
		app.openDesktopWindowLocked(winEditor, "/FES/OLD.CFG")
		app.mu.Unlock()
		<-firstReadStarted

		// Close and reopen Workbench; window IDs and ReqGen restart in the new session.
		app.CloseConsole(now)
		app.OpenConsole(now.Add(time.Second))
		app.mu.Lock()
		fresh := app.openDesktopWindowLocked(winEditor, "/FES/NEW.CFG")
		app.mu.Unlock()
		waitFor(t, app, "fresh session read", func(s Snapshot) bool {
			for _, w := range s.Console.Desktop.Windows {
				if w.ID == fresh.ID && !w.Busy && len(w.Lines) == 1 && w.Lines[0] == "FRESH_SESSION_DATA" {
					return true
				}
			}
			return false
		})

		close(releaseFirstRead)
		time.Sleep(20 * time.Millisecond)
		for _, w := range app.Snapshot().Console.Desktop.Windows {
			if w.ID == fresh.ID && (len(w.Lines) != 1 || w.Lines[0] != "FRESH_SESSION_DATA") {
				t.Fatalf("stale callback corrupted fresh session window: %+v", w.Lines)
			}
		}
	})

	t.Run("saves serialize and preserve dirty state for newer edits", func(t *testing.T) {
		firstSaveStarted := make(chan struct{})
		releaseFirstSave := make(chan struct{})
		var mu sync.Mutex
		var inFlight int
		var maxInFlight int
		var savedPayloads []string

		app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720, 100)
		app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
		app.SetDesktopServices(DesktopServices{
			Writable: func() bool { return true },
			ReadFile: func(_ context.Context, _ string, _ int64) ([]byte, bool, error) {
				return []byte("A"), false, nil
			},
			WriteFile: func(_ context.Context, _ string, data []byte) error {
				mu.Lock()
				inFlight++
				if inFlight > maxInFlight {
					maxInFlight = inFlight
				}
				callNum := len(savedPayloads) + 1
				savedPayloads = append(savedPayloads, string(data))
				mu.Unlock()
				if callNum == 1 {
					close(firstSaveStarted)
					<-releaseFirstSave
				}
				mu.Lock()
				inFlight--
				mu.Unlock()
				return nil
			},
		})
		now := time.Now()
		app.OpenConsole(now)
		app.mu.Lock()
		ed := app.openDesktopWindowLocked(winEditor, "/FES/EDIT.CFG")
		app.mu.Unlock()
		waitFor(t, app, "editor ready", func(s Snapshot) bool {
			for _, w := range s.Console.Desktop.Windows {
				if w.ID == ed.ID && !w.Busy && len(w.Lines) == 1 && w.Lines[0] == "A" {
					return true
				}
			}
			return false
		})

		// First edit + save ("BA").
		app.FeedConsoleBytes([]byte("B\x13"), now)
		<-firstSaveStarted
		// Second edit + queued save ("BCA") while first write is still running.
		app.FeedConsoleBytes([]byte("C\x13"), now)
		close(releaseFirstSave)

		waitFor(t, app, "serialized saves settle", func(s Snapshot) bool {
			for _, w := range s.Console.Desktop.Windows {
				if w.ID == ed.ID && !w.Busy && !w.Modified {
					mu.Lock()
					n := len(savedPayloads)
					mu.Unlock()
					return n == 2
				}
			}
			return false
		})

		mu.Lock()
		defer mu.Unlock()
		if maxInFlight != 1 {
			t.Fatalf("expected serialized WriteFile (maxInFlight=1), got %d", maxInFlight)
		}
		if len(savedPayloads) != 2 || savedPayloads[0] != "BA" || savedPayloads[1] != "BCA" {
			t.Fatalf("unexpected saved payloads: %v", savedPayloads)
		}
	})
}
