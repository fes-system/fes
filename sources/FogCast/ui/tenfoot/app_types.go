package tenfoot

import (
	"image"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// LaunchSnapshot is the current host launch attempt.
type LaunchSnapshot struct {
	ndsRetry *hostclient.Game // retry must reopen the same edition, with a fresh digest
	// kitHostRetry is the start whose preparation failed: retry prepares it again.
	kitHostRetry *kitHostStart
	// roomGame is the room's game when Play was pressed. A room that rereads
	// behind the launch box can move its selection; retry still starts this.
	roomGame     string
	resolving    bool // idle only while a resolved game is handed to the start
	GameID       string
	Title        string // the game's title, as Play started it
	Phase        string
	Message      string
	HTTPStatus   int
	State        string
	ErrorCode    string
	ErrorMessage string
	StartedAt    time.Time
}

// SessionSnapshot is the live host session from GET /api/v1/session (and launch/stop).
type SessionSnapshot struct {
	State             string
	Notice            string // Local guidance for a recognized session notice.
	Chrome            string
	GameID            string
	Title             string
	System            string
	CartridgeSwap     bool // The linked cartridge can be changed by a new load.
	Execution         string
	Media             string
	InputState        string
	InputHint         string
	InputBusy         bool
	Progress          string
	Stopping          bool
	RetryStop         bool
	RetryHint         string
	RetryCode         string
	LaunchLocked      bool
	Events            []string
	DevelopmentActive bool
	DevelopmentState  string
	Diagnostic        bool
	LoadTape          bool // Live removable-media support, separate from ROM-linked cartridge swaps.
	ControlsNotice    string
	ControlsOpen      bool
	MediaSelector     bool // The kit session plane is available for direct media controls.
	// KeypadSelect keeps Select with a keypad machine; Guide opens controls.
	KeypadSelect bool
	// SelectHold gives the machine Select too; held alone it opens controls.
	SelectHold          bool
	KeyboardHID         bool // The running core receives physical Escape and Backspace.
	KeyboardUnavailable bool // This kit window cannot safely delegate a physical keyboard.
	HardwareRoom        bool
}

// KitLeaseSnapshot is status-only kit ownership from GET /v1/kit/lease.
type KitLeaseSnapshot struct {
	Line        string
	State       string
	Owner       string
	Purpose     string
	Generation  string
	Expires     string
	Reason      string
	Unreachable bool
}

// HealthSnapshot is kit/host reachability from GET /api/v1/health.
type HealthSnapshot struct {
	HostUnreachable bool
	Ready           bool
	TargetReachable bool
	TargetReady     bool
	Line            string
	Connection      hostclient.TargetConnection
}

// Snapshot is a frame-loop readable copy of launcher state.
type Snapshot struct {
	Screen Screen
	Status string
	// PowerAction is the restart or shutdown that covers the menu, or "".
	PowerAction string
	Covers      map[string]*image.RGBA
	Launch      LaunchSnapshot
	LaunchBIOS  string // system whose files can be added over this launch error
	Prepare     PrepareSnapshot
	Gamepads    int
	Keyboards   int
	Mice        int
	Affinity    InputKind
	AffinityID  int
	// Prompts draws pad button words as the glyphs of the pad in use, or of
	// the last one used. Nil, before any pad, keeps the words.
	Prompts     PadPrompts
	FocusDetail shared.FocusDetail
	// DetailPlay is the focused title's classified play destination: the
	// same readiness, reason and Confirm the launcher acts on.
	DetailPlay rooms.Destination
	// KitPlay is the kit state Library rows, cover cells and the header
	// classify with, the same as Details and Confirm.
	KitPlay             kitPlayState
	Controllers         ControllersSnapshot
	PadGuide            PadGuideSnapshot
	Session             SessionSnapshot
	GPUParked           bool
	Surround            SurroundSnapshot
	Programming         ProgrammingKeyboard
	GuestKeyboard       GuestKeyboard
	Attract             AttractSnapshot
	SafeAreaPct         float64
	Settings            SettingsSnapshot
	Background          BackgroundWorkSnapshot
	OSK                 shared.OSKSnapshot
	Health              HealthSnapshot
	KitLease            KitLeaseSnapshot
	Detail              DetailSnapshot
	Screenshots         map[string]*image.RGBA
	Preview             PreviewSnapshot
	Theme               theme.Theme
	DebugHUD            DebugHUDSnapshot
	Console             ConsoleSnapshot
	Room                RoomSnapshot
	Storage             FirmwarePickerSnapshot
	CoreLibrary         FirmwarePickerSnapshot
	FirmwarePicker      FirmwarePickerSnapshot
	FirmwareCard        FirmwareCardSnapshot
	TapePicker          TapePickerSnapshot
	ReducedMotion       bool
	MenuSounds          bool
	HostPresentsPaused  bool
	HostLateAdopt       bool
	sessionObservation  uint64
	displayFrameRequest uint64
}

// DebugHUDSnapshot is the optional corner overlay (off by default).
type DebugHUDSnapshot struct {
	Enabled bool
	Lines   []string
}
