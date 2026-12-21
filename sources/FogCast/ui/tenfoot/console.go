package tenfoot

import (
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LocalShell runs an interactive console session over rw until exit or ctx cancellation.
type LocalShell func(ctx context.Context, rw io.ReadWriter) int

const (
	consoleCols       = 74
	consoleRows       = 30
	consoleScrollback = 200
	consoleInputCap   = 4096
)

// ConsoleSnapshot is the renderer-facing state of the on-screen local shell / Workbench Desktop.
type ConsoleSnapshot struct {
	Open         bool
	Running      bool
	Lines        []string
	CursorRow    int
	CursorCol    int
	ScrollOffset int
	Desktop      DesktopSnapshot
}

type consoleState struct {
	open         bool
	running      bool
	gen          uint64
	cancel       context.CancelFunc
	io           *consoleIO
	screen       *termScreen
	scrollOffset int
	desktop      desktopState
}

type consoleIO struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	closed bool
	screen *termScreen
}

func newConsoleIO(screen *termScreen) *consoleIO {
	c := &consoleIO{screen: screen}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *consoleIO) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.buf) == 0 && !c.closed {
		c.cond.Wait()
	}
	if len(c.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	if len(c.buf) == 0 {
		c.buf = c.buf[:0]
	}
	return n, nil
}

func (c *consoleIO) Write(p []byte) (int, error) {
	if c.screen == nil {
		return len(p), nil
	}
	return c.screen.Write(p)
}

func (c *consoleIO) feed(b []byte) {
	if len(b) == 0 {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	avail := consoleInputCap - len(c.buf)
	if avail > 0 {
		if len(b) > avail {
			b = b[:avail]
		}
		c.buf = append(c.buf, b...)
		c.cond.Signal()
	}
	c.mu.Unlock()
}

func (c *consoleIO) close() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

type termScreen struct {
	mu        sync.Mutex
	cols      int
	rows      int
	scrollMax int
	lines     [][]byte
	row       int
	col       int
	escState  int
	escBuf    []byte
}

func newTermScreen(cols, rows, scrollMax int) *termScreen {
	t := &termScreen{
		cols:      cols,
		rows:      rows,
		scrollMax: scrollMax,
	}
	t.resetLocked()
	return t
}

func (t *termScreen) resetLocked() {
	t.lines = make([][]byte, 1)
	t.lines[0] = make([]byte, t.cols)
	for i := range t.lines[0] {
		t.lines[0][i] = ' '
	}
	t.row = 0
	t.col = 0
}

func (t *termScreen) clearLineTailLocked(row, fromCol int) {
	if row < 0 || row >= len(t.lines) {
		return
	}
	if fromCol < 0 {
		fromCol = 0
	}
	for i := fromCol; i < t.cols; i++ {
		t.lines[row][i] = ' '
	}
}

func (t *termScreen) newBlankLine() []byte {
	line := make([]byte, t.cols)
	for i := range line {
		line[i] = ' '
	}
	return line
}

func (t *termScreen) newlineLocked() {
	t.row++
	if t.row >= len(t.lines) {
		t.lines = append(t.lines, t.newBlankLine())
		maxLines := t.rows + t.scrollMax
		if len(t.lines) > maxLines {
			drop := len(t.lines) - maxLines
			copy(t.lines, t.lines[drop:])
			t.lines = t.lines[:maxLines]
			t.row -= drop
			if t.row < 0 {
				t.row = 0
			}
		}
	}
}

func (t *termScreen) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range p {
		if t.escState == 1 {
			if b == '[' {
				t.escState = 2
				t.escBuf = t.escBuf[:0]
			} else {
				t.escState = 0
			}
			continue
		}
		if t.escState == 2 {
			if b >= 0x40 && b <= 0x7e {
				t.handleCSILocked(b, string(t.escBuf))
				t.escState = 0
				t.escBuf = t.escBuf[:0]
			} else if len(t.escBuf) < 16 {
				t.escBuf = append(t.escBuf, b)
			} else {
				t.escState = 0
				t.escBuf = t.escBuf[:0]
			}
			continue
		}
		switch b {
		case 0x1b:
			t.escState = 1
		case '\r':
			t.col = 0
		case '\n':
			t.newlineLocked()
		case '\b':
			if t.col > 0 {
				t.col--
			}
		case '\t':
			next := ((t.col / 8) + 1) * 8
			if next >= t.cols {
				next = t.cols - 1
			}
			t.col = next
		default:
			if b >= 0x20 && b <= 0x7e {
				if t.col >= t.cols {
					t.col = 0
					t.newlineLocked()
				}
				t.lines[t.row][t.col] = b
				t.col++
			}
		}
	}
	return len(p), nil
}

func (t *termScreen) handleCSILocked(final byte, param string) {
	n := 1
	if param != "" {
		if parsed, err := strconv.Atoi(param); err == nil {
			n = parsed
		}
	}
	switch final {
	case 'K':
		t.clearLineTailLocked(t.row, t.col)
	case 'C':
		if n < 1 {
			n = 1
		}
		t.col += n
		if t.col >= t.cols {
			t.col = t.cols - 1
		}
	case 'D':
		if n < 1 {
			n = 1
		}
		t.col -= n
		if t.col < 0 {
			t.col = 0
		}
	case 'J':
		if param == "2" {
			t.resetLocked()
		}
	case 'H':
		if len(t.lines) > t.rows {
			t.row = len(t.lines) - t.rows
		} else {
			t.row = 0
		}
		t.col = 0
	}
}

func (t *termScreen) snapshot(scrollOffset int) (lines []string, cursorRow, cursorCol, clampedScroll int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	total := len(t.lines)
	maxScroll := 0
	if total > t.rows {
		maxScroll = total - t.rows
	}
	if scrollOffset < 0 {
		scrollOffset = 0
	}
	if scrollOffset > maxScroll {
		scrollOffset = maxScroll
	}
	end := total - scrollOffset
	start := end - t.rows
	if start < 0 {
		start = 0
	}
	lines = make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lines = append(lines, strings.TrimRight(string(t.lines[i]), " "))
	}
	cursorRow = t.row - start
	cursorCol = t.col
	if cursorCol >= t.cols {
		cursorCol = t.cols - 1
	}
	if cursorRow < 0 || cursorRow >= t.rows {
		cursorRow = -1
	}
	return lines, cursorRow, cursorCol, scrollOffset
}

func (t *termScreen) maxScroll() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.lines) <= t.rows {
		return 0
	}
	return len(t.lines) - t.rows
}

// SetLocalShell registers the local on-screen shell handler used by the
// Utilities tile, Settings > Diagnostics, and Ctrl-Alt-T.
func (a *App) SetLocalShell(fn LocalShell) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.localShell = fn
	a.mu.Unlock()
}

// ConsoleOpen reports whether the on-screen local shell overlay is active.
func (a *App) ConsoleOpen() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.console.open
}

// OpenConsole opens the on-screen local shell overlay when configured and idle.
func (a *App) OpenConsole(now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noteActivityLocked(now)
	a.openConsoleLocked(now)
}

func (a *App) openConsoleLocked(now time.Time) {
	if a.localShell == nil {
		a.status = "Local shell is not available."
		return
	}
	if a.sessionStopOfferedLocked() {
		a.status = "Stop the running machine before opening the system shell."
		return
	}
	if a.console.open {
		return
	}
	a.settingsOpen = false
	a.closeRoomOverlaysLocked()
	a.closeFiltersLocked()
	a.closeCollectionOverlaysLocked()
	a.searchOpen = false
	a.noteActivityLocked(now)

	screen := newTermScreen(consoleCols, consoleRows, consoleScrollback)
	a.console.gen++
	a.console.open = true
	a.console.running = false
	a.console.cancel = nil
	a.console.io = nil
	a.console.screen = screen
	a.console.scrollOffset = 0
	a.initDesktopLocked(now)
}

func (a *App) startLocalShellLocked() {
	if a.localShell == nil {
		return
	}
	screen := a.console.screen
	if screen == nil {
		screen = newTermScreen(consoleCols, consoleRows, consoleScrollback)
		a.console.screen = screen
	}
	cio := newConsoleIO(screen)
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)
	gen := a.console.gen
	a.console.running = true
	a.console.cancel = cancel
	a.console.io = cio
	a.console.scrollOffset = 0
	fn := a.localShell

	go func() {
		defer func() {
			cancel()
			cio.close()
			a.mu.Lock()
			if a.console.gen == gen && a.console.io == cio {
				a.console.running = false
				a.console.cancel = nil
				a.console.io = nil
				for _, w := range a.console.desktop.windows {
					if w.Kind == winShell {
						a.closeDesktopWindowLocked(w.ID)
						break
					}
				}
				if len(a.console.desktop.windows) == 0 {
					a.console.open = false
					a.console.desktop.initialized = false
				}
			}
			a.mu.Unlock()
		}()
		_ = fn(ctx, cio)
	}()
}

// CloseConsole closes the on-screen local shell overlay and stops its session.
func (a *App) CloseConsole(now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noteActivityLocked(now)
	a.closeConsoleLocked()
}

func (a *App) closeConsoleLocked() {
	if !a.console.open && a.console.cancel == nil && a.console.io == nil {
		return
	}
	cancel := a.console.cancel
	cio := a.console.io
	a.console.gen++
	a.console.open = false
	a.console.running = false
	a.console.cancel = nil
	a.console.io = nil
	a.console.scrollOffset = 0
	a.console.desktop.initialized = false
	a.console.desktop.windows = nil
	a.console.desktop.prompt = nil
	a.console.desktop.openMenu = ""
	a.console.desktop.dragWinID = 0
	a.console.desktop.leftDown = false
	if cancel != nil {
		cancel()
	}
	if cio != nil {
		cio.close()
	}
}

// FeedConsoleBytes forwards raw terminal bytes to the active Workbench focus
// target (inline prompt, Text Editor, File Manager, or Shell terminal).
func (a *App) FeedConsoleBytes(b []byte, now time.Time) {
	if a == nil || len(b) == 0 {
		return
	}
	a.mu.Lock()
	a.noteActivityLocked(now)
	if !a.console.open {
		a.mu.Unlock()
		return
	}
	shellFeed := a.routeDesktopBytesLocked(b, now)
	cio := a.console.io
	a.mu.Unlock()
	if len(shellFeed) > 0 && cio != nil {
		cio.feed(shellFeed)
	}
}

func (a *App) scrollConsoleLocked(delta int) {
	if a.console.screen == nil {
		return
	}
	next := a.console.scrollOffset + delta
	maxS := a.console.screen.maxScroll()
	if next < 0 {
		next = 0
	}
	if next > maxS {
		next = maxS
	}
	a.console.scrollOffset = next
}

func (a *App) consoleSnapshotLocked() ConsoleSnapshot {
	if !a.console.open || a.console.screen == nil {
		return ConsoleSnapshot{}
	}
	lines, crow, ccol, scroll := a.console.screen.snapshot(a.console.scrollOffset)
	a.console.scrollOffset = scroll
	return ConsoleSnapshot{
		Open:         true,
		Running:      a.console.running,
		Lines:        lines,
		CursorRow:    crow,
		CursorCol:    ccol,
		ScrollOffset: scroll,
		Desktop:      a.desktopSnapshotLocked(time.Now()),
	}
}
