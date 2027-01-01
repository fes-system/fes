package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/internal/sessiondisplayipc"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/storage"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"github.com/fes-system/fes/sources/software/ui/localfeed"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

const (
	coverWorkers              = 6
	prefetchRows              = 2
	maxInflight               = 8
	coverJobBuffer            = 128
	searchDebounce            = 280 * time.Millisecond
	presentationRetryMin      = 400 * time.Millisecond
	presentationRetryMax      = 8 * time.Second
	sessionPollInterval       = time.Second
	kitMenuReadinessLogPeriod = 10 * time.Second
	shellLeaseReleaseAttempts = 3
)

const sessionDisplayUnavailableNotice = "HDMI controls unavailable. Back returns to play."

type coverPhase int

const (
	coverIdle coverPhase = iota
	coverPresentation
	coverArtwork
	coverReady
	coverMissing
	coverFailed
)

type coverSlot struct {
	phase      coverPhase
	handle     string
	image      *image.RGBA
	message    string
	detailTry  int
	detailNext time.Time
}

type workKind int

const (
	workPresentation workKind = iota
	workArtwork
	workScreenshot
)

type pendingWork struct {
	item workItem
	key  string
}

type workItem struct {
	kind    workKind
	gameID  string
	handle  string
	gen     int
	shotGen int
}

type workResult struct {
	kind          workKind
	gameID        string
	handle        string
	image         *image.RGBA
	err           error
	missing       bool
	state         string
	year          string
	genre         string
	summary       string
	studio        string
	players       string
	screenshotIDs []string
	attribution   string
	gen           int
	shotGen       int
}

// App owns catalog, focus, async covers, and host launch. SDL stays out.
type App struct {
	directMedia             sessiondisplayipc.DirectMedia
	driveManager            *storage.Manager
	localDrives, hostDrives []storage.Drive
	// gamesMounts names the mounts of network shares and USB games drives, by path.
	gamesMounts   map[string]string
	driveRootsGen int
	driveSettings driveSettingsState

	coreLibrary coreLibraryState
	client      *Client
	ctx         context.Context
	cancel      context.CancelFunc

	mu                      sync.Mutex
	screen                  Screen
	covers                  map[string]*coverSlot
	inflight                map[string]workKind
	status                  string
	statusLeaseRefusal      bool
	launchLeaseRefusal      bool
	launch                  LaunchSnapshot
	launchPackageID         string // pending Workshop package selection retained for retry
	launchExpectedPackageID string
	gamepads                int
	keyboards               int
	mice                    int
	affinity                affinityTracker
	// padPrompts holds each attached pad's hint glyphs by input ID.
	padPrompts map[int]PadPrompts
	// lostPadPrompts is the glyphs in use when the last pad detached.
	lostPadPrompts PadPrompts
	// pads is the kit's attached pads by input ID, and padDown the physical
	// buttons each is holding.
	pads    map[int]PadInfo
	padDown map[int]map[remoteinput.Code]bool
	// padProfiles is the saved profiles by GUID, read on first use.
	// padProfilesUnread is a preferences file that could not be read, so a
	// save would lose what it holds.
	padProfiles       map[string]inputmap.Profile
	padProfilesUnread bool
	// padPlayers is the player chosen for a pad by PadInfo.ID, read with
	// padProfiles.
	padPlayers           map[string]int
	padProfileGen        uint64
	padStateGen          uint64 // room.pads() changes: attach, leave, press, release, save
	controllers          controllersState
	repeat               Repeater
	theme                theme.Theme
	themeSpec            string
	themesDir            string
	installedThemes      []theme.InstalledTheme
	themeRevertActive    bool
	themeRevertDeadline  time.Time
	themeRevertPrevTheme theme.Theme
	themeRevertPrevSpec  string
	lastTickAt           time.Time
	updateChannel        string
	catalogSvc           rooms.CatalogService
	catalogSourcesSvc    CatalogSourcesService
	catalogClose         func() error
	catalogSetChannel    func(string)
	// kitSoftware, kitSoftwareView and the flags beside it back the Settings
	// row for kit software from the catalog.
	kitSoftware         kitSoftwareService
	kitSoftwareView     kitSoftwareView
	kitSoftwareHaveView bool
	kitSoftwareLoading  bool
	kitSoftwareBusy     bool
	kitSoftwareErr      string
	// kitSoftwareLine and osImageLine are those rows' updates as last put on
	// the status line. The Updated flags say this launcher started on newer
	// FES software or a newer system image than the one before it;
	// runningSoftware and runningImage name what it runs on.
	kitSoftwareLine                    string
	osImageLine                        string
	kitSoftwareUpdated, osImageUpdated bool
	// systemUpdateGen counts finished installs of either, so an answer asked
	// for before one does not undo what it left.
	systemUpdateGen               int
	runningSoftware, runningImage string
	// osImage and the fields beside it back the Settings row for the OS
	// image from the catalog and the idle rule that applies it.
	osImage          OSImageService
	osImageView      OSImageView
	osImageHaveView  bool
	osImageLoading   bool
	osImageBusy      bool
	osImageErr       string
	osImageLastGame  time.Time
	osImageStartedAt time.Time
	thumbCache       ArtworkThumbCache
	jobs             chan workItem
	results          chan workResult

	details                   map[string]shared.FocusDetail
	shots                     map[string]*shotSlot
	shotIDs                   map[string][]string
	detailOpen                bool
	detailRemoveID            string
	detailRemoveError         string
	detailRemoveBusy          bool
	detailRemoveGeneration    uint64
	carouselIndex             int
	shotGen                   int
	shotCtx                   context.Context
	shotCancel                context.CancelFunc
	settingsOpen              bool
	settingsScopeChanged      bool
	settingsIndex             int
	settingsScopeFocus        bool
	settingsGen               int
	settingsWriteGen          int
	settingsPatchSeq          int
	settingsAppliedSeq        int
	settingsLoading           bool
	settingsBusy              bool
	settingsHydrated          bool
	settingsStatus            string
	settingsDraftIdle         int
	settingsDraftRegions      []string
	settingsDraftTarget       string
	settingsDraftTargets      []settingsTargetDraft
	settingsTargetsDirty      bool
	settingsDraftLibraries    []hostclient.LibraryRoot
	settingsLibrariesDirty    bool
	settingsFromRoom   bool
	settingsFoldersChanged    bool
	settingsPendingResumeSeq  int
	settingsPendingScanResume bool
	settingsScan              hostclient.LibraryScanStatus
	settingsScanReqSeq        uint64
	settingsScanAppliedSeq    uint64
	settingsScanInFlight      bool
	settingsScanQueued        bool
	settingsScanPollAt        time.Time
	settingsPlaces            settingsPlacesState
	background                backgroundWork
	settingsFolderSystems     []string // Settings › Games folders shows these systems alone
	gamesPlacesSystems        []string // the same, while the games screen is open from there
	gamesPlacesFromRoom       bool
	settingsFocusSystem       string // a room's Change folder, focused once the folders arrive
	gamesPlacesFromSettings   bool   // the games screen came from Settings › Games folders
	// settingsFolderOpen is the games folder whose choices (Change folder,
	// System, Remove) show under it in Settings › Games folders: its index
	// plus one, 0 for none. gamesPlacesReplace is the folder the games
	// screen is picking a new place for (Change folder), or nil.
	settingsFolderOpen    int
	gamesPlacesReplace    *hostclient.LibraryRoot
	gamesPlacesPick       string // "bios" while that screen is Settings › Firmware's BIOS folder picker
	settingsRegionIndex   int
	settingsOSKKind       settingsOSKKind
	settingsOSKIndex      int
	settingsOSKIsAdd      bool
	settingsOSKField      shared.TextField
	hostSettings          hostclient.LibrarySettings
	attractPrefEnabled    bool
	attractForcedOff      bool
	hold                  HoldGate
	session               hostclient.SessionResult
	playingSetupSession   hostclient.SessionResult
	playingSetupCoreID    string
	playingSetupPending   bool
	playingSetupRequest   uint64
	playingSetupCancel    context.CancelFunc
	playingSetupRoom      *rooms.Instance
	sessionTitle          string
	resolvedSessionTitle  string
	resolvedSessionGameID string
	sessionTitlePending   bool
	sessionTitleRequest   uint64
	sessionTitleNext      time.Time
	// retainedIdleLease is set when this shell's Soft-stop kept an idle kit
	// grant, and when a kit Select+Start release failed while that grant may
	// still be renewing. A later active or relaunched play does not clear it:
	// another target's grant can still be retained. Shell exit and Release
	// kit are the global idle release. A bound Select+Start drops only the
	// captured target, so those exits leave
	// every other retained grant tracked. B/Back does not release.
	retainedIdleLease    bool
	retainedIdleTargets  map[string]struct{}
	retainedIdleUnscoped bool
	leaseReleaseBusy     bool
	// stopResponseLost is a Soft-stop whose transport failed after the host
	// may already have retained the grant. Shell exit reconciles it.
	stopResponseLost bool
	// stopWait is closed when the in-flight Soft-stop goroutine returns.
	stopWait              chan struct{}
	sessionGen            int
	sessionFetchSequence  uint64
	sessionFetchApplied   uint64
	sessionFetchExhausted bool
	healthFetchSequence   uint64
	healthFetchApplied    uint64
	healthFetchExhausted  bool
	healthObservedAt      time.Time
	stopPhase             string
	stopExpected          hostclient.SessionResult
	// stopReleasesLease is the kit Select+Start completed exit. A retry of
	// that stop keeps releasing. Rooms B/Back leaves it false. Session
	// change clears it so the next stop captures the new play on its own.
	stopReleasesLease bool
	// stopRetryIdleRelease is a Select+Start whose cleanup reached idle and
	// then failed to release the grant. The host rejects the captured play
	// once idle, so Retry Stop posts the idle-grant release instead.
	stopRetryIdleRelease bool
	// stopCaptured is a Select+Start or Soft-stop queued while input was
	// busy. stopExpected is the play from chord time, not from the flush.
	stopCaptured      bool
	stopMessage       string
	gpuParked         bool
	sessionKick       chan struct{}
	health            hostclient.HealthResult
	healthHave        bool
	hostUnreachable   bool
	inputBusy         bool
	inputAction       string
	inputMessage      string
	stopQueued        bool
	retryStopLock     bool
	retryStopHint     string
	retryStopCode     string
	sessionEvents     []hostclient.SessionEvent
	sessionEventAfter uint64
	flightID          string
	lastNavKey        string
	// workGen and workCtx scope cover, presentation and screenshot work.
	// Parking the menu for play replaces both, so work queued before the
	// park is dropped and its requests are cancelled.
	workGen                int
	workCtx                context.Context
	workCancel             context.CancelFunc
	debugHUD               bool
	kitLease               KitLeaseStatus
	kitLeaseHave           bool
	localKeyboardUncertain bool
	developmentRBFPath     string
	devLoadPhase           string
	devLoadMessage         string

	roomsIndex       *rooms.Index
	roomsDir         string
	homeRoom         string
	reducedMotion    bool
	menuSounds       bool
	menuAudio        MenuAudioPlayer
	pendingMenuSound MenuSoundKind
	allCores         bool // cores outside the v1 release are listed
	// coreInfo holds installed cores' catalog entries; release scope comes
	// from there. Nil when Tenfoot has no preferences directory.
	coreInfo            *coreinfo.Store
	room                *rooms.Instance
	roomBudget          rooms.Budget
	roomStack           []*rooms.Instance
	roomFrame           rooms.Frame
	roomErr             string
	roomStartup         roomStartup
	homeRecovery        homeRecovery
	roomWasParked       bool
	roomDuringPlay      bool
	padGuideOpen        bool
	padGuideID          int
	mediaControlsDirect bool
	roomSessionNotice   string
	// roomAnswer and roomHeld are the last press on the room: what the
	// launcher said back, and a Confirm waiting for its item to be checked.
	roomAnswer roomAnswer
	roomHeld   heldConfirm
	// frameTrace records frame timings on the kit display loop (nil elsewhere).
	frameTrace *frameTrace
	// frameLua is the room Step from the Tick in progress. Tick clears it,
	// and only a Step that actually ran this iteration fills it again.
	frameLua                 rooms.StepTiming
	menuDisplay              *gfx.MenuDisplay
	nativeSessionDisplay     bool
	nativeSessionPicture     func() image.Rectangle
	runningMachineModel      func(string, string, uint64) (uint16, bool)
	programming              programmingMode
	guestKeyboard            GuestKeyboard
	guestKeyTap              func(context.Context, string, uint64, uint8, uint8) error
	guestKeyCancel           context.CancelFunc
	guestKeyWait             <-chan struct{}
	sessionDisplayBusy       bool
	sessionDisplayNonHandoff bool
	sessionDisplay           protocol.SessionDisplay
	displayIPC               bool
	displayIPCFailure        <-chan error
	displayShuttingDown      bool
	displayShutdownClose     bool
	displayOutbound          bool
	displayOutboundWait      chan struct{}
	displaySurroundOverride  *bool
	displayFrameRequest      uint64
	displayFrameSeq          uint64
	displayStartupFenced     bool
	startupFrameVerify       func(context.Context) error
	startupFrameCheck        <-chan error
	startupFrameNextCheck    time.Time
	sessionDisplayUncertain  bool
	surround, surroundFailed bool
	pcMidiSynth              bool
	pcMidiSynthExplicit      bool
	pcMidiSyncRunning        bool
	pcMidiSyncDesired        bool
	displayModesEnabled      bool
	displayRefresh           string
	displayRefreshRevertAt   time.Time
	displayRefreshSet        DisplayRefreshSetter
	displayRefreshBusy       bool
	displayRefreshApplied    string
	displayRefreshFailed     string
	displayRefreshRetryAt    time.Time
	displayEDIDRead          DisplayEDIDReader
	displayEDIDBusy          bool
	displayEDIDAt            time.Time
	displayLacks50           bool
	displayEDIDSeen          string
	settingsOverrides        SettingsOverrides
	coreProfiles             coreOptionsPanel
	settingsScopeKind        SettingsScopeKind
	settingsScopeSystem      string
	settingsScopeGame        string
	cpuHdmiMode              string
	cpuHdmiCRT               string
	cpuHdmiScale             string
	cpuHdmiAppliedKey        string
	cpuHdmiBusy              bool
	cpuHdmiResync            bool
	cpuHdmiFailed            bool
	sessionDisplayEpoch      uint64
	sessionDisplayBinding    hostclient.SessionResult
	sessionDisplayWait       chan struct{}
	playKeyHeld              map[physicalPlayKey]bool
	playKeySuppressed        map[physicalPlayKey]bool
	playKeyAdmitted          map[physicalPlayKey]playHIDKey
	playKeyPendingRelease    map[physicalPlayKey]playHIDKey
	playPadHeld              map[padKey]remoteinput.Event
	playPadSuppressed        map[padKey]bool
	playPadPair              chordPairs
	playPadChordSince        time.Time
	playPadChordFired        bool
	playPadSetupSince        [localControllerPorts]time.Time
	playHIDHeld              map[playHIDKey]remoteinput.Event
	playMice                 map[int]*playMouse
	playHIDTail              chan struct{}
	playHIDContext           context.Context
	playHIDCancel            context.CancelFunc
	playHIDEpoch             uint64
	playHIDPending           int
	roomCoverSem             chan struct{}
	roomDetail               hostclient.Game
	ndsSetup                 *ndsSetup
	roomChoiceOpen           bool
	roomChoiceIndex          int
	roomChoice               []hostclient.Game
	roomPicks                map[string]string
	firmwarePickerOpen       bool
	// pickerLibrariesAt is when a file picker last read the host's games
	// folders (refreshPickerLibrariesLocked).
	pickerLibrariesAt      time.Time
	firmwareCard           firmwareCardState
	firmwareCardSeen       map[string]bool
	setup                  setupState  // first-run setup (setup.go)
	setupPairingBusy       atomic.Bool // a setup Bluetooth pairing call runs
	firmwarePickerAtRoots  bool
	firmwarePickerBusy     bool
	firmwarePickerIndex    int
	firmwarePickerGen      int
	firmwarePickerPath     string
	firmwarePickerStatus   string
	firmwarePickerRows     []FirmwarePickerRow
	firmwarePickerGame     hostclient.Game
	tapePickerOpen         bool
	tapePickerAtSlots      bool
	tapePickerAtRoots      bool
	tapePickerBusy         bool
	tapePickerOpenedDirect bool
	// diskChangeBusy is a Next disk in flight, from the core screen or Shift+F12.
	diskChangeBusy bool
	// diskNotice is what Shift+F12 did, shown over the machine picture until
	// diskNoticeUntil.
	diskNotice         string
	diskNoticeUntil    time.Time
	tapePickerUnit     uint8
	tapePickerSlots    map[uint8]*tapePickerSlotState
	tapePickerIndex    int
	tapePickerGen      int
	tapePickerPath     string
	tapePickerStatus   string
	tapePickerRows     []TapePickerRow
	tapePickerSession  hostclient.SessionResult
	tapePickerStarters []hostclient.HardwareTape
	// tapePickerSet is the running game's disk set as picker rows.
	tapePickerSet []TapePickerRow

	// A bounded, root-requested test observation may defer the surround for
	// this exact play session. It never changes the saved user preference.
	diagnosticSurroundSession hostclient.SessionResult
	diagnosticSurroundUntil   time.Time

	safeAreaPct        float64
	prefsPath          string
	preferenceStore    PreferenceStore
	prefsWriteWarned   bool
	attractDisabled    bool
	attractIdle        time.Duration
	attractCycle       time.Duration
	attractIdleSeconds int
	attractIdleReady   bool
	attractIdleAt      time.Time
	attractIdleRefresh time.Duration
	attractTried       map[string]bool
	lastInput          time.Time
	// userInputAt is the last real input. lastInput also moves when attract
	// has nothing to show, so idle rules that must not run while someone is
	// at the kit read this instead.
	userInputAt        time.Time
	attractActive      bool
	attractItems       []hostclient.AttractItem
	attractIndex       int
	attractImage       *image.RGBA
	attractHandle      string
	attractTitle       string
	attractLoading     bool
	attractGen         int
	attractCycleAt     time.Time
	attractResults     chan attractResult
	openAttractVideo   func(context.Context, *Client, string) (attractPlayer, error)
	openAttractCached  func(path string) (attractPlayer, error)
	attractPlayer      attractPlayer
	attractVideo       bool
	attractEnded       bool
	attractFrameSeq    int
	attractVideoPath   string
	attractClosed      bool
	attractMediaCancel context.CancelFunc

	nds                *ndsPreview
	lastNDSCapture     ndsCapture
	ndsUnfocused       bool
	previewGen         int
	previewCancel      context.CancelFunc
	previewLive        bool
	previewUnavailable bool
	previewImage       *image.RGBA
	previewSeq         int
	previewFails       int
	previewNext        time.Time

	localCores         rooms.LocalCores
	localShell         LocalShell
	desktopSvc         DesktopServices
	console            consoleState
	nativeLocalOnly    bool
	kitHost            bool
	managedKitSoftware bool
	// powerAction is the restart or shutdown under way, "" for none.
	powerAction        string
	kitV2InputDisabled bool
	// SDL cannot obtain authoritative held-key state per physical keyboard.
	// This gates only the kit-local delegated HID keyboard route.
	kitLocalKeyboardUnavailable bool
	// The v2 latch is set only by the eventual acknowledged authority path.
	// It stays set through quarantine; zero-value App does not enable v2.
	delegatedV2Active         bool
	nativeKeyboardQuarantined bool
	nativeKeyboardClosing     bool
	nativeGuest               nativeGuestLifecycle
	nativeGuestBinding        nativeGuestBinding
	nativeGuestQueueEpoch     uint64
	// True from native pad-only promotion until a correlated recovery proves
	// that exact connection's local non-HID source has drained.
	nativePadRetiring                 bool
	nativePadRetirementEpoch          uint64
	nativePadRetirementBinding        padOnlyAuthority
	nativeMappedPad                   nativeMappedPadLedger
	nativePadConnectionFence          *localfeed.PadWriteFence
	nativePadMappingFence             *localfeed.PadWriteFence
	nativePadDeviceFences             map[localhid.DeviceID]*localfeed.PadWriteFence
	nativePadDeviceBlocked            map[localhid.DeviceID]bool
	nativePadMappingFenced            bool
	nativeGuestSnapshotAllowed        bool
	nativeGuestSnapshotDeclined       bool // this generation has no usable keyboard; pads and mice keep the connection
	nativeGuestBeginRequest           *localhid.Request
	nativeKeyboardGeneration          uint64
	nativeKeyboardGenerationExhausted bool
	nativeKeyboardWake                chan struct{}
	nativeUIOnlyInFlight              uint32
	nativeUIRaw                       nativeKeyboardUIRawLedger
	nativeUIActionNext                uint64
	nativeUIActions                   map[uint64]nativeKeyboardUIAction
	kitHostPreparing                  bool
	kitHostPrepare                    PrepareSnapshot // what kitHostPreparing prepares
	hostLaunchPending                 func()
	hostPresentsPaused                bool
	hostAwaitStatus                   bool
	sessionObservation                uint64
	sessionObservedAt                 time.Time
	sessionRuntimeInputRetained       bool      // session.RuntimeInput kept from an earlier read of the same play
	sessionRuntimeInputReportedAt     time.Time // request start of the last session read that reported it
	sessionReadyWrittenAt             time.Time
	kitMenuStartedAt                  time.Time
	kitMenuSessionSeen                bool
	kitMenuSessionState               string
	kitMenuSessionHTTPStatus          int
	kitMenuSessionError               string
	kitMenuHealthSeen                 bool
	kitMenuHealthError                string
	kitMenuReadyLogf                  func(string, ...any)
	kitMenuReadyLogKey                string
	kitMenuReadyLogAt                 time.Time
	localFeed                         localPadSender
	localInstallKnown                 bool
	localInstalled                    map[string]string // core id -> selected package id
	localCartridges                   map[string]string // core id -> package, for cores that boot one cartridge
	localInstalledAt                  time.Time         // when localInstalled was read
	localUses                         localCoreUses     // what installed cores use, for Settings rows only some need
	localInstallGen                   uint64
	localInstallCancel                context.CancelFunc

	// settingsSection is the open Settings section; "" is the section list.
	settingsSection string
	// settingsConfirm is the row waiting for a second Select (factory-reset).
	settingsConfirm string
	// settingsWired is the kit's wired link, read as Settings or Network opens.
	settingsWired string
	// network is the kit's wired address choice in Settings › Network.
	network settingsNetworkState
	// coreOptions is the running MiSTer port's menu, shown by Settings → Core settings.
	coreOptions settingsCoreOptionsState
	// machineSettings is the same section while no game runs.
	machineSettings machineSettingsPanel
	// storage is the host library storage shown by Settings → Storage.
	storage settingsStorageState
	// settingsFirmware is the host's bundled firmware for Settings › Firmware.
	settingsFirmware settingsFirmware
	// biosFiles is the inventory from the Linux host or the local FesOS card.
	biosFiles  biosFilesState
	nativeBIOS NativeBIOSStore
	// Settings › Updates live snapshot, Update all compatible, and custom sources wizard.
	updatesSnap             rooms.CatalogSnapshot
	updatesHaveSnap         bool
	updatesLoading          bool
	updatesRefreshDone      chan struct{}
	updatesErr              string
	updatesGen              int
	updatesBulkBusy         bool
	updatesFollowedAt       time.Time
	updateRun               updateRun
	catalogSourceDraftLabel string
	catalogSourceDraftURL   string
	// bluetooth is the optional local Bluetooth stack for Settings › Bluetooth.
	bluetooth BluetoothController
	// bluetoothPairing is set while a pairing window opened in Settings runs.
	bluetoothPairing *bluetoothPairRun
	// padPorts is the optional local controller port reassignment hook for Settings › Controllers.
	padPorts PlayerPortController
	// padPortCount is how many players padPorts can assign.
	padPortCount int
	// kitDisplay is the kit's own menu display; kitID is its target ID.
	kitDisplay       bool
	kitID            string
	kitWiredStatusFn func() string
	kitDefaultNameFn func() string
	// kitName is the name Settings › About saves; empty shows kitDefaultName.
	// kitShown is the name rooms read (room.kit_name) without a.mu.
	kitName  string
	kitShown atomic.Value
	// setupShown is what room.setup_status() reads without a.mu.
	setupShown atomic.Value
	// dev is the kit's developer mode; devShown is what room.dev_mode() reads
	// without a.mu.
	dev      devModeState
	devShown atomic.Value
}

// SetTheme installs the sofa look. Zero Theme is Default.
func (a *App) SetTheme(th theme.Theme) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.theme = th.Complete()
	if strings.TrimSpace(a.themeSpec) == "" || strings.TrimSpace(th.Name) != "" {
		a.themeSpec = a.theme.Name
	}
}

func (a *App) SetThemesDir(dir string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.themesDir = strings.TrimSpace(dir)
}

// SetInstalledThemes registers preloaded custom theme packs (for platforms
// without a direct kernel VFS mount under ThemesDir).
func (a *App) SetInstalledThemes(items []theme.InstalledTheme) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	copied := make([]theme.InstalledTheme, len(items))
	copy(copied, items)
	a.installedThemes = copied
}

func (a *App) listInstalledThemesLocked() []theme.InstalledTheme {
	byID := make(map[string]theme.InstalledTheme, len(a.installedThemes))
	for _, it := range a.installedThemes {
		id := strings.ToLower(strings.TrimSpace(it.ID))
		if id != "" {
			byID[id] = it
		}
	}
	if a.themesDir != "" {
		if installed, err := theme.ListInstalled(a.themesDir); err == nil {
			for _, it := range installed {
				id := strings.ToLower(strings.TrimSpace(it.ID))
				if id != "" {
					byID[id] = it
				}
			}
		}
	}
	out := make([]theme.InstalledTheme, 0, len(byID))
	for _, it := range byID {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (a *App) resolveThemeLocked(spec string) (theme.Theme, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed != "" {
		if a.themesDir != "" {
			if installed, err := theme.ListInstalled(a.themesDir); err == nil {
				for _, it := range installed {
					if strings.EqualFold(it.ID, trimmed) {
						return it.Theme.Complete(), nil
					}
				}
			}
		}
		for _, it := range a.installedThemes {
			if strings.EqualFold(it.ID, trimmed) {
				return it.Theme.Complete(), nil
			}
		}
	}
	return theme.ResolveWithDir(a.themesDir, spec)
}

// ArtworkThumbCache stores pre-scaled decoded artwork by handle and box bounds.
type ArtworkThumbCache interface {
	Get(handle string, maxW, maxH int) (*image.RGBA, bool)
	Put(handle string, maxW, maxH int, src image.Image) (*image.RGBA, error)
}

func (a *App) SetThumbCache(cache ArtworkThumbCache) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.thumbCache = cache
}

func (a *App) thumbCacheValue() ArtworkThumbCache {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.thumbCache
}

// CatalogSourceInfo describes a configured Catalog v2 feed without importing corecatalog.
type CatalogSourceInfo struct {
	ID           string
	Label        string
	BaseURL      string
	Channel      string
	PublicKeyHex string
	Official     bool
	Enabled      bool
	Error        string
}

// CatalogSourcesService manages configured Catalog v2 sources at runtime.
type CatalogSourcesService interface {
	ListSources() []CatalogSourceInfo
	AddSource(src CatalogSourceInfo) error
	SetSourceEnabled(id string, enabled bool) error
	RemoveSource(id string) error
}

func (a *App) SetCatalogService(svc rooms.CatalogService) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.catalogSvc = svc
}

func (a *App) SetCatalogSourcesService(svc CatalogSourcesService) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.catalogSourcesSvc = svc
}

// SetCatalogChannelSetter registers a callback invoked when the user switches
// the update channel in Settings or First-Run Setup.
func (a *App) SetCatalogChannelSetter(fn func(string)) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.catalogSetChannel = fn
}

// ActiveThemeName returns the active theme spec or built-in theme name.
func (a *App) ActiveThemeName() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if spec := strings.TrimSpace(a.themeSpec); spec != "" {
		return spec
	}
	return a.theme.Name
}

// ActiveRoomID returns the currently open room ID, or "".
func (a *App) ActiveRoomID() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.room == nil {
		return ""
	}
	return a.room.ID()
}

// ApplyThemeBySpec resolves spec and previews it as the active theme.
func (a *App) ApplyThemeBySpec(spec string) error {
	if a == nil {
		return errors.New("tenfoot app is nil")
	}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return errors.New("theme name is required")
	}
	a.mu.Lock()
	th, err := a.resolveThemeLocked(spec)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	a.applyThemePreviewLocked(th, spec, a.clockNowLocked())
	a.mu.Unlock()
	return nil
}

// UpdateChannel is the channel Settings selects: stable, experimental or
// nightly.
func (a *App) UpdateChannel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return normalizeUpdateChannel(a.updateChannel)
}

func (a *App) SetUpdateChannel(ch string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.updateChannel = normalizeUpdateChannel(ch)
}

// padProfile reads the profile tenfoot.json saves for a pad's GUID: the
// zero Profile when there is none. The input layer reads it as the pad
// attaches, and again when Settings › Controllers changes a profile.
func (a *App) padProfile(guid string) (inputmap.Profile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.preferenceStore == nil && a.prefsPath == "" {
		return inputmap.Profile{}, nil
	}
	prefs, err := a.readPreferencesLocked()
	if errors.Is(err, fs.ErrNotExist) {
		return inputmap.Profile{}, nil
	}
	if err != nil {
		return inputmap.Profile{}, fmt.Errorf("%s: %w", a.preferenceSourceLocked(), err)
	}
	return prefs.Controllers[guid], nil
}

// coreReleased reports whether the default (not "all cores") view lists a
// core: its recorded catalog entry puts it in a planned release, or says it is
// installed. A core with no entry is held back. An app with no catalog store (no preferences
// directory, or a TamaGo card staged with no core records) cannot know, so it
// lists every core.
func (a *App) coreReleased(coreID string) bool {
	if a.coreInfo == nil {
		return true
	}
	return a.coreInfo.Listed(coreID)
}

// SetCoreRecords gives an app with no catalog client (TamaGo) the verified
// catalog entries its host staged beside the cores. Names, families, release
// scope and presentation then come from them as on a Linux kit, and a core
// with no record is held back, even when the set is empty. nil (the card has
// no records file) keeps no store, so the app lists every core. Call before
// Start.
func (a *App) SetCoreRecords(records []corecatalog.CoreRecord) {
	if records == nil {
		return
	}
	a.mu.Lock()
	a.coreInfo = coreinfo.FromRecords(records)
	a.mu.Unlock()
}

// NewApp builds a launcher model bound to the host API client.
func NewApp(client *Client, width, height int) *App {
	if client == nil {
		client = NewClient("", nil)
	}
	screen := Screen{}
	screen.Layout(width, height)
	return &App{
		setup:              setupState{step: -1},
		client:             client,
		screen:             screen,
		covers:             map[string]*coverSlot{},
		inflight:           map[string]workKind{},
		status:             "connecting to host API",
		launch:             LaunchSnapshot{Phase: "idle"},
		jobs:               make(chan workItem, coverJobBuffer),
		results:            make(chan workResult, coverJobBuffer),
		details:            map[string]shared.FocusDetail{},
		shots:              map[string]*shotSlot{},
		shotIDs:            map[string][]string{},
		sessionKick:        make(chan struct{}, 1),
		nativeKeyboardWake: make(chan struct{}, 1),
		stopPhase:          "idle",
		displayRefresh:     displayRefresh60,
		cpuHdmiMode:        "beam",
		cpuHdmiCRT:         "none",
		cpuHdmiScale:       "bilinear",
		pcMidiSynth:        true,
		attractPrefEnabled: true,
		attractIdle:        attractIdleDuration(defaultAttractIdleSeconds),
		attractCycle:       defaultAttractCycle,
		attractResults:     make(chan attractResult, 4),
	}
}

// Start opens Home and runs the background workers.
func (a *App) Start(parent context.Context) {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	a.ctx = ctx
	a.cancel = cancel
	a.lastInput = time.Now()
	a.userInputAt = a.lastInput
	if a.kitHost && a.kitMenuStartedAt.IsZero() {
		a.kitMenuStartedAt = time.Now()
	}
	if a.pcMidiSynthExplicit {
		a.syncPcMidiSynthAsyncLocked(a.pcMidiSynth)
	}
	if !a.roomDuringPlay {
		a.showHomeLocked()
	}
	a.mu.Unlock()
	for i := 0; i < coverWorkers; i++ {
		go a.worker(ctx)
	}
	go a.loadEditionPreferences(ctx)
	go a.pollSession(ctx)
	go a.pollKitMenuReadiness(ctx)
	go a.hydrateAttractIdle(ctx)
}

// Stop waits for an in-flight Soft-stop, releases an idle lease this shell
// retained, then cancels background work.
func (a *App) Stop() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.displayShuttingDown = true
	keyDone := a.guestKeyWait
	a.closeGuestKeyboardLocked()
	done := a.stopWait
	displayDone := a.sessionDisplayWait
	outboundDone := a.displayOutboundWait
	a.mu.Unlock()
	if keyDone != nil {
		<-keyDone
	}
	if done != nil {
		<-done
	}
	if displayDone != nil {
		<-displayDone
	}
	if outboundDone != nil {
		<-outboundDone
	}
	a.mu.Lock()
	a.displayShutdownClose = true
	a.mu.Unlock()
	a.returnSessionDisplayOnExit()
	a.mu.Lock()
	a.displayShutdownClose = false
	displayDone = a.sessionDisplayWait
	a.mu.Unlock()
	if displayDone != nil {
		<-displayDone
	}
	a.releaseOwnedIdleLease()
	a.mu.Lock()
	a.hideAttractLocked()
	a.stopPreviewLocked()
	a.cancelPlayHIDLocked()
	a.closeConsoleLocked()
	a.closeAllRoomsLocked()
	a.attractClosed = true
	feed := a.localFeed
	a.localFeed = nil
	installCancel := a.localInstallCancel
	a.localInstallCancel = nil
	catalogClose := a.catalogClose
	a.catalogClose = nil
	cancel := a.cancel
	a.mu.Unlock()
	if catalogClose != nil {
		_ = catalogClose()
	}
	if installCancel != nil {
		installCancel()
	}
	if feed != nil {
		feed.Close()
	}
	if cancel != nil {
		cancel()
	}
	a.drainAttractResults()
}

// Affinity reports the device that currently owns sofa hints and focus.
func (a *App) Affinity() Affinity {
	if a == nil {
		return Affinity{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.affinity.current
}
