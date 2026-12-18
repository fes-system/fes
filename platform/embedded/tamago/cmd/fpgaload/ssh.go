//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"strconv"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/board"
	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/tamago/gic"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/platform/embedded/tamago/shell"
	"github.com/fes-system/fes/platform/embedded/tamago/sshd"
	"github.com/fes-system/fes/platform/embedded/tamago/wdt"
)

var programSSHBootTime = time.Now()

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

func startProgramSSH(
	ctx context.Context,
	prov *sshd.Provisioning,
	iface *network.Interface,
	service *nativefabric.ProgramService,
	lease *sdcontrol.Session,
	storageMetrics *block.Metrics,
	pkgStore *agentapi.FATPackageStore,
	g *gic.Controller,
	wdtSup *wdt.Supervisor,
	hdmiCtrl *adv7513.HDMIController,
	sntpSyncer *network.SNTPSyncer,
	serialPlatform *nativefabric.ProgramSerialPlatform,
) (func(), error) {
	if prov == nil || iface == nil {
		return func() {}, nil
	}

	var rootVol fs.FS
	if programWritableVol != nil {
		rootVol = programWritableVol
	} else {
		rootVol = programVolume
	}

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

	vfs := shell.NewVolumeFS(rootVol, shell.VolumeFSOptions{
		RootMount:  "/",
		RootFSType: "fat32",
		RunWithStorage: func(rCtx context.Context, fn func(context.Context) error) error {
			return runWithServiceOrLease(rCtx, service, lease, fn)
		},
		RunWithStorageIfMediaIdle: func(rCtx context.Context, fsPaths []string, fn func(context.Context) error) error {
			if service != nil {
				return service.RunWithStorageIfAllMediaIdle(rCtx, fsPaths, fn)
			}
			return runWithServiceOrLease(rCtx, service, lease, fn)
		},
		ExtraStatFS:    extraStatFS,
		ProtectedRoots: []string{nativefabric.FESData3MountPrefix},
	})

	var listPackages func(context.Context) ([]shell.PackageSummary, error)
	if pkgStore != nil {
		listPackages = func(pCtx context.Context) ([]shell.PackageSummary, error) {
			var out []shell.PackageSummary
			err := runWithServiceOrLease(pCtx, service, lease, func(rCtx context.Context) error {
				inspections, err := pkgStore.List(rCtx)
				if err != nil {
					return err
				}
				sels, err := pkgStore.Selections(rCtx)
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

	var rebootFn func() error
	if serialPlatform != nil {
		rebootFn = func() error {
			go func() {
				time.Sleep(250 * time.Millisecond)
				fmt.Println("FES_NATIVE_SSH_REBOOT")
				serialPlatform.RequestReboot()
			}()
			return nil
		}
	}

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
		Shell: shell.Config{
			FS:       vfs,
			Hostname: board.Name,
			Username: prov.Username,
			Banner:   "FES-TamaGo console (simple shell; type 'help')",
			Tools: shell.Tools{
				ConsoleLog: serial.ConsoleLog(),
				Now: func() time.Time {
					t, _ := de25nano.WallTime()
					return t
				},
				NetworkInfo: func() (shell.NetworkStatus, bool) {
					if iface == nil {
						return shell.NetworkStatus{}, false
					}
					stats := iface.Statistics()
					st := shell.NetworkStatus{
						Address:   iface.Address(),
						MAC:       iface.MAC(),
						RXPackets: stats.Received,
						TXPackets: stats.Transmitted,
						Extra: []shell.InfoRow{
							{Key: "Dropped", Value: strconv.FormatUint(stats.Dropped, 10)},
						},
					}
					if leaseInfo, ok := iface.Lease(); ok {
						st.DHCP = true
						st.Address = leaseInfo.Address
						st.Gateway = leaseInfo.Gateway
						st.DHCPServer = leaseInfo.Server
					}
					return st, true
				},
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
					if service != nil {
						view := service.Status()
						rows = append(rows,
							shell.InfoRow{Key: "CoreState", Value: string(view.State)},
							shell.InfoRow{Key: "SharedSD", Value: strconv.FormatBool(service.SharedStorage())},
						)
					}
					if g != nil {
						rows = append(rows, shell.InfoRow{Key: "GICWakeups", Value: strconv.FormatUint(g.IdleWakeups(), 10)})
					}
					if storageMetrics != nil {
						bs := storageMetrics.Stats()
						rows = append(rows, shell.InfoRow{
							Key:   "BlockIO",
							Value: fmt.Sprintf("r=%d(%ds) w=%d(%ds) err=%d", bs.ReadOps, bs.SectorsRead, bs.WriteOps, bs.SectorsWritten, bs.ReadErrors+bs.WriteErrors+bs.FlushErrors),
						})
					}
					if sntpSyncer != nil {
						ss := sntpSyncer.Status()
						rows = append(rows, shell.InfoRow{
							Key:   "SNTP",
							Value: fmt.Sprintf("synced=%t count=%d errs=%d", ss.Synced, ss.SyncCount, ss.ErrorCount),
						})
					}
					if wdtSup != nil {
						ws := wdtSup.Stats()
						rows = append(rows, shell.InfoRow{
							Key:   "Watchdog",
							Value: fmt.Sprintf("running=%t kicks=%d fails=%d", ws.Running, ws.Kicks, ws.CheckFailures+ws.KickFailures),
						})
					}
					if hdmiCtrl != nil {
						hs := hdmiCtrl.Summary()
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
		},
	})
	if err != nil {
		if errors.Is(err, sshd.ErrHardwareEntropyRequired) {
			fmt.Println("FES_NATIVE_SSH_UNAVAILABLE reason=hardware-entropy-unavailable")
			return func() {}, nil
		}
		return func() {}, err
	}
	if err := srv.Start(ctx, iface); err != nil {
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
