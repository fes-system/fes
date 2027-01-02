// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	stdimage "image"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type fakeMisterShellPort struct {
	mu      sync.Mutex
	id      uint32
	version uint32
	control uint32
	gpo     uint32
	gpi     uint32
	status  uint32
	fault   uint32
	wide    bool
	config  string

	activeTarget string
	curCmd       []uint16
	strobeHigh   bool

	statusWords [8]uint16
	joyWords    []uint32
	fileCmds    [][]uint16
	fileStatus  [8]uint16

	reply          uint32
	displayLayout  uint16
	displayEnabled bool
	displaySuppr   bool
	displayCrop960 bool

	audioCapMagic    uint32
	audioCapOverflow bool
	audioCapFIFO     []uint32
	audioCapClears   int

	burstBank  []uint16
	userCmds   [][]uint16
	sdStatus   func() [4]uint16
	sdReadData func(slot uint, lba uint32, n int) []byte
	sdOnWrite  func(slot uint, lba uint32, data []byte)
	maskFn     func() uint16
}

func newFakeMisterShellPort(config string, wide bool) *fakeMisterShellPort {
	return &fakeMisterShellPort{
		id:      cg.FesMisterShellIdentity,
		version: cg.FesMisterShellVersion,
		gpo:     cg.FesMisterShellGpCoreIdStrobeMask,
		status:  cg.FesMisterShellStatusVideoReady | cg.FesMisterShellStatusFileReady,
		wide:    wide,
		config:  config,
	}
}

func (f *fakeMisterShellPort) Read32(offset uint32) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch offset {
	case cg.FesMisterShellIdOffset:
		return f.id, nil
	case cg.FesMisterShellVersionOffset:
		return f.version, nil
	case cg.FesMisterShellControlOffset:
		return f.control, nil
	case cg.FesMisterShellGpoOffset:
		return f.gpo, nil
	case cg.FesMisterShellGpiOffset:
		if f.gpo&cg.FesMisterShellGpCoreIdStrobeMask == 0 {
			return cg.FesMisterShellCoreMagic, nil
		}
		return f.gpi, nil
	case cg.FesMisterShellStatusOffset:
		return f.status, nil
	case cg.FesMisterShellFaultOffset:
		return f.fault, nil
	case cg.FesMisterShellReplyOffset:
		return f.reply, nil
	case cg.FesMisterShellUartOffset:
		return 0, nil
	case cg.FesMisterShellAudioCapCsrOffset:
		csr := (f.audioCapMagic << 16) | uint32(len(f.audioCapFIFO))&cg.FesMisterShellAudioCapLevelMask
		if f.audioCapOverflow {
			csr |= cg.FesMisterShellAudioCapOverflow
		}
		return csr, nil
	case cg.FesMisterShellAudioCapPopOffset:
		if len(f.audioCapFIFO) == 0 {
			return 0, nil
		}
		v := f.audioCapFIFO[0]
		f.audioCapFIFO = f.audioCapFIFO[1:]
		return v, nil
	default:
		return 0, computer.ErrArgument
	}
}

func (f *fakeMisterShellPort) Write32(offset, value uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch offset {
	case cg.FesMisterShellControlOffset:
		f.control = value & cg.FesMisterShellControlRun
		return nil
	case cg.FesMisterShellFaultOffset:
		f.fault &^= value
		return nil
	case cg.FesMisterShellAudioCapCsrOffset:
		if value&cg.FesMisterShellAudioCapClear != 0 {
			f.audioCapClears++
			f.audioCapFIFO = nil
			f.audioCapOverflow = false
		}
		return nil
	case cg.FesMisterShellFileDataOffset:
		f.burstBank = append(f.burstBank, uint16(value), uint16(value>>16))
		return nil
	case cg.FesMisterShellFileCommitOffset:
		n := int(value)
		if n > len(f.burstBank) {
			f.fault |= cg.FesMisterShellFaultFile
			f.burstBank = nil
			return nil
		}
		f.curCmd = append(f.curCmd, f.burstBank[:n]...)
		f.burstBank = nil
		return nil
	case cg.FesMisterShellGpoOffset:
		f.gpo = value
		if value&cg.FesMisterShellGpCoreIdStrobeMask == 0 {
			f.gpi = cg.FesMisterShellCoreMagic
			return nil
		}
		baseGpi := cg.FesMisterShellGpVersion << cg.FesMisterShellGpVersionShift
		if f.wide {
			baseGpi |= cg.FesMisterShellGpWideMask
		}
		target := ""
		if value&cg.FesMisterShellGpUserSelectMask != 0 {
			target = "user"
		} else if value&cg.FesMisterShellGpFileSelectMask != 0 {
			target = "file"
		}
		if target == "" {
			if f.activeTarget != "" && len(f.curCmd) > 0 {
				cp := append([]uint16(nil), f.curCmd...)
				if f.activeTarget == "user" {
					f.userCmds = append(f.userCmds, cp)
					if cp[0] == 0x1e && len(cp) == 9 {
						copy(f.statusWords[:], cp[1:])
					}
					if cp[0] == 0x02 && len(cp) >= 3 {
						f.joyWords = append(f.joyWords, uint32(cp[1])|(uint32(cp[2])<<16))
					}
					if cp[0]&0xff == 0x18 && f.sdOnWrite != nil && len(cp) > 1 {
						slot := uint((cp[0] >> 8) & 0xf)
						var data []byte
						for _, w := range cp[1:] {
							data = append(data, byte(w))
							if f.wide {
								data = append(data, byte(w>>8))
							}
						}
						f.sdOnWrite(slot, 0, data)
					}
				} else {
					if cp[0] == 0x55 {
						f.fileStatus = f.statusWords
					}
					f.fileCmds = append(f.fileCmds, cp)
				}
				f.curCmd = nil
			}
			f.activeTarget = ""
			f.strobeHigh = false
			f.gpi = baseGpi
			return nil
		}
		f.activeTarget = target
		strobe := value&cg.FesMisterShellGpStrobeMask != 0
		if strobe && !f.strobeHigh {
			word := uint16(value & cg.FesMisterShellGpDataMask)
			f.curCmd = append(f.curCmd, word)
			resp := word
			if target == "user" && len(f.curCmd) >= 2 && f.curCmd[0] == 0x14 {
				idx := len(f.curCmd) - 2
				if idx < len(f.config) {
					resp = uint16(f.config[idx])
				} else {
					resp = 0
				}
			} else if target == "user" && len(f.curCmd) >= 2 && f.curCmd[0] == 0x2e {
				if f.maskFn != nil {
					resp = f.maskFn()
				} else {
					resp = 0
				}
			} else if target == "user" && len(f.curCmd) >= 1 && f.curCmd[0] == 0x16 && f.sdStatus != nil {
				st := f.sdStatus()
				if len(f.curCmd)-1 < len(st) {
					resp = st[len(f.curCmd)-1]
				}
			} else if target == "user" && len(f.curCmd) >= 2 && f.curCmd[0]&0xff == 0x18 && f.sdReadData != nil {
				resp = 0
			} else if target == "user" && len(f.curCmd) >= 2 && f.curCmd[0] == 0x34 {
				resp = 0
			}
			f.strobeHigh = true
			f.gpi = baseGpi | cg.FesMisterShellGpAckMask | uint32(resp)
		} else if !strobe && f.strobeHigh {
			f.strobeHigh = false
			f.gpi = baseGpi
		}
		return nil
	case cg.FesMisterShellDisplayOffset:
		op := uint8(value >> 24)
		idx := uint8(value >> 16)
		arg := uint16(value)
		nextToggle := (f.reply & cg.FesMisterShellReplyToggle) ^ cg.FesMisterShellReplyToggle
		var out uint16
		switch uint32(op) {
		case cg.FesComputerOpcodeMenuInfo:
			switch idx {
			case 0:
				out = 1280
			case 1:
				out = 720
			case 2:
				out = 5120
			case 3:
				out = uint16((1280 * 720 * 4) & 0xffff)
			case 4:
				out = uint16((1280 * 720 * 4) >> 16)
			case 5:
				out = 0
			case 6:
				out = uint16((4 << 20) >> 16)
			case 7:
				out = 2
			case 8:
				out = 2
			case 9:
				var st uint16 = 8
				if f.displayLayout != 0 {
					st |= 1
				}
				if f.displayEnabled {
					st |= 2
					st &^= 8
				}
				out = st
			case 14:
				out = 80
			case 15:
				out = 0
			case 16:
				out = 960
			case 17:
				out = 720
			}
		case cg.FesComputerOpcodeMenuConfigure:
			f.displayLayout = arg
		case cg.FesComputerOpcodeMenuControl:
			switch idx {
			case 0:
				f.displayEnabled = arg != 0
			case 1:
				f.displaySuppr = arg != 0
				f.displayCrop960 = arg == 7
			}
		}
		f.reply = nextToggle | uint32(out)
		return nil
	default:
		return computer.ErrArgument
	}
}

type misterShellCPU struct {
	*reloadCPU
	msPort   *fakeMisterShellPort
	winMem   *fakeWindowMem
	winIO    *fakeWindowIO
	baseAddr uint64
}

func (c *misterShellCPU) WithMisterShellBatch(base uint64, send func(computer.IO) error) error {
	return send(c.msPort)
}

func (c *misterShellCPU) ReadPhysical32(address uint64) (uint32, error) {
	if c.msPort != nil && address >= c.baseAddr && address < c.baseAddr+uint64(cg.FesMisterShellSpan) {
		return c.msPort.Read32(uint32(address - c.baseAddr))
	}
	return c.reloadCPU.ReadPhysical32(address)
}

func (c *misterShellCPU) WritePhysical32(address uint64, value uint32) error {
	if c.msPort != nil && address >= c.baseAddr && address < c.baseAddr+uint64(cg.FesMisterShellSpan) {
		return c.msPort.Write32(uint32(address-c.baseAddr), value)
	}
	return c.reloadCPU.WritePhysical32(address, value)
}

func buildMisterShellPackageBytes(t *testing.T, loader *ProgramLoader) ([]byte, string) {
	t.Helper()
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, 128)
	payloadSum := fmtSum256(payload)
	manifest := fmtManifest(loader.platform.Platform, loader.platform.Device, len(payload), payloadSum)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "core.rbf"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := corepackage.CanonicalArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := corepackage.RetainArchive(t.Context(), int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return raw, archive.Inspection().PackageID
}

func fmtSum256(b []byte) string {
	s := sha256.Sum256(b)
	return strings.ToLower(strings.TrimSpace(string(hexBytes(s[:]))))
}

func hexBytes(b []byte) []byte {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexDigits[v>>4]
		out[i*2+1] = hexDigits[v&0xf]
	}
	return out
}

func fmtManifest(platform, device string, size int, sum string) string {
	return `format = 2

[core]
id = "mister.nes"
name = "NES"
description = "MiSTer NES"
version = "1.0.0"

[target]
platform = "` + platform + `"
device = "` + device + `"
programming_profile = "` + runtimeadmission.DE25MisterShellProfile + `"

[payload]
file = "core.rbf"
size = ` + strings.TrimSpace(strconvItoa(size)) + `
sha256 = "` + sum + `"

[abi]
id = "` + runtimeadmission.DE25MisterShellABIID + `"
major = 1
minor = 3

[build]
id = "0dcbcbcdc488833d902af13c58aa8565"
repository = "https://example.invalid/fes.git"
revision = "` + strings.Repeat("b", 40) + `"
recipe_sha256 = "` + strings.Repeat("c", 64) + `"
toolchain = "quartus-pro 26.3"

[[interfaces]]
id = "fes.audio.pcm-s16-stereo-48k"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.capture.de25-native"
major = 1
minor = 0
required = false

[[interfaces]]
id = "fes.fabric.de25-hps-window"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.fabric.de25-scanout"
major = 1
minor = 3
required = true

[[interfaces]]
id = "fes.fabric.video.display-plane"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.gamepad"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.media.blob"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.media.blob-stream"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.memory.hps-ddr"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.video.fixed-720p60"
major = 1
minor = 0
required = true

[[interfaces]]
id = "fes.video.session-display"
major = 1
minor = 0
required = true
`
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestDE25MisterShellLifecycleMediaStreamCpuHdmiGamepad(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}

	msPort := newFakeMisterShellPort("NES;;F,NESFDSNSF,Load *.NES;O[72:70],System Type,Auto,NTSC,PAL;H8O[73],DIP 1,Off,On;jn,A,B,Select,Start,X,Y,L,R;", true)
	msCPU := &misterShellCPU{
		reloadCPU: r.f.cpu,
		msPort:    msPort,
		winMem:    &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)},
		winIO: &fakeWindowIO{regs: map[uint32]uint32{
			cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
			cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
			cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
		}},
		baseAddr: r.f.loader.control.ArchitecturalLWBase + r.f.loader.control.BridgeBase + uint64(cg.FesMisterShellPeripheralOffset),
	}
	loader.boot.cpu = msCPU
	r.f.s.state.loader = loader

	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = sharedStore

	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, generation uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(msCPU.winIO, msCPU.winMem, hpswindow.GrantConfig{
			Generation: generation,
			Base:       0x20000000,
			Span:       span,
		})
	}); err != nil {
		t.Fatal(err)
	}

	fakeHdmi := newTestCpuHdmiBackend(t)
	r.f.s.state.cpuHdmiBackendOpen = func(ctx context.Context, p *programService, view ProgramServiceStatus) (cpuhdmi.Backend, error) {
		disp := p.computer.SessionDisplay()
		if err := disp.ConfigureSessionDisplay(ctx); err != nil {
			return nil, err
		}
		if err := disp.EnableSessionDisplay(ctx); err != nil {
			return nil, err
		}
		if err := disp.SetSessionDisplayPresenterSuppressed(ctx, true); err != nil {
			return nil, err
		}
		return fakeHdmi, nil
	}
	r.f.s.state.sessionDisplayBackendOpen = func(context.Context, *programService, ProgramServiceStatus) (sessionDisplayBackend, error) {
		return &fakeSessionDisplayBackend{openPic: stdimage.Rect(80, 0, 1040, 720)}, nil
	}

	nic, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	prefs := &ProgramPreferences{}
	if err := r.f.s.AttachPreferences(prefs); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:11")}}
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00f9", Token: "secret-ms", Port: 8283}
	if _, err := backend.NewControllableTargetService(ep.rt, cfg, r.f.s.Status().Owner, testProgramBootID, nil); err != nil {
		t.Fatal(err)
	}

	httpCli := &http.Client{Transport: ep}
	baseURL, _ := url.Parse("http://native.invalid")
	lease := targetclient.NewKitLease(baseURL, cfg.Token, httpCli, "test@host", "mister-shell")
	defer func() { _ = lease.Close(context.Background()) }()
	client := targetclient.NewClient(baseURL, cfg.Token, httpCli).WithKitLease(lease)

	// 1. Capabilities advertises de25-mister-shell-v1 + fes.mister-shell at the generated minor.
	capReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://native.invalid/v1/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	capResp, err := httpCli.Do(capReq)
	if err != nil || capResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/capabilities = %v err=%v", capResp, err)
	}
	var caps protocol.TargetCapabilities
	_ = json.NewDecoder(capResp.Body).Decode(&caps)
	_ = capResp.Body.Close()
	if !caps.MediaExtension {
		t.Fatal("typed cartridge streams unavailable to the launcher")
	}
	if !slices.Contains(caps.ProgrammingProfiles, runtimeadmission.DE25MisterShellProfile) {
		t.Fatalf("missing %s in capabilities profiles: %+v", runtimeadmission.DE25MisterShellProfile, caps.ProgrammingProfiles)
	}
	hasShellABI := false
	for _, abi := range caps.ABIs {
		if abi.ID == runtimeadmission.DE25MisterShellABIID && abi.Major == 1 && abi.Minor == cg.FesMisterShellABIMinor {
			hasShellABI = true
		}
	}
	if !hasShellABI {
		t.Fatalf("missing fes.mister-shell 1.%d in ABIs: %+v", cg.FesMisterShellABIMinor, caps.ABIs)
	}

	// 2. InspectCore + LoadCore for fes.mister-shell 1.3 mister.nes.
	fcoreBytes, pkgID := buildMisterShellPackageBytes(t, loader)
	insp, err := client.InspectCore(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil || !insp.Compatible || insp.PackageID != pkgID {
		t.Fatalf("InspectCore(mister.nes) = %+v err=%v", insp, err)
	}
	st, err := client.LoadCore(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil || st.State != protocol.StateActive || st.CorePackage == nil ||
		st.CorePackage.PackageID != pkgID || !st.CorePackage.Gamepad ||
		!protocol.MediaStreamCapable(st.CorePackage) || !protocol.CpuHdmiCapable(st.CorePackage) {
		t.Fatalf("LoadCore(mister.nes) = %+v err=%v", st, err)
	}
	if r.f.s.state.window == nil {
		t.Fatal("expected HPS window opened for fes.mister-shell 1.3")
	}

	// 3. Start CPU-HDMI via POST /v1/session/cpu-hdmi -> configures/enables Display channel.
	cpuReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/v1/session/cpu-hdmi",
		strings.NewReader(`{"action":"start","mode":"beam","scale":"bilinear","crt":"none","stripes":8}`))
	cpuReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	cpuReq.Header.Set("Content-Type", "application/json")
	cpuReq.Header.Set(agentapi.KitLeaseHeader, lease.CurrentToken())
	protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: st.CorePackage.Generation}.SetHeaders(cpuReq.Header)
	cpuResp, err := httpCli.Do(cpuReq)
	if err != nil || cpuResp.StatusCode != http.StatusOK {
		t.Fatalf("cpu-hdmi start resp=%v err=%v", cpuResp, err)
	}
	_ = cpuResp.Body.Close()
	if !msPort.displayEnabled || !msPort.displaySuppr {
		t.Fatalf("expected display enabled & presenter suppressed, got enabled=%v suppr=%v", msPort.displayEnabled, msPort.displaySuppr)
	}

	// 3b. SessionDisplayCapable + SetSessionDisplay while CpuHdmi is active uses SessionDisplay() without nil-computer panic.
	if !protocol.SessionDisplayCapable(st.CorePackage) {
		t.Fatalf("expected SessionDisplayCapable(mister.nes)=true: %+v", st.CorePackage)
	}
	sdBind := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: st.CorePackage.Generation}
	if apiErr := r.f.s.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, sdBind); apiErr != nil {
		t.Fatalf("SetSessionDisplay(focused) during CpuHdmi: %v", apiErr)
	}
	if apiErr := r.f.s.SetSessionDisplay(ctx, protocol.SessionDisplayClosed, sdBind); apiErr != nil {
		t.Fatalf("SetSessionDisplay(closed) during CpuHdmi: %v", apiErr)
	}

	// 4. Stream a 24 KiB NES ROM via POST /v1/development/media-stream -> FileIO 0x55/0x56/0x53/0x54/0x53,
	// verifying that backend.operation stays unlocked while reading the request body.
	rom := bytes.Repeat([]byte{0x4e, 0x45, 0x53, 0x1a, 0xde, 0xad, 0xbe, 0xef}, 3072)
	br := &blockingMidRead{data: rom, entered: make(chan struct{}), release: make(chan struct{})}
	target := controllableProgramTarget{
		programTarget: programTarget{service: r.f.s, owner: r.f.s.Status().Owner, bootID: testProgramBootID},
		backend:       backend,
	}
	mediaBind := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: st.CorePackage.Generation, Stream: true}
	mediaDone := make(chan *protocol.APIError, 1)
	go func() {
		_, apiErr := target.LoadDevelopmentMedia(ctx, int64(len(rom)), br, mediaBind)
		mediaDone <- apiErr
	}()
	select {
	case <-br.entered:
	case apiErr := <-mediaDone:
		t.Fatalf("LoadDevelopmentMedia returned before reading body: %+v", apiErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for LoadDevelopmentMedia to read body")
	}
	if err := backend.lockOperation(ctx); err != nil {
		close(br.release)
		t.Fatalf("backend.operation held during LoadDevelopmentMedia body read: %v", err)
	}
	backend.operation.Unlock()
	close(br.release)
	if apiErr := <-mediaDone; apiErr != nil {
		t.Fatalf("LoadDevelopmentMedia blocked read failed: %+v", apiErr)
	}
	msPort.fileCmds = nil
	msReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/v1/development/media-stream", bytes.NewReader(rom))
	msReq.Header.Set("Authorization", "Bearer "+cfg.Token)
	msReq.Header.Set("Content-Type", "application/octet-stream")
	msReq.Header.Set(agentapi.KitLeaseHeader, lease.CurrentToken())
	// Even a bound stream cannot opt a volatile developer session into
	// library preferences or add it to the editor.
	mediaBind.GameID, mediaBind.BaseMediaID, mediaBind.Extension = "nes-demo", sha256HexBytes(rom), "nes"
	mediaBind.SetHeaders(msReq.Header)
	msResp, err := httpCli.Do(msReq)
	if err != nil || msResp.StatusCode != http.StatusOK {
		t.Fatalf("media-stream resp=%v err=%v", msResp, err)
	}
	_ = msResp.Body.Close()
	var received []byte
	for _, cmd := range msPort.fileCmds {
		if cmd[0] == 0x54 {
			for _, w := range cmd[1:] {
				received = append(received, byte(w))
				if len(received) < len(rom) {
					received = append(received, byte(w>>8))
				}
			}
		}
	}
	if !bytes.Equal(received, rom) {
		t.Fatalf("streamed ROM mismatch got=%d want=%d", len(received), len(rom))
	}

	// 5. Exercise 12-bit ControllerButtons mapping onto UIO 0x02 joystick 0.
	sess := backend.session
	if err := r.f.s.ControllerButtons(ctx, sess, 0, mistershell.PadRight|mistershell.PadStart|mistershell.PadR); err != nil {
		t.Fatalf("ControllerButtons: %v", err)
	}
	wantJoy := uint32((1 << 0) | (1 << 7) | (1 << 11))
	if len(msPort.joyWords) == 0 || msPort.joyWords[len(msPort.joyWords)-1] != wantJoy {
		t.Fatalf("joyWords=%#x want last=%#x", msPort.joyWords, wantJoy)
	}

	// 5b. Multi-port buttons (ports 1..3), ignored port 4, analog stick delta, and PS/2 keyboard events.
	msPort.mu.Lock()
	msPort.userCmds = nil
	msPort.mu.Unlock()
	if err := r.f.s.ControllerButtons(ctx, sess, 1, mistershell.PadLeft); err != nil {
		t.Fatalf("ControllerButtons(port 1): %v", err)
	}
	if err := r.f.s.ControllerButtons(ctx, sess, 3, mistershell.PadUp); err != nil {
		t.Fatalf("ControllerButtons(port 3): %v", err)
	}
	if err := r.f.s.ControllerButtons(ctx, sess, 4, mistershell.PadDown); err != nil {
		t.Fatalf("ControllerButtons(port 4): %v", err)
	}
	if err := r.f.s.controllerInput(ctx, sess, 0, 0, [2]int8{42, -17}); err != nil {
		t.Fatalf("controllerInput(analog): %v", err)
	}
	if err := r.f.s.controllerInput(ctx, sess, 0, 0, [2]int8{42, -17}); err != nil {
		t.Fatalf("controllerInput(analog duplicate): %v", err)
	}
	var kbRows [9]uint16
	kbRows[0] = 1 << 4 // HID usage 0x04 ('A') -> PS/2 0x1C
	if err := r.f.s.KeyboardEvents(ctx, sess, kbRows); err != nil {
		t.Fatalf("KeyboardEvents(press): %v", err)
	}
	if !r.f.s.MisterKeyboardPending() {
		t.Fatal("expected MisterKeyboardPending() == true after KeyboardEvents(press)")
	}
	if _, err := r.f.s.ServiceKeyboard(ctx, sess); err != nil {
		t.Fatalf("ServiceKeyboard(press): %v", err)
	}
	if r.f.s.MisterKeyboardPending() {
		t.Fatal("expected MisterKeyboardPending() == false after ServiceKeyboard(press)")
	}
	if err := r.f.s.KeyboardEvents(ctx, sess, [9]uint16{}); err != nil {
		t.Fatalf("KeyboardEvents(release): %v", err)
	}
	if _, err := r.f.s.ServiceKeyboard(ctx, sess); err != nil {
		t.Fatalf("ServiceKeyboard(release): %v", err)
	}
	if err := r.f.s.controllerSticks(ctx, sess, 2, 0, [4]int8{1, 2, 3, 4}); err != nil {
		t.Fatalf("controllerSticks: %v", err)
	}
	msPort.mu.Lock()
	sawSticks := 0
	for _, cmd := range msPort.userCmds {
		if len(cmd) == 3 && cmd[1] == 2 && (cmd[0] == 0x1a && cmd[2] == 0x0201 || cmd[0] == 0x3d && cmd[2] == 0x0403) {
			sawSticks++
		}
	}
	msPort.mu.Unlock()
	if sawSticks != 2 {
		t.Fatalf("pad 3's two sticks: saw %d of 2 commands", sawSticks)
	}
	msPort.mu.Lock()
	var sawJoy1, sawJoy3, sawAnalogL, sawAnalogR, sawKeyPress, sawKeyRelease bool
	analogCount := 0
	for _, cmd := range msPort.userCmds {
		switch cmd[0] {
		case 0x03:
			sawJoy1 = true
		case 0x11:
			if len(cmd) == 3 && cmd[1] == uint16(1<<3) {
				sawJoy3 = true
			}
		case 0x05:
			if len(cmd) == 2 && cmd[1] == 0x1c {
				sawKeyPress = true
			} else if len(cmd) == 3 && cmd[1] == 0xf0 && cmd[2] == 0x1c {
				sawKeyRelease = true
			}
		case 0x1a:
			if len(cmd) == 3 && cmd[1] == 0 {
				analogCount++
			}
			if len(cmd) == 3 && cmd[1] == 0 && cmd[2] == (uint16(0xef)<<8|uint16(42)) {
				sawAnalogL = true
			}
		case 0x3d:
			if len(cmd) == 3 && cmd[1] == 0 && cmd[2] == 0 {
				sawAnalogR = true
			}
		}
	}
	msPort.mu.Unlock()
	if !sawJoy1 || !sawJoy3 || !sawAnalogL || !sawAnalogR || analogCount != 1 || !sawKeyPress || !sawKeyRelease {
		t.Fatalf("mister parity cmds missing: joy1=%v joy3=%v analogL=%v analogR=%v analogCount=%d keyPress=%v keyRelease=%v",
			sawJoy1, sawJoy3, sawAnalogL, sawAnalogR, analogCount, sawKeyPress, sawKeyRelease)
	}

	// 6. Stop returns cleanly to idle MENU and releases HPS window + stops CpuHdmi.
	stopped, err := client.Stop(ctx)
	if err != nil || stopped.State != protocol.StateIdle {
		t.Fatalf("Stop = %+v err=%v", stopped, err)
	}
	fakeHdmi.mu.Lock()
	hdmiClosed := fakeHdmi.closed
	fakeHdmi.mu.Unlock()
	if !hdmiClosed || r.f.s.state.window != nil || msPort.control != 0 {
		t.Fatalf("unexpected stop state hdmiClosed=%v win=%v control=%#x", hdmiClosed, r.f.s.state.window, msPort.control)
	}

	// 7. Retained initial media >16 KiB bypasses ZX81 tape budget during LaunchUploaded.
	msPort.fileCmds = nil
	archive, err := corepackage.RetainArchive(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil {
		t.Fatalf("RetainArchive: %v", err)
	}
	uploaded := packagestore.UploadedSelection{
		Archive: archive,
		Tape:    rom,
	}
	sess2, err := r.f.s.LaunchUploaded(ctx, r.f.s.Status().Generation, uploaded, false)
	if err != nil {
		t.Fatalf("LaunchUploaded with >16KiB initial MiSTer media: %v", err)
	}
	if st2 := r.f.s.Status(); st2.TapeBytes != len(rom) {
		t.Fatalf("expected TapeBytes=%d, got %d", len(rom), st2.TapeBytes)
	}
	var gotInit []byte
	for _, cmd := range msPort.fileCmds {
		if cmd[0] == 0x54 {
			for _, w := range cmd[1:] {
				gotInit = append(gotInit, byte(w))
				if len(gotInit) < len(rom) {
					gotInit = append(gotInit, byte(w>>8))
				}
			}
		}
	}
	if !bytes.Equal(gotInit, rom) {
		t.Fatalf("initial media mismatch got=%d want=%d", len(gotInit), len(rom))
	}
	if _, err := r.f.s.Return(ctx, sess2); err != nil {
		t.Fatalf("Return after initial-media session: %v", err)
	}

	// 8. Only the library path discovers options. On the next launch the
	// same port must see a region at reset release and a DIP after FileIO.
	if len(backend.CoreOptionTargets()) != 0 {
		t.Fatal("volatile developer launch changed library settings")
	}
	opts := LibraryLaunchOptions{Persistent: true, GameID: "nes-demo"}
	launch := func() ProgramSession {
		t.Helper()
		session, err := r.f.s.LaunchUploadedWithOptions(ctx, r.f.s.Status().Generation, uploaded, opts)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	first := launch()
	targets := backend.CoreOptionTargets()
	if len(targets) != 1 || len(targets[0].Schema.Options) != 2 || targets[0].GameID != opts.GameID {
		t.Fatalf("no cartridge options: %+v", targets)
	}
	entry := targets[0]
	var picks coreoptions.Profiles
	pinOption(t, &picks, entry, coreoptions.Core, entry.Schema.Options[0].Key, "v2")
	pinOption(t, &picks, entry, coreoptions.Game, entry.Schema.Options[1].Key, "v1")
	writeOptionProfiles(t, prefs, picks)
	if msPort.statusWords[4] != 0 {
		t.Fatal("edit changed the running cartridge")
	}
	if _, err := r.f.s.Return(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := launch()
	if got := msPort.statusWords[4]; got != 2<<6|1<<9 {
		t.Fatalf("wrong region and DIP on relaunch: %x", got)
	}
	if _, err := r.f.s.Return(ctx, second); err != nil {
		t.Fatal(err)
	}
	opts.GameID = "other"
	third := launch()
	if got := msPort.statusWords[4]; got != 2<<6 {
		t.Fatalf("DIP leaked into sibling: %x", got)
	}
	if _, err := r.f.s.Return(ctx, third); err != nil {
		t.Fatal(err)
	}

	// 9. An anonymous upload and the same bytes streamed over FileIO share
	// a profile. Switching to another cartridge clears its predecessor's DIP.
	opts.GameID = ""
	// FDS launches carry the user's BIOS ahead of the game. The library
	// digest covers the game, and the boot file must use its own index.
	envelope := append([]byte("FESBOOT1"), 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0xaa, 0xbb)
	envelope = append(envelope, rom...)
	uploaded.Tape = envelope
	anon := launch()
	anonymous := backend.CoreOptionTargets()
	if len(anonymous) != 1 || anonymous[0].GameID != "media-"+sha256HexBytes(rom) {
		t.Fatalf("anonymous identity: %+v", anonymous)
	}
	pinOption(t, &picks, anonymous[0], coreoptions.Game, entry.Schema.Options[1].Key, "v1")
	writeOptionProfiles(t, prefs, picks)
	if _, err := r.f.s.Return(ctx, anon); err != nil {
		t.Fatal(err)
	}
	uploaded.Tape = nil
	stream := launch()
	for i, data := range [][]byte{rom, {0, 1, 2}} {
		if err := r.f.s.LoadMisterShellMedia(ctx, stream, data); err != nil {
			t.Fatal(err)
		}
		if got := msPort.statusWords[4]; got != []uint16{2<<6 | 1<<9, 2<<6}[i] {
			t.Fatalf("wrong selection on stream %d: %x", i, got)
		}
		if got := backend.CoreOptionTargets(); len(got) != 1 || got[0].GameID != "media-"+sha256HexBytes(data) {
			t.Fatalf("stale streamed cartridge: %+v", got)
		}
	}
	if _, err := r.f.s.Return(ctx, stream); err != nil {
		t.Fatal(err)
	}

	// 10. Run the same protocol as a FogCast library launch. The bound
	// game overrides the core before FileIO. A digest mismatch or a hot
	// swap that needs another SDRAM clock cannot change the active title.
	pinOption(t, &picks, entry, coreoptions.Game, entry.Schema.Options[0].Key, "v1")
	writeOptionProfiles(t, prefs, picks)
	st, err = client.LoadLibraryCore(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes), pkgID)
	if err != nil || st.CorePackage == nil {
		t.Fatalf("load port for library stream: %v", err)
	}
	mediaBind.Generation = st.CorePackage.Generation
	mediaBind.Extension = "fds"
	upload := func(b protocol.DevelopmentMediaBinding) error {
		_, err := client.LoadDevelopmentMedia(ctx, int64(len(envelope)), bytes.NewReader(envelope), b)
		return err
	}
	msPort.fileCmds = nil
	bad := mediaBind
	bad.BaseMediaID = strings.Repeat("a", 64)
	if err := upload(bad); err == nil || len(msPort.fileCmds) != 0 || msPort.statusWords[4] != 2<<6 {
		t.Fatalf("bad digest changed hardware: err=%v status=%x", err, msPort.statusWords)
	}
	if err := upload(mediaBind); err != nil {
		t.Fatal(err)
	}
	if len(msPort.fileCmds) < 6 || !slices.Equal(msPort.fileCmds[0], []uint16{0x55, 0}) ||
		!slices.Equal(msPort.fileCmds[2], []uint16{0x54, 0xbbaa}) ||
		!slices.Equal(msPort.fileCmds[4], []uint16{0x55, 1 | 1<<6}) ||
		!slices.Equal(msPort.fileCmds[5], []uint16{0x56, 0x2e46, 0x4453}) {
		t.Fatal("bound extension did not select NES core's FDS file type")
	}
	if msPort.fileStatus[4] != 1<<6 || msPort.statusWords[4] != 1<<6|1<<9 {
		t.Fatalf("wrong region before transfer or DIP after it: pre=%x post=%x", msPort.fileStatus, msPort.statusWords)
	}
	other := mediaBind
	other.GameID = "another-title"
	msPort.fileCmds = nil
	if err := upload(other); err == nil || !strings.Contains(err.Error(), "relaunch") || len(msPort.fileCmds) != 0 ||
		msPort.statusWords[4] != 1<<6|1<<9 || target.Status().State != protocol.StateActive {
		t.Fatalf("unsafe region swap: err=%v status=%x", err, msPort.statusWords)
	}
	if got := backend.CoreOptionTargets(); len(got) != 1 || got[0].GameID != mediaBind.GameID {
		t.Fatalf("lost the active game after rejecting swap: %+v", got)
	}
	if err := upload(mediaBind); err != nil {
		t.Fatalf("previous session no longer usable: %v", err)
	}
	if _, err := client.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestDE25MisterShellScopedMACReceipt(t *testing.T) {
	want := maccontrol.Receipt{Owner: 42, Generation: 7}
	menu := &programServiceMenu{
		standardMACReceipt: func() (maccontrol.Receipt, bool) { return want, true },
	}
	for _, profile := range []string{de25MisterShellProfile, de25StandardProfile, runtimeadmission.DE25CoreV2Profile} {
		fn, ok := menu.scopedMACReceipt(fabricmodel.PackageIdentity{ProgrammingProfile: profile})
		if !ok || fn == nil {
			t.Fatalf("scopedMACReceipt(%q) = (%v, %t), want (non-nil, true)", profile, fn != nil, ok)
		}
		got, gotOK := fn()
		if !gotOK || got != want {
			t.Fatalf("scopedMACReceipt(%q)() = (%+v, %t), want (%+v, true)", profile, got, gotOK, want)
		}
	}
	if fn, ok := menu.scopedMACReceipt(fabricmodel.PackageIdentity{ProgrammingProfile: HPSFirstMenuProfile}); ok || fn != nil {
		t.Fatalf("scopedMACReceipt(%q) = (%v, %t), want (nil, false)", HPSFirstMenuProfile, fn != nil, ok)
	}
}

func TestDE25MisterN64PreflightAndStartUsesLoadN64(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, 128)
	manifest := strings.Replace(fmtManifest(loader.platform.Platform, loader.platform.Device, len(payload), fmtSum256(payload)), `id = "mister.nes"`, `id = "`+protocol.MisterN64Core+`"`, 1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "core.rbf"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := corepackage.CanonicalArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := corepackage.RetainArchive(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	pkgID := archive.Inspection().PackageID

	// Build a minimal valid little-endian .n64 NTSC ROM (64-byte header + data).
	rom := make([]byte, 0x2000)
	copy(rom[:4], []byte{0x40, 0x12, 0x37, 0x80})
	rom[0x3e^3] = 'E' // NTSC
	romPath := "fesdata3/games/n64/demo.N64"
	pkgPath := "fesdata3/core-library/archives/" + pkgID + ".fcore"
	bootNTSC := bytes.Repeat([]byte{0xa5}, n64BootBytes)
	r.f.files.files[pkgPath] = &fstest.MapFile{Data: raw}
	r.f.files.files[romPath] = &fstest.MapFile{Data: rom}
	r.f.files.files["fesdata3/games/n64/BIOS/boot.rom"] = &fstest.MapFile{Data: bootNTSC}

	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	store, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	sel, err := store.Retain(ctx, packagestore.Request{
		Path:      pkgPath,
		PackageID: pkgID,
		Tape: packagestore.TapeRequest{
			Path:   romPath,
			Format: packagestore.MisterN64Format,
			SHA256: fmtSum256(rom),
			Size:   int64(len(rom)),
		},
	})
	if err != nil {
		t.Fatalf("store.Retain(mister.n64): %v", err)
	}
	plan, err := loader.Preflight(sel)
	if err != nil {
		t.Fatalf("Preflight(mister.n64): %v", err)
	}
	prog := plan.state.program
	if prog.media0Ext != "n64" {
		t.Fatalf("prog.media0Ext = %q, want %q", prog.media0Ext, "n64")
	}
	wantCartSHA := prog.media0BaseSHA
	if err := prepareMisterN64(ctx, store, prog); err != nil {
		t.Fatalf("prepareMisterN64(NTSC): %v", err)
	}
	if prog.media0BaseSHA != wantCartSHA {
		t.Fatalf("prepareMisterN64 altered media0BaseSHA: got %q want %q", prog.media0BaseSHA, wantCartSHA)
	}
	cart, err := mistershell.ParseCartridgeLimit(prog.tape, mistershell.N64MaximumBytes)
	if err != nil || len(cart.Game()) != len(rom) || !bytes.HasPrefix(prog.tape, []byte("FESBOOT1")) {
		t.Fatalf("unexpected FESBOOT1 envelope after prepareMisterN64(NTSC): err=%v gameLen=%d totalLen=%d", err, len(cart.Game()), len(prog.tape))
	}
	if gotCount := uint32(prog.tape[8]) | uint32(prog.tape[9])<<8 | uint32(prog.tape[10])<<16 | uint32(prog.tape[11])<<24; gotCount != 1 {
		t.Fatalf("NTSC boot count = %d, want 1", gotCount)
	}
	if gotIdx := uint32(prog.tape[12]) | uint32(prog.tape[13])<<8 | uint32(prog.tape[14])<<16 | uint32(prog.tape[15])<<24; gotIdx != 0x00 {
		t.Fatalf("NTSC boot index = %#x, want 0x00", gotIdx)
	}
	if gotSize := uint32(prog.tape[16]) | uint32(prog.tape[17])<<8 | uint32(prog.tape[18])<<16 | uint32(prog.tape[19])<<24; gotSize != n64BootROMBytes {
		t.Fatalf("NTSC boot size = %d, want %d", gotSize, n64BootROMBytes)
	}
	// Already-enveloped FESBOOT1 cartridge is left unchanged.
	preWrappedLen := len(prog.tape)
	if err := prepareMisterN64(ctx, store, prog); err != nil || len(prog.tape) != preWrappedLen {
		t.Fatalf("prepareMisterN64 re-wrapped existing FESBOOT1: err=%v len=%d want=%d", err, len(prog.tape), preWrappedLen)
	}

	// PAL .z64 without boot1.rom/pif.pal.rom must fail cleanly.
	palROM := make([]byte, 0x2000)
	copy(palROM[:4], []byte{0x80, 0x37, 0x12, 0x40})
	palROM[0x3e] = 'P'
	palProg := &selectedProgram{identity: prog.identity, tape: append([]byte(nil), palROM...)}
	if err := prepareMisterN64(ctx, store, palProg); err == nil {
		t.Fatal("expected prepareMisterN64(PAL) without PAL boot ROM to fail")
	}
	// With pif.pal.rom in an extra BIOS root, PAL .v64 resolves index 0x40.
	prevExtra := ExtraBIOSRoots()
	t.Cleanup(func() { SetExtraBIOSRoots(prevExtra) })
	SetExtraBIOSRoots([]string{"custom-bios"})
	r.f.files.files["fesdata3/custom-bios/pif.pal.rom"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x5a}, n64BootROMBytes)}
	v64PAL := make([]byte, 0x2000)
	copy(v64PAL[:4], []byte{0x37, 0x80, 0x40, 0x12})
	v64PAL[0x3e^1] = 'P'
	v64Prog := &selectedProgram{identity: prog.identity, tape: v64PAL}
	if err := prepareMisterN64(ctx, store, v64Prog); err != nil {
		t.Fatalf("prepareMisterN64(v64 PAL extra root): %v", err)
	}
	v64Cart, err := mistershell.ParseCartridgeLimit(v64Prog.tape, mistershell.N64MaximumBytes)
	if err != nil || len(v64Cart.Game()) != len(v64PAL) || !bytes.HasPrefix(v64Prog.tape, []byte("FESBOOT1")) {
		t.Fatalf("unexpected v64 PAL FESBOOT1 envelope: err=%v gameLen=%d totalLen=%d", err, len(v64Cart.Game()), len(v64Prog.tape))
	}
	if gotCount := uint32(v64Prog.tape[8]) | uint32(v64Prog.tape[9])<<8 | uint32(v64Prog.tape[10])<<16 | uint32(v64Prog.tape[11])<<24; gotCount != 2 {
		t.Fatalf("v64 PAL boot count = %d, want 2", gotCount)
	}
	if gotIdx := uint32(v64Prog.tape[20]) | uint32(v64Prog.tape[21])<<8 | uint32(v64Prog.tape[22])<<16 | uint32(v64Prog.tape[23])<<24; gotIdx != 0x40 {
		t.Fatalf("v64 PAL second boot index = %#x, want 0x40", gotIdx)
	}

	// Verify startMisterShellExecution invokes LoadN64 (sends boot ROM slot 0x00 and byte-swaps .n64 to big-endian .z64).
	msPort := newFakeMisterShellPort("N64;;FS1,Z64N64V64,Load *.N64;", true)
	msCPU := &misterShellCPU{
		reloadCPU: r.f.cpu,
		msPort:    msPort,
		winMem:    &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)},
		winIO: &fakeWindowIO{regs: map[uint32]uint32{
			cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
			cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
			cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
		}},
		baseAddr: loader.control.ArchitecturalLWBase + loader.control.BridgeBase + uint64(cg.FesMisterShellPeripheralOffset),
	}
	svc := r.f.s.state
	svc.view = ProgramServiceStatus{
		State:      ProgramReady,
		Owner:      1,
		Generation: 1,
		Identity:   prog.identity,
	}
	svc.limits.Timeout = 5 * time.Second
	svc.hpsWindowOpen = func(_ context.Context, gen, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(msCPU.winIO, msCPU.winMem, hpswindow.GrantConfig{
			Generation: gen,
			Base:       0x20000000,
			Span:       span,
		})
	}
	ms, err := mistershell.Open(ctx, msPort, computer.Limits{Timeout: 5 * time.Second, Now: time.Now, Yield: func() {}}, cg.FesMisterShellABIMinor)
	if err != nil {
		t.Fatalf("mistershell.Open: %v", err)
	}
	svc.misterShellDriver = ms
	svc.limits.Now = time.Now
	now := svc.limits.Now()
	if _, err := svc.startMisterShellExecution(ctx, svc.view, prog, ms, &ProgramFetchObservation{Generation: 1}, now, &now); err != nil {
		t.Fatalf("startMisterShellExecution(mister.n64): %v", err)
	}
	var bootSent bool
	var received []byte
	for _, cmd := range msPort.fileCmds {
		if len(cmd) > 1 && cmd[0] == 0x54 {
			if len(received) == 0 && cmd[1] == 0xa5a5 {
				bootSent = true
				continue
			}
			for _, w := range cmd[1:] {
				received = append(received, byte(w), byte(w>>8))
			}
		}
	}
	if !bootSent {
		t.Fatalf("expected LoadN64 to send PIF boot ROM over FileIO before cartridge")
	}
	if len(received) < 4 {
		t.Fatalf("expected LoadN64 to send ROM bytes over FileIO, got %d bytes (cmds=%d)", len(received), len(msPort.fileCmds))
	}
	if !bytes.Equal(received[:4], []byte{0x80, 0x37, 0x12, 0x40}) {
		t.Fatalf("expected LoadN64 to byte-swap .n64 header to z64 magic, got %x", received[:4])
	}
}
