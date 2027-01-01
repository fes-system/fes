// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func buildTestZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFindGrepDUAndUnzip(t *testing.T) {
	fs := newMemFS(true)
	ctx := context.Background()
	_ = fs.MkdirAll(ctx, "FES/ROMS")
	_ = fs.ReplaceFile(ctx, "FES/BOOT.CFG", []byte("default=linux\nnext=fesos\n"))
	_ = fs.ReplaceFile(ctx, "FES/ROMS/GAME.TXT", []byte("hello retro world\nsecond line\n"))
	_ = fs.ReplaceFile(ctx, "FES/PACK.ZIP", buildTestZip(t, map[string]string{
		"sub/hello.txt": "inside zip\n",
	}))
	_ = fs.ReplaceFile(ctx, "FES/EVIL.ZIP", buildTestZip(t, map[string]string{
		"../escape.txt": "boom",
	}))

	s := NewSession(Config{FS: fs, Hostname: "test", Username: "local"})

	// find
	var out, errBuf bytes.Buffer
	if rc := s.Exec(ctx, "find /FES -name \"*.CFG\" -type f", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("find rc=%d err=%s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "/FES/BOOT.CFG") {
		t.Fatalf("find missing BOOT.CFG: %q", out.String())
	}

	// grep
	out.Reset()
	errBuf.Reset()
	if rc := s.Exec(ctx, "grep -i -n RETRO /FES/ROMS/GAME.TXT", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("grep rc=%d err=%s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "1:hello retro world") {
		t.Fatalf("unexpected grep output: %q", out.String())
	}
	out.Reset()
	if rc := s.Exec(ctx, "grep MISSING /FES/BOOT.CFG", nil, &out, &errBuf); rc != 1 {
		t.Fatalf("expected grep exit 1 for no match, got %d", rc)
	}

	// du
	out.Reset()
	errBuf.Reset()
	if rc := s.Exec(ctx, "du -s /FES", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("du rc=%d err=%s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "/FES") {
		t.Fatalf("unexpected du output: %q", out.String())
	}

	// unzip list & extract
	out.Reset()
	errBuf.Reset()
	if rc := s.Exec(ctx, "unzip -l /FES/PACK.ZIP", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("unzip -l rc=%d err=%s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "sub/hello.txt") {
		t.Fatalf("unzip -l missing entry: %q", out.String())
	}
	out.Reset()
	errBuf.Reset()
	if rc := s.Exec(ctx, "unzip /FES/PACK.ZIP -d /FES/OUT", nil, &out, &errBuf); rc != 0 {
		t.Fatalf("unzip rc=%d err=%s", rc, errBuf.String())
	}
	got, err := fs.ReadFile("FES/OUT/sub/hello.txt")
	if err != nil || string(got) != "inside zip\n" {
		t.Fatalf("extracted file mismatch: err=%v got=%q", err, got)
	}

	// zip-slip rejection
	out.Reset()
	errBuf.Reset()
	if rc := s.Exec(ctx, "unzip /FES/EVIL.ZIP -d /FES/OUT", nil, &out, &errBuf); rc == 0 {
		t.Fatalf("expected unzip to reject path traversal entry")
	}
	if !strings.Contains(errBuf.String(), "unsafe") {
		t.Fatalf("expected unsafe error, got %q", errBuf.String())
	}
}

func TestSystemToolsFSCheckScreenshotNetHWCoreSSHAndPackages(t *testing.T) {
	fs := newMemFS(true)
	ctx := context.Background()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(1, 1, color.RGBA{R: 10, G: 20, B: 30, A: 255})

	var (
		synced    bool
		pairedFor time.Duration
		forgotMAC string
		stopped   bool
		sshState  = SSHConfigSummary{Configured: false, Running: false}
		selCore   string
		selPkg    string
		rmPkg     string
	)
	var schedStatus FSCheckScheduleStatus
	var schedReboots int
	var schedCleared bool
	s := NewSession(Config{
		FS:       fs,
		Hostname: "de25",
		Username: "local",
		Tools: Tools{
			FSCheck: &FSCheckOps{
				CheckFAT: func(_ context.Context, fix bool) (FATCheckReport, error) {
					return FATCheckReport{Label: "FES", TotalClusters: 100, FreeClusters: 90, UsedClusters: 10, Clean: true, DirtyAfter: false, Repairs: func() []string {
						if fix {
							return []string{"checked"}
						}
						return nil
					}()}, nil
				},
				CheckExt4: func(_ context.Context) (Ext4CheckReport, error) {
					return Ext4CheckReport{Label: "FESDATA3", BlockSize: 4096, CleanState: true, SuperblockCsumOK: true, RootInodeOK: true, Clean: true}, nil
				},
				Sync: func(_ context.Context) error { synced = true; return nil },
				ScheduleStatus: func(_ context.Context) (FSCheckScheduleStatus, error) {
					return schedStatus, nil
				},
				Schedule: func(_ context.Context, target, returnOS string, rebootNow bool) (FSCheckScheduleStatus, error) {
					schedStatus.Pending = true
					schedStatus.PendingTarget = target
					schedStatus.PendingReturn = returnOS
					if rebootNow {
						schedReboots++
					}
					return schedStatus, nil
				},
				CancelSchedule: func(_ context.Context) (bool, error) {
					schedCleared = schedStatus.Pending
					schedStatus.Pending = false
					return schedCleared, nil
				},
			},
			CaptureScreen: func(_ context.Context) (*image.RGBA, string, error) {
				return img, "tenfoot", nil
			},
			NetDiag: &NetDiagOps{
				Ping: func(_ context.Context, target netip.Addr, _, seq uint16, _ time.Duration) (PingResult, error) {
					if target == netip.MustParseAddr("192.0.2.1") {
						return PingResult{}, errors.New("timeout")
					}
					return PingResult{Target: target, Seq: seq, Bytes: 40, TTL: 64, RTT: 2 * time.Millisecond}, nil
				},
				ResolveA: func(_ context.Context, host, _ string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr("192.168.1.1")}, nil
				},
				NTPStatus: func() (NTPStatus, bool) {
					return NTPStatus{Synced: true, Server: "192.168.1.1", SyncCount: 1, LastSync: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}, true
				},
				NTPSync: func(_ context.Context) (NTPStatus, error) {
					return NTPStatus{Synced: true, Server: "192.168.1.1", SyncCount: 2, RTT: 5 * time.Millisecond}, nil
				},
			},
			Hardware: &HardwareOps{
				USBInfo: func() (USBSummary, bool) {
					return USBSummary{Mode: "uart+shared-usb-multi", Keyboards: 1, Devices: []USBDeviceInfo{{Address: 1, Vendor: 0x046d, Product: 0xc52b, Class: 3, Speed: "full", Name: "Logitech"}}}, true
				},
				HDMIStatus: func() (HDMISummary, bool) {
					return HDMISummary{ChipRev: 0x13, HPD: true, MonitorSense: true, PLLLocked: true, VIC: 4, Width: 1280, Height: 720, EDIDPresent: true, Manufacturer: "DEL", MonitorName: "U2415"}, true
				},
				HDMIReinit: func(_ context.Context) (HDMISummary, error) {
					return HDMISummary{ChipRev: 0x13, HPD: true, PLLLocked: true, VIC: 4, Width: 1280, Height: 720}, nil
				},
				BTStatus: func() (BTSummary, bool) {
					return BTSummary{DongleConnected: true, DongleName: "RTL8761BU", ConnectedCount: 1, Devices: []BTDeviceInfo{{Address: "AA:BB:CC:DD:EE:FF", Name: "DualSense", Kind: "dualsense", Connected: true, Bonded: true, Slot: 0}}}, true
				},
				BTStartPairing: func(d time.Duration) error { pairedFor = d; return nil },
				BTStopPairing:  func() error { pairedFor = 0; return nil },
				BTForget:       func(_ context.Context, addr string) error { forgotMAC = addr; return nil },
			},
			Core: &CoreOps{
				Status: func() (CoreSummary, bool) {
					return CoreSummary{State: "running", CoreID: "fes.zx81", PackageID: "pkg-1", Owner: 1, Generation: 2, MediaUnits: []CoreMediaUnit{{Unit: 0, Name: "tape", Format: "tzx", Inserted: true}}}, true
				},
				Stop: func(_ context.Context) error { stopped = true; return nil },
			},
			ListPackages: func(_ context.Context) ([]PackageSummary, error) {
				return []PackageSummary{{CoreID: "fes.zx81", Version: "1.0.0", PackageID: "pkg-1", Selected: true}}, nil
			},
			Packages: &PackageOps{
				Select: func(_ context.Context, c, p string) error { selCore, selPkg = c, p; return nil },
				Remove: func(_ context.Context, p string) error { rmPkg = p; return nil },
			},
			SSH: &SSHOps{
				Status: func(_ context.Context) (SSHConfigSummary, error) { return sshState, nil },
				Enable: func(_ context.Context, user, pw string, port uint16) error {
					sshState = SSHConfigSummary{Configured: true, Username: user, HasPassword: pw != "", Port: port}
					return nil
				},
				SetPassword: func(_ context.Context, pw string) error { sshState.HasPassword = pw != ""; return nil },
				SetPort:     func(_ context.Context, p uint16) error { sshState.Port = p; return nil },
				Disable:     func(_ context.Context) error { sshState = SSHConfigSummary{}; return nil },
			},
		},
	})

	run := func(cmd string) (int, string, string) {
		var o, e bytes.Buffer
		rc := s.Exec(ctx, cmd, nil, &o, &e)
		return rc, o.String(), e.String()
	}

	if rc, o, e := run("fsck"); rc != 0 || !strings.Contains(o, "FAT32 (/): CLEAN") || !strings.Contains(o, "ext4 (/fesdata3): CLEAN") {
		t.Fatalf("fsck rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("fsck status"); rc != 0 || !strings.Contains(o, "pending: none") || !strings.Contains(o, "last_log: none") {
		t.Fatalf("fsck status rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("fsck log"); rc != 0 || !strings.Contains(o, "no offline repair log") {
		t.Fatalf("fsck log empty rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, _, _ := run("fsck schedule --return bad"); rc == 0 {
		t.Fatalf("expected invalid --return to fail")
	}
	if rc, o, e := run("fsck schedule all --return linux --reboot"); rc != 0 || schedReboots != 1 || !strings.Contains(o, "target=all return=linux") {
		t.Fatalf("fsck schedule rc=%d reboots=%d out=%q err=%q", rc, schedReboots, o, e)
	}
	schedStatus.HasLastLog = true
	schedStatus.LastLog = "result=CLEAN\nrepaired: reclaimed 5 orphan cluster(s)\n"
	if rc, o, e := run("fsck status"); rc != 0 || !strings.Contains(o, "pending: yes (target=all return=linux)") || !strings.Contains(o, "result=CLEAN") {
		t.Fatalf("fsck status pending rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("fsck log"); rc != 0 || !strings.Contains(o, "reclaimed 5 orphan cluster(s)") {
		t.Fatalf("fsck log rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("fsck cancel"); rc != 0 || !schedCleared || !strings.Contains(o, "cancelled") {
		t.Fatalf("fsck cancel rc=%d cleared=%t out=%q err=%q", rc, schedCleared, o, e)
	}
	if rc, o, e := run("fsck cancel"); rc != 0 || !strings.Contains(o, "no pending") {
		t.Fatalf("fsck cancel empty rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, _, e := run("sync"); rc != 0 || !synced {
		t.Fatalf("sync rc=%d synced=%t err=%q", rc, synced, e)
	}
	if rc, o, e := run("screenshot /FES/SHOT.PNG"); rc != 0 || !strings.Contains(o, "4x4") {
		t.Fatalf("screenshot file rc=%d out=%q err=%q", rc, o, e)
	}
	rawPNG, err := fs.ReadFile("FES/SHOT.PNG")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(rawPNG)); err != nil {
		t.Fatalf("invalid PNG saved: %v", err)
	}
	// Interactive screenshot - must refuse without --raw.
	s.interactive = true
	if rc, _, e := run("screenshot -"); rc == 0 || !strings.Contains(e, "--raw") {
		t.Fatalf("expected interactive screenshot refusal, rc=%d err=%q", rc, e)
	}
	s.interactive = false
	if rc, o, e := run("screenshot -"); rc != 0 || !strings.HasPrefix(o, "\x89PNG") {
		t.Fatalf("screenshot stdout rc=%d len=%d err=%q", rc, len(o), e)
	}

	if rc, o, e := run("ping -c 2 192.168.1.1"); rc != 0 || !strings.Contains(o, "2 received") {
		t.Fatalf("ping rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("dns router.local"); rc != 0 || !strings.Contains(o, "192.168.1.1") {
		t.Fatalf("dns rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("ntp status"); rc != 0 || !strings.Contains(o, "Synced:") {
		t.Fatalf("ntp status rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("ntp sync"); rc != 0 || !strings.Contains(o, "2 (errors=0)") {
		t.Fatalf("ntp sync rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("lsusb"); rc != 0 || !strings.Contains(o, "046d:c52b") {
		t.Fatalf("lsusb rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("hdmi status"); rc != 0 || !strings.Contains(o, "1280x720") {
		t.Fatalf("hdmi rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("hdmi reinit"); rc != 0 || !strings.Contains(o, "1280x720") {
		t.Fatalf("hdmi reinit rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, o, e := run("bt status"); rc != 0 || !strings.Contains(o, "DualSense") {
		t.Fatalf("bt status rc=%d out=%q err=%q", rc, o, e)
	}
	if rc, _, _ := run("bt pair 45"); rc != 0 || pairedFor != 45*time.Second {
		t.Fatalf("bt pair rc=%d pairedFor=%s", rc, pairedFor)
	}
	if rc, _, _ := run("bt stop"); rc != 0 || pairedFor != 0 {
		t.Fatalf("bt stop rc=%d pairedFor=%s", rc, pairedFor)
	}
	if rc, _, _ := run("bt forget AA:BB:CC:DD:EE:FF"); rc != 0 || forgotMAC != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("bt forget rc=%d forgot=%q", rc, forgotMAC)
	}
	if rc, o, _ := run("core status"); rc != 0 || !strings.Contains(o, "fes.zx81") {
		t.Fatalf("core status rc=%d out=%q", rc, o)
	}
	if rc, o, _ := run("core media"); rc != 0 || !strings.Contains(o, "tzx") {
		t.Fatalf("core media rc=%d out=%q", rc, o)
	}
	if rc, _, _ := run("core stop"); rc != 0 || !stopped {
		t.Fatalf("core stop rc=%d stopped=%t", rc, stopped)
	}
	if rc, _, _ := run("packages select fes.zx81 pkg-2"); rc != 0 || selCore != "fes.zx81" || selPkg != "pkg-2" {
		t.Fatalf("packages select rc=%d core=%q pkg=%q", rc, selCore, selPkg)
	}
	if rc, _, _ := run("packages rm pkg-2"); rc != 0 || rmPkg != "pkg-2" {
		t.Fatalf("packages rm rc=%d rm=%q", rc, rmPkg)
	}
	if rc, o, _ := run("ssh status"); rc != 0 || !strings.Contains(o, "ssh password <new-password>") {
		t.Fatalf("ssh status without a login rc=%d out=%q", rc, o)
	}
	if rc, o, _ := run("ssh enable fes secret 2222"); rc != 0 || !sshState.Configured || sshState.Port != 2222 || !strings.Contains(o, "SSH is not running") {
		t.Fatalf("ssh enable rc=%d state=%+v out=%q", rc, sshState, o)
	}
	sshState.Running = true
	if rc, o, _ := run("ssh status"); rc != 0 || strings.Contains(o, "secret") || !strings.Contains(o, "PasswordSet:   true") {
		t.Fatalf("ssh status leaked password or wrong output: rc=%d out=%q", rc, o)
	}
	if rc, o, _ := run("ssh password newpw"); rc != 0 || !sshState.HasPassword || strings.Contains(o, "newpw") || !strings.Contains(o, `SSH is on: user "fes", port 2222`) {
		t.Fatalf("ssh password rc=%d out=%q", rc, o)
	}
	if rc, _, _ := run("ssh port 22"); rc != 0 || sshState.Port != 22 {
		t.Fatalf("ssh port rc=%d port=%d", rc, sshState.Port)
	}
	if rc, _, _ := run("ssh disable"); rc != 0 || sshState.Configured {
		t.Fatalf("ssh disable rc=%d state=%+v", rc, sshState)
	}
}

func TestPackagesInstallAndRefresh(t *testing.T) {
	ctx := context.Background()
	fs := newMemFS(true)
	_ = fs.MkdirAll(ctx, "usb0")
	_ = fs.ReplaceFile(ctx, "usb0/zx81.fcore", []byte("FAKE-FCORE-BYTES"))
	_ = fs.ReplaceFile(ctx, "usb0/empty.fcore", nil)

	var (
		gotData    []byte
		gotSelect  bool
		installRes PackageInstallResult
		installErr error
		refreshed  int
		refreshErr error
	)
	s := NewSession(Config{
		FS: fs,
		Tools: Tools{
			Packages: &PackageOps{
				Install: func(_ context.Context, data []byte, selectAfter bool) (PackageInstallResult, error) {
					gotData = append([]byte(nil), data...)
					gotSelect = selectAfter
					return installRes, installErr
				},
				Refresh: func(_ context.Context) error {
					refreshed++
					return refreshErr
				},
			},
		},
	})
	run := func(cmd string) (int, string, string) {
		var o, e bytes.Buffer
		rc := s.Exec(ctx, cmd, nil, &o, &e)
		return rc, o.String(), e.String()
	}

	// Bad usage cases.
	for _, bad := range []string{"packages install", "packages install --select", "packages install --bad /usb0/zx81.fcore", "packages install a b", "packages refresh extra"} {
		if rc, _, _ := run(bad); rc == 0 {
			t.Fatalf("expected non-zero exit for %q", bad)
		}
	}
	// Missing file, directory, empty file.
	if rc, _, e := run("packages install /usb0/missing.fcore"); rc == 0 || !strings.Contains(e, "missing.fcore") {
		t.Fatalf("expected missing file error, rc=%d err=%q", rc, e)
	}
	if rc, _, e := run("packages install /usb0"); rc == 0 || !strings.Contains(e, "is a directory") {
		t.Fatalf("expected directory error, rc=%d err=%q", rc, e)
	}
	if rc, _, e := run("packages install /usb0/empty.fcore"); rc == 0 || !strings.Contains(e, "empty") {
		t.Fatalf("expected empty file error, rc=%d err=%q", rc, e)
	}

	// Fresh install without select.
	installRes = PackageInstallResult{CoreID: "fes.zx81", Version: "1.0.0", PackageID: "pkg-123", Created: true, Selected: false}
	if rc, o, e := run("packages install /usb0/zx81.fcore"); rc != 0 || string(gotData) != "FAKE-FCORE-BYTES" || gotSelect || !strings.Contains(o, "installed fes.zx81 1.0.0 pkg-123") || e != "" {
		t.Fatalf("install rc=%d gotSelect=%t out=%q err=%q", rc, gotSelect, o, e)
	}

	// Repeat install with --select and refresh warning.
	installRes = PackageInstallResult{CoreID: "fes.zx81", Version: "1.0.0", PackageID: "pkg-123", Created: false, Selected: true, RefreshWarning: "busy"}
	if rc, o, e := run("packages install --select /usb0/zx81.fcore"); rc != 0 || !gotSelect || !strings.Contains(o, "already installed; selected fes.zx81 1.0.0 pkg-123") || !strings.Contains(e, "warning: library refresh failed: busy") {
		t.Fatalf("install --select repeat rc=%d gotSelect=%t out=%q err=%q", rc, gotSelect, o, e)
	}

	// Install with -s after path.
	installRes = PackageInstallResult{CoreID: "fes.zx81", Version: "2.0.0", PackageID: "pkg-456", Created: true, Selected: true}
	if rc, o, e := run("packages install /usb0/zx81.fcore -s"); rc != 0 || !gotSelect || !strings.Contains(o, "installed and selected fes.zx81 2.0.0 pkg-456") || e != "" {
		t.Fatalf("install -s rc=%d gotSelect=%t out=%q err=%q", rc, gotSelect, o, e)
	}

	// Callback error.
	installErr = errors.New("corrupt archive")
	if rc, _, e := run("packages install /usb0/zx81.fcore"); rc == 0 || !strings.Contains(e, "corrupt archive") {
		t.Fatalf("expected callback error, rc=%d err=%q", rc, e)
	}

	// Refresh success and error.
	if rc, o, e := run("packages refresh"); rc != 0 || refreshed != 1 || !strings.Contains(o, "refreshed core and game library") || e != "" {
		t.Fatalf("refresh rc=%d refreshed=%d out=%q err=%q", rc, refreshed, o, e)
	}
	refreshErr = errors.New("sd busy")
	if rc, _, e := run("packages refresh"); rc == 0 || !strings.Contains(e, "sd busy") {
		t.Fatalf("expected refresh error, rc=%d err=%q", rc, e)
	}

	// Unavailable callbacks.
	sUnavail := NewSession(Config{FS: fs})
	var o, e bytes.Buffer
	if rc := sUnavail.Exec(ctx, "packages install /usb0/zx81.fcore", nil, &o, &e); rc == 0 || !strings.Contains(e.String(), "install unavailable") {
		t.Fatalf("expected install unavailable, rc=%d err=%q", rc, e.String())
	}
	e.Reset()
	if rc := sUnavail.Exec(ctx, "packages refresh", nil, &o, &e); rc == 0 || !strings.Contains(e.String(), "refresh unavailable") {
		t.Fatalf("expected refresh unavailable, rc=%d err=%q", rc, e.String())
	}
}
