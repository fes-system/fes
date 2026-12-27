package tenfoot

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/shared"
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
			case cmd == "fsck status":
				return "pending: yes (target=fat return=fesos)\nlast_log: /FES/FSCK.LOG\n  result=CLEAN\n", 0
			case cmd == "fsck log":
				return "FES offline boot storage repair\nresult=CLEAN\n", 0
			case strings.HasPrefix(cmd, "fsck schedule"):
				return "scheduled offline repair: target=fat return=fesos\nrebooting into offline repair...\n", 0
			case cmd == "fsck cancel":
				return "cancelled pending offline repair (/FES/FSCK.REQ removed)\n", 0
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
	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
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

		app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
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

		app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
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

		app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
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

func TestWorkbenchManagementAppletsConfirmationsImageAndWheel(t *testing.T) {
	// Encode a small 8x6 PNG in memory for the image viewer test.
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 40), B: 200, A: 255})
		}
	}
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	// Craft a minimal valid PNG IHDR (with valid CRC) claiming oversized 4096x4096 dimensions.
	var bigBuf bytes.Buffer
	bigBuf.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	bigBuf.Write([]byte{0x00, 0x00, 0x00, 0x0d}) // IHDR length = 13
	ihdr := []byte{
		'I', 'H', 'D', 'R',
		0x00, 0x00, 0x10, 0x00, // width = 4096
		0x00, 0x00, 0x10, 0x00, // height = 4096
		8, 2, 0, 0, 0,
	}
	bigBuf.Write(ihdr)
	crc := crc32.ChecksumIEEE(ihdr)
	bigBuf.Write([]byte{byte(crc >> 24), byte(crc >> 16), byte(crc >> 8), byte(crc)})

	dfs := newFakeDesktopFS()
	dfs.files["/FES/SHOT.PNG"] = pngBuf.Bytes()
	dfs.files["/FES/HUGE.PNG"] = bigBuf.Bytes()
	svc := dfs.services()
	origExec := svc.Exec
	svc.Exec = func(ctx context.Context, cmd string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmd)
		dfs.mu.Unlock()
		switch {
		case cmd == "net status":
			return "Address: 192.168.10.50\nGateway: 192.168.10.1\nSaved Mode: dhcp\n", 0
		case cmd == "ssh status":
			return "Configured: true\nRunning: true\nUsername: fes\nPort: 2222\n", 0
		case cmd == "boot status":
			return "Default: fesos\nNext: (none)\n", 0
		case cmd == "date":
			return "2026-12-21T20:00:00Z\n", 0
		case cmd == "ntp status":
			return "Synced: true\nServer: pool.ntp.org\n", 0
		case cmd == "packages list":
			return "* fes.zx81 1.2.3 abcdef0123456789\n  fes.c64 2.0.1 1122334455667788\n", 0
		case cmd == "core status":
			return "State: idle\n", 0
		case strings.HasPrefix(cmd, "dmesg"):
			return "boot: init ok\nusb: keyboard attached\nnet: dhcp 192.168.10.50\nline4\nline5\nline6\nline7\n", 0
		case strings.HasPrefix(cmd, "find "):
			return "/FES/BOOT.CFG\n/FES/SHOT.PNG\n", 0
		case strings.HasPrefix(cmd, "mv "):
			// Simple fake mv for rename fallback test.
			parts := strings.Fields(cmd)
			if len(parts) == 3 {
				src := strings.Trim(parts[1], `"`)
				dst := strings.Trim(parts[2], `"`)
				dfs.mu.Lock()
				dfs.files[dst] = dfs.files[src]
				delete(dfs.files, src)
				dfs.mu.Unlock()
			}
			return "", 0
		default:
			return origExec(ctx, cmd)
		}
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
	app.SetDesktopServices(svc)
	now := time.Now()
	app.OpenConsole(now)

	// 1. Prefs applet: SSH tab shows live connect hint; reboot/disable require confirm.
	app.mu.Lock()
	prefs := app.openDesktopWindowLocked(winPrefs, "")
	app.runWindowButtonLocked(prefs, "prefs-ssh", now)
	app.mu.Unlock()
	waitFor(t, app, "prefs ssh loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == prefs.ID && strings.Contains(strings.Join(w.Output, "\n"), "ssh fes@192.168.10.50 -p 2222") {
				return true
			}
		}
		return false
	})
	app.mu.Lock()
	app.runWindowButtonLocked(prefs, "pa-ssh-disable", now)
	app.mu.Unlock()
	if p := app.Snapshot().Console.Desktop.Prompt; p == nil || !p.ConfirmOnly {
		t.Fatalf("expected ConfirmOnly prompt for ssh disable, got %+v", p)
	}
	// Cancel via Escape — command must NOT run.
	app.HandleDesktopEscape(now)
	// Trigger reboot prompt and confirm via Enter.
	app.mu.Lock()
	app.runWindowButtonLocked(prefs, "pa-reboot", now)
	app.mu.Unlock()
	app.FeedConsoleBytes([]byte("abc\x7f\r"), now) // typed text ignored in ConfirmOnly
	waitFor(t, app, "reboot ran after confirm", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == "reboot" {
				return true
			}
		}
		return false
	})
	dfs.mu.Lock()
	for _, c := range dfs.execs {
		if c == "ssh disable" {
			dfs.mu.Unlock()
			t.Fatal("ssh disable ran despite canceling confirmation")
		}
	}
	dfs.mu.Unlock()

	// 2. DiskCheck repair requires confirmation.
	app.mu.Lock()
	ck := app.openDesktopWindowLocked(winFSCheck, "")
	app.runWindowButtonLocked(ck, "ck-fix", now)
	app.mu.Unlock()
	if p := app.Snapshot().Console.Desktop.Prompt; p == nil || !p.ConfirmOnly {
		t.Fatalf("expected ConfirmOnly prompt for fsck -y fat, got %+v", p)
	}
	app.FeedConsoleBytes([]byte("\r"), now)
	waitFor(t, app, "fsck repair ran", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ck.ID && w.CheckTag == "CLEAN" {
				return true
			}
		}
		return false
	})

	// 2b. DiskCheck toolbar buttons fit cleanly and offline repair requires confirmation.
	btns := winToolbarButtons(ck, true)
	if len(btns) != 8 {
		t.Fatalf("expected 8 winFSCheck buttons when writable, got %d: %+v", len(btns), btns)
	}
	app.mu.Lock()
	app.runWindowButtonLocked(ck, "ck-boot-repair", now)
	var execCmd string
	if app.console.desktop.prompt != nil {
		execCmd = app.console.desktop.prompt.ExecCmd
	}
	app.mu.Unlock()
	if p := app.Snapshot().Console.Desktop.Prompt; p == nil || !p.ConfirmOnly || execCmd != "fsck schedule fat --reboot" {
		t.Fatalf("expected ConfirmOnly prompt for offline boot repair, got %+v execCmd=%q", p, execCmd)
	}
	app.FeedConsoleBytes([]byte("\r"), now)
	waitFor(t, app, "fsck schedule ran", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ck.ID && w.CheckTag == "Scheduled" {
				return true
			}
		}
		return false
	})
	app.mu.Lock()
	app.runWindowButtonLocked(ck, "ck-log", now)
	app.mu.Unlock()
	waitFor(t, app, "fsck log ran", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ck.ID && w.CheckTag == "Log" {
				return true
			}
		}
		return false
	})
	app.mu.Lock()
	app.runWindowButtonLocked(ck, "ck-status", now)
	app.mu.Unlock()
	waitFor(t, app, "fsck status ran", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ck.ID && w.CheckTag == "Scheduled" {
				return true
			}
		}
		return false
	})
	app.mu.Lock()
	app.runWindowButtonLocked(ck, "ck-cancel", now)
	app.mu.Unlock()
	waitFor(t, app, "fsck cancel ran", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == ck.ID && w.CheckTag == "OK" {
				return true
			}
		}
		return false
	})

	// 3. Packages manager: list, select second package, confirm remove.
	app.mu.Lock()
	pkgWin := app.openDesktopWindowLocked(winPackages, "")
	app.mu.Unlock()
	waitFor(t, app, "packages loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == pkgWin.ID && len(w.Packages) == 2 && w.Packages[0].CoreID == "fes.zx81" {
				return true
			}
		}
		return false
	})
	app.FeedConsoleBytes([]byte("\x1b[B"), now) // select fes.c64
	app.mu.Lock()
	app.runWindowButtonLocked(pkgWin, "pkg-select", now)
	app.mu.Unlock()
	waitFor(t, app, "packages select ran", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == `packages select "fes.c64" "1122334455667788"` {
				return true
			}
		}
		return false
	})

	// 4. Logs applet: load dmesg, filter, wheel scroll, save /FES/DMESG.LOG.
	app.mu.Lock()
	logWin := app.openDesktopWindowLocked(winLogs, "")
	app.mu.Unlock()
	waitFor(t, app, "logs loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == logWin.ID && len(w.Output) == 7 {
				return true
			}
		}
		return false
	})
	app.PointerWheel(-1, now) // scroll down 3 lines
	scrolled := false
	for _, w := range app.Snapshot().Console.Desktop.Windows {
		if w.ID == logWin.ID && w.Scroll == 3 {
			scrolled = true
		}
	}
	if !scrolled {
		t.Fatal("expected PointerWheel(-1) to scroll logs window by 3")
	}
	app.mu.Lock()
	app.runWindowButtonLocked(logWin, "log-filter", now)
	app.mu.Unlock()
	app.FeedConsoleBytes([]byte("DHCP\r"), now)
	app.mu.Lock()
	app.runWindowButtonLocked(logWin, "log-save", now)
	app.mu.Unlock()
	waitFor(t, app, "filtered dmesg saved", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		return strings.Contains(string(dfs.files["/FES/DMESG.LOG"]), "dhcp 192.168.10.50")
	})

	// 5. File Manager: sort, rename via mv fallback, and find opening a PNG.
	app.mu.Lock()
	fm := app.openDesktopWindowLocked(winFiles, "/FES")
	app.mu.Unlock()
	waitFor(t, app, "files loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == fm.ID && len(w.Entries) >= 3 {
				return true
			}
		}
		return false
	})
	// Existing file must NOT be overwritten/truncated by New File.
	origBoot := string(dfs.files["/FES/BOOT.CFG"])
	app.mu.Lock()
	app.bringToFrontLocked(fm.ID)
	app.runWindowButtonLocked(fm, "fm-mkfile", now)
	app.mu.Unlock()
	app.FeedConsoleBytes([]byte("BOOT.CFG\r"), now)
	waitFor(t, app, "mkfile rejected existing file", func(s Snapshot) bool {
		return strings.Contains(s.Console.Desktop.Toast, "Already exists")
	})
	dfs.mu.Lock()
	gotBoot := string(dfs.files["/FES/BOOT.CFG"])
	dfs.mu.Unlock()
	if gotBoot != origBoot {
		t.Fatalf("New File truncated existing BOOT.CFG: got %q want %q", gotBoot, origBoot)
	}

	app.mu.Lock()
	app.runWindowButtonLocked(fm, "fm-sort", now)
	app.runWindowButtonLocked(fm, "fm-mkfile", now)
	app.mu.Unlock()
	app.FeedConsoleBytes([]byte("NOTE.TXT\r"), now)
	waitFor(t, app, "new file created and opened", func(s Snapshot) bool {
		dfs.mu.Lock()
		_, ok := dfs.files["/FES/NOTE.TXT"]
		dfs.mu.Unlock()
		return ok
	})
	app.mu.Lock()
	app.bringToFrontLocked(fm.ID)
	app.console.desktop.prompt = &desktopPrompt{Kind: "rename", Title: "Rename", Path: "/FES/NOTE.TXT", Value: "RENAMED.TXT", Cursor: 11}
	app.runPromptConfirmLocked(now)
	app.mu.Unlock()
	waitFor(t, app, "file renamed via mv fallback", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		_, oldOK := dfs.files["/FES/NOTE.TXT"]
		_, newOK := dfs.files["/FES/RENAMED.TXT"]
		return !oldOK && newOK
	})

	// 6. Image viewer: valid PNG renders via GPU texture cache; oversized PNG rejected.
	app.mu.Lock()
	imgWin := app.openDesktopWindowLocked(winImage, "/FES/SHOT.PNG")
	hugeWin := app.openDesktopWindowLocked(winImage, "/FES/HUGE.PNG")
	app.mu.Unlock()
	waitFor(t, app, "valid PNG decoded and huge PNG rejected", func(s Snapshot) bool {
		okValid, okHuge := false, false
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == imgWin.ID && w.Image != nil && w.ImgW == 8 && w.ImgH == 6 {
				okValid = true
			}
			if w.ID == hugeWin.ID && strings.Contains(w.ErrorMsg, "exceed") {
				okHuge = true
			}
		}
		return okValid && okHuge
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
	if err := p.Draw(app.Snapshot()); err != nil {
		t.Fatalf("Draw with Workbench image viewer failed: %v", err)
	}
	// Closing image viewer evicts its GPU texture on next frame.
	app.mu.Lock()
	app.closeDesktopWindowLocked(imgWin.ID)
	app.mu.Unlock()
	if err := p.Draw(app.Snapshot()); err != nil {
		t.Fatalf("Draw after closing image viewer failed: %v", err)
	}
	if _, still := p.textures[fmt.Sprintf("wb-img:%d", imgWin.ID)]; still {
		t.Fatal("expected image texture eviction after close")
	}

	// Verify Prefs tab renders action buttons and 1:1 oversized image passes cropped src rect.
	var rec gfx.Recorder
	app.mu.Lock()
	prefsSnap := app.desktopSnapshotLocked(now)
	app.mu.Unlock()
	drawDesktop(&rec, Snapshot{Console: ConsoleSnapshot{Open: true, Desktop: prefsSnap}}, nil, nil, nil)
	foundEnable := false
	for _, call := range rec.Calls {
		if call.Text == "Enable" {
			foundEnable = true
			break
		}
	}
	if !foundEnable {
		t.Fatal("expected Prefs SSH action button 'Enable' to render")
	}
	rec = gfx.Recorder{}
	bigImg := image.NewRGBA(image.Rect(0, 0, 1200, 900))
	bigWS := DesktopWindowSnapshot{
		ID: 99, Kind: winImage, Title: "Big", X: 10, Y: 30, W: 400, H: 300,
		Image: bigImg, ImgW: 1200, ImgH: 900, ImgNative: true,
	}
	tex := map[string]gpuTexture{"wb-img:99": {w: 1200, h: 900, src: bigImg}}
	drawImageWindowBody(&rec, wbRect{X: 10, Y: 60, W: 400, H: 200}, bigWS, tex)
	foundCrop := false
	for _, call := range rec.Calls {
		if call.Op == "Draw" && call.Src != nil && call.Src.W == call.Dst.W && call.Src.H == call.Dst.H && call.Src.W < 1200 && call.Src.H < 900 {
			foundCrop = true
			break
		}
	}
	if !foundCrop {
		t.Fatalf("expected cropped src rect in 1:1 mode, calls=%+v", rec.Calls)
	}
}

func TestWorkbenchGamepadResizeTaskbarAndHardware(t *testing.T) {
	dfs := newFakeDesktopFS()
	svc := dfs.services()
	origExec := svc.Exec
	svc.Exec = func(ctx context.Context, cmd string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmd)
		dfs.mu.Unlock()
		switch cmd {
		case "bt status":
			return "Dongle: true\nPairing: false\nConnected: 1\n", 0
		case "bt pair 30":
			return "pairing enabled for 30s\n", 0
		case "hdmi status":
			return "ChipRev: 0x13\nLink: hpd=true sense=true pll=true\nMode: 1280x720 (vic=4)\n", 0
		case "hdmi reinit":
			return "ChipRev: 0x13\nMode: 1280x720\n", 0
		case "usb":
			return "Mode: multi\nWired: keyboards=1 mice=1 gamepads=1\n", 0
		default:
			return origExec(ctx, cmd)
		}
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
	app.SetDesktopServices(svc)
	app.mu.Lock()
	if app.pads == nil {
		app.pads = map[int]PadInfo{}
	}
	app.pads[1] = PadInfo{Name: "TestPad", Vendor: 0x045e, Product: 0x028e}
	app.mu.Unlock()

	now := time.Now()
	app.OpenConsole(now)
	shellWin := app.Snapshot().Console.Desktop.Windows[0]

	// 1. Gamepad pointer stepping + acceleration.
	startX, startY := app.Snapshot().Console.Desktop.CursorX, app.Snapshot().Console.Desktop.CursorY
	app.HandleCommand(CmdRight, now)
	if got := app.Snapshot().Console.Desktop.CursorX; got != startX+18 {
		t.Fatalf("expected +18px first step, got %d (start=%d)", got, startX)
	}
	app.HandleCommand(CmdRight, now.Add(50*time.Millisecond))
	if got := app.Snapshot().Console.Desktop.CursorX; got != startX+50 {
		t.Fatalf("expected +32px accelerated step, got %d (start=%d)", got, startX)
	}
	app.HandleCommand(CmdUp, now.Add(100*time.Millisecond))
	if got := app.Snapshot().Console.Desktop.CursorY; got != startY-18 {
		t.Fatalf("expected -18px up step, got %d (start=%d)", got, startY)
	}
	if app.Snapshot().Console.Desktop.LastPadCmd != "Up" {
		t.Fatalf("expected LastPadCmd=Up, got %q", app.Snapshot().Console.Desktop.LastPadCmd)
	}

	// 2. Gamepad X zooms active window, Y toggles Workbench menu, B closes menu first.
	app.HandleCommand(CmdSortCycle, now)
	if !app.Snapshot().Console.Desktop.Windows[0].Zoomed {
		t.Fatal("expected X (CmdSortCycle) to zoom active window")
	}
	app.HandleCommand(CmdSortCycle, now) // unzoom
	app.HandleCommand(CmdDetails, now)
	if !app.Snapshot().Console.Desktop.Menus[0].Open {
		t.Fatal("expected Y (CmdDetails) to open Workbench menu")
	}
	app.HandleCommand(CmdBack, now)
	if !app.ConsoleOpen() || app.Snapshot().Console.Desktop.Menus[0].Open {
		t.Fatal("expected B (CmdBack) to close menu without exiting Workbench")
	}

	// 3. Window resize via bottom-right corner drag + min-size clamp.
	origW, origH := shellWin.W, shellWin.H
	cornerX := shellWin.X + shellWin.W - wbBorder - 8
	cornerY := shellWin.Y + shellWin.H - wbBorder - 8
	app.PointerButtonFrom(1, cornerX, cornerY, 1, true, now)
	app.PointerMoveFrom(1, cornerX-1000, cornerY-1000, now)
	app.PointerButtonFrom(1, cornerX-1000, cornerY-1000, 1, false, now)
	resized := app.Snapshot().Console.Desktop.Windows[0]
	if resized.W != 320 || resized.H != 180 {
		t.Fatalf("expected min-size clamp 320x180, got %dx%d", resized.W, resized.H)
	}
	cornerX = resized.X + resized.W - wbBorder - 8
	cornerY = resized.Y + resized.H - wbBorder - 8
	app.PointerButtonFrom(1, cornerX, cornerY, 1, true, now)
	app.PointerMoveFrom(1, cornerX+200, cornerY+140, now)
	app.PointerButtonFrom(1, cornerX+200, cornerY+140, 1, false, now)
	resized = app.Snapshot().Console.Desktop.Windows[0]
	if resized.W != 520 || resized.H != 320 {
		t.Fatalf("expected resize to 520x320, got %dx%d (orig %dx%d)", resized.W, resized.H, origW, origH)
	}

	// 4. Open Hardware applet -> taskbar has 2 pills; RB/LB & taskbar click switch focus.
	app.mu.Lock()
	hw := app.openDesktopWindowLocked(winHardware, "")
	app.mu.Unlock()
	waitFor(t, app, "hardware bt tab loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == hw.ID && strings.Contains(strings.Join(w.Output, "\n"), "Dongle: true") {
				return true
			}
		}
		return false
	})
	snap := app.Snapshot()
	if len(snap.Console.Desktop.Taskbar) != 2 {
		t.Fatalf("expected 2 taskbar pills, got %+v", snap.Console.Desktop.Taskbar)
	}
	// RB cycles Shell to front; LB sends it back; clicking Shell pill focuses Shell.
	app.HandleCommand(CmdFilterNext, now)
	if ws := app.Snapshot().Console.Desktop.Windows; ws[len(ws)-1].ID != shellWin.ID {
		t.Fatalf("expected RB to bring Shell to front, got active=%d", ws[len(ws)-1].ID)
	}
	app.HandleCommand(CmdFilterPrev, now)
	if ws := app.Snapshot().Console.Desktop.Windows; ws[len(ws)-1].ID != hw.ID {
		t.Fatalf("expected LB to send Shell to back, got active=%d", ws[len(ws)-1].ID)
	}
	shellPill := app.Snapshot().Console.Desktop.Taskbar[0]
	app.PointerButtonFrom(1, shellPill.Rect.X+4, shellPill.Rect.Y+4, 1, true, now)
	app.PointerButtonFrom(1, shellPill.Rect.X+4, shellPill.Rect.Y+4, 1, false, now)
	if ws := app.Snapshot().Console.Desktop.Windows; ws[len(ws)-1].ID != shellWin.ID {
		t.Fatalf("expected taskbar click to focus Shell, got active=%d", ws[len(ws)-1].ID)
	}

	// Bring Hardware back and exercise BT pair, HDMI Test Pattern + confirmed reinit, USB live input tester.
	app.HandleCommand(CmdFilterNext, now)
	app.mu.Lock()
	app.runWindowButtonLocked(hw, "hw-bt-pair", now)
	app.mu.Unlock()
	waitFor(t, app, "bt pair ran", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == "bt pair 30" {
				return true
			}
		}
		return false
	})
	app.mu.Lock()
	app.runWindowButtonLocked(hw, "hw-hdmi", now)
	app.runWindowButtonLocked(hw, "hw-hdmi-pattern", now)
	app.mu.Unlock()
	waitFor(t, app, "hdmi pattern active", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == hw.ID && w.TestPattern {
				return true
			}
		}
		return false
	})
	var rec gfx.Recorder
	drawDesktop(&rec, app.Snapshot(), nil, nil, nil)
	foundPat := false
	for _, call := range rec.Calls {
		if strings.Contains(call.Text, "Display Test Pattern") {
			foundPat = true
			break
		}
	}
	if !foundPat {
		t.Fatal("expected HDMI test pattern label to render")
	}
	// Reinit requires ConfirmOnly prompt.
	app.mu.Lock()
	app.runWindowButtonLocked(hw, "hw-hdmi-reinit", now)
	app.mu.Unlock()
	if p := app.Snapshot().Console.Desktop.Prompt; p == nil || !p.ConfirmOnly {
		t.Fatalf("expected ConfirmOnly prompt for hdmi reinit, got %+v", p)
	}
	app.FeedConsoleBytes([]byte("\r"), now)
	waitFor(t, app, "hdmi reinit ran after confirm", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == "hdmi reinit" {
				return true
			}
		}
		return false
	})
	// USB/Input tester renders attached pad and last gamepad command.
	app.mu.Lock()
	app.runWindowButtonLocked(hw, "hw-usb", now)
	app.mu.Unlock()
	waitFor(t, app, "usb tab loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == hw.ID && strings.Contains(strings.Join(w.Output, "\n"), "Mode: multi") {
				return true
			}
		}
		return false
	})
	rec = gfx.Recorder{}
	drawDesktop(&rec, app.Snapshot(), nil, nil, nil)
	foundPad := false
	for _, call := range rec.Calls {
		if strings.Contains(call.Text, "TestPad") {
			foundPad = true
			break
		}
	}
	if !foundPad {
		t.Fatal("expected Input Tester to render connected TestPad")
	}

	// Shrunk Shell window keeps the live prompt/cursor row visible instead of clipping.
	rec = gfx.Recorder{}
	shrunk := DesktopSnapshot{
		ShellLines: []string{"l0", "l1", "l2", "l3", "l4", "l5", "l6", "l7", "l8", "l9", "PROMPT$ "},
		ShellRow:   10,
		ShellCol:   8,
	}
	drawShellWindowBody(&rec, wbRect{X: 0, Y: 0, W: 300, H: 80}, shrunk)
	foundPrompt, foundCursor := false, false
	for _, call := range rec.Calls {
		if strings.Contains(call.Text, "PROMPT$") {
			foundPrompt = true
		}
		if call.Op == "FillRect" && call.Color == wbTermCursor {
			foundCursor = true
		}
	}
	if !foundPrompt || !foundCursor {
		t.Fatalf("expected shrunk shell to show live prompt & cursor (prompt=%t cursor=%t)", foundPrompt, foundCursor)
	}

	// Render full desktop through Software gfx device.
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
		t.Fatalf("Draw Workbench with Hardware applet failed: %v", err)
	}

	// Gamepad CmdSelect on Exit button closes Workbench cleanly.
	exitRect := app.Snapshot().Console.Desktop.ExitRect
	app.mu.Lock()
	app.console.desktop.cursorX = exitRect.X + 4
	app.console.desktop.cursorY = exitRect.Y + 4
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	if app.ConsoleOpen() {
		t.Fatal("expected gamepad A on Exit button to close Workbench")
	}
}

func TestWorkbenchPromptOSKAndShellCommandPrompt(t *testing.T) {
	dfs := newFakeDesktopFS()
	svc := dfs.services()
	var sshRunning atomic.Bool
	svc.Exec = func(_ context.Context, cmdLine string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmdLine)
		dfs.mu.Unlock()
		switch cmdLine {
		case "ssh status":
			return fmt.Sprintf("Configured: true\nRunning: %t\nUsername: fes\nPort: 22\n", sshRunning.Load()), 0
		case "net status":
			return "Address: 192.168.10.50\n", 0
		default:
			return "ok\n", 0
		}
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	shellCmds := make(chan string, 16)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		_, _ = io.WriteString(rw, "WB_SHELL_READY\r\n")
		br := bufio.NewReader(rw)
		for {
			line, err := br.ReadString('\r')
			if err != nil {
				return 0
			}
			line = strings.TrimSpace(line)
			if line != "" {
				shellCmds <- line
			}
			_, _ = io.WriteString(rw, "> \r\n")
		}
	})
	app.SetDesktopServices(svc)
	now := time.Now()
	app.mu.Lock()
	app.openConsoleLocked(now)
	app.mu.Unlock()
	defer app.Stop()

	waitFor(t, app, "shell open", func(s Snapshot) bool {
		return s.Console.Desktop.Active && len(s.Console.Desktop.Windows) == 1
	})

	// 1. Shell "Type..." opens shell-cmd prompt with 4-row OSK.
	app.mu.Lock()
	shellWin := app.console.desktop.windows[0]
	app.runWindowButtonLocked(shellWin, "sh-input", now)
	app.mu.Unlock()

	p := app.Snapshot().Console.Desktop.Prompt
	if p == nil || p.Kind != "shell-cmd" || len(p.OSKRows) != 4 || p.OSKPage != shared.OSKPageLetters {
		t.Fatalf("expected 4-row letters OSK for shell-cmd prompt, got %+v", p)
	}

	// Gamepad D-Pad + A types "l" (row 1, col 8 on qwerty layout) and "s" (row 1, col 1).
	app.HandleCommand(CmdDown, now) // row 1 ('a')
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now) // 's'
	if got := app.Snapshot().Console.Desktop.Prompt.Value; got != "s" {
		t.Fatalf("expected OSK to type 's', got %q", got)
	}

	// RB cycles to symbols page; A types '2' (row 1, col 1 on symbols page).
	app.HandleCommand(CmdFilterNext, now)
	p = app.Snapshot().Console.Desktop.Prompt
	if p.OSKPage != shared.OSKPageSymbols {
		t.Fatalf("expected symbols page %d, got %d", shared.OSKPageSymbols, p.OSKPage)
	}
	// X backspaces 's'.
	app.HandleCommand(CmdSortCycle, now)
	if got := app.Snapshot().Console.Desktop.Prompt.Value; got != "" {
		t.Fatalf("expected backspace to clear 's', got %q", got)
	}

	// LB returns to letters page; mouse-click 'l' and 's'.
	app.HandleCommand(CmdFilterPrev, now)
	if got := app.Snapshot().Console.Desktop.Prompt.OSKPage; got != shared.OSKPageLetters {
		t.Fatalf("expected letters page %d, got %d", shared.OSKPageLetters, got)
	}
	clickKey := func(id string) {
		t.Helper()
		snap := app.Snapshot().Console.Desktop
		box, _, _ := desktopPromptRects(snap.ScreenW, snap.ScreenH, false)
		for _, kr := range desktopPromptOSKKeys(box, snap.Prompt.OSKRows) {
			if kr.Key.ID == id {
				app.mu.Lock()
				app.desktopLeftDownLocked(kr.Rect.X+kr.Rect.W/2, kr.Rect.Y+kr.Rect.H/2, now)
				app.mu.Unlock()
				return
			}
		}
		t.Fatalf("OSK key %q not found", id)
	}
	clickKey("char-l")
	clickKey("char-s")
	if got := app.Snapshot().Console.Desktop.Prompt.Value; got != "ls" {
		t.Fatalf("expected mouse click OSK value 'ls', got %q", got)
	}

	// Verify OSK keys never overlap OK/Cancel buttons, including on a short 320x200 display.
	for _, dim := range [][2]int{{1280, 720}, {320, 200}} {
		box, okBtn, cancelBtn := desktopPromptRects(dim[0], dim[1], false)
		keys := desktopPromptOSKKeys(box, p.OSKRows)
		if len(keys) == 0 {
			t.Fatalf("expected OSK keys on %dx%d", dim[0], dim[1])
		}
		overlaps := func(a, b wbRect) bool {
			return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
		}
		for _, kr := range keys {
			if overlaps(kr.Rect, okBtn) || overlaps(kr.Rect, cancelBtn) {
				t.Fatalf("OSK key %q (%+v) overlaps dialog button on %dx%d (ok=%+v cancel=%+v)", kr.Key.ID, kr.Rect, dim[0], dim[1], okBtn, cancelBtn)
			}
		}
	}

	// Render desktop with OSK prompt + Hardware USB legend open on Software gfx device.
	dev, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	presenter, err := NewPresenter(dev)
	if err != nil {
		t.Fatal(err)
	}
	defer presenter.Close()
	app.mu.Lock()
	hw := app.openDesktopWindowLocked(winHardware, "")
	app.loadHardwareTabLocked(hw.ID, "usb")
	app.mu.Unlock()
	if err := presenter.Draw(app.Snapshot()); err != nil {
		t.Fatalf("Draw Workbench with OSK prompt failed: %v", err)
	}

	// Y submits "ls\r" to local shell.
	app.HandleCommand(CmdDetails, now)
	if app.Snapshot().Console.Desktop.Prompt != nil {
		t.Fatal("expected prompt to close after CmdDetails submit")
	}
	select {
	case cmd := <-shellCmds:
		if cmd != "ls" {
			t.Fatalf("expected shell command 'ls', got %q", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OSK-submitted shell command")
	}

	// 2. ConfirmOnly prompt responds to gamepad B (cancel) and A (confirm).
	app.mu.Lock()
	app.console.desktop.prompt = &desktopPrompt{
		Kind: "confirm", Title: "Reboot now?", ExecCmd: "reboot", ConfirmOnly: true,
	}
	app.mu.Unlock()
	app.HandleCommand(CmdBack, now)
	if app.Snapshot().Console.Desktop.Prompt != nil {
		t.Fatal("expected CmdBack to cancel ConfirmOnly prompt")
	}
	dfs.mu.Lock()
	for _, c := range dfs.execs {
		if c == "reboot" {
			dfs.mu.Unlock()
			t.Fatal("reboot must not execute when cancelled with gamepad B")
		}
	}
	dfs.mu.Unlock()

	app.mu.Lock()
	app.console.desktop.prompt = &desktopPrompt{
		Kind: "confirm", Title: "Reboot now?", ExecCmd: "reboot", ConfirmOnly: true,
	}
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "reboot executed via gamepad A", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == "reboot" {
				return true
			}
		}
		return false
	})

	// 3. Prefs -> SSH shows Developer Mode note when Configured: true, Running: false.
	app.mu.Lock()
	prefs := app.openDesktopWindowLocked(winPrefs, "")
	app.loadPrefsTabLocked(prefs.ID, "ssh")
	app.mu.Unlock()
	waitFor(t, app, "prefs ssh dev mode note", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winPrefs && w.Tab == "ssh" {
				for _, line := range w.Output {
					if strings.Contains(line, "Developer Mode") {
						return true
					}
				}
			}
		}
		return false
	})
}

func TestWorkbenchDevModeBootRollbackAndBackupRestore(t *testing.T) {
	dfs := newFakeDesktopFS()
	svc := dfs.services()
	svc.Exec = func(_ context.Context, cmdLine string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmdLine)
		dfs.mu.Unlock()
		switch cmdLine {
		case "ssh status":
			return "Configured: true\nRunning: false\nDevMode: false\nUsername: fes\nPort: 22\n", 0
		case "net status":
			return "Address: 192.168.10.50\n", 0
		case "boot status":
			return "Default: linux\nNext: (none)\nBackup: true\n", 0
		default:
			return "ok\n", 0
		}
	}

	hasExec := func(want string) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == want {
				return true
			}
		}
		return false
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		<-ctx.Done()
		return 0
	})
	app.SetDesktopServices(svc)
	now := time.Now()
	app.mu.Lock()
	app.openConsoleLocked(now)
	prefs := app.openDesktopWindowLocked(winPrefs, "")
	app.loadPrefsTabLocked(prefs.ID, "ssh")
	app.mu.Unlock()
	defer app.Stop()

	waitFor(t, app, "prefs ssh loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winPrefs && w.Tab == "ssh" {
				for _, line := range w.Output {
					if strings.Contains(line, "Dev On/Off toggles live") {
						return true
					}
				}
			}
		}
		return false
	})

	// 1. Prefs -> SSH has Dev On / Dev Off buttons and executes devmode on/off live.
	sshBtns := prefsActionButtons(prefs, true)
	var sawDevOn, sawDevOff bool
	for _, b := range sshBtns {
		if b.ID == "pa-devmode-on" {
			sawDevOn = true
		}
		if b.ID == "pa-devmode-off" {
			sawDevOff = true
		}
	}
	if !sawDevOn || !sawDevOff {
		t.Fatalf("expected pa-devmode-on and pa-devmode-off buttons, got %+v", sshBtns)
	}
	app.mu.Lock()
	app.runWindowButtonLocked(prefs, "pa-devmode-on", now)
	app.mu.Unlock()
	waitFor(t, app, "devmode on executed", func(Snapshot) bool { return hasExec("devmode on") })

	app.mu.Lock()
	app.runWindowButtonLocked(prefs, "pa-devmode-off", now)
	app.mu.Unlock()
	waitFor(t, app, "devmode off executed", func(Snapshot) bool { return hasExec("devmode off") })

	// 2. Prefs -> Boot has confirm-gated Rollback button fitting inside the bar.
	app.mu.Lock()
	prefs.Tab = "boot"
	bootBtns := prefsActionButtons(prefs, true)
	app.mu.Unlock()
	var sawRollback bool
	for _, b := range bootBtns {
		if b.ID == "pa-boot-rollback" {
			sawRollback = true
		}
	}
	if !sawRollback {
		t.Fatalf("expected pa-boot-rollback button in boot tab, got %+v", bootBtns)
	}
	app.mu.Lock()
	app.runWindowButtonLocked(prefs, "pa-boot-rollback", now)
	p := app.console.desktop.prompt
	app.mu.Unlock()
	if p == nil || !p.ConfirmOnly || p.ExecCmd != "boot rollback --reboot" {
		t.Fatalf("expected ConfirmOnly rollback prompt, got %+v", p)
	}
	app.HandleCommand(CmdBack, now)
	if hasExec("boot rollback --reboot") {
		t.Fatal("boot rollback must not run when cancelled")
	}
	app.mu.Lock()
	app.runWindowButtonLocked(prefs, "pa-boot-rollback", now)
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "boot rollback executed", func(Snapshot) bool { return hasExec("boot rollback --reboot") })

	// 3. Tools -> Backup User Data runs backup; Tools -> Restore Backup... chains restore-path -> confirm.
	app.mu.Lock()
	app.runMenuActionLocked("tool-backup", now)
	app.mu.Unlock()
	waitFor(t, app, "backup executed", func(Snapshot) bool { return hasExec("backup") })

	app.mu.Lock()
	app.runMenuActionLocked("tool-restore", now)
	app.mu.Unlock()
	rp := app.Snapshot().Console.Desktop.Prompt
	if rp == nil || rp.Kind != "restore-path" || rp.Value != "/fesdata3/fesos/backups/" {
		t.Fatalf("expected restore-path prompt prefilled with /fesdata3/fesos/backups/, got %+v", rp)
	}
	app.mu.Lock()
	app.console.desktop.prompt.Value = "/FES/BACKUPS/TEST.ZIP"
	app.runPromptConfirmLocked(now)
	cp := app.console.desktop.prompt
	app.mu.Unlock()
	if cp == nil || !cp.ConfirmOnly || cp.ExecCmd != `restore "/FES/BACKUPS/TEST.ZIP"` {
		t.Fatalf("expected confirm prompt for restore, got %+v", cp)
	}
	app.HandleCommand(CmdBack, now)
	if hasExec(`restore "/FES/BACKUPS/TEST.ZIP"`) {
		t.Fatal("restore must not execute when cancelled")
	}
	app.mu.Lock()
	app.console.desktop.prompt = &desktopPrompt{
		Kind: "restore-path", Title: "Restore:", Value: "/FES/BACKUPS/TEST.ZIP",
	}
	app.runPromptConfirmLocked(now)
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "restore executed", func(Snapshot) bool { return hasExec(`restore "/FES/BACKUPS/TEST.ZIP"`) })
}

func TestWorkbenchUSB0DriveAndEject(t *testing.T) {
	dfs := newFakeDesktopFS()
	svc := dfs.services()
	svc.Exec = func(_ context.Context, cmdLine string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmdLine)
		dfs.mu.Unlock()
		switch cmdLine {
		case "usb":
			return "Mode:        multi\nStorage:     mounted (/usb0)\n", 0
		case "usb eject":
			return "Ejected /usb0 (safe to remove)\n", 0
		default:
			return "ok\n", 0
		}
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		<-ctx.Done()
		return 0
	})
	app.SetDesktopServices(svc)
	now := time.Now()
	app.mu.Lock()
	app.openConsoleLocked(now)
	app.mu.Unlock()
	defer app.Stop()

	// 1. Desktop exposes USB0: icon.
	var foundIcon bool
	for _, ic := range app.Snapshot().Console.Desktop.Icons {
		if ic.ID == "usb0" && ic.Label == "USB0:" {
			foundIcon = true
			break
		}
	}
	if !foundIcon {
		t.Fatal("expected USB0: desktop icon")
	}

	// 2. Windows -> Files: USB0: opens /usb0 file manager.
	app.mu.Lock()
	app.runMenuActionLocked("win-files-usb0", now)
	app.mu.Unlock()
	var foundWin bool
	for _, w := range app.Snapshot().Console.Desktop.Windows {
		if w.Kind == winFiles && w.Path == "/usb0" {
			foundWin = true
			break
		}
	}
	if !foundWin {
		t.Fatal("expected Files window opened at /usb0")
	}

	// 3. Hardware -> USB/Input exposes Eject USB0 button and executes "usb eject".
	app.mu.Lock()
	hw := app.openDesktopWindowLocked(winHardware, "")
	hw.Tab = "usb"
	btns := hardwareActionButtons(hw, true)
	app.mu.Unlock()
	var foundEject bool
	for _, b := range btns {
		if b.ID == "hw-usb-eject" {
			foundEject = true
			break
		}
	}
	if !foundEject {
		t.Fatalf("expected hw-usb-eject button, got %+v", btns)
	}
	app.mu.Lock()
	app.runWindowButtonLocked(hw, "hw-usb-eject", now)
	app.mu.Unlock()
	waitFor(t, app, "usb eject executed", func(Snapshot) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == "usb eject" {
				return true
			}
		}
		return false
	})
}

func TestWorkbenchInstallCoreFromUSBAndCopyGame(t *testing.T) {
	dfs := newFakeDesktopFS()
	dfs.dirs["/usb0"] = true
	dfs.files["/usb0/manic.tzx"] = make([]byte, 1024)
	dfs.files["/usb0/zx81.fcore"] = make([]byte, 4096)
	var pkgLists atomic.Int32
	var copiedSrc, copiedDst string
	var copyMu sync.Mutex
	svc := dfs.services()
	svc.Exec = func(_ context.Context, cmdLine string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmdLine)
		dfs.mu.Unlock()
		switch cmdLine {
		case "packages list":
			pkgLists.Add(1)
			return "* fes.zx81 1.0.0 pkg-1\n", 0
		case "core status":
			return "State: idle\n", 0
		case "packages refresh":
			return "refreshed core and game library\n", 0
		default:
			if strings.HasPrefix(cmdLine, "packages install ") {
				return "installed and selected fes.zx81 1.0.0 pkg-1\n", 0
			}
			return "ok\n", 0
		}
	}
	svc.CopyFile = func(_ context.Context, src, dst string) error {
		copyMu.Lock()
		copiedSrc, copiedDst = src, dst
		copyMu.Unlock()
		return nil
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		<-ctx.Done()
		return 0
	})
	app.SetDesktopServices(svc)
	now := time.Now()
	app.mu.Lock()
	app.openConsoleLocked(now)
	pkgWin := app.openDesktopWindowLocked(winPackages, "")
	fmWin := app.openDesktopWindowLocked(winFiles, "/usb0")
	app.mu.Unlock()
	defer app.Stop()

	waitFor(t, app, "packages and usb0 initial load", func(s Snapshot) bool {
		if pkgLists.Load() < 1 {
			return false
		}
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winFiles && w.Path == "/usb0" && len(w.Entries) == 2 {
				return true
			}
		}
		return false
	})
	app.mu.Lock()
	fmWin.Selected = 1 // zx81.fcore (sorted by name: manic.tzx, zx81.fcore)
	app.mu.Unlock()
	initialLists := pkgLists.Load()

	// 1. fm-install button exists and opens confirm prompt for .fcore.
	fmBtns := winToolbarButtons(fmWin, true)
	var hasFMInstall bool
	for _, b := range fmBtns {
		if b.ID == "fm-install" {
			hasFMInstall = true
			break
		}
	}
	if !hasFMInstall {
		t.Fatalf("expected fm-install toolbar button, got %+v", fmBtns)
	}
	app.mu.Lock()
	app.runWindowButtonLocked(fmWin, "fm-install", now)
	p := app.console.desktop.prompt
	app.mu.Unlock()
	if p == nil || !p.ConfirmOnly || p.ExecCmd != `packages install --select "/usb0/zx81.fcore"` {
		t.Fatalf("expected confirm install prompt for zx81.fcore, got %+v", p)
	}
	app.HandleCommand(CmdSelect, now)
	hasExec := func(want string) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == want {
				return true
			}
		}
		return false
	}
	waitFor(t, app, "packages install executed", func(Snapshot) bool {
		return hasExec(`packages install --select "/usb0/zx81.fcore"`)
	})
	waitFor(t, app, "packages window refreshed after install", func(Snapshot) bool {
		return pkgLists.Load() > initialLists
	})

	// 2. fm-install on non-.fcore shows toast instead of prompt.
	app.mu.Lock()
	fmWin.Selected = 0 // manic.tzx
	app.console.desktop.prompt = nil
	app.runWindowButtonLocked(fmWin, "fm-install", now)
	toast := app.console.desktop.toast
	p = app.console.desktop.prompt
	app.mu.Unlock()
	if p != nil || toast != "Select a .fcore file first" {
		t.Fatalf("expected toast for non-.fcore, got prompt=%+v toast=%q", p, toast)
	}

	// 3. Double-clicking / openDesktopFileLocked on .fcore opens confirm prompt when writable and toasts when read-only.
	app.mu.Lock()
	app.openDesktopFileLocked("/usb0/zx81.fcore")
	p = app.console.desktop.prompt
	app.mu.Unlock()
	if p == nil || !p.ConfirmOnly || p.ExecCmd != `packages install --select "/usb0/zx81.fcore"` {
		t.Fatalf("expected openDesktopFileLocked confirm prompt, got %+v", p)
	}
	app.mu.Lock()
	app.console.desktop.prompt = nil
	app.desktopSvc.Writable = func() bool { return false }
	app.openDesktopFileLocked("/usb0/zx81.fcore")
	toast = app.console.desktop.toast
	p = app.console.desktop.prompt
	app.desktopSvc.Writable = func() bool { return true }
	app.mu.Unlock()
	if p != nil || toast != "Core install requires writable storage" {
		t.Fatalf("expected read-only toast, got prompt=%+v toast=%q", p, toast)
	}

	// 4. fm-copy on /usb0/manic.tzx pre-fills a scanned system dir (/fesdata3/games/spectrum/manic.tzx)
	// and triggers packages refresh. Unknown extensions keep the .BAK default.
	app.mu.Lock()
	fmWin.Selected = 0
	app.runWindowButtonLocked(fmWin, "fm-copy", now)
	cpPrompt := app.console.desktop.prompt
	app.mu.Unlock()
	if cpPrompt == nil || cpPrompt.Kind != "copy" || cpPrompt.Value != "/fesdata3/games/spectrum/manic.tzx" {
		t.Fatalf("expected USB game copy prefill /fesdata3/games/spectrum/manic.tzx, got %+v", cpPrompt)
	}
	app.mu.Lock()
	app.runPromptConfirmLocked(now)
	app.mu.Unlock()
	waitFor(t, app, "usb game copied and library refreshed", func(Snapshot) bool {
		copyMu.Lock()
		ok := copiedSrc == "/usb0/manic.tzx" && copiedDst == "/fesdata3/games/spectrum/manic.tzx"
		copyMu.Unlock()
		return ok && hasExec("packages refresh")
	})
	for src, want := range map[string]string{
		"/usb0/C64/games/Demo.TAP":   "/fesdata3/games/c64/Demo.TAP",
		"/smb0/Commodore 64/one.tap": "/fesdata3/games/c64/one.tap",
		"/usb0/commodore64/my.tap":   "/fesdata3/games/c64/my.tap",
		"/usb0/Spectrum/one.tap":     "/fesdata3/games/spectrum/one.tap",
		"/usb0/one.tap":              "/fesdata3/games/spectrum/one.tap",
		"/smb0/c64/other.tzx":        "/fesdata3/games/spectrum/other.tzx",
	} {
		if got, ok := defaultUSBGameCopyDest(src); !ok || got != want {
			t.Errorf("copy destination %q = %q, %t, want %q", src, got, ok, want)
		}
	}
	if got, ok := defaultUSBGameCopyDest("notes.txt"); ok || got != "" {
		t.Fatalf("expected unknown extension not to map to a games dir, got (%q, %t)", got, ok)
	}
	if got, ok := defaultUSBGameCopyDest("elite.d64"); !ok || got != "/fesdata3/games/c64/elite.d64" {
		t.Fatalf("expected .d64 to map to c64 games dir, got (%q, %t)", got, ok)
	}

	// 5. Packages window Install... and Rescan buttons work.
	pkgBtns := winToolbarButtons(pkgWin, true)
	var hasPkgInstall, hasPkgRescan bool
	for _, b := range pkgBtns {
		if b.ID == "pkg-install" {
			hasPkgInstall = true
		}
		if b.ID == "pkg-rescan" {
			hasPkgRescan = true
		}
	}
	if !hasPkgInstall || !hasPkgRescan {
		t.Fatalf("expected pkg-install and pkg-rescan buttons, got %+v", pkgBtns)
	}
	app.mu.Lock()
	app.runWindowButtonLocked(pkgWin, "pkg-install", now)
	ip := app.console.desktop.prompt
	app.mu.Unlock()
	if ip == nil || ip.Kind != "pkg-install-path" || ip.Value != "/usb0/" {
		t.Fatalf("expected pkg-install-path prompt prefilled /usb0/, got %+v", ip)
	}
	app.mu.Lock()
	app.console.desktop.prompt.Value = "/usb0/custom.fcore"
	app.runPromptConfirmLocked(now)
	cp := app.console.desktop.prompt
	app.mu.Unlock()
	if cp == nil || !cp.ConfirmOnly || cp.ExecCmd != `packages install --select "/usb0/custom.fcore"` {
		t.Fatalf("expected pkg-install confirm prompt, got %+v", cp)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "pkg-install executed", func(Snapshot) bool {
		return hasExec(`packages install --select "/usb0/custom.fcore"`)
	})

	app.mu.Lock()
	dfs.mu.Lock()
	dfs.execs = nil
	dfs.mu.Unlock()
	app.runWindowButtonLocked(pkgWin, "pkg-rescan", now)
	app.mu.Unlock()
	waitFor(t, app, "pkg-rescan executed", func(Snapshot) bool {
		return hasExec("packages refresh")
	})
}

func TestWorkbenchHardwareAudioTabAndTests(t *testing.T) {
	dfs := newFakeDesktopFS()
	svc := dfs.services()
	svc.Exec = func(_ context.Context, cmdLine string) (string, int) {
		dfs.mu.Lock()
		dfs.execs = append(dfs.execs, cmdLine)
		dfs.mu.Unlock()
		switch cmdLine {
		case "audio status":
			return "HDMI Audio48k:  true\nPR Menu FIFO:   ready (level=0/2048 full=false empty=true)\nFormat:         48000 Hz S16LE stereo\n", 0
		default:
			if strings.HasPrefix(cmdLine, "audio test ") {
				return "Played " + strings.TrimPrefix(cmdLine, "audio test ") + " stereo test (48000 Hz)\n", 0
			}
			return "ok\n", 0
		}
	}
	hasExec := func(want string) bool {
		dfs.mu.Lock()
		defer dfs.mu.Unlock()
		for _, c := range dfs.execs {
			if c == want {
				return true
			}
		}
		return false
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, rw io.ReadWriter) int {
		<-ctx.Done()
		return 0
	})
	app.SetDesktopServices(svc)
	now := time.Now()
	app.mu.Lock()
	app.openConsoleLocked(now)
	hw := app.openDesktopWindowLocked(winHardware, "")
	app.mu.Unlock()
	defer app.Stop()

	// Verify hw-audio toolbar tab exists.
	var foundTab bool
	for _, b := range winToolbarButtons(hw, true) {
		if b.ID == "hw-audio" {
			foundTab = true
			break
		}
	}
	if !foundTab {
		t.Fatalf("expected hw-audio tab in Hardware toolbar")
	}

	// Switch to Audio tab -> runs "audio status".
	app.mu.Lock()
	app.runWindowButtonLocked(hw, "hw-audio", now)
	app.mu.Unlock()
	waitFor(t, app, "audio status loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winHardware && w.Tab == "audio" {
				for _, ln := range w.Output {
					if strings.Contains(ln, "48000 Hz S16LE stereo") {
						return true
					}
				}
			}
		}
		return false
	})

	// Verify all 4 test buttons fit and execute expected shell commands.
	wantButtons := []struct{ id, cmd string }{
		{"hw-audio-left", "audio test left"},
		{"hw-audio-right", "audio test right"},
		{"hw-audio-both", "audio test both"},
		{"hw-audio-sweep", "audio test sweep"},
	}
	btns := hardwareActionButtons(hw, true)
	if len(btns) != len(wantButtons) {
		t.Fatalf("expected %d audio action buttons, got %+v", len(wantButtons), btns)
	}
	for _, wb := range wantButtons {
		var present bool
		for _, b := range btns {
			if b.ID == wb.id {
				present = true
				break
			}
		}
		if !present {
			t.Fatalf("missing button %q in %+v", wb.id, btns)
		}
		app.mu.Lock()
		app.runWindowButtonLocked(hw, wb.id, now)
		app.mu.Unlock()
		waitFor(t, app, wb.cmd, func(Snapshot) bool { return hasExec(wb.cmd) })
	}
}

func TestWorkbenchSMBMountUIAndCopyDest(t *testing.T) {
	var execMu sync.Mutex
	var execs []string
	mounted := false
	dfs := newFakeDesktopFS()
	dfs.dirs["/smb0"] = true
	dfs.files["/smb0/manic.tzx"] = make([]byte, 512)
	var copiedSrc, copiedDst string
	svc := dfs.services()
	svc.StatMounts = func(context.Context) []string {
		execMu.Lock()
		isMounted := mounted
		execMu.Unlock()
		if isMounted {
			return []string{"/ (fat32)", "/smb0 (smb)"}
		}
		return []string{"/ (fat32)"}
	}
	svc.CopyFile = func(_ context.Context, src, dst string) error {
		execMu.Lock()
		copiedSrc, copiedDst = src, dst
		execMu.Unlock()
		return nil
	}
	svc.Exec = func(_ context.Context, cmd string) (string, int) {
		execMu.Lock()
		execs = append(execs, cmd)
		defer execMu.Unlock()
		switch {
		case cmd == "smb status":
			if mounted {
				return "Mounted:     true\nPath:        /smb0\nShare:       //nas/roms\n", 0
			}
			return "Mounted:     false\nSaved:       (none)\n", 0
		case strings.HasPrefix(cmd, "smb mount"):
			mounted = true
			return "mounted //nas/roms at /smb0 (rw)\n", 0
		case cmd == "smb unmount":
			mounted = false
			return "unmounted /smb0\n", 0
		case strings.HasPrefix(cmd, "smb save"):
			return "saved //nas/roms to FES/SMB.JSON\n", 0
		case cmd == "smb clear":
			return "cleared FES/SMB.JSON\n", 0
		default:
			return "", 0
		}
	}
	hasExec := func(sub string) bool {
		execMu.Lock()
		defer execMu.Unlock()
		for _, c := range execs {
			if c == sub {
				return true
			}
		}
		return false
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
	app.SetDesktopServices(svc)
	now := time.Now()
	app.mu.Lock()
	app.openConsoleLocked(now)
	var hasSMBIcon bool
	for _, ic := range app.console.desktop.icons {
		if ic.ID == "smb0" && ic.Label == "SMB0:" {
			hasSMBIcon = true
		}
	}
	if !hasSMBIcon {
		app.mu.Unlock()
		t.Fatal("expected SMB0: desktop icon")
	}
	// Opening unmounted SMB0: redirects to Prefs -> SMB/NAS tab.
	app.runMenuActionLocked("win-files-smb0", now)
	app.mu.Unlock()
	waitFor(t, app, "prefs smb tab opened", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winPrefs && w.Tab == "smb" {
				for _, ln := range w.Output {
					if strings.Contains(ln, "Mounted:     false") {
						return true
					}
				}
			}
		}
		return false
	})

	// Check prefs-smb toolbar + action buttons.
	app.mu.Lock()
	var pw *desktopWindow
	for _, w := range app.console.desktop.windows {
		if w.Kind == winPrefs {
			pw = w
		}
	}
	if pw == nil {
		app.mu.Unlock()
		t.Fatal("expected Prefs window")
	}
	btns := prefsActionButtons(pw, true)
	wantIDs := []string{"pa-smb-mount", "pa-smb-mount-saved", "pa-smb-unmount", "pa-smb-open", "pa-smb-save", "pa-smb-clear"}
	for _, id := range wantIDs {
		found := false
		for _, b := range btns {
			if b.ID == id {
				found = true
			}
		}
		if !found {
			app.mu.Unlock()
			t.Fatalf("missing button %q in %+v", id, btns)
		}
	}
	// Mount saved -> opens /smb0 cleanly.
	app.runWindowButtonLocked(pw, "pa-smb-mount-saved", now)
	app.mu.Unlock()
	waitFor(t, app, "smb mount executed", func(Snapshot) bool { return hasExec("smb mount") })

	app.mu.Lock()
	app.runMenuActionLocked("win-files-smb0", now)
	app.mu.Unlock()
	waitFor(t, app, "smb0 files loaded", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.Kind == winFiles && w.Path == "/smb0" && len(w.Entries) == 1 {
				return true
			}
		}
		return false
	})

	// Verify fm-copy on /smb0/manic.tzx prefills scanned FESDATA3 game path.
	app.mu.Lock()
	var fw *desktopWindow
	for _, w := range app.console.desktop.windows {
		if w.Kind == winFiles && w.Path == "/smb0" {
			fw = w
		}
	}
	fw.Selected = 0
	app.runWindowButtonLocked(fw, "fm-copy", now)
	cp := app.console.desktop.prompt
	if cp == nil || cp.Kind != "copy" || cp.Value != "/fesdata3/games/spectrum/manic.tzx" {
		app.mu.Unlock()
		t.Fatalf("expected /smb0 copy prefill to /fesdata3/games/spectrum/manic.tzx, got %+v", cp)
	}
	app.runPromptConfirmLocked(now)
	app.mu.Unlock()
	waitFor(t, app, "smb0 copy completed", func(Snapshot) bool {
		execMu.Lock()
		defer execMu.Unlock()
		return copiedSrc == "/smb0/manic.tzx" && copiedDst == "/fesdata3/games/spectrum/manic.tzx"
	})
}

func TestWorkbenchFolderCopyAndSystemStorageActions(t *testing.T) {
	var mu sync.Mutex
	var execs []string
	var copiedSrc, copiedDst string
	dfs := newFakeDesktopFS()
	dfs.dirs["/smb0"] = true
	dfs.dirs["/smb0/spectrum"] = true
	dfs.files["/smb0/spectrum/manic.tzx"] = []byte("tzx")
	svc := dfs.services()
	svc.CopyFile = func(_ context.Context, src, dst string) error {
		mu.Lock()
		copiedSrc, copiedDst = src, dst
		mu.Unlock()
		return nil
	}
	svc.Exec = func(_ context.Context, cmd string) (string, int) {
		mu.Lock()
		execs = append(execs, cmd)
		mu.Unlock()
		switch cmd {
		case "df":
			return "/fesdata3 ext4 32G 2G 30G\n", 0
		case "storage status":
			return "FESDATA3:    available\nAction:      expand\nCanExpand:   true\nTemp files:  2 object(s), 1.0 MiB\n", 0
		case "storage expand":
			return "expanded FESDATA3 (action=expand)\n", 0
		case "storage cleanup":
			return "removed 2 unused staged file(s) (1.0 MiB)\n", 0
		default:
			return "", 0
		}
	}
	hasExec := func(want string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range execs {
			if c == want {
				return true
			}
		}
		return false
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
	app.SetDesktopServices(svc)
	now := time.Now()

	app.mu.Lock()
	app.openConsoleLocked(now)
	fw := app.openDesktopWindowLocked(winFiles, "/smb0")
	app.mu.Unlock()
	waitFor(t, app, "smb0 folder listed", func(s Snapshot) bool {
		for _, w := range s.Console.Desktop.Windows {
			if w.ID == fw.ID && len(w.Entries) == 1 && w.Entries[0].Name == "spectrum" && w.Entries[0].IsDir {
				return true
			}
		}
		return false
	})

	app.mu.Lock()
	fw.Selected = 0
	app.runWindowButtonLocked(fw, "fm-copy", now)
	cp := app.console.desktop.prompt
	if cp == nil || cp.Kind != "copy" || cp.Value != "/fesdata3/games/spectrum" {
		app.mu.Unlock()
		t.Fatalf("expected folder copy prefill /fesdata3/games/spectrum, got %+v", cp)
	}
	app.runPromptConfirmLocked(now)
	app.mu.Unlock()
	waitFor(t, app, "folder copy finished", func(Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return copiedSrc == "/smb0/spectrum" && copiedDst == "/fesdata3/games/spectrum"
	})
	waitFor(t, app, "packages refresh triggered", func(Snapshot) bool { return hasExec("packages refresh") })

	// System -> Storage exposes Expand & Cleanup when writable and runs confirmed commands.
	app.mu.Lock()
	sys := app.openDesktopWindowLocked(winSystem, "")
	app.loadSystemTabLocked(sys.ID, "storage")
	btns := winToolbarButtons(sys, true)
	app.mu.Unlock()
	waitFor(t, app, "storage status loaded", func(Snapshot) bool { return hasExec("storage status") })
	for _, wantID := range []string{"sys-expand", "sys-cleanup"} {
		found := false
		for _, b := range btns {
			if b.ID == wantID {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing storage toolbar button %q in %+v", wantID, btns)
		}
	}

	for _, tc := range []struct {
		btn string
		cmd string
	}{
		{"sys-expand", "storage expand"},
		{"sys-cleanup", "storage cleanup"},
	} {
		app.mu.Lock()
		app.runWindowButtonLocked(sys, tc.btn, now)
		if app.console.desktop.prompt == nil || app.console.desktop.prompt.Kind != "confirm" {
			app.mu.Unlock()
			t.Fatalf("expected confirm prompt for %s, got %+v", tc.btn, app.console.desktop.prompt)
		}
		app.runPromptConfirmLocked(now)
		app.mu.Unlock()
		waitFor(t, app, tc.cmd+" executed", func(Snapshot) bool { return hasExec(tc.cmd) })
	}
}

func TestWorkbenchBIOSCheckerAndImport(t *testing.T) {
	var mu sync.Mutex
	var execs []string
	dfs := newFakeDesktopFS()
	svc := dfs.services()
	svc.Exec = func(_ context.Context, cmd string) (string, int) {
		mu.Lock()
		execs = append(execs, cmd)
		mu.Unlock()
		switch {
		case cmd == "bios status":
			return "dc-bios   MISSING  req  /fesdata3/firmware/dc/dc_boot.bin\nSummary: 0/8 installed, 0 invalid, 8 missing\n", 0
		case cmd == "bios scan":
			return "dc-bios   /usb0/dc_boot.bin  (2.0 MiB) -> /fesdata3/firmware/dc/dc_boot.bin  [new]\nFound 1 BIOS candidate(s)\n", 0
		case cmd == "bios verify":
			return "dc-bios   MISSING   /fesdata3/firmware/dc/dc_boot.bin\n", 0
		case strings.HasPrefix(cmd, "bios import"):
			return "imported dc-bios: /usb0/dc_boot.bin -> /fesdata3/firmware/dc/dc_boot.bin\nimported 1, skipped 0, errors 0\n", 0
		default:
			return "", 0
		}
	}
	hasExec := func(want string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range execs {
			if c == want {
				return true
			}
		}
		return false
	}

	app := NewApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	app.SetLocalShell(func(ctx context.Context, _ io.ReadWriter) int { <-ctx.Done(); return 0 })
	app.SetDesktopServices(svc)
	now := time.Now()

	app.mu.Lock()
	app.openConsoleLocked(now)
	app.runMenuActionLocked("tool-bios", now)
	var sys *desktopWindow
	for _, w := range app.console.desktop.windows {
		if w.Kind == winSystem && w.Tab == "bios" {
			sys = w
		}
	}
	if sys == nil {
		app.mu.Unlock()
		t.Fatal("expected tool-bios to open System window on bios tab")
	}
	btns := winToolbarButtons(sys, true)
	app.mu.Unlock()
	waitFor(t, app, "bios status loaded", func(Snapshot) bool { return hasExec("bios status") })
	for _, wantID := range []string{"sys-bios", "sys-bios-scan", "sys-bios-verify", "sys-bios-import"} {
		found := false
		for _, b := range btns {
			if b.ID == wantID {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing BIOS toolbar button %q in %+v", wantID, btns)
		}
	}

	app.mu.Lock()
	app.runWindowButtonLocked(sys, "sys-bios-scan", now)
	app.mu.Unlock()
	waitFor(t, app, "bios scan executed", func(Snapshot) bool { return hasExec("bios scan") })

	app.mu.Lock()
	app.runWindowButtonLocked(sys, "sys-bios-verify", now)
	app.mu.Unlock()
	waitFor(t, app, "bios verify executed", func(Snapshot) bool { return hasExec("bios verify") })

	app.mu.Lock()
	app.runWindowButtonLocked(sys, "sys-bios-import", now)
	p := app.console.desktop.prompt
	if p == nil || p.Kind != "sys-exec" || p.Value != "/usb0" {
		app.mu.Unlock()
		t.Fatalf("unexpected bios import prompt: %+v", p)
	}
	app.runPromptConfirmLocked(now)
	app.mu.Unlock()
	waitFor(t, app, "bios import executed", func(Snapshot) bool { return hasExec(`bios import "/usb0"`) })
}
