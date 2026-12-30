//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net/netip"
	"path"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/adv7513"
	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/board"
	"github.com/fes-system/fes/platform/embedded/fesos/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/fesos/bootconfig"
	"github.com/fes-system/fes/platform/embedded/fesos/contentpage"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/sdhci"
	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/platform/embedded/fesos/smbclient"
	"github.com/fes-system/fes/platform/embedded/fesos/sshd"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/platform/embedded/fesos/usbstorage"
	"github.com/fes-system/fes/platform/embedded/fesos/wdt"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

var programSSHBootTime = time.Now()

type capturePlatform struct {
	inner   tenfoot.Platform
	capture *shell.FrameCapture
	fb      func() *image.RGBA
}

func (c capturePlatform) Next(ctx context.Context) (tenfoot.PlatformInput, error) {
	return c.inner.Next(ctx)
}

func (c capturePlatform) Present(ctx context.Context, snapshot tenfoot.Snapshot) error {
	if err := c.inner.Present(ctx, snapshot); err != nil {
		return err
	}
	if c.capture != nil && c.fb != nil {
		c.capture.Publish(c.fb(), "tenfoot")
	}
	return nil
}

// programShellRuntime late-binds subsystems initialized after startProgramSSH.
type programShellRuntime struct {
	mu           sync.RWMutex
	hub          *usbhub.Hub
	busHost      usb.BusHost
	usbStorage   *usbstorage.Manager
	frameCapture *shell.FrameCapture
	directFrame  func() (*image.RGBA, string)
	backend      *nativefabric.ProgramBackend
	sshRunning   bool
	sshAddr      string
}

func (r *programShellRuntime) setHub(h *usbhub.Hub) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.hub = h
	r.mu.Unlock()
}

func (r *programShellRuntime) getHub() *usbhub.Hub {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	h := r.hub
	r.mu.RUnlock()
	return h
}

func (r *programShellRuntime) setUSBStorage(m *usbstorage.Manager) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.usbStorage = m
	r.mu.Unlock()
}

func (r *programShellRuntime) getUSBStorage() *usbstorage.Manager {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	m := r.usbStorage
	r.mu.RUnlock()
	return m
}

func (r *programShellRuntime) setFrameCapture(fc *shell.FrameCapture, directFn func() (*image.RGBA, string)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.frameCapture = fc
	r.directFrame = directFn
	r.mu.Unlock()
}

func (r *programShellRuntime) setLoopPaused(paused bool) {
	if r == nil {
		return
	}
	r.mu.RLock()
	fc := r.frameCapture
	fn := r.directFrame
	r.mu.RUnlock()
	if fc != nil {
		fc.SetLoopPaused(paused, fn)
	}
}

func (r *programShellRuntime) captureFrame(ctx context.Context) (*image.RGBA, string, error) {
	if r == nil {
		return nil, "", errors.New("screenshot capture unavailable")
	}
	r.mu.RLock()
	fc := r.frameCapture
	r.mu.RUnlock()
	if fc == nil {
		return nil, "", errors.New("framebuffer capture not ready")
	}
	return fc.Capture(ctx)
}

func (r *programShellRuntime) setSSHRunning(running bool, addr string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.sshRunning = running
	r.sshAddr = addr
	r.mu.Unlock()
}

func (r *programShellRuntime) sshStatus() (bool, string) {
	if r == nil {
		return false, ""
	}
	r.mu.RLock()
	running, addr := r.sshRunning, r.sshAddr
	r.mu.RUnlock()
	return running, addr
}

func (r *programShellRuntime) getBackend() *nativefabric.ProgramBackend {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	b := r.backend
	r.mu.RUnlock()
	return b
}

func (r *programShellRuntime) stopSession(ctx context.Context) error {
	if r == nil {
		return errors.New("backend unavailable")
	}
	b := r.getBackend()
	if b == nil {
		return errors.New("backend unavailable")
	}
	return b.StopSession(ctx)
}

func (r *programShellRuntime) getBusHost() usb.BusHost {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	bh := r.busHost
	r.mu.RUnlock()
	return bh
}

type programShellDeps struct {
	iface          *network.Interface
	service        *nativefabric.ProgramService
	lease          *sdcontrol.Session
	storageMetrics *block.Metrics
	pkgStore       *agentapi.FATPackageStore
	store          *packagestore.Store
	g              *gic.Controller
	wdtSup         *wdt.Supervisor
	hdmiCtrl       *adv7513.HDMIController
	prSession      *prshell.Session
	sntpSyncer     *network.SNTPSyncer
	serialPlatform *nativefabric.ProgramSerialPlatform
	runtime        *programShellRuntime
	devMode        *programDevModeController
	smbClient      *smbclient.Manager
	storageHandler nativefabric.ProgramStorageHandler
}

type programDevModeController struct {
	mu      sync.Mutex
	vol     *storagepolicy.Volume
	service *nativefabric.ProgramService
	lease   *sdcontrol.Session
	cached  storagepolicy.DevModeSettings
	sshMgr  *programSSHManager
}

func newProgramDevModeController(
	vol *storagepolicy.Volume,
	service *nativefabric.ProgramService,
	lease *sdcontrol.Session,
	initial storagepolicy.DevModeSettings,
) *programDevModeController {
	return &programDevModeController{
		vol:     vol,
		service: service,
		lease:   lease,
		cached:  initial,
	}
}

func (c *programDevModeController) SetSSHManager(m *programSSHManager) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.sshMgr = m
	c.mu.Unlock()
}

func (c *programDevModeController) Get(context.Context) (storagepolicy.DevModeSettings, error) {
	if c == nil {
		return storagepolicy.DevModeSettings{}, errors.New("developer mode unavailable")
	}
	c.mu.Lock()
	cur := c.cached
	c.mu.Unlock()
	return cur, nil
}

func (c *programDevModeController) Set(ctx context.Context, enabled, hold bool) (storagepolicy.DevModeSettings, error) {
	if c == nil || c.vol == nil {
		return storagepolicy.DevModeSettings{}, errors.New("read-only storage")
	}
	c.mu.Lock()
	before := c.cached
	mgr := c.sshMgr
	next := storagepolicy.DevModeSettings{Enabled: enabled, Hold: hold}
	if _, err := storagepolicy.EncodeDevMode(next); err != nil {
		c.mu.Unlock()
		return storagepolicy.DevModeSettings{}, err
	}
	var saved storagepolicy.DevModeSettings
	err := runWithShellStorage(ctx, c.service, c.lease, func(rCtx context.Context) error {
		var wErr error
		saved, wErr = c.vol.WriteDevMode(rCtx, next)
		return wErr
	})
	if err != nil {
		c.mu.Unlock()
		return storagepolicy.DevModeSettings{}, err
	}
	c.cached = saved
	c.mu.Unlock()
	if before.Enabled != saved.Enabled && mgr != nil {
		if syncErr := mgr.Sync(saved.Enabled); syncErr != nil {
			fmt.Printf("FES_NATIVE_SSH_WARN err=%v\n", syncErr)
		}
	}
	return saved, nil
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

func mapHDMISummary(hs adv7513.DisplaySummary) shell.HDMISummary {
	var w, h int
	switch hs.VIC {
	case 4:
		w, h = 1280, 720
	case 16:
		w, h = 1920, 1080
	}
	return shell.HDMISummary{
		ChipRev:      hs.ChipRevision,
		HPD:          hs.Status.HPD,
		MonitorSense: hs.Status.MonitorSense,
		PLLLocked:    hs.Status.PLLLocked,
		VIC:          hs.VIC,
		Width:        w,
		Height:       h,
		Audio48k:     hs.AudioEnabled,
		EDIDPresent:  hs.EDIDValid,
		Manufacturer: hs.Manufacturer,
		MonitorName:  hs.MonitorName,
	}
}

func mapNTPStatus(ss network.SNTPSyncStatus) shell.NTPStatus {
	out := shell.NTPStatus{
		Synced:    ss.Synced,
		LastSync:  ss.LastSync,
		Server:    ss.LastResult.Server,
		RTT:       ss.LastResult.RTT,
		SyncCount: ss.SyncCount,
		ErrorCnt:  ss.ErrorCount,
	}
	if ss.LastErr != nil {
		out.LastErr = ss.LastErr.Error()
	}
	return out
}

func usbSpeedName(sp usb.Speed) string {
	switch sp {
	case usb.SpeedLow:
		return "low"
	case usb.SpeedFull:
		return "full"
	case usb.SpeedHigh:
		return "high"
	default:
		return fmt.Sprintf("%d", sp)
	}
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
		var mounts []shell.DynamicMount
		if deps.runtime != nil {
			var usbFSMu sync.Mutex
			var cachedUSBVol *fat.Volume
			var cachedUSBRO bool
			var cachedUSBFS shell.FS
			mounts = append(mounts, shell.DynamicMount{
				Name: "usb0",
				Resolve: func() shell.FS {
					mgr := deps.runtime.getUSBStorage()
					if mgr == nil {
						return nil
					}
					vol, ok := mgr.MountedVolume()
					if !ok || vol == nil {
						usbFSMu.Lock()
						cachedUSBVol = nil
						cachedUSBFS = nil
						usbFSMu.Unlock()
						return nil
					}
					ro := !mgr.Status().Writable
					usbFSMu.Lock()
					defer usbFSMu.Unlock()
					if cachedUSBVol == vol && cachedUSBRO == ro && cachedUSBFS != nil {
						return cachedUSBFS
					}
					cachedUSBVol = vol
					cachedUSBRO = ro
					cachedUSBFS = shell.NewVolumeFS(vol, shell.VolumeFSOptions{
						RootMount:  "/usb0",
						RootFSType: "fat32",
						ReadOnly:   ro,
						RunWithStorage: func(rCtx context.Context, fn func(context.Context) error) error {
							return mgr.RunWithMount(rCtx, func(_ context.Context, cur *fat.Volume) error {
								if cur != vol {
									return usbstorage.ErrDetached
								}
								return fn(rCtx)
							})
						},
					})
					return cachedUSBFS
				},
			})
		}
		if deps.smbClient != nil {
			smbMgr := deps.smbClient
			mounts = append(mounts, shell.DynamicMount{
				Name: "smb0",
				Resolve: func() shell.FS {
					return smbMgr.MountedFS()
				},
			})
		}
		if len(mounts) > 0 {
			vfs = shell.NewMountFS(vfs, mounts...)
		}
	}

	refreshLibrary := func(rCtx context.Context) error {
		if deps.store == nil || deps.runtime == nil {
			return errors.New("library refresh unavailable")
		}
		backend := deps.runtime.getBackend()
		if backend == nil {
			return errors.New("library refresh unavailable")
		}
		return backend.RefreshCorePackages(rCtx, deps.store)
	}
	canRefreshLibrary := func() bool {
		return deps.store != nil && deps.runtime != nil && deps.runtime.getBackend() != nil
	}

	var listPackages func(context.Context) ([]shell.PackageSummary, error)
	var pkgOps *shell.PackageOps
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
		pkgOps = &shell.PackageOps{
			Install: func(pCtx context.Context, data []byte, selectAfter bool) (shell.PackageInstallResult, error) {
				var res shell.PackageInstallResult
				err := runWithShellStorage(pCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					insp, created, err := deps.pkgStore.Install(rCtx, int64(len(data)), bytes.NewReader(data))
					if err != nil {
						return err
					}
					res.CoreID = insp.Descriptor.Core.ID
					res.Version = insp.Descriptor.Core.Version
					res.PackageID = insp.PackageID
					res.Created = created
					if selectAfter {
						if apiErr := deps.pkgStore.Select(rCtx, res.CoreID, protocol.KitCoreSelectionRequest{PackageID: res.PackageID}); apiErr != nil {
							return errors.New(apiErr.Message)
						}
						res.Selected = true
					}
					if canRefreshLibrary() {
						if refErr := refreshLibrary(rCtx); refErr != nil {
							res.RefreshWarning = refErr.Error()
						}
					}
					return nil
				})
				return res, err
			},
			Select: func(pCtx context.Context, coreID, packageID string) error {
				return runWithShellStorage(pCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if apiErr := deps.pkgStore.Select(rCtx, coreID, protocol.KitCoreSelectionRequest{PackageID: packageID}); apiErr != nil {
						return errors.New(apiErr.Message)
					}
					if canRefreshLibrary() {
						_ = refreshLibrary(rCtx)
					}
					return nil
				})
			},
			Remove: func(pCtx context.Context, packageID string) error {
				protected := map[string]struct{}{}
				if deps.service != nil {
					if st := deps.service.Status(); st.Identity.PackageID != "" {
						protected[st.Identity.PackageID] = struct{}{}
					}
					if prPkg := deps.service.ActiveHdmiPrShellPackageID(); prPkg != "" {
						protected[prPkg] = struct{}{}
					}
				}
				return runWithShellStorage(pCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if apiErr := deps.pkgStore.Remove(rCtx, packageID, protected); apiErr != nil {
						return errors.New(apiErr.Message)
					}
					if canRefreshLibrary() {
						_ = refreshLibrary(rCtx)
					}
					return nil
				})
			},
		}
	}
	if deps.store != nil && deps.runtime != nil {
		if pkgOps == nil {
			pkgOps = &shell.PackageOps{}
		}
		pkgOps.Refresh = func(pCtx context.Context) error {
			return runWithShellStorage(pCtx, deps.service, deps.lease, func(rCtx context.Context) error {
				return refreshLibrary(rCtx)
			})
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

	var fsCheckOps *shell.FSCheckOps
	if rootVol != nil {
		loadFSCheckScheduleStatus := func() (shell.FSCheckScheduleStatus, error) {
			var st shell.FSCheckScheduleStatus
			req, present, reqErr := bootconfig.LoadFSCheckRequest(rootVol)
			if present {
				st.Pending = true
				if reqErr != nil {
					st.PendingError = reqErr.Error()
				} else {
					st.PendingTarget = req.Target
					st.PendingReturn = req.Return
				}
			}
			logText, hasLog, logErr := bootconfig.LoadFSCheckLog(rootVol)
			if logErr != nil {
				return st, logErr
			}
			st.HasLastLog = hasLog
			st.LastLog = logText
			return st, nil
		}
		fsCheckOps = &shell.FSCheckOps{
			CheckFAT: func(cCtx context.Context, fix bool) (shell.FATCheckReport, error) {
				var rep fat.CheckReport
				err := runWithShellStorage(cCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					var checkErr error
					switch {
					case programWritableVol != nil:
						rep, checkErr = programWritableVol.Volume.Check(rCtx, fat.CheckOptions{Fix: fix})
					case !fix:
						if sp, ok := programVolume.(*storagepolicy.Volume); ok && sp != nil && sp.Volume != nil {
							rep, checkErr = sp.Volume.Check(rCtx, fat.CheckOptions{Fix: false})
						} else if fv, ok := programVolume.(*fat.Volume); ok && fv != nil {
							rep, checkErr = fv.Check(rCtx, fat.CheckOptions{Fix: false})
						} else {
							checkErr = errors.New("FAT32 volume unavailable")
						}
					default:
						checkErr = errors.New("read-only storage")
					}
					return checkErr
				})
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
			Sync: func(cCtx context.Context) error {
				if programWritableVol == nil {
					return errors.New("read-only storage")
				}
				return runWithShellStorage(cCtx, deps.service, deps.lease, func(context.Context) error {
					return programWritableVol.Flush()
				})
			},
			ScheduleStatus: func(cCtx context.Context) (shell.FSCheckScheduleStatus, error) {
				var st shell.FSCheckScheduleStatus
				err := runWithShellStorage(cCtx, deps.service, deps.lease, func(context.Context) error {
					var loadErr error
					st, loadErr = loadFSCheckScheduleStatus()
					return loadErr
				})
				return st, err
			},
			Schedule: func(cCtx context.Context, target, returnOS string, rebootNow bool) (shell.FSCheckScheduleStatus, error) {
				if programWritableVol == nil {
					return shell.FSCheckScheduleStatus{}, errors.New("read-only storage")
				}
				var st shell.FSCheckScheduleStatus
				err := runWithShellStorage(cCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					req := bootconfig.FSCheckRequest{Target: target, Return: returnOS}
					if err := bootconfig.SaveFSCheckRequest(rCtx, programWritableVol, req); err != nil {
						return err
					}
					cfg, _, _ := bootconfig.Load(programWritableVol)
					effectiveNext := cfg.Default
					if cfg.Next != "" {
						effectiveNext = cfg.Next
					}
					if effectiveNext != bootconfig.OSFesOS {
						if _, err := bootconfig.SelectOS(rCtx, programWritableVol, bootconfig.OSFesOS, false); err != nil {
							return err
						}
					}
					if err := programWritableVol.Flush(); err != nil {
						return err
					}
					var loadErr error
					st, loadErr = loadFSCheckScheduleStatus()
					return loadErr
				})
				if err != nil {
					return st, err
				}
				if rebootNow {
					if err := rebootFn(); err != nil {
						return st, err
					}
				}
				return st, nil
			},
			CancelSchedule: func(cCtx context.Context) (bool, error) {
				if programWritableVol == nil {
					return false, errors.New("read-only storage")
				}
				var cleared bool
				err := runWithShellStorage(cCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					var clrErr error
					cleared, clrErr = bootconfig.ClearFSCheckRequest(rCtx, programWritableVol)
					if clrErr != nil {
						return clrErr
					}
					if !cleared {
						return nil
					}
					return programWritableVol.Flush()
				})
				return cleared, err
			},
		}
		if programStorageCtrl != nil {
			fsCheckOps.CheckExt4 = func(cCtx context.Context) (shell.Ext4CheckReport, error) {
				rep, err := programStorageCtrl.CheckExt4(cCtx)
				if err != nil {
					return shell.Ext4CheckReport{}, err
				}
				return shell.Ext4CheckReport{
					Label:                rep.Label,
					UUID:                 rep.UUID,
					BlockSize:            rep.BlockSize,
					TotalBlocks:          rep.TotalBlocks,
					FreeBlocks:           rep.FreeBlocks,
					TotalInodes:          rep.TotalInodes,
					FreeInodes:           rep.FreeInodes,
					GroupCount:           rep.GroupCount,
					CleanState:           rep.CleanState,
					HasErrorsFlag:        rep.HasErrorsFlag,
					NeedsJournalRecovery: rep.NeedsJournalRecovery,
					MetadataCsumEnabled:  rep.MetadataCsumEnabled,
					SuperblockCsumOK:     rep.SuperblockCsumOK,
					GroupDescCsumErrors:  rep.GroupDescCsumErrors,
					RootInodeOK:          rep.RootInodeOK,
					Issues:               rep.Issues,
					Clean:                rep.Clean,
				}, nil
			}
		}
	}

	var netDiagOps *shell.NetDiagOps
	if deps.iface != nil || deps.sntpSyncer != nil {
		netDiagOps = &shell.NetDiagOps{}
		if deps.iface != nil {
			netDiagOps.Ping = func(pCtx context.Context, target netip.Addr, id, seq uint16, timeout time.Duration) (shell.PingResult, error) {
				res, err := deps.iface.PingOnce(pCtx, target, id, seq, timeout)
				if err != nil {
					return shell.PingResult{}, err
				}
				return shell.PingResult{
					Target: res.Target,
					Seq:    res.Seq,
					Bytes:  res.Bytes,
					TTL:    res.TTL,
					RTT:    res.RTT,
				}, nil
			}
			netDiagOps.ResolveA = func(dCtx context.Context, host, server string) ([]netip.Addr, error) {
				var cfg network.DNSConfig
				if server != "" {
					cfg.Servers = []string{server}
				}
				return deps.iface.ResolveA(dCtx, host, cfg)
			}
		}
		if deps.sntpSyncer != nil {
			netDiagOps.NTPStatus = func() (shell.NTPStatus, bool) {
				return mapNTPStatus(deps.sntpSyncer.Status()), true
			}
			netDiagOps.NTPSync = func(sCtx context.Context) (shell.NTPStatus, error) {
				_, err := deps.sntpSyncer.SyncOnce(sCtx)
				st := mapNTPStatus(deps.sntpSyncer.Status())
				if err != nil {
					return st, err
				}
				return st, nil
			}
		}
	}

	hwOps := &shell.HardwareOps{
		USBInfo: func() (shell.USBSummary, bool) {
			diag := sharedInputDiagnostics.InputDiagnostics()
			out := shell.USBSummary{
				Mode:      diag.Mode,
				Keyboards: diag.WiredKeyboards,
				Mice:      diag.WiredMice,
				Gamepads:  diag.WiredGamepads,
				Polls:     diag.Polls,
			}
			if bh := deps.runtime.getBusHost(); bh != nil {
				for _, d := range bh.Devices() {
					out.Devices = append(out.Devices, shell.USBDeviceInfo{
						Address: d.Address,
						Vendor:  d.Descriptor.VendorID,
						Product: d.Descriptor.ProductID,
						Class:   d.Descriptor.Class,
						Speed:   usbSpeedName(d.Speed),
					})
				}
			}
			if len(out.Devices) == 0 && len(diag.Gamepads) > 0 {
				for _, gp := range diag.Gamepads {
					out.Devices = append(out.Devices, shell.USBDeviceInfo{
						Name: gp.Name,
					})
				}
			}
			return out, true
		},
		USBStorageStatus: func() (shell.USBStorageStatus, bool) {
			mgr := deps.runtime.getUSBStorage()
			if mgr == nil {
				return shell.USBStorageStatus{}, false
			}
			ds := mgr.Status()
			return shell.USBStorageStatus{
				Present:    ds.Present,
				Mounted:    ds.Mounted,
				Ejected:    ds.Ejected,
				Address:    ds.Address,
				Vendor:     ds.Vendor,
				Product:    ds.Product,
				Label:      ds.Label,
				TotalBytes: ds.TotalBytes,
				FreeBytes:  ds.FreeBytes,
				Writable:   ds.Writable,
				Error:      ds.Error,
			}, true
		},
		USBStorageEject: func(eCtx context.Context) error {
			mgr := deps.runtime.getUSBStorage()
			if mgr == nil {
				return errors.New("USB storage manager unavailable")
			}
			return mgr.Eject(eCtx)
		},
		BTStatus: func() (shell.BTSummary, bool) {
			hub := deps.runtime.getHub()
			if hub == nil {
				return shell.BTSummary{}, false
			}
			snap := hub.BluetoothSnapshot()
			out := shell.BTSummary{
				DongleConnected: snap.DongleConnected,
				DongleName:      snap.DongleName,
				PairingActive:   snap.PairingActive,
				PairingRemain:   snap.PairingRemaining,
				ConnectedCount:  snap.ConnectedCount,
			}
			for _, d := range snap.Devices {
				slot := -1
				if d.Slot > 0 {
					slot = int(d.Slot)
				}
				out.Devices = append(out.Devices, shell.BTDeviceInfo{
					Address:   d.Address,
					Name:      d.Name,
					Kind:      d.Kind.String(),
					Connected: d.Connected,
					Bonded:    true,
					Slot:      slot,
				})
			}
			return out, true
		},
		BTStartPairing: func(dur time.Duration) error {
			hub := deps.runtime.getHub()
			if hub == nil {
				return errors.New("Bluetooth hub unavailable")
			}
			return hub.StartPairing(dur)
		},
		BTStopPairing: func() error {
			hub := deps.runtime.getHub()
			if hub == nil {
				return errors.New("Bluetooth hub unavailable")
			}
			return hub.StopPairing()
		},
		BTForget: func(bCtx context.Context, addr string) error {
			hub := deps.runtime.getHub()
			if hub == nil {
				return errors.New("Bluetooth hub unavailable")
			}
			if err := hub.ForgetBluetoothDevice(addr); err != nil {
				return err
			}
			_, err := hub.SaveBondsIfDirty(bCtx)
			return err
		},
	}
	if deps.hdmiCtrl != nil {
		hwOps.HDMIStatus = func() (shell.HDMISummary, bool) {
			return mapHDMISummary(deps.hdmiCtrl.Summary()), true
		}
		hwOps.HDMIReinit = func(hCtx context.Context) (shell.HDMISummary, error) {
			hs, err := deps.hdmiCtrl.BringUp(hCtx)
			if err != nil {
				return shell.HDMISummary{}, err
			}
			return mapHDMISummary(hs), nil
		}
	}
	if deps.hdmiCtrl != nil || deps.prSession != nil {
		hwOps.AudioStatus = func() (shell.AudioSummary, bool) {
			out := shell.AudioSummary{SampleRateHz: shell.AudioTestSampleRate}
			if deps.hdmiCtrl != nil {
				hs := deps.hdmiCtrl.Summary()
				out.HDMIAvailable = true
				out.HDMIAudio48k = hs.AudioEnabled
				out.HDMIHPD = hs.Status.HPD
				out.HDMIPLLLocked = hs.Status.PLLLocked
			}
			if deps.prSession != nil {
				if ps, err := deps.prSession.MenuAudioStatus(); err == nil {
					out.PRSession = ps.SessionActive
					out.PRScanout = ps.ScanoutActive
					out.FIFOSupported = ps.Supported
					out.FIFODepth = ps.Depth
					out.FIFOLevel = ps.Level
					out.FIFOFull = ps.Full
					out.FIFOEmpty = ps.Empty
				}
			}
			return out, true
		}
	}
	if deps.prSession != nil {
		hwOps.AudioTest = func(aCtx context.Context, pcm48kStereo []int16) error {
			return deps.prSession.StreamMenuAudioPCM(aCtx, pcm48kStereo)
		}
	}

	var coreOps *shell.CoreOps
	if deps.service != nil {
		coreOps = &shell.CoreOps{
			Status: func() (shell.CoreSummary, bool) {
				st := deps.service.Status()
				out := shell.CoreSummary{
					State:      string(st.State),
					Owner:      st.Owner,
					Generation: st.Generation,
					CoreID:     st.Identity.CoreID,
					PackageID:  st.Identity.PackageID,
					PRShellPkg: deps.service.ActiveHdmiPrShellPackageID(),
					ROMReceipt: st.ROMReceiptSHA256,
					DiskSHA256: st.DiskSHA256,
					DiskBytes:  st.DiskBytes,
					TapeSHA256: st.TapeSHA256,
					TapeBytes:  st.TapeBytes,
					LastError:  st.Error,
				}
				for _, m := range deps.service.MediaUnits() {
					out.MediaUnits = append(out.MediaUnits, shell.CoreMediaUnit{
						Unit:     m.Unit,
						Format:   m.Format,
						Inserted: m.Mounted,
					})
				}
				return out, true
			},
			Stop: func(cCtx context.Context) error {
				return deps.runtime.stopSession(cCtx)
			},
		}
	}

	var sshOps *shell.SSHOps
	if rootVol != nil {
		updateSSH := func(sCtx context.Context, mutate func(*sshd.Provisioning) error) error {
			if programWritableVol == nil {
				return errors.New("read-only storage")
			}
			return runWithShellStorage(sCtx, deps.service, deps.lease, func(rCtx context.Context) error {
				var cfg sshd.Provisioning
				if existing, err := loadProgramSSHProvisioning(programWritableVol); err == nil && existing != nil {
					cfg = *existing
				}
				if err := mutate(&cfg); err != nil {
					return err
				}
				raw, err := sshd.EncodeProvisioning(cfg)
				if err != nil {
					return err
				}
				return writeShellFATFile(rCtx, sshd.ProvisioningPath, raw)
			})
		}
		sshOps = &shell.SSHOps{
			Status: func(sCtx context.Context) (shell.SSHConfigSummary, error) {
				running, addr := deps.runtime.sshStatus()
				out := shell.SSHConfigSummary{
					Running:    running,
					ListenAddr: addr,
				}
				if deps.devMode != nil {
					if dm, dmErr := deps.devMode.Get(sCtx); dmErr == nil {
						out.DevMode = dm.Enabled
						out.DevModeKnown = true
					}
				}
				err := runWithShellStorage(sCtx, deps.service, deps.lease, func(context.Context) error {
					prov, loadErr := loadProgramSSHProvisioning(rootVol)
					if loadErr != nil {
						return loadErr
					}
					if prov != nil {
						out.Configured = true
						out.Port = prov.Port
						out.Username = prov.Username
						out.HasPassword = prov.Password != ""
						out.AuthorizedKeys = len(prov.AuthorizedKeys)
					}
					return nil
				})
				return out, err
			},
			Enable: func(sCtx context.Context, user, password string, port uint16) error {
				return updateSSH(sCtx, func(cfg *sshd.Provisioning) error {
					cfg.Username = user
					cfg.Password = password
					cfg.Port = port
					return nil
				})
			},
			SetPassword: func(sCtx context.Context, password string) error {
				return updateSSH(sCtx, func(cfg *sshd.Provisioning) error {
					cfg.Password = password
					return nil
				})
			},
			SetPort: func(sCtx context.Context, port uint16) error {
				return updateSSH(sCtx, func(cfg *sshd.Provisioning) error {
					cfg.Port = port
					return nil
				})
			},
			Disable: func(sCtx context.Context) error {
				if programWritableVol == nil {
					return errors.New("read-only storage")
				}
				return runWithShellStorage(sCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if err := programWritableVol.RemoveFile(rCtx, sshd.ProvisioningPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
					return programWritableVol.Flush()
				})
			},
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
			Rollback: func(bCtx context.Context, rebootNow bool) (shell.BootRollbackResult, error) {
				if programWritableVol == nil {
					return shell.BootRollbackResult{}, errors.New("read-only storage")
				}
				var res shell.BootRollbackResult
				err := runWithShellStorage(bCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if !programWritableVol.HasValidDualBootBackup() {
						return storagepolicy.ErrBootBackupMissing
					}
					digest, rErr := programWritableVol.RestoreDualBootBackup(rCtx)
					if rErr != nil {
						return rErr
					}
					cleared, cErr := bootconfig.ClearTrial(rCtx, programWritableVol)
					if cErr != nil {
						return cErr
					}
					if fErr := programWritableVol.Flush(); fErr != nil {
						return fErr
					}
					res = shell.BootRollbackResult{
						SHA256:       hex.EncodeToString(digest[:]),
						TrialCleared: cleared,
						Rebooting:    rebootNow,
					}
					return nil
				})
				if err != nil {
					return shell.BootRollbackResult{}, err
				}
				if rebootNow {
					if deps.serialPlatform != nil {
						go func() {
							time.Sleep(250 * time.Millisecond)
							fmt.Printf("FES_NATIVE_BOOT_ROLLBACK_REBOOT sha256=%s\n", res.SHA256)
							deps.serialPlatform.RequestBootSwitch(bootconfig.OSFesOS, false)
						}()
					} else if err := rebootFn(); err != nil {
						return res, err
					}
				}
				return res, nil
			},
		}
	}

	var devModeOps *shell.DevModeOps
	if deps.devMode != nil {
		devModeOps = &shell.DevModeOps{
			Get: func(dCtx context.Context) (shell.DevModeStatus, error) {
				st, err := deps.devMode.Get(dCtx)
				if err != nil {
					return shell.DevModeStatus{}, err
				}
				return shell.DevModeStatus{Enabled: st.Enabled, Hold: st.Hold}, nil
			},
			Set: func(dCtx context.Context, enabled, hold bool) (shell.DevModeStatus, error) {
				st, err := deps.devMode.Set(dCtx, enabled, hold)
				if err != nil {
					return shell.DevModeStatus{}, err
				}
				return shell.DevModeStatus{Enabled: st.Enabled, Hold: st.Hold}, nil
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

	var storageOps *shell.StorageOps
	if deps.storageHandler != nil {
		sh := deps.storageHandler
		cleaner, hasCleaner := sh.(nativefabric.ProgramUnusedMediaCleaner)
		mapStorage := func(st hostclient.LibraryStorage) shell.StorageSummary {
			out := shell.StorageSummary{
				DiskTotalBytes: uint64(max(st.DiskTotalBytes, 0)),
				DiskFreeBytes:  uint64(max(st.DiskFreeBytes, 0)),
				CleanupAvail:   hasCleaner,
				UnusedObjects:  st.UnusedObjects,
				UnusedBytes:    st.UnusedBytes,
			}
			if dp := st.DataPartition; dp != nil {
				out.Available = dp.Available
				out.Action = dp.Action
				out.CanExpand = dp.CanExpand
				out.Reason = dp.Reason
				if out.Reason == "" {
					out.Reason = dp.BlockedReason
				}
				out.PartitionIndex = dp.PartitionIndex
				out.CurrentBytes = dp.CurrentBytes
				out.TargetBytes = dp.TargetBytes
				out.DiskBytes = dp.DiskBytes
				out.ExpandableBytes = dp.ExpandableBytes
				if out.DiskTotalBytes == 0 {
					out.DiskTotalBytes = dp.DiskTotalBytes
				}
				if out.DiskFreeBytes == 0 {
					out.DiskFreeBytes = dp.DiskFreeBytes
				}
			}
			return out
		}
		storageOps = &shell.StorageOps{
			Status: func(ctx context.Context) (shell.StorageSummary, error) {
				st, err := sh.StorageStatus(ctx)
				if err != nil {
					return shell.StorageSummary{}, err
				}
				return mapStorage(st), nil
			},
			Expand: func(ctx context.Context) (shell.StorageExpandResult, error) {
				if deps.service != nil && deps.service.Status().State != nativefabric.ProgramReady {
					return shell.StorageExpandResult{}, errors.New("stop the active core before expanding FESDATA3")
				}
				if deps.service != nil {
					rel := deps.service.BeginBulkTransfer()
					defer rel()
				}
				res, err := sh.ExpandDataPartition(ctx)
				if err != nil {
					return shell.StorageExpandResult{}, err
				}
				return shell.StorageExpandResult{
					Action:  res.Action,
					Storage: mapStorage(res.Storage),
				}, nil
			},
		}
		if hasCleaner {
			storageOps.Cleanup = func(ctx context.Context) (shell.StorageCleanupResult, error) {
				if deps.service != nil && deps.service.Status().State != nativefabric.ProgramReady {
					return shell.StorageCleanupResult{}, errors.New("stop the active core before cleaning staged temp files")
				}
				res, err := cleaner.RemoveUnusedMedia(ctx)
				if err != nil {
					return shell.StorageCleanupResult{}, err
				}
				return shell.StorageCleanupResult{
					DeletedObjects: res.DeletedObjects,
					DeletedBytes:   res.DeletedBytes,
					Storage:        mapStorage(res.Storage),
				}, nil
			}
		}
	}

	var smbOps *shell.SMBOps
	if deps.smbClient != nil {
		smbMgr := deps.smbClient
		savedSummary := func(ctx context.Context) (*shell.SMBSavedConfig, *smbclient.ShareConfig, error) {
			if rootVol == nil {
				return nil, nil, nil
			}
			var cfg smbclient.ShareConfig
			var ok bool
			err := runWithShellStorage(ctx, deps.service, deps.lease, func(context.Context) error {
				var lErr error
				cfg, ok, lErr = smbclient.LoadConfig(rootVol)
				return lErr
			})
			if err != nil || !ok {
				return nil, nil, err
			}
			sum := &shell.SMBSavedConfig{
				Share:       cfg.Share,
				Username:    cfg.Username,
				Domain:      cfg.Domain,
				HasPassword: cfg.Password != "",
				ReadOnly:    cfg.ReadOnly,
				AutoMount:   cfg.AutoMount,
			}
			return sum, &cfg, nil
		}
		toShellSMBStatus := func(st smbclient.Status, saved *shell.SMBSavedConfig) shell.SMBStatus {
			return shell.SMBStatus{
				Mounted:     st.Mounted,
				MountPath:   "/smb0",
				Share:       st.Share,
				Username:    st.Username,
				Domain:      st.Domain,
				HasPassword: st.HasPassword,
				ReadOnly:    st.ReadOnly,
				LastError:   st.LastError,
				Saved:       saved,
			}
		}
		saveSMBCfg := func(sCtx context.Context, cfg smbclient.ShareConfig) (shell.SMBSavedConfig, error) {
			if programWritableVol == nil {
				return shell.SMBSavedConfig{}, errors.New("read-only storage")
			}
			norm, err := smbclient.ValidateConfig(cfg)
			if err != nil {
				return shell.SMBSavedConfig{}, err
			}
			raw, err := smbclient.EncodeConfig(norm)
			if err != nil {
				return shell.SMBSavedConfig{}, err
			}
			if err := runWithShellStorage(sCtx, deps.service, deps.lease, func(rCtx context.Context) error {
				return writeShellFATFile(rCtx, smbclient.ConfigPath, raw)
			}); err != nil {
				return shell.SMBSavedConfig{}, err
			}
			return shell.SMBSavedConfig{
				Share:       norm.Share,
				Username:    norm.Username,
				Domain:      norm.Domain,
				HasPassword: norm.Password != "",
				ReadOnly:    norm.ReadOnly,
				AutoMount:   norm.AutoMount,
			}, nil
		}
		smbOps = &shell.SMBOps{
			Status: func(sCtx context.Context) (shell.SMBStatus, error) {
				saved, _, err := savedSummary(sCtx)
				st := toShellSMBStatus(smbMgr.Status(), saved)
				if err != nil && st.LastError == "" {
					st.LastError = err.Error()
				}
				return st, nil
			},
			Mount: func(sCtx context.Context, req shell.SMBMountRequest) (shell.SMBStatus, error) {
				var cfg smbclient.ShareConfig
				if req.Share == "" {
					_, savedCfg, err := savedSummary(sCtx)
					if err != nil {
						return shell.SMBStatus{}, err
					}
					if savedCfg == nil {
						return shell.SMBStatus{}, errors.New("no saved share in FES/SMB.JSON")
					}
					cfg = *savedCfg
					if req.ReadOnly {
						cfg.ReadOnly = true
					}
				} else {
					cfg = smbclient.ShareConfig{
						Share:     req.Share,
						Username:  req.Username,
						Password:  req.Password,
						Domain:    req.Domain,
						ReadOnly:  req.ReadOnly,
						AutoMount: req.AutoMount,
					}
				}
				st, err := smbMgr.Mount(sCtx, cfg)
				if err != nil {
					return shell.SMBStatus{}, err
				}
				var saved *shell.SMBSavedConfig
				if req.Save && req.Share != "" {
					s, saveErr := saveSMBCfg(sCtx, cfg)
					if saveErr != nil {
						return toShellSMBStatus(st, nil), saveErr
					}
					saved = &s
				} else {
					saved, _, _ = savedSummary(sCtx)
				}
				return toShellSMBStatus(st, saved), nil
			},
			Unmount: func(context.Context) error {
				return smbMgr.Unmount()
			},
			Save: func(sCtx context.Context, req shell.SMBMountRequest) (shell.SMBSavedConfig, error) {
				return saveSMBCfg(sCtx, smbclient.ShareConfig{
					Share:     req.Share,
					Username:  req.Username,
					Password:  req.Password,
					Domain:    req.Domain,
					ReadOnly:  req.ReadOnly,
					AutoMount: req.AutoMount,
				})
			},
			Clear: func(sCtx context.Context) error {
				if programWritableVol == nil {
					return errors.New("read-only storage")
				}
				return runWithShellStorage(sCtx, deps.service, deps.lease, func(rCtx context.Context) error {
					if err := programWritableVol.RemoveFile(rCtx, smbclient.ConfigPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
					return programWritableVol.Flush()
				})
			},
		}
	}

	var captureScreen func(context.Context) (*image.RGBA, string, error)
	if deps.runtime != nil {
		captureScreen = deps.runtime.captureFrame
	}

	return shell.Config{
        ExtraCommands: sst1Commands(deps),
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
			NetConfig:     netCfgOps,
			NetDiag:       netDiagOps,
			SMB:           smbOps,
			Storage:       storageOps,
			Boot:          bootOps,
			FSCheck:       fsCheckOps,
			CaptureScreen: captureScreen,
			Hardware:      hwOps,
			Core:          coreOps,
			Packages:      pkgOps,
			SSH:           sshOps,
			DevMode:       devModeOps,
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

func buildProgramContentMaintenance(deps programShellDeps, vfs shell.FS) *contentpage.Maintenance {
	m := &contentpage.Maintenance{
		Screenshot: func(ctx context.Context) ([]byte, error) {
			if deps.runtime == nil {
				return nil, errors.New("screenshot capture unavailable")
			}
			img, _, err := deps.runtime.captureFrame(ctx)
			if err != nil {
				return nil, err
			}
			if deps.service != nil {
				release := deps.service.BeginBulkTransfer()
				defer release()
			}
			var buf bytes.Buffer
			enc := png.Encoder{CompressionLevel: png.BestSpeed}
			if err := enc.Encode(&buf, img); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		},
		Dmesg: func(n int) string {
			ring := serial.ConsoleLog()
			if ring == nil {
				return ""
			}
			snap := ring.Snapshot(0, serial.ConsoleLogRingSize)
			if len(snap.Data) == 0 {
				return ""
			}
			lines := bytes.Split(snap.Data, []byte{'\n'})
			if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
				lines = lines[:len(lines)-1]
			}
			if n > 0 && len(lines) > n {
				lines = lines[len(lines)-n:]
			}
			var out bytes.Buffer
			for _, ln := range lines {
				out.Write(bytes.TrimSuffix(ln, []byte{'\r'}))
				out.WriteByte('\n')
			}
			return out.String()
		},
	}
	if vfs != nil {
		m.Backup = func(ctx context.Context) ([]byte, string, error) {
			if deps.service != nil {
				release := deps.service.BeginBulkTransfer()
				defer release()
			}
			now, ok := de25nano.WallTime()
			if !ok {
				now = time.Time{}
			}
			res, err := shell.BuildBackupArchive(ctx, vfs, now)
			if err != nil {
				return nil, "", err
			}
			name := "fes-backup.zip"
			if !now.IsZero() {
				name = fmt.Sprintf("fes-backup-%s.zip", now.UTC().Format("20060102-150405"))
			}
			return res.ZipBytes, name, nil
		}
		if vfs.Writable() {
			m.Restore = func(ctx context.Context, zipBytes []byte, dryRun bool) (contentpage.RestoreSummary, error) {
				if deps.service != nil {
					release := deps.service.BeginBulkTransfer()
					defer release()
				}
				syncFn := func(context.Context) error {
					return vfs.Flush()
				}
				res, err := shell.RestoreBackupArchive(ctx, vfs, zipBytes, dryRun, syncFn)
				if err != nil {
					return contentpage.RestoreSummary{}, err
				}
				files := make([]contentpage.RestoreFileSummary, len(res.Files))
				for i, f := range res.Files {
					files[i] = contentpage.RestoreFileSummary{
						Path:   f.Path,
						Size:   f.Size,
						SHA256: f.SHA256,
					}
				}
				return contentpage.RestoreSummary{
					DryRun:     res.DryRun,
					Created:    res.Created,
					TotalBytes: res.TotalBytes,
					Files:      files,
				}, nil
			}
		}
	}
	return m
}

func startProgramLocalShell(app *tenfoot.App, deps programShellDeps, uartIRQ bool) shell.FS {
	cfg, vfs := buildProgramShellConfig(
		deps,
		"local",
		"FesOS local shell (no password/SSH/network; type 'help', 'exit' to return)",
	)
	var readyCh <-chan struct{}
	if uartIRQ {
		readyCh = serial.Ready()
	}
	if deps.serialPlatform != nil {
		deps.serialPlatform.SetLocalShell(func(shellCtx context.Context) {
			serial.SetConsoleMuted(true)
			defer serial.SetConsoleMuted(false)
			deps.runtime.setLoopPaused(true)
			defer deps.runtime.setLoopPaused(false)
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
		app.SetDesktopServices(buildDesktopServices(cfg, vfs, deps.smbClient))
	}
	fmt.Printf("FES_NATIVE_LOCAL_SHELL_READY trigger=ctrl-] writable=%t\n", vfs != nil && vfs.Writable())
	return vfs
}

func buildDesktopServices(cfg shell.Config, vfs shell.FS, smbMgr *smbclient.Manager) tenfoot.DesktopServices {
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
		Writable: func() bool {
			return vfs != nil && vfs.Writable()
		},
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
		if _, err := shell.CopyTree(ctx, vfs, sRel, dRel, shell.DefaultMaxWriteBytes, true); err != nil {
			return err
		}
		return vfs.Flush()
	}
	svc.StatMounts = func(ctx context.Context) []string {
		stats, err := vfs.StatFS(ctx)
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(stats))
		for _, st := range stats {
			out = append(out, st.Mount)
		}
		return out
	}
	svc.SMBMounted = func() bool {
		return smbMgr != nil && smbMgr.Status().Mounted
	}
	return svc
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
		"FesOS RESCUE shell (type 'help', 'dmesg', 'fsck', 'boot', 'net', 'ssh', 'reboot', or 'exit')",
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

type programSSHManager struct {
	mu      sync.Mutex
	ctx     context.Context
	deps    programShellDeps
	prov    *sshd.Provisioning
	stop    func()
	running bool
}

func newProgramSSHManager(ctx context.Context, prov *sshd.Provisioning, deps programShellDeps) *programSSHManager {
	return &programSSHManager{
		ctx:  ctx,
		deps: deps,
		prov: prov,
	}
}

func (m *programSSHManager) Sync(enabled bool) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !enabled {
		if m.running {
			if m.stop != nil {
				m.stop()
				m.stop = nil
			}
			m.running = false
			fmt.Println("FES_NATIVE_SSH_STOPPED reason=dev-mode-off")
			return nil
		}
		if m.prov != nil {
			fmt.Println("FES_NATIVE_SSH_DISABLED reason=dev-mode-off")
		}
		return nil
	}
	if m.running {
		return nil
	}
	if m.prov == nil && programVolume != nil {
		var reloaded *sshd.Provisioning
		_ = runWithShellStorage(m.ctx, m.deps.service, m.deps.lease, func(context.Context) error {
			p, err := loadProgramSSHProvisioning(programVolume)
			if err != nil {
				fmt.Printf("FES_NATIVE_SSH_WARN err=%v\n", err)
				return nil
			}
			reloaded = p
			return nil
		})
		m.prov = reloaded
	}
	if m.prov == nil {
		return nil
	}
	stopFn, err := startProgramSSH(m.ctx, m.prov, m.deps)
	if err != nil {
		return err
	}
	if running, _ := m.deps.runtime.sshStatus(); running {
		m.stop = stopFn
		m.running = true
	}
	return nil
}

func (m *programSSHManager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	m.running = false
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
		"FesOS console (simple shell; type 'help')",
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
	deps.runtime.setSSHRunning(true, srv.Addr())
	fmt.Printf("FES_NATIVE_SSH_READY addr=%s writable=%t entropy=%s fp=%s\n",
		srv.Addr(), vfs != nil && vfs.Writable(), de25nano.EntropySource(), srv.HostKeyFingerprint())
	return func() {
		deps.runtime.setSSHRunning(false, "")
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Stop(stopCtx)
	}, nil
}
