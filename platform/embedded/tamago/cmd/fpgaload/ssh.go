//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"runtime"
	"strconv"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/board"
	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
	"github.com/fes-system/fes/platform/embedded/tamago/gic"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/platform/embedded/tamago/shell"
	"github.com/fes-system/fes/platform/embedded/tamago/sshd"
	"github.com/fes-system/fes/platform/embedded/tamago/wdt"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

var programSSHBootTime = time.Now()

type programShellDeps struct {
	iface          *network.Interface
	service        *nativefabric.ProgramService
	lease          *sdcontrol.Session
	storageMetrics *block.Metrics
	pkgStore       *agentapi.FATPackageStore
	g              *gic.Controller
	wdtSup         *wdt.Supervisor
	hdmiCtrl       *adv7513.HDMIController
	sntpSyncer     *network.SNTPSyncer
	serialPlatform *nativefabric.ProgramSerialPlatform
}

// loadProgramSSHProvisioning reads optional FES/SSH.JSON while SD storage is open.
// A missing file disables SSH silently. Parse errors are value-free.
func loadProgramSSHProvisioning(vol fs.FS) (*sshd.Provisioning, error) {
	if vol == nil {
		return nil, nil
	}
	raw, err := fs.ReadFile(vol, sshd.ProvisioningPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	prov, err := sshd.ParseProvisioning(raw)
	if err != nil {
		return nil, err
	}
	return &prov, nil
}

func runWithShellStorage(ctx context.Context, service *nativefabric.ProgramService, lease *sdcontrol.Session, fn func(context.Context) error) error {
	if service != nil || lease != nil {
		err := runWithServiceOrLease(ctx, service, lease, fn)
		if errors.Is(err, sdhci.ErrQuiesced) && lease != nil && service == nil {
			if resumeErr := lease.Resume(); resumeErr != nil {
				return resumeErr
			}
			return fn(ctx)
		}
		return err
	}
	return fn(ctx)
}

func writeShellFATFile(ctx context.Context, path string, data []byte) error {
	if programWritableVol == nil {
		return errors.New("read-only storage")
	}
	f, err := programWritableVol.Open(path)
	if err == nil {
		_ = f.Close()
		if err := programWritableVol.ReplaceFile(ctx, path, data); err != nil {
			return err
		}
		return programWritableVol.Flush()
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := programWritableVol.MkdirAll(ctx, "FES"); err != nil {
		return err
	}
	if err := programWritableVol.CreateFile(ctx, path, data); err != nil {
		return err
	}
	return programWritableVol.Flush()
}

func buildProgramShellConfig(deps programShellDeps, username, banner string) (shell.Config, shell.FS) {
	var rootVol fs.FS
	if programWritableVol != nil {
		rootVol = programWritableVol
	} else {
		rootVol = programVolume
	}

	var vfs shell.FS
	if rootVol != nil {
		var extraStatFS func(context.Context) []shell.StatFSInfo
		if programStorageCtrl != nil {
			extraStatFS = func(sCtx context.Context) []shell.StatFSInfo {
				st, err := programStorageCtrl.StorageStatus(sCtx)
				if err != nil || st.DiskTotalBytes <= 0 {
					return nil
				}
				total := uint64(st.DiskTotalBytes)
				free := uint64(max(st.DiskFreeBytes, 0))
				used := uint64(0)
				if total >= free {
					used = total - free
				}
				return []shell.StatFSInfo{{
					Mount:      "/" + nativefabric.FESData3MountPrefix,
					FSType:     "ext4",
					Label:      "FESDATA3",
					TotalBytes: total,
					UsedBytes:  used,
					FreeBytes:  free,
					Writable:   programStorageCtrl.WritableExt4(),
				}}
			}
		}

		vfs = shell.NewVolumeFS(rootVol, shell.VolumeFSOptions{
			RootMount:  "/",
			RootFSType: "fat32",
			RunWithStorage: func(rCtx context.Context, fn func(context.Context) error) error {
				return runWithShellStorage(rCtx, deps.service, deps.lease, fn)
			},
			RunWithStorageIfMediaIdle: func(rCtx context.Context, fsPaths []string, fn func(context.Context) error) error {
				if deps.service != nil {
					return deps.service.RunWithStorageIfAllMediaIdle(rCtx, fsPaths, fn)
				}
				return runWithShellStorage(rCtx, deps.service, deps.lease, fn)
			},
			ExtraStatFS:    extraStatFS,
			ProtectedRoots: []string{nativefabric.FESData3MountPrefix},
		})
	}

	var listPackages func(context.Context) ([]shell.PackageSummary, error)
	if deps.pkgStore != nil {
		listPackages = func(pCtx context.Context) ([]shell.PackageSummary, error) {
			var out []shell.PackageSummary
			err := runWithShellStorage(pCtx, deps.service, deps.lease, func(rCtx context.Context) error {
				inspections, err := deps.pkgStore.List(rCtx)
				if err != nil {
					return err
				}
				sels, err := deps.pkgStore.Selections(rCtx)
				if err != nil {
					return err
				}
				selected := make(map[string]string, len(sels))
				for _, sel := range sels {
					selected[sel.CoreID] = sel.PackageID
				}
				out = make([]shell.PackageSummary, 0, len(inspections))
				for _, insp := range inspections {
					out = append(out, shell.PackageSummary{
						CoreID:    insp.Descriptor.Core.ID,
						Version:   insp.Descriptor.Core.Version,
						PackageID: insp.PackageID,
						Selected:  selected[insp.Descriptor.Core.ID] == insp.PackageID,
					})
				}
				return nil
			})
			return out, err
		}
	}

	var bootOps *shell.BootOps
	if rootVol != nil {
		bootStatusFromVol := func() (shell.BootStatus, error) {
			cfg, src, err := bootconfig.Load(rootVol)
			st := shell.BootStatus{
				Default: cfg.Default,
				Next:    cfg.Next,
				Source:  src,
			}
			if programWritableVol != nil {
				st.BackupAvail = programWritableVol.HasValidDualBootBackup()
				if trial, present, trialErr := bootconfig.LoadTrial(programWritableVol); trialErr == nil && present {
					st.TrialState = string(trial.State)
				}
			}
			return st, err
		}
		bootOps = &shell.BootOps{
			Status: func(bCtx context.Context) (shell.BootStatus, error) {
				var st shell.BootStatus
				err := runWithShellStorage(bCtx, deps.service, deps.lease, func(context.Context) error {
					var loadErr error
					st, loadErr = bootStatusFromVol()
					return loadErr
				})
				return st, err
			},
			Set: func(bCtx context.Context, target string, persist bool) (shell.BootStatus, error) {
				if programWritableVol == nil {
					return shell.BootStatus{}, errors.New("read-only storage")
				}
				var st shell.BootStatus
				err := runWithShellStorage(bCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if _, err := bootconfig.SelectOS(rCtx, programWritableVol, target, persist); err != nil {
						return err
					}
					if err := programWritableVol.Flush(); err != nil {
						return err
					}
					var loadErr error
					st, loadErr = bootStatusFromVol()
					return loadErr
				})
				return st, err
			},
			ClearNext: func(bCtx context.Context) (shell.BootStatus, error) {
				if programWritableVol == nil {
					return shell.BootStatus{}, errors.New("read-only storage")
				}
				var st shell.BootStatus
				err := runWithShellStorage(bCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					cfg, _, _ := bootconfig.Load(programWritableVol)
					cfg.Next = ""
					if err := bootconfig.Save(rCtx, programWritableVol, cfg); err != nil {
						return err
					}
					if err := programWritableVol.Flush(); err != nil {
						return err
					}
					var loadErr error
					st, loadErr = bootStatusFromVol()
					return loadErr
				})
				return st, err
			},
			Switch: func(bCtx context.Context, target string, persist bool) error {
				if programWritableVol == nil {
					return errors.New("read-only storage")
				}
				if deps.serialPlatform != nil {
					go func() {
						time.Sleep(250 * time.Millisecond)
						fmt.Printf("FES_NATIVE_BOOT_SWITCH_SHELL target=%s persist=%t\n", target, persist)
						deps.serialPlatform.RequestBootSwitch(target, persist)
					}()
					return nil
				}
				err := runWithShellStorage(bCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if _, err := bootconfig.SelectOS(rCtx, programWritableVol, target, persist); err != nil {
						return err
					}
					return programWritableVol.Flush()
				})
				if err != nil {
					return err
				}
				if deps.lease != nil {
					if qErr := deps.lease.Quiesce(); qErr != nil && !errors.Is(qErr, sdhci.ErrQuiesced) {
						fmt.Printf("FES_NATIVE_RESCUE_REBOOT_WARN quiesce=%v\n", qErr)
					}
				}
				fmt.Printf("FES_NATIVE_BOOT_SWITCH_REBOOT target=%s\n", target)
				return de25nano.Reset()
			},
		}
	}

	var netCfgOps *shell.NetConfigOps
	if rootVol != nil {
		netCfgOps = &shell.NetConfigOps{
			Get: func(nCtx context.Context) (shell.NetConfigSummary, error) {
				var out shell.NetConfigSummary
				err := runWithShellStorage(nCtx, deps.service, deps.lease, func(context.Context) error {
					cfg, src, loadErr := network.LoadWiredConfig(rootVol)
					if loadErr != nil {
						return loadErr
					}
					out = shell.NetConfigSummary{
						Mode:    cfg.Mode,
						Address: cfg.Address,
						Gateway: cfg.Gateway,
						DNS:     cfg.DNS,
						Source:  src,
					}
					return nil
				})
				return out, err
			},
			SetDHCP: func(nCtx context.Context) error {
				raw, err := network.EncodeWiredConfig(network.WiredConfig{Mode: "dhcp"})
				if err != nil {
					return err
				}
				return runWithShellStorage(nCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					return writeShellFATFile(rCtx, network.WiredConfigPath, raw)
				})
			},
			SetStatic: func(nCtx context.Context, address, gateway string, dns []string) (shell.NetConfigSummary, error) {
				norm, err := network.ValidateWiredConfig(network.WiredConfig{
					Mode:    "static",
					Address: address,
					Gateway: gateway,
					DNS:     dns,
				})
				if err != nil {
					return shell.NetConfigSummary{}, err
				}
				raw, err := network.EncodeWiredConfig(norm)
				if err != nil {
					return shell.NetConfigSummary{}, err
				}
				err = runWithShellStorage(nCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					return writeShellFATFile(rCtx, network.WiredConfigPath, raw)
				})
				if err != nil {
					return shell.NetConfigSummary{}, err
				}
				return shell.NetConfigSummary{
					Mode:    norm.Mode,
					Address: norm.Address,
					Gateway: norm.Gateway,
					DNS:     norm.DNS,
					Source:  network.WiredConfigPath,
				}, nil
			},
		}
	}

	var rebootFn func() error
	if deps.serialPlatform != nil {
		rebootFn = func() error {
			go func() {
				time.Sleep(250 * time.Millisecond)
				fmt.Println("FES_NATIVE_SHELL_REBOOT")
				deps.serialPlatform.RequestReboot()
			}()
			return nil
		}
	} else {
		rebootFn = func() error {
			if deps.lease != nil {
				if qErr := deps.lease.Quiesce(); qErr != nil && !errors.Is(qErr, sdhci.ErrQuiesced) {
					fmt.Printf("FES_NATIVE_RESCUE_REBOOT_WARN quiesce=%v\n", qErr)
				}
			}
			fmt.Println("FES_NATIVE_RESCUE_REBOOT")
			return de25nano.Reset()
		}
	}

	return shell.Config{
		FS:       vfs,
		Hostname: board.Name,
		Username: username,
		Banner:   banner,
		Tools: shell.Tools{
			ConsoleLog: serial.ConsoleLog(),
			Now: func() time.Time {
				t, _ := de25nano.WallTime()
				return t
			},
			NetworkInfo: func() (shell.NetworkStatus, bool) {
				if deps.iface == nil {
					return shell.NetworkStatus{}, false
				}
				stats := deps.iface.Statistics()
				st := shell.NetworkStatus{
					Address:   deps.iface.Address(),
					MAC:       deps.iface.MAC(),
					RXPackets: stats.Received,
					TXPackets: stats.Transmitted,
					Extra: []shell.InfoRow{
						{Key: "Dropped", Value: strconv.FormatUint(stats.Dropped, 10)},
					},
				}
				if leaseInfo, ok := deps.iface.Lease(); ok {
					st.DHCP = true
					st.Address = leaseInfo.Address
					st.Gateway = leaseInfo.Gateway
					st.DHCPServer = leaseInfo.Server
				}
				return st, true
			},
			NetConfig: netCfgOps,
			Boot:      bootOps,
			SystemInfo: func() []shell.InfoRow {
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				rows := []shell.InfoRow{
					{Key: "Board", Value: board.Name},
					{Key: "Uptime", Value: time.Since(programSSHBootTime).Round(time.Second).String()},
					{Key: "Runtime", Value: runtime.GOOS + "/" + runtime.GOARCH},
					{Key: "Goroutines", Value: strconv.Itoa(runtime.NumGoroutine())},
					{Key: "HeapAlloc", Value: fmt.Sprintf("%d KiB", ms.HeapAlloc>>10)},
					{Key: "Entropy", Value: de25nano.EntropySource().String()},
				}
				if deps.service != nil {
					view := deps.service.Status()
					rows = append(rows,
						shell.InfoRow{Key: "CoreState", Value: string(view.State)},
						shell.InfoRow{Key: "SharedSD", Value: strconv.FormatBool(deps.service.SharedStorage())},
					)
				}
				if deps.g != nil {
					rows = append(rows, shell.InfoRow{Key: "GICWakeups", Value: strconv.FormatUint(deps.g.IdleWakeups(), 10)})
				}
				if deps.storageMetrics != nil {
					bs := deps.storageMetrics.Stats()
					rows = append(rows, shell.InfoRow{
						Key:   "BlockIO",
						Value: fmt.Sprintf("r=%d(%ds) w=%d(%ds) err=%d", bs.ReadOps, bs.SectorsRead, bs.WriteOps, bs.SectorsWritten, bs.ReadErrors+bs.WriteErrors+bs.FlushErrors),
					})
				}
				if deps.sntpSyncer != nil {
					ss := deps.sntpSyncer.Status()
					rows = append(rows, shell.InfoRow{
						Key:   "SNTP",
						Value: fmt.Sprintf("synced=%t count=%d errs=%d", ss.Synced, ss.SyncCount, ss.ErrorCount),
					})
				}
				if deps.wdtSup != nil {
					ws := deps.wdtSup.Stats()
					rows = append(rows, shell.InfoRow{
						Key:   "Watchdog",
						Value: fmt.Sprintf("running=%t kicks=%d fails=%d", ws.Running, ws.Kicks, ws.CheckFailures+ws.KickFailures),
					})
				}
				if deps.hdmiCtrl != nil {
					hs := deps.hdmiCtrl.Summary()
					rows = append(rows, shell.InfoRow{
						Key:   "HDMI",
						Value: fmt.Sprintf("hpd=%t sense=%t pll=%t vic=%d", hs.Status.HPD, hs.Status.MonitorSense, hs.Status.PLLLocked, hs.VIC),
					})
				}
				return rows
			},
			ListPackages: listPackages,
			Reboot:       rebootFn,
		},
	}, vfs
}

func startProgramLocalShell(app *tenfoot.App, deps programShellDeps, uartIRQ bool) {
	cfg, vfs := buildProgramShellConfig(
		deps,
		"local",
		"FES-TamaGo local shell (no password/SSH/network; type 'help', 'exit' to return)",
	)
	var readyCh <-chan struct{}
	if uartIRQ {
		readyCh = serial.Ready()
	}
	if deps.serialPlatform != nil {
		deps.serialPlatform.SetLocalShell(func(shellCtx context.Context) {
			serial.SetConsoleMuted(true)
			defer serial.SetConsoleMuted(false)
			serial.WriteDirect([]byte("\r\nFES_NATIVE_LOCAL_SHELL_ENTER\r\n"))
			rw := shell.NewUARTConsoleRW(shellCtx, serial.Read, readyCh, func(p []byte) error {
				serial.WriteDirect(p)
				return nil
			})
			_ = shell.NewSession(cfg).RunInteractive(shellCtx, rw, true)
			serial.WriteDirect([]byte("\r\nFES_NATIVE_LOCAL_SHELL_EXIT\r\n"))
		})
	}
	if app != nil {
		app.SetLocalShell(func(shellCtx context.Context, rw io.ReadWriter) int {
			return shell.NewSession(cfg).RunInteractive(shellCtx, rw, true)
		})
	}
	fmt.Printf("FES_NATIVE_LOCAL_SHELL_READY trigger=ctrl-] writable=%t\n", vfs != nil && vfs.Writable())
}

func runProgramRescueShell(reason string, panicReboot bool, lease *sdcontrol.Session) bool {
	serial.WriteDirect([]byte(fmt.Sprintf("\r\nFES_NATIVE_RESCUE_REASON err=%q\r\n", reason)))
	if panicReboot {
		serial.WriteDirect([]byte("FES_NATIVE_RESCUE_PROMPT timeout_s=5 hint=\"press Ctrl-] for local shell\"\r\n"))
		if !shell.WaitForEscape(context.Background(), 5*time.Second, nativefabric.LocalShellTriggerByte, serial.Read, nil) {
			return false
		}
	}
	cfg, _ := buildProgramShellConfig(
		programShellDeps{
			lease:          lease,
			storageMetrics: programBlockMetrics,
		},
		"rescue",
		"FES-TamaGo RESCUE shell (type 'help', 'dmesg', 'boot', 'net', 'reboot', or 'exit')",
	)
	serial.SetConsoleMuted(true)
	defer serial.SetConsoleMuted(false)
	serial.WriteDirect([]byte("\r\nFES_NATIVE_RESCUE_SHELL_ENTER\r\n"))
	rw := shell.NewUARTConsoleRW(context.Background(), serial.Read, nil, func(p []byte) error {
		serial.WriteDirect(p)
		return nil
	})
	_ = shell.NewSession(cfg).RunInteractive(context.Background(), rw, true)
	serial.WriteDirect([]byte("\r\nFES_NATIVE_RESCUE_SHELL_EXIT\r\n"))
	return true
}

func startProgramSSH(
	ctx context.Context,
	prov *sshd.Provisioning,
	deps programShellDeps,
) (func(), error) {
	if prov == nil || deps.iface == nil {
		return func() {}, nil
	}

	shellCfg, vfs := buildProgramShellConfig(
		deps,
		prov.Username,
		"FES-TamaGo console (simple shell; type 'help')",
	)

	srv, err := sshd.NewServer(sshd.Config{
		Port:                 prov.Port,
		Username:             prov.Username,
		Password:             prov.Password,
		AuthorizedKeys:       prov.AuthorizedKeys,
		EntropySource:        de25nano.RefreshEntropySource,
		AllowFallbackEntropy: false,
		OnError: func(err error) {
			fmt.Printf("FES_NATIVE_SSH_ERROR err=%q\n", err)
		},
		Shell: shellCfg,
	})
	if err != nil {
		if errors.Is(err, sshd.ErrHardwareEntropyRequired) {
			fmt.Println("FES_NATIVE_SSH_UNAVAILABLE reason=hardware-entropy-unavailable")
			return func() {}, nil
		}
		return func() {}, err
	}
	if err := srv.Start(ctx, deps.iface); err != nil {
		return func() {}, err
	}
	fmt.Printf("FES_NATIVE_SSH_READY addr=%s writable=%t entropy=%s fp=%s\n",
		srv.Addr(), vfs != nil && vfs.Writable(), de25nano.EntropySource(), srv.HostKeyFingerprint())
	return func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(stopCtx)
	}, nil
}
