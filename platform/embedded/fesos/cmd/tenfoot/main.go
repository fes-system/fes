//go:build tamago

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"runtime"
	"strconv"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/adv7513"
	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/audiotap"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/board"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/platform/embedded/fesos/modelbackend"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/ota"
	"github.com/fes-system/fes/platform/embedded/fesos/psci"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/platform/embedded/fesos/sshd"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/targethttp"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

type bootConfig struct {
	Model                   bool     `json:"model"`
	APIURL                  string   `json:"api_url"`
	APIHost                 string   `json:"api_host"`
	Input                   string   `json:"input"`
	AgentPort               uint16   `json:"agent_port"`
	AgentTargetID           string   `json:"agent_target_id"`
	AgentToken              string   `json:"agent_token"`
	AgentOpen               bool     `json:"agent_allow_unauthenticated"`
	AgentMDNS               bool     `json:"agent_mdns"`
	AgentInstance           string   `json:"agent_instance"`
	AgentHost               string   `json:"agent_host"`
	AgentOTA                bool     `json:"agent_ota"`
	AgentPackages           bool     `json:"agent_packages"`
	HDMIBus                 *int     `json:"hdmi_bus"`
	HDMIClockHz             uint64   `json:"hdmi_clock_hz"`
	HDMIAddr                uint8    `json:"hdmi_addr"`
	HDMIAudio               bool     `json:"hdmi_audio"`
	SSHPort                 uint16   `json:"ssh_port"`
	SSHUsername             string   `json:"ssh_username"`
	SSHPassword             string   `json:"ssh_password"`
	SSHAuthorizedKeys       []string `json:"ssh_authorized_keys"`
	SSHAllowFallbackEntropy bool     `json:"ssh_allow_fallback_entropy"`
}

// This Tenfoot frontend runs games on its configured remote host. It never
// acquires a local execution lease, even while its own HTTP server is up.
type remoteFrontendLease struct{}

func (remoteFrontendLease) Status() kitlease.Status {
	return kitlease.Status{State: "blocked", Reason: "this frontend only runs remote sessions"}
}

type observedTransport struct{ base http.RoundTripper }

func (t observedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(request)
	if err != nil {
		fmt.Printf("FES_HTTP method=%s path=%s error=%q\n", request.Method, request.URL.Path, err)
	} else {
		fmt.Printf("FES_HTTP method=%s path=%s status=%d\n", request.Method, request.URL.Path, response.StatusCode)
	}
	return response, err
}

type preferenceStore struct{ volume *fat.Volume }

func (p preferenceStore) ReadPreferences() ([]byte, error) {
	return p.volume.ReadFile("FES/PREFS.JSON")
}

func (p preferenceStore) WritePreferences(data []byte) error {
	if err := p.volume.ReplaceFile(context.Background(), "FES/PREFS.JSON", data); err != nil {
		return err
	}
	fmt.Printf("FES_PREFERENCES_SAVED bytes=%d\n", len(data))
	return nil
}

type framePlatform struct {
	app           *tenfoot.App
	model         *modelbackend.Backend
	frame         *modelbackend.Frame
	oldFrame      *modelbackend.Frame
	oldGeneration uint64
	lastModel     string
	device        *gfx.Software
	display       board.Display
	frameCapture  *shell.FrameCapture
	network       board.Network
	uart          input.UART
	uartDecoder   input.Decoder
	uartIRQ       bool
	localShell    func(context.Context)
	keyboard      *input.USBKeyboard
	client        *tenfoot.Client
	lastFrame     time.Time
	lastState     string
	ready         bool
	seq           uint64
}

func (p *framePlatform) Next(ctx context.Context) (tenfoot.PlatformInput, error) {
	if p.network != nil {
		if err := p.network.Err(); err != nil {
			return tenfoot.PlatformInput{}, fmt.Errorf("network stopped: %w", err)
		}
	}
	// Yield to the network stack and UI workers on this cooperative runtime.
	delay := 50*time.Millisecond - time.Since(p.lastFrame)
	if delay > 0 {
		if p.uartIRQ {
			select {
			case <-ctx.Done():
				return tenfoot.PlatformInput{}, ctx.Err()
			case <-serial.Ready():
			case <-time.After(delay):
			}
		} else {
			select {
			case <-ctx.Done():
				return tenfoot.PlatformInput{}, ctx.Err()
			case <-time.After(delay):
			}
		}
	} else {
		runtime.Gosched()
	}
	now := time.Now()
	p.lastFrame = now
	frame := tenfoot.PlatformInput{At: now}
	var events []input.Event
	if p.keyboard != nil {
		if p.app != nil && p.app.ConsoleOpen() {
			raw, closeConsole, err := p.keyboard.PollTerminalBytes()
			if err != nil {
				return tenfoot.PlatformInput{}, fmt.Errorf("USB keyboard: %w", err)
			}
			if len(raw) > 0 {
				p.app.FeedConsoleBytes(raw, now)
			}
			if closeConsole {
				p.app.CloseConsole(now)
			}
		} else {
			var err error
			events, err = p.keyboard.Poll()
			if err != nil {
				return tenfoot.PlatformInput{}, fmt.Errorf("USB keyboard: %w", err)
			}
		}
	} else if p.app != nil && p.app.ConsoleOpen() {
		var raw []byte
		closeConsole := false
		for i := 0; i < 64; i++ {
			value, ready := serial.Read()
			if !ready {
				break
			}
			if value == 0x1d {
				closeConsole = true
				break
			}
			raw = append(raw, value)
		}
		if len(raw) > 0 {
			p.app.FeedConsoleBytes(raw, now)
		}
		if closeConsole {
			p.app.CloseConsole(now)
		}
	} else if p.localShell != nil {
		if event, ok := p.uartDecoder.Flush(now); ok {
			events = append(events, event)
		}
		for i := 0; i < 64; i++ {
			value, ready := serial.Read()
			if !ready {
				break
			}
			if value == 0x1d {
				p.localShell(ctx)
				p.lastFrame = time.Now()
				return tenfoot.PlatformInput{At: p.lastFrame}, ctx.Err()
			}
			if event, ok := p.uartDecoder.Feed(value, now); ok {
				events = append(events, event)
			}
		}
		if event, ok := p.uartDecoder.Flush(now); ok {
			events = append(events, event)
		}
	} else {
		events = p.uart.Poll(now)
	}
	for _, event := range events {
		if p.model != nil && p.model.View().Status.State == fabricmodel.Running && event.Key != "escape" && event.Key != "s" && event.Key != "backspace" {
			if err := p.model.Input(ctx, p.model.View().Status.CoreGeneration, event.Key); err != nil && !errors.Is(err, fabricmodel.ErrStale) {
				return tenfoot.PlatformInput{}, err
			}
			continue
		}
		fmt.Printf("FES_INPUT key=%s\n", event.Key)
		if command := tenfoot.CommandFromKey(event.Key); command != tenfoot.CmdNone {
			frame.Commands = append(frame.Commands, command)
		}
		frame.Text += event.Text
	}
	for _, command := range frame.Commands {
		if command == tenfoot.CmdQuit {
			return frame, nil
		}
	}
	if p.model != nil {
		view := p.model.View()
		if p.oldGeneration != 0 && view.Status.CoreGeneration != p.oldGeneration {
			if err := p.model.Input(ctx, p.oldGeneration, "delayed-right"); !errors.Is(err, fabricmodel.ErrStale) {
				return tenfoot.PlatformInput{}, fmt.Errorf("stale input accepted: %v", err)
			}
			fmt.Println("FES_MODEL_STALE_INPUT PASS")
			p.oldGeneration = 0
		}
		if view.Status.CoreGeneration != 0 {
			p.oldGeneration = view.Status.CoreGeneration
		}
		if p.oldFrame != nil && view.Status.DisplayGeneration != 0 && p.oldFrame.Generation != view.Status.DisplayGeneration {
			if err := p.model.FinishFrame(ctx, *p.oldFrame); !errors.Is(err, fabricmodel.ErrStale) {
				return tenfoot.PlatformInput{}, fmt.Errorf("stale frame accepted: %v", err)
			}
			fmt.Println("FES_MODEL_STALE_FRAME PASS")
			p.oldFrame = nil
		}
		token, err := p.model.BeginFrame(ctx)
		if err == nil {
			p.frame = &token
		} else if !errors.Is(err, fabricmodel.ErrBusy) {
			return tenfoot.PlatformInput{}, err
		}
	}
	return frame, ctx.Err()
}

func (p *framePlatform) Present(ctx context.Context, snapshot tenfoot.Snapshot) error {
	if p.model == nil || p.frame != nil {
		err := p.display.Present(p.device.Framebuffer())
		if err != nil {
			// A failed publication cannot finish the renderer's model grant. Close
			// must refuse it; neither this path nor a CPU copy proves physical drain.
			return err
		}
		if p.frameCapture != nil {
			p.frameCapture.Publish(p.device.Framebuffer(), "tenfoot")
		}
		if p.frame != nil {
			if finish := p.model.FinishFrame(ctx, *p.frame); finish != nil {
				return finish
			}
			if p.oldFrame == nil {
				copy := *p.frame
				p.oldFrame = &copy
			}
			p.frame = nil
		}
	}
	if p.model != nil {
		data, _ := json.Marshal(map[string]any{"room": snapshot.Room.ID, "game": homeGame(snapshot), "session": snapshot.Session.State, "launch": snapshot.Launch.Phase, "launch_game": snapshot.Launch.GameID, "retry": snapshot.Session.RetryStop, "parked": snapshot.GPUParked, "backend": p.model.View()})
		if string(data) != p.lastModel {
			fmt.Printf("FES_PLAY_STATE %s\n", data)
			p.lastModel = string(data)
		}
	}
	p.seq++
	dest := snapshot.Room.Destination
	state := fmt.Sprintf("room=%s kind=%s game=%s safe=%d label=%q", orDash(snapshot.Room.ID), orDash(string(dest.Kind)), orDash(dest.GameID), safePermille(snapshot.SafeAreaPct), dest.Label)
	if state != p.lastState {
		fmt.Printf("FES_FRAME seq=%d %s\n", p.seq, state)
		p.lastState = state
	}
	if !p.ready && homeShowsTitle(snapshot) {
		p.ready = true
		go p.reportReady(ctx)
	}
	return nil
}

// homeGame is the game Home's shelf has focused and publishes for Play,
// or "" when focus is elsewhere or the title is not one ready game.
func homeGame(snapshot tenfoot.Snapshot) string {
	if snapshot.Room.ID != homeRoomID || snapshot.Room.Destination.Kind != "game" {
		return ""
	}
	return snapshot.Room.Destination.GameID
}

// homeShowsTitle reports that Home has read the catalog and focused a
// title on its GAMES shelf.
func homeShowsTitle(snapshot tenfoot.Snapshot) bool {
	if snapshot.Room.ID != homeRoomID || snapshot.Room.Err != "" {
		return false
	}
	dest := snapshot.Room.Destination
	return (dest.Kind == "game" || dest.Kind == "unresolved") && dest.Label != "" && dest.Label != "No games here yet"
}

const homeRoomID = "example.home"

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func safePermille(pct float64) int { return int(math.Round(pct * 1000)) }

// reportReady lists the catalog through the guest's own client once Home
// shows it, so the runner can compare the IDs with the host's scanner.
func (p *framePlatform) reportReady(ctx context.Context) {
	ids := []string{}
	query := hostclient.GameListQuery{Availability: "all"}
	for {
		games, next, err := p.client.ListGames(ctx, query)
		if err != nil {
			fmt.Printf("FES_CATALOG_ERROR %q\n", err)
			return
		}
		for _, game := range games {
			ids = append(ids, game.ID)
		}
		if next == "" {
			break
		}
		query.Cursor = next
	}
	catalog, _ := json.Marshal(ids)
	fmt.Printf("FES_CATALOG ids=%s\n", catalog)
	if p.network != nil {
		fmt.Printf("FES_NETWORK_STATS %+v\n", p.network.Stats())
		if irqs := p.network.IRQCount(); irqs > 0 {
			fmt.Printf("FES_NET_IRQ_STATS irqs=%d\n", irqs)
		}
	}
	if g := board.GIC(); g != nil {
		if wakeups := g.IdleWakeups(); wakeups > 0 {
			fmt.Printf("FES_GIC_IDLE_READY wakeups=%d\n", wakeups)
		}
	}
	fmt.Println("FES_TENFOOT_READY")
}

func buildQEMUShellConfig(
	volume *fat.Volume,
	iface board.Network,
	diskMetrics *block.Metrics,
	g *gic.Controller,
	gicActive bool,
	bootTime time.Time,
	username, banner string,
	frameCapture *shell.FrameCapture,
) shell.Config {
	vfs := shell.NewVolumeFS(volume, shell.VolumeFSOptions{
		RootMount:  "/",
		RootFSType: "fat32",
	})
	var fsCheckOps *shell.FSCheckOps
	if volume != nil {
		fsCheckOps = &shell.FSCheckOps{
			CheckFAT: func(cCtx context.Context, fix bool) (shell.FATCheckReport, error) {
				rep, err := volume.Check(cCtx, fat.CheckOptions{Fix: fix})
				if err != nil {
					return shell.FATCheckReport{}, err
				}
				return shell.FATCheckReport{
					Label:               rep.Label,
					TotalClusters:       rep.TotalClusters,
					FreeClusters:        rep.FreeClusters,
					UsedClusters:        rep.UsedClusters,
					BadClusters:         rep.BadClusters,
					DirtyBefore:         rep.DirtyBefore,
					DirtyAfter:          rep.DirtyAfter,
					FATCopies:           rep.FATCopies,
					FATCopyMismatches:   rep.FATCopyMismatches,
					FSInfoValid:         rep.FSInfoValid,
					FSInfoMismatch:      rep.FSInfoMismatch,
					FSInfoRepaired:      rep.FSInfoRepaired,
					FilesChecked:        rep.FilesChecked,
					DirsChecked:         rep.DirsChecked,
					CrossLinkedClusters: rep.CrossLinkedClusters,
					OrphanClusters:      rep.OrphanClusters,
					BrokenChains:        rep.BrokenChains,
					InvalidEntries:      rep.InvalidEntries,
					Issues:              rep.Issues,
					Repairs:             rep.Repairs,
					Clean:               rep.Clean,
				}, nil
			},
			Sync: func(context.Context) error { return vfs.Flush() },
		}
	}
	var netDiagOps *shell.NetDiagOps
	if iface != nil {
		if pingable, ok := iface.(interface {
			PingOnce(context.Context, netip.Addr, uint16, uint16, time.Duration) (network.PingResult, error)
		}); ok {
			netDiagOps = &shell.NetDiagOps{}
			netDiagOps.Ping = func(pCtx context.Context, target netip.Addr, id, seq uint16, timeout time.Duration) (shell.PingResult, error) {
				res, err := pingable.PingOnce(pCtx, target, id, seq, timeout)
				if err != nil {
					return shell.PingResult{}, err
				}
				return shell.PingResult{Target: res.Target, Seq: res.Seq, Bytes: res.Bytes, TTL: res.TTL, RTT: res.RTT}, nil
			}
		}
		if resolvable, ok := iface.(interface {
			ResolveA(context.Context, string, network.DNSConfig) ([]netip.Addr, error)
		}); ok {
			if netDiagOps == nil {
				netDiagOps = &shell.NetDiagOps{}
			}
			netDiagOps.ResolveA = func(dCtx context.Context, host, server string) ([]netip.Addr, error) {
				var cfg network.DNSConfig
				if server != "" {
					cfg.Servers = []string{server}
				}
				return resolvable.ResolveA(dCtx, host, cfg)
			}
		}
	}
	var captureScreen func(context.Context) (*image.RGBA, string, error)
	if frameCapture != nil {
		captureScreen = frameCapture.Capture
	}
	return shell.Config{
		FS:       vfs,
		Hostname: board.Name,
		Username: username,
		Banner:   banner,
		Tools: shell.Tools{
			ConsoleLog: serial.ConsoleLog(),
			Now: func() time.Time {
				t, _ := board.WallTime()
				return t
			},
			NetworkInfo: func() (shell.NetworkStatus, bool) {
				if iface == nil {
					return shell.NetworkStatus{}, false
				}
				st := shell.NetworkStatus{
					Address: iface.Address(),
					MAC:     iface.MAC(),
				}
				if statFn, ok := iface.(interface{ Statistics() network.Stats }); ok {
					ns := statFn.Statistics()
					st.RXPackets = ns.Received
					st.TXPackets = ns.Transmitted
					st.Extra = append(st.Extra, shell.InfoRow{Key: "Dropped", Value: strconv.FormatUint(ns.Dropped, 10)})
				}
				if leaseInfo, ok := iface.Lease(); ok {
					st.DHCP = true
					st.Address = leaseInfo.Address
					st.Gateway = leaseInfo.Gateway
					st.DHCPServer = leaseInfo.Server
				}
				return st, true
			},
			NetDiag:       netDiagOps,
			FSCheck:       fsCheckOps,
			CaptureScreen: captureScreen,
			SystemInfo: func() []shell.InfoRow {
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				bs := diskMetrics.Stats()
				rows := []shell.InfoRow{
					{Key: "Board", Value: board.Name},
					{Key: "Uptime", Value: time.Since(bootTime).Round(time.Second).String()},
					{Key: "Runtime", Value: runtime.GOOS + "/" + runtime.GOARCH},
					{Key: "Goroutines", Value: strconv.Itoa(runtime.NumGoroutine())},
					{Key: "HeapAlloc", Value: fmt.Sprintf("%d KiB", ms.HeapAlloc>>10)},
					{Key: "Entropy", Value: board.EntropySource().String()},
					{Key: "BlockIO", Value: fmt.Sprintf("r=%d(%ds) w=%d(%ds) err=%d", bs.ReadOps, bs.SectorsRead, bs.WriteOps, bs.SectorsWritten, bs.ReadErrors+bs.WriteErrors+bs.FlushErrors)},
				}
				if gicActive {
					rows = append(rows, shell.InfoRow{Key: "GICWakeups", Value: strconv.FormatUint(g.IdleWakeups(), 10)})
				}
				return rows
			},
			Reboot:   board.Reset,
			PowerOff: board.PowerOff,
		},
	}
}

func run() (result error) {
	fmt.Printf("FES tenfoot native Go os=%s arch=%s EL=%d\n", runtime.GOOS, runtime.GOARCH, board.ExceptionLevel())
	if runtime.GOOS != "tamago" || runtime.GOARCH != "arm64" || board.ExceptionLevel() != 1 {
		return fmt.Errorf("unexpected boot contract")
	}
	g := board.GIC()
	gicActive := false
	if g != nil {
		if err := g.Init(); err != nil {
			if !errors.Is(err, gic.ErrUnsupported) {
				return fmt.Errorf("init GIC: %w", err)
			}
			fmt.Println("FES_GIC_IDLE enabled=false reason=unsupported")
		} else {
			if err := g.EnableIdle(); err != nil {
				return fmt.Errorf("enable WFI idle: %w", err)
			}
			gicActive = true
			defer func() {
				wakeups := g.IdleWakeups()
				g.DisableIdle()
				fmt.Printf("FES_GIC_IDLE_EXIT wakeups=%d\n", wakeups)
			}()
			fmt.Printf("FES_GIC_IDLE enabled=true redistributor=%#x lines=%d\n", g.Redistributor(), g.Lines())
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				g.Serve(stop)
			}()
			defer func() {
				close(stop)
				<-done
			}()
		}
	}
	frameMemory, err := board.InitDevices()
	if err != nil {
		return err
	}
	disk, err := board.OpenStorage()
	if err != nil {
		return err
	}
	type irqStorage interface {
		EnableIRQ(*gic.Controller) error
		DisableIRQ(*gic.Controller)
		IRQCount() uint64
	}
	if gicActive {
		if irqDisk, ok := disk.(irqStorage); ok {
			if err := irqDisk.EnableIRQ(g); err != nil {
				if !errors.Is(err, gic.ErrUnsupported) {
					return fmt.Errorf("enable storage IRQ: %w", err)
				}
			} else {
				defer func() {
					irqs := irqDisk.IRQCount()
					irqDisk.DisableIRQ(g)
					fmt.Printf("FES_STORAGE_IRQ_EXIT irqs=%d\n", irqs)
				}()
				fmt.Println("FES_STORAGE_IRQ enabled=true")
			}
		}
	}
	diskMetrics, err := block.NewMetrics(disk)
	if err != nil {
		return err
	}
	cachedDisk, err := block.NewCache(diskMetrics, block.CacheConfig{Capacity: 128})
	if err != nil {
		return err
	}
	volume, err := fat.Mount(cachedDisk)
	if err != nil {
		return err
	}
	if _, ok := board.WallTime(); ok {
		volume.SetClock(func() time.Time {
			t, _ := board.WallTime()
			return t
		})
	}
	fmt.Printf("FES_STORAGE_READY sectors=%d\n", disk.SectorCount())
	data, err := volume.ReadFile("FES/BOOT.JSON")
	if err != nil {
		return err
	}
	var config bootConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return err
	}
	ctx := context.Background()
	var iface board.Network
	var backend *modelbackend.Backend
	var client *tenfoot.Client
	if config.Model {
		policyData, err := volume.ReadFile("FES/RUNTIME.JSON")
		if err != nil {
			return err
		}
		configData, err := volume.ReadFile("FES/PLAY.JSON")
		if err != nil {
			return err
		}
		if len(policyData) > 1<<20 || len(configData) > 1<<20 {
			return fmt.Errorf("model configuration too large")
		}
		var policy runtimeadmission.Policy
		var modelConfig modelbackend.Config
		if err = json.Unmarshal(policyData, &policy); err != nil {
			return err
		}
		if err = json.Unmarshal(configData, &modelConfig); err != nil {
			return err
		}
		backend, err = modelbackend.New(policy, modelConfig, volume.ReadFile, func(event modelbackend.Event) {
			data, _ := json.Marshal(event)
			fmt.Printf("FES_MODEL_EVENT %s\n", data)
		})
		if err != nil {
			return err
		}
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := backend.Close(closeCtx); err != nil {
				result = err
			} else {
				fmt.Println("FES_MODEL_CLOSED PASS")
			}
		}()
		client = tenfoot.NewClient("http://qemu-model.invalid", &http.Client{Timeout: 30 * time.Second, Transport: backend})
		fmt.Println("FES_MODEL_BACKEND_READY physical_activation=unavailable")
	} else {
		api, err := url.Parse(config.APIURL)
		if err != nil {
			return err
		}
		address, err := netip.ParseAddr(api.Hostname())
		if err != nil || !address.Is4() || api.Scheme != "http" || api.User != nil || api.Path != "" || api.RawQuery != "" || api.Fragment != "" {
			return fmt.Errorf("prototype API must be a plain HTTP IPv4 origin")
		}
		fmt.Printf("FES_BOOT_CONFIG api_url=%s\n", config.APIURL)
		iface, err = board.OpenNetwork(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("FES_NETWORK_READY address=%s\n", iface.Address())
		client = tenfoot.NewClient(config.APIURL, &http.Client{Timeout: 5 * time.Second, Transport: observedTransport{base: &http.Transport{MaxIdleConnsPerHost: 4}}})
		client.Client = client.Client.WithAPIHost(config.APIHost)
	}
	if gicActive && iface != nil {
		if err := iface.EnableIRQ(g); err != nil {
			if !errors.Is(err, gic.ErrUnsupported) {
				return fmt.Errorf("enable network RX IRQ: %w", err)
			}
		} else {
			defer func() {
				irqs := iface.IRQCount()
				iface.DisableIRQ(g)
				fmt.Printf("FES_NET_IRQ_EXIT irqs=%d\n", irqs)
			}()
			fmt.Println("FES_NET_IRQ enabled=true")
		}
	}
	var otaMgr *ota.Manager
	if config.AgentOTA {
		otaCfg := ota.Config{Board: board.Name}
		if _, ok := board.WallTime(); ok {
			otaCfg.Now = func() time.Time {
				t, _ := board.WallTime()
				return t
			}
		}
		otaMgr, err = ota.Open(ctx, volume, otaCfg)
		if err != nil {
			return fmt.Errorf("open OTA manager: %w", err)
		}
		st := otaMgr.Status()
		fmt.Printf("FES_OTA_READY active_slot=%s phase=%s generation=%d\n", st.ActiveSlot, st.Phase, st.Generation)
	}
	var hdmiCtrl *adv7513.HDMIController
	if config.HDMIBus != nil {
		spec, err := adv7513.ValidateHDMISpec(adv7513.HDMISpec{
			Bus:            *config.HDMIBus,
			ClockHz:        config.HDMIClockHz,
			MainAddr:       config.HDMIAddr,
			EnableAudio48k: config.HDMIAudio,
		})
		if err != nil {
			return fmt.Errorf("invalid HDMI configuration: %w", err)
		}
		hdmiDev, err := board.OpenHDMI(spec.Bus, spec.ClockHz, adv7513.Config{MainAddr: spec.MainAddr})
		if err != nil {
			return fmt.Errorf("open HDMI TX: %w", err)
		}
		hdmiCtrl, err = adv7513.NewHDMIController(hdmiDev, adv7513.BringUpConfig{EnableAudio48k: spec.EnableAudio48k})
		if err != nil {
			return fmt.Errorf("init HDMI controller: %w", err)
		}
		hdmiCtx, hdmiCancel := context.WithTimeout(ctx, 2*time.Second)
		summary, err := hdmiCtrl.BringUp(hdmiCtx)
		hdmiCancel()
		if err != nil {
			return fmt.Errorf("HDMI bring-up: %w", err)
		}
		fmt.Printf("FES_HDMI_READY bus=%d chip_rev=0x%02x hpd=%t sense=%t pll=%t vic=%d edid=%t monitor=%q preferred=%q audio=%t\n",
			spec.Bus, summary.ChipRevision, summary.Status.HPD, summary.Status.MonitorSense,
			summary.Status.PLLLocked, summary.VIC, summary.EDIDValid, summary.MonitorName, summary.PreferredMode, summary.AudioEnabled)
		stopHDMIPoll := hdmiCtrl.StartPolling(ctx, 500*time.Millisecond, func(s adv7513.DisplaySummary, pollErr error) {
			if pollErr != nil {
				fmt.Printf("FES_HDMI_ERROR err=%q\n", pollErr)
				return
			}
			fmt.Printf("FES_HDMI_HOTPLUG hpd=%t sense=%t pll=%t edid=%t monitor=%q preferred=%q audio=%t\n",
				s.Status.HPD, s.Status.MonitorSense, s.Status.PLLLocked, s.EDIDValid, s.MonitorName, s.PreferredMode, s.AudioEnabled)
		})
		defer func() {
			stopHDMIPoll()
			qCtx, qCancel := context.WithTimeout(context.Background(), time.Second)
			defer qCancel()
			_ = hdmiCtrl.Quiesce(qCtx)
		}()
	}
	frameCapture := shell.NewFrameCapture()
	if iface != nil && config.AgentPort != 0 {
		var diagGIC *gic.Controller
		if gicActive {
			diagGIC = g
		}
		var pkgStore targethttp.PackageStore
		if config.AgentPackages {
			openedStore, err := agentapi.OpenFATPackageStore(ctx, volume, agentapi.FATPackageStoreConfig{})
			if err != nil {
				return fmt.Errorf("open core package store: %w", err)
			}
			pkgStats := openedStore.Stats()
			fmt.Printf("FES_PACKAGES_READY packages=%d selections=%d\n", pkgStats.Packages, pkgStats.Selections)
			pkgStore = openedStore
		}
		agentCtrl := agentapi.NewStateController(agentapi.StateControllerConfig{
			Board:   board.Name,
			Address: iface.Address(),
		})
		audioTap := audiotap.New(audiotap.Config{})
		agentSvc, err := agentapi.NewService(agentapi.ServiceConfig{
			Endpoint:             iface,
			Port:                 config.AgentPort,
			TargetID:             config.AgentTargetID,
			Token:                config.AgentToken,
			AllowUnauthenticated: config.AgentOpen,
			AdvertiseMDNS:        config.AgentMDNS,
			MDNSInstance:         config.AgentInstance,
			MDNSHost:             config.AgentHost,
			Controller:           agentCtrl,
			DisplayFrame:         agentapi.NewMenuDisplayFrameController(frameCapture),
			AudioStream:          audioTap,
			Packages:             pkgStore,
			KitLease:             remoteFrontendLease{},
			// Package installs and selections are authenticated target API writes.
			// Keep the observation-only surface when packages are disabled, but
			// expose those writes when the package store is explicitly enabled.
			ReadOnly: !config.AgentPackages,
			OTA:      otaMgr,
			HDMI:     hdmiCtrl,
			Storage:  diskMetrics,
			Clock:    board.WallClock(),
			GIC:      diagGIC,
			OnError: func(err error) {
				fmt.Printf("FES_AGENT_ERROR err=%q\n", err)
			},
		})
		if err != nil {
			audioTap.Stop()
			return fmt.Errorf("configure target agent: %w", err)
		}
		if err := agentSvc.Start(ctx); err != nil {
			audioTap.Stop()
			return fmt.Errorf("start target agent: %w", err)
		}
		defer func() {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer stopCancel()
			_ = agentSvc.Stop(stopCtx)
			audioTap.Stop()
		}()
		fmt.Printf("FES_AGENT_READY addr=%s target_id=%s mdns=%t packages=%t\n", agentSvc.Addr(), config.AgentTargetID, config.AgentMDNS, config.AgentPackages)
	}
	shellBootTime := time.Now()
	if iface != nil && config.SSHPort != 0 {
		sshCfg := buildQEMUShellConfig(volume, iface, diskMetrics, g, gicActive, shellBootTime, config.SSHUsername, "FesOS console (simple shell; type 'help')", frameCapture)
		sshSrv, err := sshd.NewServer(sshd.Config{
			Port:                 config.SSHPort,
			Username:             config.SSHUsername,
			Password:             config.SSHPassword,
			AuthorizedKeys:       config.SSHAuthorizedKeys,
			EntropySource:        board.EntropySource,
			AllowFallbackEntropy: config.SSHAllowFallbackEntropy,
			OnError: func(err error) {
				fmt.Printf("FES_SSH_ERROR err=%q\n", err)
			},
			Shell: sshCfg,
		})
		if err != nil {
			return fmt.Errorf("configure SSH server: %w", err)
		}
		if err := sshSrv.Start(ctx, iface); err != nil {
			return fmt.Errorf("start SSH server: %w", err)
		}
		defer func() {
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer stopCancel()
			_ = sshSrv.Stop(stopCtx)
		}()
		fmt.Printf("FES_SSH_READY addr=%s entropy=%s fp=%s\n", sshSrv.Addr(), board.EntropySource(), sshSrv.HostKeyFingerprint())
	}
	var keyboard *input.USBKeyboard
	uartIRQ := false
	switch config.Input {
	case "usb":
		keyboard, err = board.OpenKeyboard()
		if err != nil {
			return err
		}
	case "uart":
		fmt.Println("FES_UART_INPUT_READY")
		if gicActive {
			if err := serial.EnableIRQ(g); err != nil {
				return fmt.Errorf("enable UART RX IRQ: %w", err)
			}
			uartIRQ = true
			defer func() {
				irqs := serial.IRQCount()
				dropped := serial.Dropped()
				serial.DisableIRQ(g)
				fmt.Printf("FES_UART_IRQ_EXIT irqs=%d dropped=%d\n", irqs, dropped)
			}()
			fmt.Println("FES_UART_IRQ enabled=true")
		}
	default:
		return fmt.Errorf("boot input must explicitly select usb or uart")
	}
	const width, height = 1280, 720
	device, err := gfx.NewSoftware(width, height)
	if err != nil {
		return err
	}
	defer device.Close()
	screen, err := board.OpenDisplay(width, height, frameMemory)
	if err != nil {
		return err
	}
	if workerPool, poolErr := board.OpenWorkerPool(4); poolErr != nil {
		if !errors.Is(poolErr, psci.ErrUnsupported) {
			fmt.Printf("FES_SMP_WORKERS WARN err=%v\n", poolErr)
		}
	} else {
		defer func() {
			_ = workerPool.Shutdown()
		}()
		if bc, ok := screen.(interface {
			SetBandConverter(scanout.RGBABandConverter)
		}); ok {
			bc.SetBandConverter(workerPool)
		}
		fmt.Printf("FES_SMP_WORKERS online=%d a76=%d\n", workerPool.OnlineCount(), len(workerPool.CortexA76Workers()))
	}
	app := tenfoot.NewApp(client, width, height, 400)
	// The built-in Home is the only start screen; setup is not run here.
	rooms.PrepareDrawAssets()
	app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
	app.SetHomeRooms(true)
	localShellCfg := buildQEMUShellConfig(volume, iface, diskMetrics, g, gicActive, shellBootTime, "local", "FesOS local shell (no password/SSH/network; type 'help', 'exit' to return)", frameCapture)
	app.SetLocalShell(func(shellCtx context.Context, rw io.ReadWriter) int {
		return shell.NewSession(localShellCfg).RunInteractive(shellCtx, rw, true)
	})
	app.SetDesktopServices(buildQEMUDesktopServices(localShellCfg))
	var localUART func(context.Context)
	if config.Input == "uart" {
		var readyCh <-chan struct{}
		if uartIRQ {
			readyCh = serial.Ready()
		}
		localUART = func(shellCtx context.Context) {
			serial.SetConsoleMuted(true)
			defer serial.SetConsoleMuted(false)
			frameCapture.SetLoopPaused(true, func() (*image.RGBA, string) {
				return device.Framebuffer(), "tenfoot"
			})
			defer frameCapture.SetLoopPaused(false, nil)
			serial.WriteDirect([]byte("\r\nFES_LOCAL_SHELL_ENTER\r\n"))
			rw := shell.NewUARTConsoleRW(shellCtx, serial.Read, readyCh, func(p []byte) error {
				serial.WriteDirect(p)
				return nil
			})
			_ = shell.NewSession(localShellCfg).RunInteractive(shellCtx, rw, true)
			serial.WriteDirect([]byte("\r\nFES_LOCAL_SHELL_EXIT\r\n"))
		}
		fmt.Println("FES_LOCAL_SHELL_READY trigger=ctrl-]")
	}
	if err := app.SetPreferenceStore(preferenceStore{volume}); err != nil {
		return fmt.Errorf("load preferences: %w", err)
	}
	fmt.Printf("FES_PREFERENCES_LOADED safe=%d\n", safePermille(app.Snapshot().SafeAreaPct))
	return tenfoot.RunPlatform(ctx, app, device, &framePlatform{app: app, client: client, device: device, display: screen, frameCapture: frameCapture, network: iface, uartIRQ: uartIRQ, localShell: localUART, keyboard: keyboard, model: backend})
}

func main() {
	if err := run(); err != nil {
		panic(err)
	}
	fmt.Println("FES_TENFOOT_EXIT PASS")
}

func buildQEMUDesktopServices(cfg shell.Config) tenfoot.DesktopServices {
	vfs := cfg.FS
	svc := tenfoot.DesktopServices{
		Exec: func(ctx context.Context, cmdLine string) (string, int) {
			var out, errBuf bytes.Buffer
			rc := shell.NewSession(cfg).Exec(ctx, cmdLine, nil, &out, &errBuf)
			combined := out.String()
			if errBuf.Len() > 0 {
				if combined != "" && !bytes.HasSuffix(out.Bytes(), []byte("\n")) {
					combined += "\n"
				}
				combined += errBuf.String()
			}
			return combined, rc
		},
		Writable: func() bool { return vfs != nil && vfs.Writable() },
	}
	if vfs == nil {
		return svc
	}
	svc.ReadDir = func(_ context.Context, p string) ([]tenfoot.DesktopDirEntry, error) {
		_, rel, err := shell.ResolvePath("/", p)
		if err != nil {
			return nil, err
		}
		entries, err := vfs.ReadDir(rel)
		if err != nil {
			return nil, err
		}
		out := make([]tenfoot.DesktopDirEntry, 0, len(entries))
		for _, e := range entries {
			sz := int64(0)
			if fi, fiErr := e.Info(); fiErr == nil {
				sz = fi.Size()
			}
			out = append(out, tenfoot.DesktopDirEntry{Name: e.Name(), IsDir: e.IsDir(), Size: sz})
		}
		return out, nil
	}
	svc.ReadFile = func(_ context.Context, p string, maxBytes int64) ([]byte, bool, error) {
		_, rel, err := shell.ResolvePath("/", p)
		if err != nil {
			return nil, false, err
		}
		f, err := vfs.Open(rel)
		if err != nil {
			return nil, false, err
		}
		defer f.Close()
		if maxBytes <= 0 {
			maxBytes = 64 << 10
		}
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return nil, false, err
		}
		if int64(len(data)) > maxBytes {
			return data[:maxBytes], true, nil
		}
		return data, false, nil
	}
	svc.WriteFile = func(ctx context.Context, p string, data []byte) error {
		if !vfs.Writable() {
			return shell.ErrReadOnly
		}
		_, rel, err := shell.ResolvePath("/", p)
		if err != nil {
			return err
		}
		if dir := path.Dir(rel); dir != "." && dir != "" {
			if err := vfs.MkdirAll(ctx, dir); err != nil {
				return err
			}
		}
		if err := vfs.ReplaceFile(ctx, rel, data); err != nil {
			return err
		}
		return vfs.Flush()
	}
	svc.Mkdir = func(ctx context.Context, p string) error {
		if !vfs.Writable() {
			return shell.ErrReadOnly
		}
		_, rel, err := shell.ResolvePath("/", p)
		if err != nil {
			return err
		}
		if err := vfs.MkdirAll(ctx, rel); err != nil {
			return err
		}
		return vfs.Flush()
	}
	svc.Remove = func(ctx context.Context, p string, recursive bool) error {
		if !vfs.Writable() {
			return shell.ErrReadOnly
		}
		_, rel, err := shell.ResolvePath("/", p)
		if err != nil {
			return err
		}
		if recursive {
			if err := vfs.RemoveDir(ctx, rel); err != nil {
				return err
			}
		} else {
			if err := vfs.RemoveFile(ctx, rel); err != nil {
				return err
			}
		}
		return vfs.Flush()
	}
	svc.CopyFile = func(ctx context.Context, src, dst string) error {
		if !vfs.Writable() {
			return shell.ErrReadOnly
		}
		_, sRel, err := shell.ResolvePath("/", src)
		if err != nil {
			return err
		}
		_, dRel, err := shell.ResolvePath("/", dst)
		if err != nil {
			return err
		}
		data, err := vfs.ReadFile(sRel)
		if err != nil {
			return err
		}
		if err := vfs.ReplaceFile(ctx, dRel, data); err != nil {
			return err
		}
		return vfs.Flush()
	}
	return svc
}
