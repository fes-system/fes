package tenfoot

import (
	"context"
	"image"
	"time"

	"github.com/fes-system/fes/sources/software/ui/shared"
)

// DesktopDirEntry is one directory listing entry displayed by the Workbench File Manager.
type DesktopDirEntry struct {
	Name  string
	IsDir bool
	Size  int64
}

// DesktopServices exposes bounded filesystem and shell command operations to
// the Amiga Workbench 2.0-style on-kit Desktop OS view.
type DesktopServices struct {
	Exec       func(ctx context.Context, cmdLine string) (string, int)
	Writable   func() bool
	ReadDir    func(ctx context.Context, path string) ([]DesktopDirEntry, error)
	ReadFile   func(ctx context.Context, path string, maxBytes int64) ([]byte, bool, error)
	WriteFile  func(ctx context.Context, path string, data []byte) error
	Mkdir      func(ctx context.Context, path string) error
	Remove     func(ctx context.Context, path string, recursive bool) error
	CopyFile   func(ctx context.Context, src, dst string) error
	Rename     func(ctx context.Context, oldPath, newPath string) error
	StatMounts func(ctx context.Context) []string
	SMBMounted func() bool
}

// DesktopPackageEntry is one installed core package row shown by the Packages applet.
type DesktopPackageEntry struct {
	Selected  bool
	CoreID    string
	Version   string
	PackageID string
}

// desktopWinKind selects which built-in Workbench applet a window renders.
type desktopWinKind int

const (
	winShell desktopWinKind = iota + 1
	winFiles
	winEditor
	winSystem
	winFSCheck
	winPrefs
	winPackages
	winLogs
	winImage
	winHardware
	winAbout
)

const (
	wbMenuBarH      = 24
	wbTitleBarH     = 22
	wbToolbarH      = 26
	wbStatusBarH    = 20
	wbBorder        = 3
	wbIconW         = 86
	wbIconH         = 66
	wbIconGapY      = 8
	wbIconStartX    = 14
	wbIconStartY    = wbMenuBarH + 14
	wbEditorMaxSize = 64 << 10
	wbImageMaxSize  = 2 << 20
	wbImageMaxDim   = 2048
	wbDoubleClickMS = 450
)

type wbRect struct {
	X, Y, W, H int
}

func (r wbRect) contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

type desktopMenuItem struct {
	ID       string
	Label    string
	Disabled bool
	Sep      bool
}

type desktopMenuDef struct {
	ID    string
	Label string
	Items []desktopMenuItem
}

type desktopIcon struct {
	ID    string
	Label string
	Kind  string // "drive", "shell", "system", "fsck"
	Path  string
	X, Y  int
}

type desktopPrompt struct {
	Kind        string // "mkdir", "mkfile", "rename", "copy", "delete", "unzip", "find", "log-filter", "prefs-exec", "hw-exec", "shell-cmd", "confirm"
	Title       string
	Path        string // base dir or target file
	Value       string
	Cursor      int
	ConfirmOnly bool
	ExecCmd     string
	WinID       int
	Recursive   bool
	OSK         shared.OSK
}

type desktopButton struct {
	ID    string
	Label string
	Rect  wbRect
}

type desktopWindow struct {
	ID       int
	Kind     desktopWinKind
	Title    string
	X, Y     int
	W, H     int
	Zoomed   bool
	Saved    wbRect
	Scroll   int
	Busy     bool
	Status   string
	ErrorMsg string
	ReqGen   uint64

	// File Manager fields.
	Path       string
	Entries    []DesktopDirEntry
	Selected   int
	SortBySize bool

	// Editor fields.
	FilePath    string
	Lines       []string
	RawHex      []string
	Loaded      bool
	Saving      bool
	SavePending bool
	EditRev     uint64
	HexMode     bool
	Binary      bool
	Truncated   bool
	Modified    bool
	CursorLine  int
	CursorCol   int
	HorizOff    int

	// System, Diagnostics, Prefs, Packages, and Logs fields.
	Tab      string // System: "system".."boot"; Prefs: "network", "ssh", "boot", "ntp"
	Output   []string
	CheckTag string // "Idle", "Running", "CLEAN", "ISSUES"
	Packages []DesktopPackageEntry
	RawLogs  []string
	Filter   string
	LogCmd   string
	FindMode bool

	// Image viewer & Hardware fields.
	Image       *image.RGBA
	ImgW        int
	ImgH        int
	ImgNative   bool
	TestPattern bool
}

type desktopState struct {
	initialized  bool
	screenW      int
	screenH      int
	nextWinID    int
	cursorX      int
	cursorY      int
	cursorVis    bool
	leftDown     bool
	dragWinID    int
	dragOffX     int
	dragOffY     int
	resizeWinID  int
	resizeOrigW  int
	resizeOrigH  int
	resizeStartX int
	resizeStartY int
	openMenu     string
	selectedIco  string
	icons        []desktopIcon
	windows      []*desktopWindow // back-to-front; last element is active
	prompt       *desktopPrompt
	toast        string
	toastUntil   time.Time
	writable     bool

	lastPadCmd string
	lastPadDir Command
	lastPadAt  time.Time

	lastClickAt     time.Time
	lastClickX      int
	lastClickY      int
	lastClickTarget string

	escState int
	escBuf   []byte
}

// DesktopIconSnapshot is the renderer-facing snapshot of a desktop icon.
type DesktopIconSnapshot struct {
	ID       string
	Label    string
	Kind     string
	X, Y     int
	Selected bool
}

// DesktopMenuItemSnapshot is the renderer-facing snapshot of one dropdown item.
type DesktopMenuItemSnapshot struct {
	ID       string
	Label    string
	Disabled bool
	Sep      bool
}

// DesktopMenuSnapshot is the renderer-facing snapshot of one top menu.
type DesktopMenuSnapshot struct {
	ID    string
	Label string
	Rect  wbRect
	Open  bool
	Items []DesktopMenuItemSnapshot
}

// DesktopOSKKeyRect is one clickable/focusable key cell in a Workbench prompt OSK.
type DesktopOSKKeyRect struct {
	Key  shared.OSKKey
	Rect wbRect
}

// DesktopPromptSnapshot is the renderer-facing snapshot of an inline dialog prompt.
type DesktopPromptSnapshot struct {
	Kind        string
	Title       string
	Value       string
	Cursor      int
	ConfirmOnly bool
	OSKPage     int
	OSKRows     [][]shared.OSKKey
}

// DesktopWindowSnapshot is the renderer-facing snapshot of one Workbench window.
type DesktopWindowSnapshot struct {
	ID         int
	Kind       desktopWinKind
	Title      string
	X, Y, W, H int
	Active     bool
	Zoomed     bool
	Scroll     int
	Busy       bool
	Status     string
	ErrorMsg   string

	// File Manager.
	Path       string
	Entries    []DesktopDirEntry
	Selected   int
	SortBySize bool

	// Editor.
	FilePath   string
	Lines      []string
	HexMode    bool
	Binary     bool
	Truncated  bool
	Modified   bool
	CursorLine int
	CursorCol  int
	HorizOff   int

	// System, fsck, Prefs, Packages, Logs.
	Tab      string
	Output   []string
	CheckTag string
	Packages []DesktopPackageEntry
	Filter   string
	FindMode bool

	// Image viewer & Hardware.
	Image       *image.RGBA
	ImgW        int
	ImgH        int
	ImgNative   bool
	TestPattern bool
}

// DesktopTaskbarItem is one open-window switcher pill in the top menu bar.
type DesktopTaskbarItem struct {
	WinID  int
	Label  string
	Rect   wbRect
	Active bool
}

// DesktopSnapshot is the complete renderer-facing Workbench OS state.
type DesktopSnapshot struct {
	Active       bool
	ScreenW      int
	ScreenH      int
	Writable     bool
	CursorX      int
	CursorY      int
	CursorVis    bool
	LeftDown     bool
	LastPadCmd   string
	Pads         []string
	Icons        []DesktopIconSnapshot
	Menus        []DesktopMenuSnapshot
	Taskbar      []DesktopTaskbarItem
	ExitRect     wbRect
	Windows      []DesktopWindowSnapshot
	Prompt       *DesktopPromptSnapshot
	Toast        string
	ShellRunning bool
	ShellLines   []string
	ShellRow     int
	ShellCol     int
	ShellScroll  int
}
