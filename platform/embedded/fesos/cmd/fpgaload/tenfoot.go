//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/fesos/bootconfig"
	"github.com/fes-system/fes/platform/embedded/fesos/bt/l2cap"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/contentpage"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/sdhci"
	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/platform/embedded/fesos/smbclient"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/platform/embedded/fesos/sshd"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/platform/embedded/fesos/usbstorage"
	"github.com/fes-system/fes/platform/embedded/fesos/wdt"
	fogcastcp "github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	"github.com/fes-system/fes/sources/software/ui/theme"
	"github.com/google/uuid"
)

// Remain rooted even if the UI stops with an uncertain native transition.
var nativeProgramPlatform tenfoot.Platform

const tenfootSerialLinked = true

var expectedC64DiskSwap string

// expectedDisplayModes is "1" in a build that offers the 50 Hz output setting
// (run.py --display-modes), as FOGCAST_TENFOOT_EXPERIMENTAL_DISPLAY_MODES is on Linux.
var expectedDisplayModes string
var expectedLifecycleTrace string

func serveProgramTenfoot(loader *nativefabric.ProgramLoader, store *packagestore.Store, lease *sdcontrol.Session) {
	uartIRQ := false
	var activeGIC *gic.Controller
	if g := de25nano.GIC(); g != nil {
		if err := g.Init(); err != nil {
			if !errors.Is(err, gic.ErrUnsupported) {
				panic(err)
			}
		} else {
			if err := g.EnableIdle(); err != nil {
				panic(err)
			}
			defer g.DisableIdle()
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
			if err := serial.EnableIRQ(g); err != nil {
				panic(err)
			}
			defer serial.DisableIRQ(g)
			if lease != nil {
				if err := lease.EnableIRQ(g, de25nano.IRQSDMMC); err != nil {
					panic(err)
				}
				defer lease.DisableIRQ()
			}
			uartIRQ = true
			activeGIC = g
		}
	}
	paired := expectedCompiledMenuProgram != ""
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	startup, err := nativefabric.ReadProgramStartup(ctx, store, programWritableStorageSelected, paired)
	var initialBootCfg bootconfig.Config
	var initialBootSrc string
	var initialBootErr error
	var initialTrialCfg bootconfig.TrialConfig
	var initialTrialPresent bool
	var initialTrialErr error
	var initialBackupAvail bool
	var sshProv *sshd.Provisioning
	var devMode storagepolicy.DevModeSettings
	var wiredCfg *network.WiredConfig
	var initialSMBCfg smbclient.ShareConfig
	var initialSMBPresent bool
	var initialSMBPlaces []string
	var initialBIOSFolders []string
	var initialHiddenGames map[string]map[string]bool
	if err == nil && programVolume != nil {
		var sshErr error
		sshProv, sshErr = loadProgramSSHProvisioning(programVolume)
		if sshErr != nil {
			fmt.Printf("FES_NATIVE_SSH_WARN err=%v\n", sshErr)
		}
		var devErr error
		devMode, devErr = storagepolicy.ReadDevMode(programVolume)
		if devErr != nil {
			fmt.Printf("FES_NATIVE_DEV_MODE_WARN err=%v\n", devErr)
			devMode = storagepolicy.DevModeSettings{}
		}
		loadedCfg, cfgSrc, cfgErr := network.LoadWiredConfig(programVolume)
		if cfgErr != nil {
			fmt.Printf("FES_NATIVE_NETWORK_CFG_WARN src=%s err=%v\n", cfgSrc, cfgErr)
		} else if cfgSrc != "default" {
			fmt.Printf("FES_NATIVE_NETWORK_CFG_LOADED src=%s mode=%s\n", cfgSrc, loadedCfg.Mode)
			wiredCfg = &loadedCfg
		}
		var smbCfgErr error
		initialSMBCfg, initialSMBPresent, smbCfgErr = smbclient.LoadConfig(programVolume)
		if smbCfgErr != nil {
			fmt.Printf("FES_NATIVE_SMB_WARN err=%q\n", smbCfgErr)
		}
		if rawPlaces, readErr := fs.ReadFile(programVolume, nativefabric.SMBPlacesConfigPath); readErr == nil {
			if decoded, decErr := nativefabric.DecodeSMBPlaces(rawPlaces); decErr == nil {
				initialSMBPlaces = decoded
			} else {
				fmt.Printf("FES_NATIVE_SMB_PLACES_WARN err=%q\n", decErr)
			}
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			fmt.Printf("FES_NATIVE_SMB_PLACES_WARN err=%q\n", readErr)
		}
		if rawBIOSDirs, readErr := fs.ReadFile(programVolume, nativefabric.BIOSFoldersConfigPath); readErr == nil {
			if decoded, decErr := nativefabric.DecodeBIOSFolders(rawBIOSDirs); decErr == nil {
				initialBIOSFolders = decoded
				extraRels := make([]string, 0, len(decoded))
				for _, full := range decoded {
					if _, rel, ok := nativefabric.NormalizeBIOSFolderPath(full); ok && rel != "" {
						extraRels = append(extraRels, rel)
					}
				}
				nativefabric.SetExtraBIOSRoots(extraRels)
			} else {
				fmt.Printf("FES_NATIVE_BIOS_FOLDERS_WARN err=%q\n", decErr)
			}
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			fmt.Printf("FES_NATIVE_BIOS_FOLDERS_WARN err=%q\n", readErr)
		}
		if rawHidden, readErr := fs.ReadFile(programVolume, nativefabric.HiddenGamesConfigPath); readErr == nil {
			if decoded, decErr := nativefabric.DecodeHiddenGames(rawHidden); decErr == nil {
				initialHiddenGames = decoded
			} else {
				fmt.Printf("FES_NATIVE_HIDDEN_GAMES_WARN err=%q\n", decErr)
			}
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			fmt.Printf("FES_NATIVE_HIDDEN_GAMES_WARN err=%q\n", readErr)
		}
	}
	if err == nil && paired && startup.Agent == nil && !bootFSCheckRebootToLinux && programVolume != nil {
		var rawTOML, rawTargetID []byte
		var parseErr error
		if data, readErr := fs.ReadFile(programVolume, agentapi.LinuxAgentConfigPath); readErr == nil {
			rawTOML = data
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			fmt.Printf("FES_NATIVE_PROVISION_WARN file=%s err=%v\n", agentapi.LinuxAgentConfigPath, readErr)
		}
		if data, readErr := fs.ReadFile(programVolume, agentapi.LinuxTargetIDPath); readErr == nil {
			rawTargetID = data
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			fmt.Printf("FES_NATIVE_PROVISION_WARN file=%s err=%v\n", agentapi.LinuxTargetIDPath, readErr)
		}
		linuxTargetID, linuxToken, parseErr := agentapi.ParseLinuxProvisioning(rawTOML, rawTargetID)
		clear(rawTOML)
		clear(rawTargetID)
		if parseErr != nil {
			fmt.Printf("FES_NATIVE_PROVISION_WARN err=%v\n", parseErr)
			linuxTargetID, linuxToken = "", ""
		}
		needEntropy := linuxTargetID == "" || linuxToken == ""
		if needEntropy && (!programWritableStorageSelected || !de25nano.RefreshEntropySource().IsHardware()) {
			fmt.Println("FES_NATIVE_PROVISION_SKIP reason=hardware-entropy-or-rw-required")
		} else if prov, genErr := agentapi.GenerateProvisioning(cryptorand.Reader, linuxTargetID, linuxToken); genErr != nil {
			fmt.Printf("FES_NATIVE_PROVISION_WARN err=%v\n", genErr)
		} else {
			persisted := false
			if programWritableStorageSelected {
				if raw, encErr := agentapi.EncodeProvisioning(prov); encErr != nil {
					fmt.Printf("FES_NATIVE_PROVISION_WARN err=%v\n", encErr)
				} else if writeErr := store.WriteAgentProvisioning(ctx, raw); writeErr != nil {
					clear(raw)
					fmt.Printf("FES_NATIVE_PROVISION_WARN err=%v\n", writeErr)
				} else {
					clear(raw)
					persisted = true
				}
			}
			if persisted || !needEntropy {
				source := "first-boot"
				if linuxTargetID != "" && linuxToken != "" {
					source = "linux-adopted"
				} else if linuxToken != "" {
					source = "linux-token-adopted"
				}
				startup.Agent = &prov
				fmt.Printf("FES_NATIVE_PROVISION_READY source=%s target_id=%s\n", source, prov.TargetID)
			}
		}
	}
	if err == nil && programWritableVol != nil {
		if !bootFSCheckRebootToLinux {
			if cleared, clearErr := bootconfig.ClearNextIfTarget(ctx, programWritableVol, bootconfig.OSFesOS); clearErr != nil {
				fmt.Printf("FES_NATIVE_BOOT_CFG_WARN err=%v\n", clearErr)
			} else if cleared {
				if flushErr := programWritableVol.Flush(); flushErr != nil {
					fmt.Printf("FES_NATIVE_BOOT_CFG_WARN flush=%v\n", flushErr)
				} else {
					fmt.Println("FES_NATIVE_BOOT_CFG_CLEARED next=fesos")
				}
			}
		}
		initialBootCfg, initialBootSrc, initialBootErr = bootconfig.Load(programWritableVol)
		initialTrialCfg, initialTrialPresent, initialTrialErr = bootconfig.LoadTrial(programWritableVol)
		initialBackupAvail = programWritableVol.HasValidDualBootBackup()
	}
	if err == nil && !bootFSCheckRebootToLinux && startup.Agent != nil && programWritableStorageSelected && de25nano.NetworkEnabled() {
		id, seedErr := store.RotateBootID(ctx)
		if seedErr == nil {
			programCardBootID = id.String()
			fmt.Println("FES_NATIVE_BOOT_ID_SOURCE saved-card-seed")
		} else if _, leaseErr := store.ActiveReceipt(); leaseErr != nil {
			err = leaseErr
		}
	}
	var disks *nativefabric.ProgramC64DiskSet
	if err == nil && expectedC64DiskSwap == "1" {
		disks, err = nativefabric.ReadProgramC64DiskSet(ctx, store, startup.Entries)
	}
	cancel()
	if err != nil {
		panic(err)
	}
	var openedPkgStore *agentapi.FATPackageStore
	if programWritableFS != nil && !bootFSCheckRebootToLinux {
		var pkgErr error
		openedPkgStore, pkgErr = agentapi.OpenFATPackageStore(context.Background(), programWritableFS, agentapi.FATPackageStoreConfig{})
		if pkgErr != nil {
			fmt.Printf("FES_NATIVE_PACKAGES_WARN err=%v\n", pkgErr)
		} else {
			pkgStats := openedPkgStore.Stats()
			fmt.Printf("FES_NATIVE_PACKAGES_READY packages=%d selections=%d\n", pkgStats.Packages, pkgStats.Selections)
		}
	}
	limits := computer.Limits{Timeout: time.Second, MaxPolls: 64, Now: time.Now, Yield: runtime.Gosched}
	var bandConverter scanout.RGBABandConverter
	var shutdownWorkers func()
	if paired {
		var workerPool *smp.Pool
		if pool, poolErr := de25nano.OpenWorkerPool(); poolErr != nil {
			fmt.Printf("FES_NATIVE_SMP_WORKERS WARN err=%v\n", poolErr)
		} else {
			workerPool = pool
			fmt.Printf("FES_NATIVE_SMP_WORKERS online=%d a76=%d\n", workerPool.OnlineCount(), len(workerPool.CortexA76Workers()))
			if selfRes, selfErr := cpuhdmi.SelfTestOnHardware(workerPool); selfErr != nil {
				fmt.Printf("FES_NATIVE_CPUHDMI_SELFTEST status=fail err=%v\n", selfErr)
			} else {
				fmt.Printf("FES_NATIVE_CPUHDMI_SELFTEST status=pass cases=%d workers=%d a76=%d duration_us=%d\n",
					selfRes.CasesPassed, selfRes.OnlineWorkers, selfRes.CortexA76Count, selfRes.DurationUS)
			}
			if acRes, acErr := smp.SelfTestAppCoreOnHardware(workerPool, activeGIC); acErr != nil {
				fmt.Printf("FES_NATIVE_APPCORE_SELFTEST status=fail err=%v\n", acErr)
			} else {
				fmt.Printf("FES_NATIVE_APPCORE_SELFTEST status=pass cases=%d duration_us=%d\n",
					acRes.CasesPassed, acRes.DurationUS)
			}
			bandConverter = workerPool
			shutdownWorkers = sync.OnceFunc(func() {
				if shutdownErr := workerPool.Shutdown(); shutdownErr != nil {
					fmt.Printf("FES_NATIVE_SMP_WORKERS WARN shutdown=%v\n", shutdownErr)
				}
			})
			defer shutdownWorkers()
		}
		load, done := context.WithTimeout(context.Background(), 100*time.Second)
		c64Package, c64Receipt := de25nano.C64NetworkScope()
		emitter := newProgramMenuEmitter(uartIRQ, expectedVerifyMenuArena == "1")
		programService, err = nativefabric.NewProgramServiceWithMenu(load, loader, store, de25nano.ReserveConfiguration, limits,
			nativefabric.ProgramMenuOptions{NetworkInMenuOnly: de25nano.NetworkInMenuOnly(), C64NetworkPackageID: c64Package, C64MACReceipt: c64Receipt, StandardMACReceipt: de25nano.NetworkMACReceipt(), Request: startup.Menu, Reserve: de25nano.ReserveMenuMemory, WorkerPool: workerPool, GIC: activeGIC, BandConverter: bandConverter, SkipArenaReadback: expectedVerifyMenuArena != "1",
				Observe: emitter.Observe,
				Limits: scanout.MenuLimits{PublicationTimeout: 4 * time.Second,
					ReaderLimits: scanout.ReaderLimits{Timeout: time.Second, MaxPolls: 512, Now: time.Now, Yield: func() { serial.DrainTX(); time.Sleep(200 * time.Microsecond) }}}})
		done()
	} else {
		programService, err = nativefabric.NewProgramService(loader, store, de25nano.ReserveConfiguration, limits)
	}
	if err != nil {
		panic(err)
	}
	if bootFSCheckRebootToLinux {
		if paired {
			parkCtx, parkCancel := context.WithTimeout(context.Background(), 30*time.Second)
			if parkErr := programService.ParkMenu(parkCtx); parkErr != nil {
				fmt.Printf("FES_NATIVE_BOOT_FSCK_WARN park=%v\n", parkErr)
			}
			parkCancel()
		}
		if usbErr := closeProgramUSB(); usbErr != nil {
			fmt.Printf("FES_NATIVE_BOOT_FSCK_WARN usb=%v\n", usbErr)
		}
		if lease != nil {
			if qErr := lease.Quiesce(); qErr != nil && !errors.Is(qErr, sdhci.ErrQuiesced) {
				fmt.Printf("FES_NATIVE_BOOT_FSCK_WARN quiesce=%v\n", qErr)
			}
		}
		fmt.Println("FES_NATIVE_BOOT_FSCK_REBOOT target=linux")
		if shutdownWorkers != nil {
			shutdownWorkers()
		}
		if resetErr := de25nano.Reset(); resetErr != nil {
			panic(resetErr)
		}
		return
	}
	if err := programService.AttachPreferences(startup.Preferences); err != nil {
		panic(err)
	}
	if err := programService.SetWallClock(func() time.Time {
		if now, ok := de25nano.WallTime(); ok {
			return now
		}
		return time.Now().UTC()
	}); err != nil {
		panic(err)
	}
	if hpsWindowBase != 0 && hpsWindowSpan != 0 {
		if err := programService.SetHPSWindowOpener(func(_ context.Context, generation uint64, span uint64) (*hpswindow.Window, error) {
			grantSpan := hpsWindowSpan
			if span > 0 && span < grantSpan {
				grantSpan = span
			}
			return de25nano.OpenHPSWindow(de25nano.HPSWindowConfig{
				Base:       hpsWindowBase,
				Span:       grantSpan,
				Generation: generation,
			})
		}); err != nil {
			panic(err)
		}
	}
	var openedPRShellStore *prshell.Store
	var firmwarePRSession *prshell.Session
	if expectedHdmiPrShell == "1" {
		if programWritableFS == nil {
			panic("persistent HDMI+PR shell requires writable FESDATA3 storage")
		}
		var prStoreErr error
		openedPRShellStore, prStoreErr = prshell.OpenStore(programWritableFS, prshell.StoreConfig{})
		if prStoreErr != nil {
			panic(prStoreErr)
		}
		progStatic, relStatic := programService.PRShellStaticCallbacks()
		prSess, prScanout, prSessErr := de25nano.NewPRShellSession(
			de25nano.PRShellStaticOps{ProgramStatic: progStatic, ReleaseStatic: relStatic},
			hpsWindowBase,
			hpsWindowSpan,
			bandConverter,
			func() time.Time {
				if now, ok := de25nano.WallTime(); ok {
					return now
				}
				return time.Now().UTC()
			},
		)
		if prSessErr != nil {
			panic(prSessErr)
		}
		firmwarePRSession = prSess
		if err := programService.SetHdmiPrShell(openedPRShellStore, prSess, prScanout.PresentRGBA); err != nil {
			panic(err)
		}
		fmt.Println("FES_NATIVE_PR_SHELL_READY root=" + prshell.DefaultStoreRoot)
	}
	defer func() {
		if paired && programService.Status().State != nativefabric.ProgramParked && programService.Status().State != nativefabric.ProgramRebootRequired {
			_ = programService.Retire(errors.New("native Tenfoot exited before owned menu shutdown"))
		}
	}()
	serialPlatform, err := nativefabric.NewProgramSerialPlatform(programService, serial.Read, func(ctx context.Context, data []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		serial.FlushTX()
		_, err := fmt.Print(string(data))
		return err
	})
	if err != nil {
		panic(err)
	}
	if expectedLifecycleTrace == "1" {
		serialPlatform.EnableLifecycleTrace()
	}
	if uartIRQ {
		serialPlatform.SetReady(serial.Ready())
	}
	if programWritableStorageSelected {
		serialPlatform.EnableInstallerViews()
	}
	if programWritableVol != nil {
		serialPlatform.EnableBootSwitch()
	}
	wdtSup, stopWatchdog, err := startProgramWatchdog(context.Background(), lease)
	if err != nil {
		panic(err)
	}
	defer stopWatchdog()
	if firmwarePRSession != nil && wdtSup != nil {
		firmwarePRSession.SetFirmwareWatchdogKick(func() error {
			if err := wdtSup.KickNow(); err != nil {
				if errors.Is(err, wdt.ErrNotRunning) {
					return prshell.ErrWatchdogNotRunning
				}
				return err
			}
			return nil
		})
	}
	if programService != nil && wdtSup != nil {
		programService.SetWatchdogKick(wdtSup.KickNow)
	}
	hdmiCtrl, stopHDMI, err := startProgramHDMI(context.Background())
	if err != nil {
		panic(err)
	}
	defer stopHDMI()
	var targetOpts nativefabric.TargetServiceOptions
	targetOpts.ConsoleLog = serial.ConsoleLog()
	targetOpts.Storage = programBlockMetrics
	targetOpts.Watchdog = wdtSup
	targetOpts.HDMI = hdmiCtrl
	targetOpts.Clock = de25nano.WallClock()
	sharedInputDiagnostics.setMode("uart")
	targetOpts.GIC = activeGIC
	targetOpts.Input = &sharedInputDiagnostics
	if openedPkgStore != nil {
		targetOpts.Packages = &programPackageStore{store: openedPkgStore, service: programService}
	}
	if openedPRShellStore != nil {
		targetOpts.HdmiPrShell = programService
		targetOpts.HdmiPrShellStore = &programPRShellStore{store: openedPRShellStore, service: programService}
	}
	targetOpts.OnDevReboot = func() {
		go func() {
			time.Sleep(250 * time.Millisecond)
			fmt.Println("FES_NATIVE_DEV_HTTP_REBOOT")
			serialPlatform.RequestReboot()
		}()
	}
	targetOpts.OnKitReboot = func() {
		go func() {
			time.Sleep(250 * time.Millisecond)
			fmt.Println("FES_NATIVE_KIT_REBOOT")
			serialPlatform.RequestReboot()
		}()
	}
	if programStorageCtrl != nil {
		programStorageCtrl.setRuntime(programService, lease)
		targetOpts.StorageExpander = programStorageCtrl
		targetOpts.FlightSnapshotStore = programStorageCtrl
	}
	targetOpts.FlightDiag = agentapi.NewFlightRecorder(agentapi.FlightRecorderConfig{
		Now: func() time.Time {
			if t, ok := de25nano.WallTime(); ok {
				return t
			}
			return time.Now()
		},
		Store:      targetOpts.FlightSnapshotStore,
		ConsoleLog: serial.ConsoleLog(),
	})
	var bootSwitch *programBootSwitcher
	if programWritableVol != nil {
		bootSwitch = newProgramBootSwitcher(
			programWritableVol,
			lease,
			programService,
			initialBootCfg,
			initialBootSrc,
			initialBootErr,
			initialBackupAvail,
			initialTrialCfg,
			initialTrialPresent,
			initialTrialErr,
		)
		targetOpts.BootSwitch = bootSwitch
		targetOpts.OnBootSwitchReboot = func() {
			go func() {
				time.Sleep(250 * time.Millisecond)
				if bootSwitch.PendingUploadReboot() {
					fmt.Println("FES_NATIVE_BOOT_UPLOAD_HTTP_REBOOT")
					serialPlatform.RequestReboot()
					return
				}
				if target, persist, ok := bootSwitch.PendingReboot(); ok {
					fmt.Printf("FES_NATIVE_BOOT_SWITCH_HTTP_REBOOT target=%s persist=%t\n", target, persist)
					serialPlatform.RequestBootSwitch(target, persist)
				}
			}()
		}
	}
	var activeContentPage atomic.Pointer[contentpage.Server]
	contentPageProvider := func() (int, string) {
		if srv := activeContentPage.Load(); srv != nil {
			info := srv.ContentPageInfo()
			return info.Port, info.PIN
		}
		return 0, ""
	}
	targetOpts.ContentPage = contentPageProvider
	devInputProxy := &programDevInputProxy{}
	remoteInputProxy := &programRemoteInputProxy{}
	frameCapture := shell.NewFrameCapture()
	targetOpts.DevInput = devInputProxy
	targetOpts.RemoteInput = remoteInputProxy
	targetOpts.MenuFrameCapture = frameCapture
	iface, sntpSyncer, publishNetwork, cleanupNetwork, err := startProgramNetwork(activeGIC, startup.Agent, wiredCfg, targetOpts)
	if err != nil {
		panic(err)
	}
	stopNetworkServices := sync.OnceFunc(cleanupNetwork)
	defer stopNetworkServices()
	nativeProgramBackend, err = nativefabric.NewProgramBackend(programService, startup.Entries)
	if err != nil {
		panic(err)
	}
	if len(startup.GameCovers) > 0 || len(startup.Artwork) > 0 {
		nativeProgramBackend.AttachPresentationArtwork(startup.GameCovers, startup.Artwork)
	}
	if disks != nil {
		if err := nativeProgramBackend.AttachC64DiskSet(disks); err != nil {
			panic(err)
		}
	}
	if len(startup.Staged) != 0 {
		if err = nativeProgramBackend.AttachStagedPrograms(context.Background(), startup.Staged); err != nil {
			if programService.Status().State != nativefabric.ProgramReady {
				panic(err)
			}
			startup.StagedError = err
		}
	}
	nativeProgramBackend.SetStagedSourceError(startup.StagedError)
	var cpStorage *contentPageStorage
	var storageHandler nativefabric.ProgramStorageHandler
	if programStorageCtrl != nil && programStorageCtrl.WritableExt4() && store != nil {
		cpStorage = newContentPageStorage(programStorageCtrl, store, nativeProgramBackend)
		storageHandler = cpStorage
		nativeProgramBackend.SetStorageHandler(cpStorage)
	} else if programStorageCtrl != nil {
		storageHandler = programStorageCtrl
		nativeProgramBackend.SetStorageHandler(programStorageCtrl)
	}
	stopContentPage := func() {}
	if cpStorage != nil {
		_, _ = cpStorage.InstalledDescriptors(context.Background())
		cpStorage.OnBIOSUpdated(context.Background())
	} else if store != nil {
		// Read-only cards still need their system rows and the Storage hint.
		_ = programService.RunWithStorage(context.Background(), func(ctx context.Context) error {
			return nativeProgramBackend.RefreshCoreDescriptors(ctx, store)
		})
	}
	var smbMgr *smbclient.Manager
	if iface != nil {
		smbMgr = smbclient.NewManager(smbclient.Config{
			DialTCP: iface.DialTCP,
			Resolve: func(rCtx context.Context, host string) ([]netip.Addr, error) {
				return iface.ResolveA(rCtx, host, network.DNSConfig{})
			},
			OpenUDP: func(localPort uint16) (smbclient.UDPSocket, error) {
				conn, err := iface.OpenUDP(localPort)
				if err != nil {
					return nil, err
				}
				return smbUDPConnAdapter{conn: conn}, nil
			},
			SubnetBroadcast: func() (netip.Addr, bool) {
				return subnetBroadcastForCIDR(iface.Address())
			},
			BeginBulkTransfer: programService.BeginBulkTransfer,
		})
		defer func() { _ = smbMgr.Close() }()
	}
	var shareProvider *contentPageShares
	if smbMgr != nil {
		if programWritableVol != nil {
			if mountErr := programWritableVol.AttachReadOnlyMount(nativefabric.SMBMountPrefix, dynamicSMBMount{mgr: smbMgr}); mountErr != nil {
				fmt.Printf("FES_NATIVE_SMB_MOUNT_WARN err=%q\n", mountErr)
			}
		}
		shareProvider = newContentPageShares(smbMgr, programService, lease, nativeProgramBackend, store)
		shareProvider.LoadPlaces(initialSMBPlaces)
		nativeProgramBackend.SetNetworkShares(shareProvider)
		nativeProgramBackend.SetGamesPlaces(shareProvider)
	}
	var saveHiddenGames func(context.Context, []byte) error
	if programWritableVol != nil && programService != nil {
		saveHiddenGames = func(saveCtx context.Context, raw []byte) error {
			return runWithShellStorage(saveCtx, programService, lease, func(rCtx context.Context) error {
				return writeShellFATFile(rCtx, nativefabric.HiddenGamesConfigPath, raw)
			})
		}
	}
	nativeProgramBackend.SetHiddenGamesStore(initialHiddenGames, saveHiddenGames)
	if iface != nil && cpStorage != nil {
		var cpShares contentpage.SharesProvider
		if shareProvider != nil {
			cpShares = shareProvider
		}
		cpSrv, cpErr := contentpage.NewServer(context.Background(), contentpage.Config{
			Storage: cpStorage,
			BIOS:    cpStorage,
			Shares:  cpShares,
		})
		if cpErr != nil {
			fmt.Printf("FES_NATIVE_CONTENT_PAGE_WARN err=%q\n", cpErr)
		} else if startErr := cpSrv.Start(context.Background(), iface, uint16(fogcastcp.DefaultPort)); startErr != nil {
			fmt.Printf("FES_NATIVE_CONTENT_PAGE_WARN err=%q\n", startErr)
		} else {
			activeContentPage.Store(cpSrv)
			nativeProgramBackend.SetContentPageProvider(cpSrv)
			fmt.Printf("FES_NATIVE_CONTENT_PAGE_READY addr=%s\n", cpSrv.Addr())
			stopContentPage = sync.OnceFunc(func() {
				activeContentPage.Store(nil)
				nativeProgramBackend.SetContentPageProvider(nil)
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer stopCancel()
				_ = cpSrv.Stop(stopCtx)
			})
		}
	}
	defer stopContentPage()
	shellRuntime := &programShellRuntime{
		backend: nativeProgramBackend,
		busHost: programBusHost,
	}
	var devCtrl *programDevModeController
	if programWritableVol != nil {
		devCtrl = newProgramDevModeController(programWritableVol, programService, lease, devMode)
	}
	shellDeps := programShellDeps{
		iface:          iface,
		service:        programService,
		lease:          lease,
		storageMetrics: programBlockMetrics,
		pkgStore:       openedPkgStore,
		store:          store,
		g:              activeGIC,
		wdtSup:         wdtSup,
		hdmiCtrl:       hdmiCtrl,
		prSession:      firmwarePRSession,
		sntpSyncer:     sntpSyncer,
		serialPlatform: serialPlatform,
		runtime:        shellRuntime,
		devMode:        devCtrl,
		smbClient:      smbMgr,
		storageHandler: storageHandler,
	}
	// SSH follows the saved login alone; developer mode does not change it.
	warnSSH := func(err error) { fmt.Printf("FES_NATIVE_SSH_WARN err=%v\n", err) }
	sshMgr := sshd.NewManager(func(prov sshd.Provisioning) (func(), error) {
		return startProgramSSH(context.Background(), prov, shellDeps)
	}, warnSSH)
	shellRuntime.setSSHManager(sshMgr)
	if sshErr := sshMgr.Apply(sshProv); sshErr != nil {
		warnSSH(sshErr)
	}
	defer sshMgr.Close()
	if devCtrl != nil {
		nativeProgramBackend.SetDevModeHandlers(
			func(gCtx context.Context) (nativefabric.ProgramDevModeState, error) {
				cur, err := devCtrl.Get(gCtx)
				if err != nil {
					return nativefabric.ProgramDevModeState{}, err
				}
				return nativefabric.ProgramDevModeState{Enabled: cur.Enabled, Hold: cur.Hold}, nil
			},
			func(sCtx context.Context, enabled, hold bool) (nativefabric.ProgramDevModeState, error) {
				saved, err := devCtrl.Set(sCtx, enabled, hold)
				if err != nil {
					return nativefabric.ProgramDevModeState{}, err
				}
				return nativefabric.ProgramDevModeState{Enabled: saved.Enabled, Hold: saved.Hold}, nil
			},
		)
	}
	if err := publishNetwork(); err != nil {
		panic(err)
	}
	// Launch requests include bounded SD reads and configuration. The existing
	// request-service budget is 100 seconds, independent of the 20s SDM bound.
	serialPlatform.SetCatalog(nativeProgramBackend.CatalogGames)
	client := tenfoot.NewClient("http://native.invalid", &http.Client{Transport: nativeProgramBackend, Timeout: 100 * time.Second})
	const width, height = 1280, 720
	device, err := gfx.NewSoftware(width, height)
	if err != nil {
		panic(err)
	}
	defer device.Close()
	renderDevice := gfx.NewFrameCache(device)
	app := tenfoot.NewApp(client, width, height)
	if firmwarePRSession != nil {
		app.SetMenuAudio(prShellMenuAudioPlayer{session: firmwarePRSession})
	}
	app.SetDisplayRefreshSetter(setDisplayRefresh)
	app.SetDisplayEDIDReader(func(context.Context) ([]byte, error) { return scanout.HDMIOutput.EDID() })
	app.SetDisplayModesEnabled(expectedDisplayModes == "1")
	if len(startup.Themes) > 0 {
		app.SetInstalledThemes(startup.Themes)
	}
	if look, themeErr := theme.ResolveWithDir("", theme.NameRetro); themeErr == nil {
		app.SetTheme(look)
	}
	if err := app.SetPreferenceStore(startup.Preferences); err != nil {
		panic(err)
	}
	nativeProgramBackend.SetCoreOptionRecords(startup.CoreRecords)
	app.SetCoreOptions(nativeProgramBackend.CoreOptionTargets)
	if startup.CoreRecordsError != nil {
		fmt.Printf("FES_NANO_CORE_RECORDS ignored: %v\n", startup.CoreRecordsError)
	}
	if startup.CoreRecords != nil {
		app.SetCoreRecords(startup.CoreRecords)
	} else if paired {
		app.SetCoreRecords(nativefabric.DefaultDE25CoreRecords())
	}
	// Every Tenfoot build opens the rooms Home, UART-only ones included.
	uiHomeRoom := ""
	rooms.PrepareDrawAssets()
	app.SetRooms(rooms.NewIndex(rooms.Examples(), startup.Rooms), startup.RoomsLabel)
	thumbCount := 0
	if startup.ThumbCache != nil {
		thumbCount = startup.ThumbCache.Len()
		app.SetThumbCache(startup.ThumbCache)
	} else {
		app.SetThumbCache(nativefabric.NewProgramThumbCache(0))
	}
	fmt.Printf("FES_NATIVE_TENFOOT_ASSETS rooms=%d themes=%d covers=%d thumbs=%d\n",
		len(startup.Rooms), len(startup.Themes), len(startup.GameCovers), thumbCount)
	app.EnableNativeLocalCores()
	if cpStorage != nil {
		// Share the publish lock with the games page when it is running.
		// Local picks also work without a listener, network or PIN.
		var biosStore *contentpage.BIOSStore
		if srv := activeContentPage.Load(); srv != nil {
			biosStore = srv.BIOSStore
		} else {
			biosStore = contentpage.NewBIOSStore(cpStorage, cpStorage)
		}
		nativeProgramBackend.SetBIOSFolders(newNativeBIOSFoldersProvider(programService, lease, biosStore, cpStorage, initialBIOSFolders))
		app.SetNativeBIOSStore(biosStore)
	}
	allCores := startup.Preferences.ResolveAllCores(true)
	app.SetAllCores(allCores)
	if paired {
		app.SetNativeSessionDisplay(true, programService.SessionDisplayPicture)
		app.SetRunningMachineModel(programService.RunningMachineModel)
	}
	targetID := ""
	if startup.Agent != nil {
		targetID = startup.Agent.TargetID
	} else if agentSpec, ok, _ := parseProgramAgentSpec(); ok {
		targetID = agentSpec.TargetID
	}
	app.SetKitDisplay(targetID)
	app.SetKitWiredStatus(func() string {
		if iface == nil {
			return "Not connected"
		}
		addr := iface.Address()
		if slash := strings.IndexByte(addr, '/'); slash >= 0 {
			addr = addr[:slash]
		}
		if addr == "" {
			return "Not connected"
		}
		return "Connected  ·  " + addr
	})
	app.SetKitDefaultName(func() string {
		if iface != nil {
			if mac, macErr := net.ParseMAC(iface.MAC()); macErr == nil && len(mac) >= 2 {
				return fmt.Sprintf("FES %02X%02X", mac[len(mac)-2], mac[len(mac)-1])
			}
		}
		return "FES"
	})
	uiHomeRoom = startup.Preferences.NativeHomeRoom()
	startup.Preferences.PromoteBootstrapHome(uiHomeRoom, allCores)
	app.SetFirstRun(true)
	app.SetHomeRoom(uiHomeRoom)
	var platform tenfoot.Platform = serialPlatform
	inputMode := "uart"
	var activeHub *usbhub.Hub
	var sharedMulti *sharedProgramMulti
	stopVirtMulti := func() {}
	defer func() {
		stopVirtMulti()
		if activeHub != nil {
			activeHub.Close()
		}
		if mgr := shellRuntime.getUSBStorage(); mgr != nil {
			mgr.Close()
			shellRuntime.setUSBStorage(nil)
		}
	}()
	hasPhysicalUSB := programBusHost != nil || programGamepadSource != nil || programKeyboardSource != nil
	headlessMultiFallback := expectedUSBInput == "multi" && programBusHost == nil
	if expectedUSBControl != "" && expectedTenfootUARTOnly != "1" && (hasPhysicalUSB || headlessMultiFallback) {
		if hasPhysicalUSB {
			cleanupUSBIRQ, err := enableProgramUSBIRQ(activeGIC)
			if err != nil {
				panic(err)
			}
			defer cleanupUSBIRQ()
		}
		switch expectedUSBInput {
		case "gamepad":
			keys := nativefabric.ProgramGamepadKeys{Up: 0x52, Down: 0x51, Left: 0x50, Right: 0x4f}
			// This diagnostic assigns S/start and Space to the first two HID buttons.
			keys.Buttons[0], keys.Buttons[1] = 0x16, 0x2c
			platform, err = nativefabric.NewProgramGamepadPlatform(serialPlatform, nativeProgramBackend, &sharedProgramGamepad{programGamepadSource, &sharedInputMetrics}, programGamepadDescriptor, input.GamepadButtons{Confirm: 1, Back: 2}, keys)
		case "multi":
			var base nativefabric.ProgramMultiSource
			if programBusHost != nil {
				bonds := l2cap.NewBondStore()
				fw := programBTFirmwareLoader{store: store}
				if store != nil {
					loadCtx, loadCancel := context.WithTimeout(context.Background(), 5*time.Second)
					raw, bondErr := store.ReadBTBonds(loadCtx)
					loadCancel()
					if bondErr == nil {
						if unmarshalErr := bonds.UnmarshalJSON(raw); unmarshalErr != nil {
							fmt.Printf("FES_NATIVE_BT_BONDS WARN action=load err=%v\n", unmarshalErr)
						}
					} else if !errors.Is(bondErr, fs.ErrNotExist) {
						fmt.Printf("FES_NATIVE_BT_BONDS WARN action=load err=%v\n", bondErr)
					}
					fw.preload("rtl8761bu_fw.bin", "rtl8761bu_config.bin")
				}
				// Like preferences, bonds stay in RAM without the writable storage
				// plan: the read-only FAT refuses every write, so a writer would
				// only retry and report ErrReadOnly for the rest of the session.
				var persistBonds func(context.Context, []byte) error
				if store != nil && programWritableStorageSelected {
					persistBonds = func(pctx context.Context, raw []byte) error {
						writeCtx, writeCancel := context.WithTimeout(pctx, 5*time.Second)
						defer writeCancel()
						return store.WriteBTBonds(writeCtx, raw)
					}
				}
				var usbStorageMgr *usbstorage.Manager
				if programBusHost != nil {
					usbStorageMgr = usbstorage.NewManager(programBusHost, usbstorage.Config{
						WallNow: func() time.Time {
							if t, ok := de25nano.WallTime(); ok {
								return t
							}
							return time.Time{}
						},
						OnEvent: func(event string, st usbstorage.DriveStatus) {
							fmt.Printf("FES_NATIVE_USB_STORAGE event=%s addr=%d mounted=%t label=%q rw=%t err=%q\n",
								event, st.Address, st.Mounted, st.Label, st.Writable, st.Error)
						},
					})
					shellRuntime.setUSBStorage(usbStorageMgr)
				}
				hub, hubErr := usbhub.NewHub(programBusHost, usbhub.Config{
					Bonds:        bonds,
					Firmware:     fw,
					PersistBonds: persistBonds,
					OnDeviceEvent: func(ev usbhub.DeviceEvent) {
						fmt.Printf("FES_NATIVE_USB_HUB event=%s addr=%d iface=%d slot=%d name=%q\n", ev.Kind, ev.Address, ev.Interface, ev.Slot, ev.Name)
					},
					OnBusEvent: usbStorageMgr.HandleBusEvent,
					OnBluetoothTrace: func(msg string) {
						fmt.Printf("FES_NATIVE_BT_TRACE %s\n", msg)
					},
				})
				if hubErr != nil {
					usbStorageMgr.Close()
					shellRuntime.setUSBStorage(nil)
					panic(hubErr)
				}
				activeHub = hub
				shellRuntime.setHub(hub)
				sharedMulti = &sharedProgramMulti{hub: hub, metrics: &sharedInputMetrics, diag: &sharedInputDiagnostics}
				base = sharedMulti
			}
			keys := nativefabric.ProgramGamepadKeys{Up: 0x52, Down: 0x51, Left: 0x50, Right: 0x4f}
			keys.Buttons[0], keys.Buttons[1] = 0x16, 0x2c
			virtMulti := nativefabric.NewVirtualMultiSource(base)
			devInputProxy.set(virtMulti)
			remoteBootID := programCardBootID
			if remoteBootID == "" {
				if id := de25nano.BootID(); id != ([16]byte{}) {
					remoteBootID = uuid.UUID(id).String()
				}
			}
			remoteInputProxy.set(nativefabric.NewRemoteInputBridge(virtMulti, programService, remoteBootID))
			stopVirtMulti = sync.OnceFunc(func() {
				remoteInputProxy.set(nil)
				devInputProxy.set(nil)
				virtMulti.Close()
			})
			var multiPlatform *nativefabric.ProgramMultiInputPlatform
			multiPlatform, err = nativefabric.NewProgramMultiInputPlatform(serialPlatform, nativeProgramBackend, virtMulti, nativefabric.ProgramMultiConfig{
				MenuButtons:     input.GamepadButtons{Confirm: 1, Back: 2},
				CoreKeys:        keys,
				PairingDuration: 30 * time.Second,
				App:             app,
				Preferences:     startup.Preferences,
				OnPairingEvent: func(active bool, pairErr error) {
					fmt.Printf("FES_NATIVE_BT_PAIRING active=%t err=%v\n", active, pairErr)
				},
				OnBondsSaved: func(saveErr error) {
					fmt.Printf("FES_NATIVE_BT_BONDS action=save err=%v\n", saveErr)
				},
			})
			if err == nil {
				err = app.SetBluetooth(multiPlatform)
			}
			if err == nil {
				err = app.SetPlayerPortController(multiPlatform)
			}
			if err == nil && paired {
				app.SetGuestKeyTap(multiPlatform.TapGuestKey)
				app.SetProgrammingKeyboard(programService.ProgrammingPicture, multiPlatform.ProgrammingKeys)
			}
			platform = multiPlatform
		default:
			platform, err = nativefabric.NewProgramInputPlatform(serialPlatform, nativeProgramBackend, &sharedProgramKeyboard{programKeyboardSource, &sharedInputMetrics})
		}
		if err != nil {
			panic(err)
		}
		if headlessMultiFallback {
			inputMode = "uart+virtual-multi"
		} else {
			inputMode = "uart+shared-usb-" + expectedUSBInput
		}
		sharedInputDiagnostics.setMode(inputMode)
		if sharedMulti != nil {
			sharedMulti.syncDiagnostics()
		}
	}

	display := "serial-state-only"
	if paired {
		serialPlatform.SetMenuFrameInterval(time.Nanosecond)
		menu, menuErr := nativefabric.NewProgramMenuPlatform(programService, platform, device.Framebuffer)
		if menuErr != nil {
			panic(menuErr)
		}
		if disks != nil {
			menu.EnableC64Picker(func(state nativefabric.ProgramServiceStatus, visible bool, activity computer.FetchActivity) {
				fmt.Printf("FES_NATIVE_C64_PICKER owner=%d generation=%d visible=%t fetches=%d disk_sha256=%s\n",
					state.Owner, state.Generation, visible, activity.Cycles, state.DiskSHA256)
			})
		}
		menu.SetFrameRevision(renderDevice.Revision)
		platform = menu
		display = "fpga-menu"
	}
	stopAgent, err := startProgramAgent(context.Background(), iface, activeGIC, wdtSup, hdmiCtrl, sntpSyncer, programBlockMetrics, &sharedInputDiagnostics, remoteInputProxy, devInputProxy, frameCapture, programVolume, programWritableFS, programWritableVol, bootSwitch, targetOpts.OnBootSwitchReboot, contentPageProvider, lease)
	if err != nil {
		panic(err)
	}
	defer stopAgent()
	stopCatalog := func() {}
	if paired && expectedTenfootUARTOnly != "1" {
		stopCatalog = startProgramCatalog(app, iface, nativeProgramBackend, programService, store, openedPkgStore, programStorageCtrl, startup, firmwarePRSession != nil)
	}
	defer stopCatalog()
	if bootSwitch != nil {
		bootSwitch.FinalizeStartupTrial(context.Background())
		startOSImageFollower(app, iface, bootSwitch, targetOpts.OnBootSwitchReboot)
	}
	shellRuntime.setFrameCapture(frameCapture, func() (*image.RGBA, string) {
		return device.Framebuffer(), "tenfoot"
	})
	platform = capturePlatform{inner: platform, capture: frameCapture, fb: device.Framebuffer}
	localVFS := startProgramLocalShell(app, shellDeps, uartIRQ)
	if srv := activeContentPage.Load(); srv != nil {
		srv.SetMaintenance(buildProgramContentMaintenance(shellDeps, localVFS))
	}
	fmt.Printf("FES_NATIVE_TENFOOT_BEGIN display=%s input=%s preferences=%s home_room=%s entries=%d\n", display, inputMode, startup.PreferencesMode, uiHomeRoom, len(startup.Entries))
	if smbMgr != nil && initialSMBPresent && initialSMBCfg.AutoMount {
		go func(cfg smbclient.ShareConfig) {
			mCtx, mCancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer mCancel()
			if st, mErr := smbMgr.Mount(mCtx, cfg); mErr != nil {
				fmt.Printf("FES_NATIVE_SMB_AUTOMOUNT ok=false share=%q err=%q\n", cfg.Share, mErr)
			} else {
				fmt.Printf("FES_NATIVE_SMB_AUTOMOUNT ok=true share=%q ro=%t\n", st.Share, st.ReadOnly)
				if shareProvider != nil && len(initialSMBPlaces) > 0 {
					// Give the initial SMB library scan its own lifetime so large
					// shares are not cancelled by the 20s mount timeout.
					scanCtx, scanCancel := context.WithTimeout(context.Background(), 2*time.Minute)
					if refErr := shareProvider.refreshLibrary(scanCtx); refErr != nil {
						fmt.Printf("FES_NATIVE_SMB_REFRESH_WARN op=automount err=%q\n", refErr)
					}
					scanCancel()
				}
			}
		}(initialSMBCfg)
	}
	stopPrefsCheckpoint := func() {}
	if store != nil && store.Shared() && startup.Preferences != nil {
		prefsCtx, prefsCancel := context.WithCancel(context.Background())
		var prefsWG sync.WaitGroup
		prefsWG.Add(1)
		go func() {
			defer prefsWG.Done()
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-prefsCtx.Done():
					return
				case <-ticker.C:
					if !startup.Preferences.PreferenceSaveState().Pending {
						continue
					}
					ckCtx, ckCancel := context.WithTimeout(prefsCtx, 10*time.Second)
					_ = programService.CheckpointPendingPreferences(ckCtx)
					ckCancel()
				}
			}
		}()
		stopPrefsCheckpoint = sync.OnceFunc(func() {
			prefsCancel()
			prefsWG.Wait()
		})
	}
	defer stopPrefsCheckpoint()
	nativeProgramPlatform = platform
	if err := tenfoot.RunPlatform(context.Background(), app, renderDevice, nativeProgramPlatform); err != nil {
		panic(err)
	}
	stopPrefsCheckpoint()
	if store != nil && store.Shared() && startup.Preferences != nil &&
		startup.Preferences.PreferenceSaveState().Pending &&
		programService.Status().State == nativefabric.ProgramReady {
		ckCtx, ckCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = programService.CheckpointPendingPreferences(ckCtx)
		ckCancel()
	}
	stopVirtMulti()
	serial.FlushTX()
	// ProgramSerialPlatform turns Quit during a running core into owned Stop,
	// then waits for Ready or terminal containment before exiting the App.
	// Publish the mDNS goodbye and close listeners before final MAC containment.
	stopContentPage()
	stopNetworkServices()
	status := programService.Status()
	if status.State != nativefabric.ProgramReady && status.State != nativefabric.ProgramRebootRequired && status.State != nativefabric.ProgramParked {
		panic("Tenfoot exited without a completed owned transition")
	}
	bootSwitchWritten := false
	switchTarget, switchPersist, switchRequested := serialPlatform.BootSwitchTarget()
	writeBootSwitch := func(bctx context.Context) error {
		bootCtx, bootCancel := context.WithTimeout(bctx, 10*time.Second)
		defer bootCancel()
		if _, switchErr := bootconfig.SelectOS(bootCtx, programWritableVol, switchTarget, switchPersist); switchErr != nil {
			return switchErr
		}
		return programWritableVol.Flush()
	}
	if status.State == nativefabric.ProgramReady {
		if paired {
			var parkErr error
			if switchRequested && programWritableVol != nil {
				parkErr = nativeProgramBackend.ParkMenuWithStorage(context.Background(), writeBootSwitch)
				if parkErr == nil {
					bootSwitchWritten = true
				}
			} else {
				parkErr = nativeProgramBackend.ParkMenu(context.Background())
			}
			if parkErr != nil {
				panic(parkErr)
			}
			status = programService.Status()
		}
		if activeHub != nil {
			activeHub.Close()
		}
		if err := closeProgramUSB(); err != nil {
			panic(err)
		}
	}
	fmt.Printf("FES_NATIVE_TENFOOT_EXIT state=%s generation=%d\n", status.State, status.Generation)
	if switchRequested && programWritableVol != nil {
		if !bootSwitchWritten {
			bootCtx, bootCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, switchErr := bootconfig.SelectOS(bootCtx, programWritableVol, switchTarget, switchPersist)
			if errors.Is(switchErr, sdhci.ErrQuiesced) && lease != nil {
				if resumeErr := lease.Resume(); resumeErr != nil {
					bootCancel()
					panic(resumeErr)
				}
				_, switchErr = bootconfig.SelectOS(bootCtx, programWritableVol, switchTarget, switchPersist)
			}
			if switchErr == nil {
				switchErr = programWritableVol.Flush()
			}
			bootCancel()
			if switchErr != nil {
				panic(switchErr)
			}
			if lease != nil {
				if qErr := lease.Quiesce(); qErr != nil && !errors.Is(qErr, sdhci.ErrQuiesced) {
					panic(qErr)
				}
			}
		}
		fmt.Printf("FES_NATIVE_BOOT_SWITCH_REBOOT target=%s\n", switchTarget)
		if shutdownWorkers != nil {
			shutdownWorkers()
		}
		if resetErr := de25nano.Reset(); resetErr != nil {
			panic(resetErr)
		}
	} else if serialPlatform.RebootRequested() {
		if lease != nil {
			if qErr := lease.Quiesce(); qErr != nil && !errors.Is(qErr, sdhci.ErrQuiesced) {
				fmt.Printf("FES_NATIVE_DEV_REBOOT_WARN quiesce=%v\n", qErr)
			}
		}
		fmt.Println("FES_NATIVE_DEV_REBOOT")
		if shutdownWorkers != nil {
			shutdownWorkers()
		}
		if resetErr := de25nano.Reset(); resetErr != nil {
			panic(resetErr)
		}
	}
}

type programBTFirmwareLoader struct {
	store  *packagestore.Store
	cached map[string][]byte
}

func (l *programBTFirmwareLoader) preload(names ...string) {
	if l.store == nil {
		return
	}
	for _, name := range names {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		b, err := l.store.ReadBTFirmware(ctx, name)
		cancel()
		if err == nil {
			if l.cached == nil {
				l.cached = make(map[string][]byte, len(names))
			}
			l.cached[name] = b
		}
	}
}

func (l programBTFirmwareLoader) LoadFirmware(name string) ([]byte, error) {
	if b, ok := l.cached[name]; ok {
		return b, nil
	}
	if l.store == nil {
		return nil, fs.ErrNotExist
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := l.store.ReadBTFirmware(ctx, name)
	if errors.Is(err, packagestore.ErrState) {
		return nil, fs.ErrNotExist
	}
	return b, err
}

const menuTelemetryMinInterval = 180 * time.Millisecond

type programMenuEmitter struct {
	mu             sync.Mutex
	uartIRQ        bool
	strictArena    bool
	lastEmit       time.Time
	lastUnderflows uint32
}

func newProgramMenuEmitter(uartIRQ, strictArena bool) *programMenuEmitter {
	return &programMenuEmitter{
		uartIRQ:     uartIRQ,
		strictArena: strictArena,
	}
}

func (e *programMenuEmitter) Observe(observation nativefabric.ProgramMenuObservation) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	var underflowBump bool
	if observation.Event != "frame" || observation.Frames <= 1 {
		// Reopening a menu generation resets its session frame sequence/baseline.
		underflowBump = observation.Frame.Underflows > 0
		e.lastUnderflows = observation.Frame.Underflows
	} else {
		underflowBump = observation.Frame.Underflows > e.lastUnderflows
		if observation.Frame.Underflows >= e.lastUnderflows {
			e.lastUnderflows = observation.Frame.Underflows
		}
	}
	syncEmit := !e.uartIRQ || e.strictArena || observation.Event != "frame" || observation.Frames <= 1 || underflowBump
	if serial.ConsoleMuted() && !syncEmit {
		return nil
	}
	if !syncEmit {
		now := time.Now()
		if !e.lastEmit.IsZero() && now.Sub(e.lastEmit) < menuTelemetryMinInterval {
			serial.DrainTX()
			return nil
		}
		if serial.PendingTX() > 0 {
			serial.DrainTX()
			if serial.PendingTX() > 0 {
				return nil
			}
		}
		raw, err := json.Marshal(observation)
		if err != nil {
			return err
		}
		line := make([]byte, 0, len("FES_NATIVE_MENU_STATE ")+len(raw)+1)
		line = append(line, "FES_NATIVE_MENU_STATE "...)
		line = append(line, raw...)
		line = append(line, '\n')
		if serial.WriteTXAsync(line) {
			e.lastEmit = now
			return nil
		}
		serial.FlushTX()
		_, err = fmt.Print(string(line))
		e.lastEmit = now
		return err
	}

	serial.FlushTX()
	raw, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	_, err = fmt.Printf("FES_NATIVE_MENU_STATE %s\n", raw)
	e.lastEmit = time.Now()
	return err
}

func setDisplayRefresh(_ context.Context, hz int) error {
	err := scanout.HDMIOutput.Set(hz)
	if errors.Is(err, scanout.ErrRefreshUnsupported) {
		return tenfoot.ErrDisplayRefreshUnsupported
	}
	return err
}

type prShellMenuAudioPlayer struct {
	session *prshell.Session
}

func (p prShellMenuAudioPlayer) PlayMenuSound(_ tenfoot.MenuSoundKind, pcm48kStereo []int16) {
	if p.session == nil {
		return
	}
	p.session.PlayMenuAudioPCM(pcm48kStereo)
}
