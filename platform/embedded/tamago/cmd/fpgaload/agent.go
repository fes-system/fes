//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/board"
	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
	"github.com/fes-system/fes/platform/embedded/tamago/gic"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/ota"
	"github.com/fes-system/fes/platform/embedded/tamago/prshell"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
	"github.com/fes-system/fes/platform/embedded/tamago/wdt"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targethttp"
)

func startProgramAgent(
	ctx context.Context,
	iface *network.Interface,
	g *gic.Controller,
	wdtSup *wdt.Supervisor,
	hdmiCtrl *adv7513.HDMIController,
	sntpSyncer *network.SNTPSyncer,
	storageMetrics *block.Metrics,
	inputDiag agentapi.InputDiagnosticsProvider,
	vol fs.FS,
	writableFS agentapi.PackageFS,
	writableVol *storagepolicy.Volume,
	lease *sdcontrol.Session,
) (func(), error) {
	spec, enabled, err := parseProgramAgentSpec()
	if err != nil {
		return func() {}, err
	}
	if !enabled {
		return func() {}, nil
	}
	if !de25nano.NetworkEnabled() || iface == nil {
		return func() {}, errors.New("native agentapi requires an active network interface")
	}

	var token string
	if !spec.AllowUnauthenticated {
		token, err = agentapi.ReadBearerToken(vol, agentapi.DefaultTokenPath)
		if err != nil {
			return func() {}, fmt.Errorf("load native agentapi token: %w", err)
		}
	}

	var otaMgr *ota.Manager
	if spec.OTA {
		if writableFS == nil {
			return func() {}, errors.New("native agentapi OTA requires writable storage")
		}
		otaCfg := ota.Config{
			Board: board.Name,
			Now: func() time.Time {
				if t, ok := de25nano.WallTime(); ok {
					return t
				}
				return time.Unix(0, 0).UTC()
			},
		}
		otaCtx, otaCancel := context.WithTimeout(ctx, 5*time.Second)
		otaMgr, err = ota.Open(otaCtx, writableFS, otaCfg)
		otaCancel()
		if err != nil {
			return func() {}, fmt.Errorf("open native OTA manager: %w", err)
		}
		st := otaMgr.Status()
		fmt.Printf("FES_NATIVE_OTA_READY active_slot=%s phase=%s generation=%d\n", st.ActiveSlot, st.Phase, st.Generation)
	}

	var pkgStore targethttp.PackageStore
	if spec.Packages {
		if writableFS == nil {
			return func() {}, errors.New("native agentapi package store requires writable storage")
		}
		openedStore, err := agentapi.OpenFATPackageStore(ctx, writableFS, agentapi.FATPackageStoreConfig{})
		if err != nil {
			return func() {}, fmt.Errorf("open native core package store: %w", err)
		}
		pkgStats := openedStore.Stats()
		fmt.Printf("FES_NATIVE_PACKAGES_READY packages=%d selections=%d\n", pkgStats.Packages, pkgStats.Selections)
		pkgStore = openedStore
	}

	var bootSwitch agentapi.BootSwitcher
	var onBootSwitchReboot func()
	if writableVol != nil {
		bootSwitch = &programBootSwitcher{vol: writableVol, lease: lease}
		onBootSwitchReboot = func() {
			go func() {
				time.Sleep(250 * time.Millisecond)
				if lease != nil {
					if err := lease.Quiesce(); err != nil && !errors.Is(err, sdhci.ErrQuiesced) {
						fmt.Printf("FES_NATIVE_BOOT_SWITCH_WARN quiesce=%v\n", err)
					}
				}
				fmt.Println("FES_NATIVE_BOOT_SWITCH_REBOOT reason=http")
				if err := de25nano.Reset(); err != nil {
					fmt.Printf("FES_NATIVE_BOOT_SWITCH_WARN reset=%v\n", err)
				}
			}()
		}
	}

	var svc *agentapi.Service
	if expectedAgentControllable == "1" {
		if spec.AllowUnauthenticated || token == "" || nativeProgramBackend == nil || programNetworkBootOwner == 0 {
			return func() {}, errors.New("native controllable agentapi requires token, native backend, and boot owner")
		}
		bootID := programCardBootID
		if bootID == "" {
			if id := de25nano.BootID(); id != ([16]byte{}) {
				bootID = uuid.UUID(id).String()
			}
		}
		if bootID == "" {
			return func() {}, errors.New("native controllable agentapi requires non-empty boot ID")
		}
		svc, err = nativeProgramBackend.NewControllableTargetServiceWithOptions(iface, agentapi.Provisioning{
			TargetID: spec.TargetID,
			Token:    token,
			Port:     spec.Port,
		}, programNetworkBootOwner, bootID, nativefabric.TargetServiceOptions{
			Packages:           pkgStore,
			BootSwitch:         bootSwitch,
			OnBootSwitchReboot: onBootSwitchReboot,
			StorageExpander:    programStorageCtrl,
			ConsoleLog:         serial.ConsoleLog(),
			HDMI:               hdmiCtrl,
			Storage:            storageMetrics,
			Watchdog:           wdtSup,
			Clock:              de25nano.WallClock(),
			SNTP:               sntpSyncer,
			GIC:                g,
			Input:              inputDiag,
			OnDevReboot: func() {
				go func() {
					time.Sleep(250 * time.Millisecond)
					if lease != nil {
						if err := lease.Quiesce(); err != nil && !errors.Is(err, sdhci.ErrQuiesced) {
							fmt.Printf("FES_NATIVE_DEV_REBOOT_WARN quiesce=%v\n", err)
						}
					}
					fmt.Println("FES_NATIVE_DEV_REBOOT")
					if err := de25nano.Reset(); err != nil {
						fmt.Printf("FES_NATIVE_DEV_REBOOT_WARN reset=%v\n", err)
					}
				}()
			},
		}, func(err error) {
			fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
		})
	} else {
		ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{
			Board:   board.Name,
			Address: iface.Address(),
		})
		svc, err = agentapi.NewService(agentapi.ServiceConfig{
			Endpoint:             iface,
			Port:                 spec.Port,
			TargetID:             spec.TargetID,
			Token:                token,
			AllowUnauthenticated: spec.AllowUnauthenticated,
			AdvertiseMDNS:        spec.MDNS,
			MDNSInstance:         spec.MDNSInstance,
			MDNSHost:             spec.MDNSHost,
			Controller:           ctrl,
			Packages:             pkgStore,
			OTA:                  otaMgr,
			BootSwitch:           bootSwitch,
			OnBootSwitchReboot:   onBootSwitchReboot,
			StorageExpander:      programStorageCtrl,
			ConsoleLog:           serial.ConsoleLog(),
			HDMI:                 hdmiCtrl,
			Storage:              storageMetrics,
			Watchdog:             wdtSup,
			Clock:                de25nano.WallClock(),
			SNTP:                 sntpSyncer,
			GIC:                  g,
			Input:                inputDiag,
			OnError: func(err error) {
				fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
			},
		})
	}
	if err != nil {
		return func() {}, err
	}
	if err := svc.Start(ctx); err != nil {
		return func() {}, err
	}
	fmt.Printf("FES_NATIVE_AGENT_READY addr=%s target_id=%s mdns=%t ota=%t packages=%t\n", svc.Addr(), spec.TargetID, spec.MDNS, spec.OTA, spec.Packages)
	return func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = svc.Stop(stopCtx)
	}, nil
}

type programBootSwitcher struct {
	mu                  sync.Mutex
	vol                 *storagepolicy.Volume
	lease               *sdcontrol.Session
	service             *nativefabric.ProgramService
	deferRebootWrite    bool
	hasCache            bool
	cached              bootconfig.Config
	cachedSource        string
	cachedErr           error
	rebootPending       bool
	pendingUploadReboot bool
	pendingTarget       string
	pendingPersist      bool
}

func newProgramBootSwitcher(
	vol *storagepolicy.Volume,
	lease *sdcontrol.Session,
	service *nativefabric.ProgramService,
	cfg bootconfig.Config,
	src string,
	loadErr error,
) *programBootSwitcher {
	return &programBootSwitcher{
		vol:              vol,
		lease:            lease,
		service:          service,
		deferRebootWrite: service != nil,
		hasCache:         vol != nil,
		cached:           cfg,
		cachedSource:     src,
		cachedErr:        loadErr,
	}
}

func (s *programBootSwitcher) PendingReboot() (string, bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingTarget, s.pendingPersist, s.rebootPending
}

func (s *programBootSwitcher) PendingUploadReboot() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rebootPending && s.pendingUploadReboot
}

func (s *programBootSwitcher) runWithStorage(ctx context.Context, action func(context.Context) error) error {
	if s.service != nil {
		return s.service.RunWithStorage(ctx, action)
	}
	err := action(ctx)
	if errors.Is(err, sdhci.ErrQuiesced) && s.lease != nil {
		if rErr := s.lease.Resume(); rErr == nil {
			defer func() { _ = s.lease.Quiesce() }()
			err = action(ctx)
		}
	}
	return err
}

func (s *programBootSwitcher) currentBootOSStatusLocked() agentapi.BootOSStatus {
	var cfg bootconfig.Config
	var src string
	var err error
	if s.hasCache {
		cfg, src, err = s.cached, s.cachedSource, s.cachedErr
	} else {
		cfg, src, err = bootconfig.Load(s.vol)
		if errors.Is(err, sdhci.ErrQuiesced) && s.lease != nil {
			if rErr := s.lease.Resume(); rErr == nil {
				defer func() { _ = s.lease.Quiesce() }()
				cfg, src, err = bootconfig.Load(s.vol)
			}
		}
	}
	st := agentapi.BootOSStatus{
		Active:  bootconfig.OSTamago,
		Default: cfg.Default,
		Next:    cfg.Next,
		Source:  src,
	}
	if err != nil {
		st.Error = err.Error()
	}
	return st
}

func (s *programBootSwitcher) BootOSStatus(_ context.Context) (agentapi.BootOSStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg bootconfig.Config
	var src string
	var err error
	if s.hasCache {
		cfg, src, err = s.cached, s.cachedSource, s.cachedErr
	} else {
		cfg, src, err = bootconfig.Load(s.vol)
		if errors.Is(err, sdhci.ErrQuiesced) && s.lease != nil {
			if rErr := s.lease.Resume(); rErr == nil {
				defer func() { _ = s.lease.Quiesce() }()
				cfg, src, err = bootconfig.Load(s.vol)
			}
		}
	}
	st := agentapi.BootOSStatus{
		Active:  bootconfig.OSTamago,
		Default: cfg.Default,
		Next:    cfg.Next,
		Source:  src,
	}
	if err != nil {
		if errors.Is(err, bootconfig.ErrInvalidConfig) {
			st.Error = err.Error()
			return st, nil
		}
		return agentapi.BootOSStatus{}, err
	}
	return st, nil
}

func (s *programBootSwitcher) SelectBootOS(ctx context.Context, req agentapi.BootOSRequest) (agentapi.BootOSResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !bootconfig.ValidTarget(req.Target) {
		return agentapi.BootOSResult{}, bootconfig.ErrInvalidTarget
	}
	if s.rebootPending {
		return agentapi.BootOSResult{}, errors.New("boot switch reboot already pending")
	}
	if req.Reboot && s.deferRebootWrite {
		cfg := s.cached
		if cfg.Default == "" {
			cfg.Default = bootconfig.OSLinux
		}
		if req.Persist {
			cfg.Default = req.Target
			cfg.Next = ""
		} else {
			cfg.Next = req.Target
		}
		s.rebootPending = true
		s.pendingTarget = req.Target
		s.pendingPersist = req.Persist
		s.cached = cfg
		s.cachedSource = "file"
		s.cachedErr = nil
		s.hasCache = true
		return agentapi.BootOSResult{
			BootOSStatus: agentapi.BootOSStatus{
				Active:  bootconfig.OSTamago,
				Default: cfg.Default,
				Next:    cfg.Next,
				Source:  "file",
			},
			Selected: req.Target,
			Persist:  req.Persist,
		}, nil
	}
	selectCtx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	var cfg bootconfig.Config
	err := s.runWithStorage(selectCtx, func(actionCtx context.Context) error {
		var writeErr error
		cfg, writeErr = bootconfig.SelectOS(actionCtx, s.vol, req.Target, req.Persist)
		if writeErr == nil {
			writeErr = s.vol.Flush()
		}
		return writeErr
	})
	if err != nil {
		return agentapi.BootOSResult{}, err
	}
	if req.Reboot {
		s.rebootPending = true
	}
	s.cached = cfg
	s.cachedSource = "file"
	s.cachedErr = nil
	s.hasCache = true
	return agentapi.BootOSResult{
		BootOSStatus: agentapi.BootOSStatus{
			Active:  bootconfig.OSTamago,
			Default: cfg.Default,
			Next:    cfg.Next,
			Source:  "file",
		},
		Selected: req.Target,
		Persist:  req.Persist,
	}, nil
}

func (s *programBootSwitcher) UploadBootImage(ctx context.Context, payload []byte, reboot bool) (agentapi.BootUploadResult, error) {
	return s.UploadBootImageChunks(ctx, [][]byte{payload}, int64(len(payload)), reboot)
}

func (s *programBootSwitcher) UploadBootImageChunks(ctx context.Context, chunks [][]byte, total int64, reboot bool) (agentapi.BootUploadResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rebootPending {
		return agentapi.BootUploadResult{}, agentapi.ErrBootUploadBusy
	}
	if s.vol == nil {
		return agentapi.BootUploadResult{}, storagepolicy.ErrBootUploadUnsupported
	}
	if s.service != nil && s.service.Status().State != nativefabric.ProgramReady {
		return agentapi.BootUploadResult{}, agentapi.ErrBootUploadBusy
	}
	uploadCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var digest [32]byte
	var cfg bootconfig.Config
	var payload []byte
	err := s.runWithStorage(uploadCtx, func(actionCtx context.Context) error {
		if payload == nil {
			payload = agentapi.FlattenBootUploadChunks(chunks, total)
		}
		var rErr error
		digest, rErr = s.vol.ReplaceDualBootUpload(actionCtx, payload)
		if rErr != nil {
			return rErr
		}
		if reboot {
			cfg, rErr = bootconfig.SelectOS(actionCtx, s.vol, bootconfig.OSTamago, false)
			if rErr == nil {
				rErr = s.vol.Flush()
			}
		}
		if rErr == nil {
			fmt.Printf("FES_NATIVE_BOOT_UPLOAD bytes=%d sha256=%x reboot=%t\n", total, digest, reboot)
		}
		return rErr
	})
	payload = nil
	if err != nil {
		if errors.Is(err, nativefabric.ErrProgramSession) {
			return agentapi.BootUploadResult{}, agentapi.ErrBootUploadBusy
		}
		return agentapi.BootUploadResult{}, err
	}
	var status agentapi.BootOSStatus
	if reboot {
		s.cached = cfg
		s.cachedSource = "file"
		s.cachedErr = nil
		s.hasCache = true
		s.rebootPending = true
		s.pendingUploadReboot = true
		status = agentapi.BootOSStatus{
			Active:  bootconfig.OSTamago,
			Default: cfg.Default,
			Next:    cfg.Next,
			Source:  "file",
		}
	} else {
		status = s.currentBootOSStatusLocked()
	}
	return agentapi.BootUploadResult{
		Path:     storagepolicy.DualBootUploadPath,
		Bytes:    total,
		SHA256:   fmt.Sprintf("%x", digest),
		Verified: true,
		BootOS:   status,
	}, nil
}

type programPackageStore struct {
	store   *agentapi.FATPackageStore
	service *nativefabric.ProgramService
}

func (s *programPackageStore) List(ctx context.Context) ([]corepackage.Inspection, error) {
	return s.store.List(ctx)
}

func (s *programPackageStore) Read(ctx context.Context, packageID string) (corepackage.Inspection, error) {
	return s.store.Read(ctx, packageID)
}

func (s *programPackageStore) Selections(ctx context.Context) ([]protocol.KitCoreSelection, error) {
	return s.store.Selections(ctx)
}

func (s *programPackageStore) Stats() agentapi.PackageStoreDiagnosticsSnapshot {
	return s.store.Stats()
}

func (s *programPackageStore) Install(ctx context.Context, size int64, r io.Reader) (corepackage.Inspection, bool, error) {
	if r == nil {
		return corepackage.Inspection{}, false, fmt.Errorf("%w: missing package archive reader", corepackage.ErrInvalidPackage)
	}
	if size < 1 || size > agentapi.DefaultMaxArchiveBytes {
		return corepackage.Inspection{}, false, fmt.Errorf("%w: archive size %d outside [1, %d]", corepackage.ErrInvalidPackage, size, agentapi.DefaultMaxArchiveBytes)
	}
	if s.service != nil {
		releaseBulk := s.service.BeginBulkTransfer()
		defer releaseBulk()
	}
	payload := make([]byte, size+1)
	n, readErr := io.ReadFull(r, payload)
	if int64(n) > size {
		return corepackage.Inspection{}, false, fmt.Errorf("%w: package archive larger than declared %d bytes", corepackage.ErrInvalidPackage, size)
	}
	if int64(n) != size || (readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF)) {
		if readErr == nil {
			readErr = io.ErrUnexpectedEOF
		}
		return corepackage.Inspection{}, false, fmt.Errorf("%w: %v", corepackage.ErrInvalidPackage, readErr)
	}
	payload = payload[:size]
	var (
		insp    corepackage.Inspection
		created bool
	)
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		var err error
		insp, created, err = s.store.Install(runCtx, size, bytes.NewReader(payload))
		return err
	})
	if runErr != nil {
		return corepackage.Inspection{}, false, runErr
	}
	return insp, created, nil
}

func (s *programPackageStore) Select(ctx context.Context, coreID string, req protocol.KitCoreSelectionRequest) *protocol.APIError {
	var apiErr *protocol.APIError
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		apiErr = s.store.Select(runCtx, coreID, req)
		return nil
	})
	if runErr != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: runErr.Error()}
	}
	return apiErr
}

type programPRShellStore struct {
	store   *prshell.Store
	service *nativefabric.ProgramService
}

func (s *programPRShellStore) List(ctx context.Context) (protocol.KitHdmiPrShellInventory, error) {
	var inv protocol.KitHdmiPrShellInventory
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		var err error
		inv, err = s.store.List(runCtx)
		return err
	})
	return inv, runErr
}

func (s *programPRShellStore) Install(ctx context.Context, size int64, r io.Reader) (protocol.HdmiPrShellBundleInfo, bool, error) {
	if r == nil {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: missing bundle archive reader", prshell.ErrInvalidBundle)
	}
	if size < 1 || size > prshell.MaxArchiveSize {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: archive size %d outside [1, %d]", prshell.ErrInvalidBundle, size, prshell.MaxArchiveSize)
	}
	if s.service != nil {
		releaseBulk := s.service.BeginBulkTransfer()
		defer releaseBulk()
	}
	const prShellUploadChunkBytes = 64 << 10
	var (
		chunks [][]byte
		total  int64
	)
	for total <= size {
		if err := ctx.Err(); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
		want := int(min(size+1-total, int64(prShellUploadChunkBytes)))
		buf := make([]byte, want)
		n, readErr := io.ReadFull(r, buf)
		if n > 0 {
			chunks = append(chunks, buf[:n])
			total += int64(n)
		}
		if total > size {
			return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: archive larger than declared %d bytes", prshell.ErrInvalidBundle, size)
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: %v", prshell.ErrInvalidBundle, readErr)
		}
		runtime.Gosched()
	}
	if total != size {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: %v", prshell.ErrInvalidBundle, io.ErrUnexpectedEOF)
	}
	var (
		info    protocol.HdmiPrShellBundleInfo
		created bool
	)
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		var err error
		info, created, err = s.store.InstallChunks(runCtx, chunks, size)
		return err
	})
	chunks = nil
	return info, created, runErr
}

func (s *programPRShellStore) Select(ctx context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	var info protocol.HdmiPrShellBundleInfo
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		var err error
		info, err = s.store.Select(runCtx, packageID)
		return err
	})
	return info, runErr
}

func (s *programPRShellStore) Remove(ctx context.Context, packageID, activePackageID string) error {
	return s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		return s.store.Remove(runCtx, packageID, activePackageID)
	})
}
