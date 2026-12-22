// Command fogcast-tenfoot is the native 10-foot FogCast launcher.
//
// It is a host API client. It does not talk to the target agent or
// /dev/MiSTer_cmd.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"strings"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/kitmemory"
	"github.com/fes-system/fes/sources/software/launcherconfig"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	// Kit images carry no CA roots, so without this HTTPS to the official
	// catalog fails certificate verification. Go uses these roots only when
	// the system has none.
	_ "golang.org/x/crypto/x509roots/fallback"
)

func init() {
	runtime.LockOSThread()
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "library-reload" {
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: fogcast-tenfoot library-reload")
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := tenfoot.RequestLibraryReload(ctx); err != nil {
			fmt.Fprintf(stderr, "library reload: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "library reload complete")
		return 0
	}
	if len(args) > 0 && (args[0] == "room-install" || args[0] == "room-rollback" || args[0] == "room-export") {
		return roomCommand(args, stdout, stderr)
	}
	_ = stdout
	opts, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if opts.GFX == "menu-display" || opts.GFX == "linuxfb" {
		kitmemory.SetLimit(kitmemory.Launcher)
	}
	var cpuProfile *os.File
	if opts.CPUProfile != "" {
		file, err := os.Create(opts.CPUProfile)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			file.Close()
			fmt.Fprintln(stderr, err)
			return 1
		}
		cpuProfile = file
	}
	defer func() {
		// Exclude forced heap GC and serialization from the CPU capture.
		if cpuProfile != nil {
			pprof.StopCPUProfile()
			cpuProfile.Close()
		}
		if opts.HeapProfile == "" {
			return
		}
		file, err := os.Create(opts.HeapProfile)
		if err == nil {
			runtime.GC()
			err = pprof.WriteHeapProfile(file)
			file.Close()
		}
		if err != nil {
			fmt.Fprintf(stderr, "heap profile: %v\n", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// With an explicit output path, SIGUSR1 captures the live renderer heap
	// before normal shutdown releases its textures and artwork caches.
	if opts.HeapProfile != "" {
		heapSignal := make(chan os.Signal, 1)
		signal.Notify(heapSignal, syscall.SIGUSR1)
		done := make(chan struct{})
		defer func() {
			signal.Stop(heapSignal)
			stop()
			<-done
		}()
		go func() {
			defer close(done)
			for {
				select {
				case <-ctx.Done():
					return
				case <-heapSignal:
					file, err := os.Create(opts.HeapProfile)
					if err == nil {
						runtime.GC()
						err = pprof.WriteHeapProfile(file)
						file.Close()
					}
					if err != nil {
						fmt.Fprintf(stderr, "heap profile: %v\n", err)
					}
				}
			}
		}()
	}
	if err := tenfoot.Run(ctx, opts); err != nil {
		fmt.Fprintf(stderr, "fogcast-tenfoot: %v\n", err)
		return 1
	}
	return 0
}

func parseArgs(args []string) (tenfoot.Options, error) {
	return parseArgsWithEnv(args, os.Getenv)
}

func parseArgsWithEnv(args []string, getenv func(string) string) (tenfoot.Options, error) {
	fs := flag.NewFlagSet("fogcast-tenfoot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cpuProfile := fs.String("cpu-profile", "", "write CPU pprof to this file until exit")
	heapProfile := fs.String("heap-profile", "", "write heap/allocation pprof on SIGUSR1 and at exit")
	configPath := fs.String("config", "/media/fat/fogcast/launcher.json", "provisioned launcher configuration")
	fs.String("api", "", "FogCast host API base URL")
	kitHost := fs.Bool("kit-host", false, "connect unpaired to this kit's local host")
	nativeKeyboardV2 := fs.Bool("native-keyboard-v2", false, "enable kit-local keyboard authority for an unmanaged kit host")
	fs.String("token", "", "launcher API bearer token")
	fs.String("target-id", "", "launcher API target identity")
	apiHost := fs.String("api-host", envOr("FOGCAST_API_HOST", ""), "optional HTTP Host header (loopback allowlist; -smoke defaults this when the API URL is not loopback)")
	width := fs.Int("width", 1280, "window width")
	height := fs.Int("height", 720, "window height")
	fullscreen := fs.Bool("fullscreen", false, "run fullscreen")
	smoke := fs.Bool("smoke", false, "run the automated smoke and exit")
	maxGames := fs.Int("max-games", 0, "optional catalog cap")
	timeout := fs.Duration("smoke-timeout", 45*time.Second, "smoke deadline")
	safeArea := fs.Float64("safe-area", tenfoot.DefaultSafeAreaPct, "TV overscan inset as a fraction of each edge (0-0.2)")
	layout := fs.String("layout", "grid", "sofa layout: grid, shelf, or list")
	envNoAttract := envTruthy("FOGCAST_TENFOOT_NO_ATTRACT")
	noAttract := fs.Bool("no-attract", envNoAttract, "disable attract mode")
	themeSpec := fs.String("theme", "", "classic/default, neon/arcade, sofa-dim/night, or JSON/TOML path (default classic)")
	gfxName := fs.String("gfx", envOr("TENFOOT_GFX", ""), "sdl (default), software, fpga, fpga-stub, linuxfb, or menu-display")
	fb := fs.String("fb", "/dev/fb0", "framebuffer node for -gfx linuxfb")
	input := fs.String("input", "auto", "linuxfb and menu-display inputs: auto, none, or comma-separated evdev nodes")
	menuSocket := fs.String("menu-socket", "", "runtime menu socket for -gfx menu-display")
	debugHUD := fs.Bool("debug-hud", envTruthy("FOGCAST_DEBUG_HUD"), "paint the optional corner overlay (flight, lease gen/ttl, last error)")
	roomsDir := fs.String("rooms", envOr("FOGCAST_ROOMS", ""), "room pack directory (default <config>/FogCast/rooms; embedded examples are always available)")
	home := fs.String("home", "rooms", "rooms, the only Home (accepted so older kit images that pass -home rooms still start)")
	homeRoom := fs.String("home-room", "", "room id opened at start and for Home (default tenfoot.json home_room, else FOGCAST_HOME_ROOM, else the built-in Home)")
	if err := fs.Parse(args); err != nil {
		return tenfoot.Options{}, err
	}
	if h := strings.ToLower(strings.TrimSpace(*home)); h != "" && h != "rooms" {
		return tenfoot.Options{}, fmt.Errorf("-home %q: only rooms is supported (the Library grid is gone)", *home)
	}
	var launcher launcherconfig.Config
	if c, err := launcherconfig.Load(*configPath); err == nil {
		launcher = c
	}
	apiValue := firstNonempty(flagValue(fs, "api"), getenv("FOGCAST_API"), launcher.API, hostclient.DefaultAPIBase)
	tokenValue := firstNonempty(flagValue(fs, "token"), getenv("FOGCAST_TOKEN"), launcher.Token)
	targetValue := firstNonempty(flagValue(fs, "target-id"), getenv("FOGCAST_TARGET_ID"), launcher.TargetID)
	safeAreaSet := false
	layoutSet := false
	noAttractSet := envNoAttract
	debugHUDSet := envTruthy("FOGCAST_DEBUG_HUD")
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "safe-area" {
			safeAreaSet = true
		}
		if f.Name == "layout" {
			layoutSet = true
		}
		if f.Name == "no-attract" {
			noAttractSet = true
		}
		if f.Name == "debug-hud" {
			debugHUDSet = true
		}
	})
	return tenfoot.Options{
		CPUProfile:       *cpuProfile,
		HeapProfile:      *heapProfile,
		APIBase:          apiValue,
		APIToken:         tokenValue,
		TargetID:         targetValue,
		KitHost:          *kitHost,
		NativeKeyboardV2: *nativeKeyboardV2,
		APIHost:          *apiHost,
		Width:            *width,
		Height:           *height,
		Fullscreen:       *fullscreen,
		Smoke:            *smoke,
		MaxGames:         *maxGames,
		SmokeTimeout:     *timeout,
		SafeAreaPct:      *safeArea,
		SafeAreaSet:      safeAreaSet,
		Layout:           *layout,
		LayoutSet:        layoutSet,
		NoAttract:        *noAttract,
		NoAttractSet:     noAttractSet,
		Theme:            *themeSpec,
		GFX:              *gfxName,
		Framebuffer:      *fb,
		MenuSocket:       *menuSocket,
		Input:            *input,
		DebugHUD:         *debugHUD,
		DebugHUDSet:      debugHUDSet,
		RoomsDir:         *roomsDir,
		HomeRoom:         strings.TrimSpace(*homeRoom),
	}, nil
}

func flagValue(fs *flag.FlagSet, name string) string {
	var value string
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			value = f.Value.String()
		}
	})
	return value
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func envTruthy(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
