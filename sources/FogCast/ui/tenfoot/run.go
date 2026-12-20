package tenfoot

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fmt"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/localfeed"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// Options configure the native launcher window.
type Options struct {
	// CPUProfile and HeapProfile write optional diagnostic pprof files.
	CPUProfile  string
	HeapProfile string
	APIBase     string
	APIToken    string
	TargetID    string
	// KitHost connects the kit UI to its own unpaired host API.
	KitHost bool
	// NativeKeyboardV2 opts an unmanaged kit-host into the local keyboard
	// authority path. Managed kit-host bundles select it automatically.
	NativeKeyboardV2 bool
	Width            int
	Height           int
	Fullscreen       bool
	Hidden           bool
	Smoke            bool
	MaxGames         int
	SmokeTimeout     time.Duration
	SafeAreaPct      float64
	SafeAreaSet      bool
	Layout           string
	LayoutSet        bool
	NoAttract        bool
	NoAttractSet     bool
	PrefsPath        string
	APIHost          string
	// GFX selects sdl (default), software, fpga, fpga-stub, linuxfb, or
	// menu-display. Empty falls back to TENFOOT_GFX, then sdl. linuxfb and
	// menu-display run the shared App directly without SDL. menu-display
	// submits frames to the runtime menu socket. Other alternatives use the
	// SDL window shell. fpga records FC2D, not HDMI FPGA UI.
	GFX string
	// Framebuffer is the Linux framebuffer node for -gfx linuxfb.
	// MenuSocket is the runtime menu socket for -gfx menu-display; empty
	// becomes /run/mister-runtime.sock. The menu-display backend takes no
	// kit lease and only talks to that socket; the tenfoot app keeps its
	// existing host session client and existing status reads (for example
	// the kit-lease status read). Input is auto, none, or comma-separated
	// evdev nodes.
	Framebuffer string
	MenuSocket  string
	Input       string
	// Theme is a built-in or pack name (default/classic, arcade/neon,
	// night/sofa-dim) or a JSON/TOML
	// file path. Empty is default.
	Theme string
	// DebugHUD paints the optional corner overlay (flight, lease gen/ttl,
	// last error). Off by default. -debug-hud, tenfoot.json debug_hud, or
	// FOGCAST_DEBUG_HUD.
	DebugHUD    bool
	DebugHUDSet bool
	// RoomsDir holds room packs (one directory per room with room.toml).
	// Empty falls back to tenfoot.json rooms_dir, FOGCAST_ROOMS, then
	// <config>/FogCast/rooms.
	RoomsDir string
	// Home is "library" or "rooms": the screen shown at start. Empty falls
	// back to tenfoot.json home, then library.
	Home    string
	HomeSet bool
	// HomeRoom is a room id opened as the root room at start and for Home
	// when Home is rooms. Empty falls back to tenfoot.json home_room, then
	// FOGCAST_HOME_ROOM. On menu-display, a rooms home that is still empty
	// uses Installed cores, including after Settings switches Home to rooms.
	// A missing or invalid id falls back to the picker.
	HomeRoom string
	// ReducedMotion skips decorative room animation. Empty falls back to
	// FOGCAST_TENFOOT_REDUCED_MOTION / FOGCAST_REDUCED_MOTION, then
	// tenfoot.json reduced_motion.
	ReducedMotion    bool
	ReducedMotionSet bool
	// MenuSounds plays short move, confirm, and back blips through HDMI menu
	// audio (off by default). Empty falls back to tenfoot.json menu_sounds.
	MenuSounds    bool
	MenuSoundsSet bool
	// Surround draws the TV surround around a running machine on kit HDMI,
	// from tenfoot.json surround. It defaults on.
	Surround            bool
	PcMidiSynth         bool
	PcMidiSynthExplicit bool
	DisplayModes      bool
	DisplayResolution string
	DisplayRefresh    string
	CpuHdmiMode       string
	CpuHdmiCRT        string
	CpuHdmiScale      string
	Overrides         SettingsOverrides
	// AllCores lists cores outside the v1 release. It is also set by
	// FOGCAST_TENFOOT_ALL_CORES or tenfoot.json all_cores.
	AllCores bool
	// KitName is the saved kit name (tenfoot.json kit_name).
	KitName string
	// ThemesDir overrides the installed theme pack directory.
	ThemesDir string
	// UpdateChannel selects stable, experimental, or nightly catalog feeds.
	UpdateChannel string
	// CatalogSourcesPath overrides catalog-sources.json for remote Catalog v2 feeds.
	CatalogSourcesPath string
	// CatalogCacheDir overrides the signed Catalog v2 index and blob cache directory.
	CatalogCacheDir string
	// CatalogFolderSearchRoots overrides local directories scanned for
	// suggested game folders after catalog core installs (primarily for tests).
	CatalogFolderSearchRoots []string
}

// RoomInstallDirectory resolves the same room directory as the running launcher.
func RoomInstallDirectory() string { return (Options{}).normalized().RoomsDir }

func defaultRoomsDir(prefsPath string) string {
	if strings.TrimSpace(prefsPath) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(prefsPath), "rooms")
}

func (o Options) prefsPath() string {
	if strings.TrimSpace(o.PrefsPath) != "" {
		return o.PrefsPath
	}
	return defaultPrefsPath()
}

func (o Options) normalized() Options {
	if strings.TrimSpace(o.APIBase) == "" {
		o.APIBase = hostclient.DefaultAPIBase
	}
	if o.Width <= 0 {
		o.Width = 1280
	}
	if o.Height <= 0 {
		o.Height = 720
	}
	if o.MaxGames <= 0 {
		o.MaxGames = defaultMaxGames
	}
	if o.Smoke && o.SmokeTimeout <= 0 {
		o.SmokeTimeout = 45 * time.Second
	}
	if o.Smoke {
		o.Hidden = true
		o.NoAttract = true
		o.NoAttractSet = true
		if o.MaxGames > 400 {
			o.MaxGames = 400
		}
		o.APIHost = smokeAPIHost(o.APIBase, o.APIHost)
	} else {
		o.APIHost = strings.TrimSpace(o.APIHost)
	}
	prefs, prefsErr := loadTenfootPrefs(o.prefsPath())
	if !o.SafeAreaSet {
		if pct, ok := parseSafeAreaEnv(os.Getenv("FOGCAST_TENFOOT_SAFE_AREA")); ok {
			o.SafeAreaPct = pct
			o.SafeAreaSet = true
		}
	}
	if !o.SafeAreaSet && prefsErr == nil {
		o.SafeAreaPct = prefs.SafeAreaPct
		o.SafeAreaSet = true
	}
	if !o.SafeAreaSet {
		o.SafeAreaPct = DefaultSafeAreaPct
	}
	o.SafeAreaPct = clampSafeAreaPct(o.SafeAreaPct)
	if !o.LayoutSet && prefsErr == nil {
		o.Layout = prefs.Layout
	}
	o.Layout = parseLayout(o.Layout).String()
	if envTruthy(os.Getenv("FOGCAST_TENFOOT_NO_ATTRACT")) {
		o.NoAttract = true
		o.NoAttractSet = true
	}
	if !o.NoAttractSet && prefsErr == nil && !prefsAttractEnabled(prefs) {
		o.NoAttract = true
	}
	if strings.TrimSpace(o.GFX) == "" {
		o.GFX = strings.TrimSpace(os.Getenv("TENFOOT_GFX"))
	}
	if strings.TrimSpace(o.MenuSocket) == "" {
		o.MenuSocket = defaultMenuSocket
	}
	if strings.TrimSpace(o.Theme) == "" && prefsErr == nil {
		o.Theme = strings.TrimSpace(prefs.Theme)
	}
	if strings.TrimSpace(o.Theme) == "" {
		o.Theme = strings.TrimSpace(os.Getenv("FOGCAST_THEME"))
	}
	if strings.TrimSpace(o.Theme) == "" {
		// The late-90s look is the default; the warm cover-grid look stays
		// in Settings as "default".
		o.Theme = theme.NameRetro
	}
	if envTruthy(os.Getenv("FOGCAST_DEBUG_HUD")) {
		o.DebugHUD = true
		o.DebugHUDSet = true
	}
	if !o.DebugHUDSet && prefsErr == nil && prefs.DebugHUD {
		o.DebugHUD = true
	}
	if strings.TrimSpace(o.RoomsDir) == "" && prefsErr == nil {
		o.RoomsDir = strings.TrimSpace(prefs.RoomsDir)
	}
	if strings.TrimSpace(o.RoomsDir) == "" {
		o.RoomsDir = strings.TrimSpace(os.Getenv("FOGCAST_ROOMS"))
	}
	if strings.TrimSpace(o.RoomsDir) == "" {
		o.RoomsDir = defaultRoomsDir(o.prefsPath())
	}
	if strings.TrimSpace(o.ThemesDir) == "" && prefsErr == nil {
		o.ThemesDir = strings.TrimSpace(prefs.ThemesDir)
	}
	if strings.TrimSpace(o.ThemesDir) == "" {
		o.ThemesDir = strings.TrimSpace(os.Getenv("FOGCAST_THEMES"))
	}
	if strings.TrimSpace(o.ThemesDir) == "" && strings.TrimSpace(o.prefsPath()) != "" {
		o.ThemesDir = filepath.Join(filepath.Dir(o.prefsPath()), "themes")
	}
	if strings.TrimSpace(o.UpdateChannel) == "" && prefsErr == nil {
		o.UpdateChannel = strings.TrimSpace(prefs.UpdateChannel)
	}
	o.UpdateChannel = normalizeUpdateChannel(o.UpdateChannel)
	if !o.HomeSet && prefsErr == nil {
		if _, ok := parseHomePref(prefs.Home); ok {
			o.Home = strings.ToLower(strings.TrimSpace(prefs.Home))
		}
	}
	if rooms, ok := parseHomePref(o.Home); ok {
		o.Home = homePrefValue(rooms)
	} else {
		o.Home = homePrefValue(false)
	}
	o.HomeRoom = strings.TrimSpace(o.HomeRoom)
	if o.HomeRoom == "" && prefsErr == nil {
		o.HomeRoom = strings.TrimSpace(prefs.HomeRoom)
	}
	if o.HomeRoom == "" {
		o.HomeRoom = strings.TrimSpace(os.Getenv("FOGCAST_HOME_ROOM"))
	}
	o.HomeRoom = menuDisplayDefaultHome(o.GFX, o.Home, o.HomeRoom)
	if envTruthy(os.Getenv("FOGCAST_TENFOOT_REDUCED_MOTION")) || envTruthy(os.Getenv("FOGCAST_REDUCED_MOTION")) {
		o.ReducedMotion = true
		o.ReducedMotionSet = true
	}
	if !o.ReducedMotionSet && prefsErr == nil {
		o.ReducedMotion = prefs.ReducedMotion
	}
	if !o.MenuSoundsSet && prefsErr == nil {
		o.MenuSounds = prefs.MenuSounds
	}
	o.Surround = prefsErr != nil || prefs.Surround == nil || *prefs.Surround
	o.PcMidiSynthExplicit = prefsErr == nil && prefs.PcMidiSynth != nil
	o.PcMidiSynth = prefsErr != nil || prefs.PcMidiSynth == nil || *prefs.PcMidiSynth
	o.DisplayModes = o.DisplayModes || envTruthy(os.Getenv("FOGCAST_TENFOOT_EXPERIMENTAL_DISPLAY_MODES"))
	if prefsErr == nil {
		o.DisplayResolution = normalizeDisplayResolution(prefs.DisplayResolution)
		o.DisplayRefresh = normalizeDisplayRefresh(prefs.DisplayRefresh)
		o.CpuHdmiMode = normalizeCpuHdmiMode(prefs.CpuHdmiMode)
		o.CpuHdmiCRT = normalizeCpuHdmiCRT(prefs.CpuHdmiCRT)
		o.CpuHdmiScale = normalizeCpuHdmiScale(prefs.CpuHdmiScale)
		o.Overrides = prefs.Overrides.Clone()
	} else {
		o.DisplayResolution = "auto"
		o.DisplayRefresh = "auto"
		o.CpuHdmiMode = "beam"
		o.CpuHdmiCRT = "none"
		o.CpuHdmiScale = "bilinear"
	}
	o.AllCores = o.AllCores || envTruthy(os.Getenv("FOGCAST_TENFOOT_ALL_CORES")) || prefsErr == nil && prefs.AllCores
	o.DisplayModes = o.DisplayModes || envTruthy(os.Getenv("FOGCAST_TENFOOT_EXPERIMENTAL_DISPLAY_MODES"))
	if prefsErr == nil {
		o.KitName = normalizeKitName(prefs.KitName)
	}
	return o
}

// defaultHomeID is the GAMES / SYSTEMS Home a kit opens by default.
const defaultHomeID = "example.home"

// builtinHomeRoom reports the built-in Home room: the root that Back keeps
// on screen and that a kit inventory change refreshes in place.
func builtinHomeRoom(id string) bool {
	return id == defaultHomeID
}

// menuDisplayDefaultHome returns the GAMES / SYSTEMS Home when a
// menu-display rooms home has no selected room. A selected room, Library
// home, and every other backend stay as given.
func menuDisplayDefaultHome(gfxName, home, homeRoom string) string {
	homeRoom = strings.TrimSpace(homeRoom)
	if homeRoom != "" || home != "rooms" {
		return homeRoom
	}
	backend, err := gfx.ParseBackend(gfxName)
	if err != nil || backend != gfx.BackendMenuDisplay {
		return homeRoom
	}
	return defaultHomeID
}

// loadRoomIndex discovers room packs for opts, merging the embedded
// examples first so a user pack with the same id wins.
func loadRoomIndex(opts Options) (*rooms.Index, error) {
	packs, err := rooms.LoadDir(opts.RoomsDir)
	if err != nil {
		return rooms.NewIndex(rooms.Examples()), err
	}
	return rooms.NewIndex(rooms.Examples(), packs), nil
}

func (o Options) attractForced() bool {
	return o.NoAttract && o.NoAttractSet
}

func envTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Managed kit-host bundles always select the same authority protocol as the
// managed agent. Explicit false flags cannot create a mixed-protocol launch.
// Unmanaged and paired-host defaults are unchanged.
func managedNativeKeyboardOptions(opts Options, managed string) Options {
	if opts.KitHost && managed == "1" {
		opts.NativeKeyboardV2 = true
	}
	return opts
}

// Smoke and explicitly disabled input need no local input connection.
func nativeKeyboardInputEnabled(opts Options) bool {
	return opts.NativeKeyboardV2 && !opts.Smoke && strings.TrimSpace(opts.Input) != "none"
}

// Run starts the native launcher. SDL3 builds use the window backend.
func Run(ctx context.Context, opts Options) error {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = managedNativeKeyboardOptions(opts.normalized(), os.Getenv("FES_SOFTWARE_MANAGED"))
	if opts.NativeKeyboardV2 && !opts.KitHost {
		return errors.New("native keyboard v2 requires kit-host mode")
	}
	backend, err := gfx.ParseBackend(opts.GFX)
	if err != nil {
		return err
	}
	switch backend {
	case gfx.BackendLinuxFB:
		return runFramebuffer(ctx, opts)
	case gfx.BackendMenuDisplay:
		return runMenuDisplay(ctx, opts)
	default:
		return runWindow(ctx, opts)
	}
}

const defaultMenuSocket = "/run/mister-runtime.sock"

// sizedOptions forces the UI to the device's pixel geometry. linuxfb uses the
// framebuffer mode; menu-display is fixed at the runtime's 1280×720 panel.
func sizedOptions(opts Options, dev interface{ Config() gfx.FBConfig }) Options {
	cfg := dev.Config()
	opts.Width, opts.Height = cfg.Width, cfg.Height
	return opts
}

// configuredApp keeps application setup identical across native display backends.
func configuredApp(opts Options) (*App, error) {
	var auth *http.Client
	if !opts.KitHost {
		auth = launcherHTTPClient(opts.APIToken, opts.TargetID)
	}
	app := NewApp(NewClient(opts.APIBase, auth).withAPIHost(opts.APIHost), opts.Width, opts.Height, opts.MaxGames)
	app.kitHost = opts.KitHost
	app.managedKitSoftware = opts.KitHost && os.Getenv("FES_SOFTWARE_MANAGED") == "1"
	app.kitV2InputDisabled = opts.KitHost && opts.NativeKeyboardV2 && !nativeKeyboardInputEnabled(opts)
	backend, err := gfx.ParseBackend(opts.GFX)
	if err != nil {
		return nil, err
	}
	// Every window backend uses SDL's aggregate keyboard state. It cannot
	// supply the per-device snapshot required by kit-local delegation.
	app.kitLocalKeyboardUnavailable = opts.KitHost && backend != gfx.BackendLinuxFB && backend != gfx.BackendMenuDisplay
	if opts.KitHost {
		app.kitMenuStartedAt = time.Now()
		// A prior UI process may have exited while a host session kept the
		// display. Wait for the host's first session read before presenting.
		app.hostPresentsPaused = true
		app.hostAwaitStatus = true
	}
	app.SetThemesDir(opts.ThemesDir)
	app.SetUpdateChannel(opts.UpdateChannel)
	look, err := theme.ResolveWithDir(opts.ThemesDir, opts.Theme)
	if err != nil {
		return nil, fmt.Errorf("theme: %w", err)
	}
	app.SetTheme(look)
	if strings.TrimSpace(opts.Theme) != "" {
		app.mu.Lock()
		app.themeSpec = strings.TrimSpace(opts.Theme)
		app.mu.Unlock()
	}
	roomIndex, roomErr := loadRoomIndex(opts)
	if roomErr != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: %v\n", roomErr)
	}
	app.SetRooms(roomIndex, opts.RoomsDir)
	homeRooms, _ := parseHomePref(opts.Home)
	app.SetHomeRooms(homeRooms)
	app.SetHomeRoom(opts.HomeRoom)
	// Settings applies the menu-display Installed cores default from this
	// backend when Home later changes to rooms.
	app.gfxBackend = opts.GFX
	app.SetDebugHUD(opts.DebugHUD)
	app.SetPrefsPath(opts.prefsPath())
	app.SetLayout(parseLayout(opts.Layout))
	app.SetSafeAreaPct(opts.SafeAreaPct)
	app.SetReducedMotion(opts.ReducedMotion)
	app.SetMenuSounds(opts.MenuSounds)
	app.SetSurround(opts.Surround)
	app.SetPcMidiSynth(opts.PcMidiSynth)
	app.mu.Lock()
	app.pcMidiSynthExplicit = opts.PcMidiSynthExplicit
	app.mu.Unlock()
	app.SetDisplayModesEnabled(opts.DisplayModes)
	app.SetDisplayResolution(opts.DisplayResolution)
	app.SetDisplayRefresh(opts.DisplayRefresh)
	app.SetCpuHdmiMode(opts.CpuHdmiMode)
	app.SetCpuHdmiCRT(opts.CpuHdmiCRT)
	app.SetCpuHdmiScale(opts.CpuHdmiScale)
	app.mu.Lock()
	app.settingsOverrides = opts.Overrides.Clone()
	app.mu.Unlock()
	app.SetAllCores(opts.AllCores)
	if prefs := opts.prefsPath(); prefs != "" {
		app.coreInfo = coreinfo.New(filepath.Join(filepath.Dir(prefs), "core-info"))
	}
	app.ConfigureAttract(opts.NoAttract, opts.attractForced())
	app.configureCatalogService(opts)
	// menu-display is the kit entry.
	if backend, err := gfx.ParseBackend(opts.GFX); err == nil && backend == gfx.BackendMenuDisplay {
		// A rooms Home on the kit opens first-run setup until it is
		// finished or skipped.
		app.SetFirstRun(homeRooms)
		targetID := opts.TargetID
		if opts.KitHost {
			targetID = ""
		}
		app.SetKitDisplay(targetID)
		app.SetKitName(opts.KitName)
		if !opts.KitHost {
			app.EnableKitLocal()
		}

	}
	// Window and framebuffer kit hosts need the input feed without inventing
	// a menu-display plane or changing the host window's room behavior.
	if opts.KitHost {
		if backend == gfx.BackendMenuDisplay {
			app.EnableKitHost()
		} else if nativeKeyboardInputEnabled(opts) {
			app.SetKitLocal(nil, localfeed.New(localfeed.DefaultSocket, nil))
		}
	}

	return app, nil
}
