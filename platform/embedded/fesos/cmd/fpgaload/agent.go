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
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/fes-system/fes/platform/embedded/fesos/adv7513"
	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/audiotap"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/board"
	"github.com/fes-system/fes/platform/embedded/fesos/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/fesos/bootconfig"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/ota"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/sdhci"
	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/platform/embedded/fesos/wdt"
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
	remoteInput agentapi.RemoteInputController,
	devInput agentapi.DevelopmentInputController,
	menuCapture agentapi.MenuFrameCapturer,
	vol fs.FS,
	writableFS agentapi.PackageFS,
	writableVol *storagepolicy.Volume,
	bootSwitchCtrl *programBootSwitcher,
	bootSwitchReboot func(),
	contentPage func() (int, string),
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
		if bootSwitchCtrl != nil {
			bootSwitch = bootSwitchCtrl
		} else {
			bootSwitch = newProgramBootSwitcher(writableVol, lease, nil, bootconfig.Config{}, "", nil, false, bootconfig.TrialConfig{}, false, nil)
		}
		if bootSwitchCtrl != nil && bootSwitchReboot != nil {
			onBootSwitchReboot = bootSwitchReboot
		} else {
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
	}

	var svc *agentapi.Service
	var stopAudioTap func()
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
		triggerReboot := func(reason string) {
			go func() {
				time.Sleep(250 * time.Millisecond)
				if lease != nil {
					if err := lease.Quiesce(); err != nil && !errors.Is(err, sdhci.ErrQuiesced) {
						fmt.Printf("FES_NATIVE_%s_REBOOT_WARN quiesce=%v\n", reason, err)
					}
				}
				fmt.Printf("FES_NATIVE_%s_REBOOT\n", reason)
				if err := de25nano.Reset(); err != nil {
					fmt.Printf("FES_NATIVE_%s_REBOOT_WARN reset=%v\n", reason, err)
				}
			}()
		}
		var snapshotStore agentapi.FlightSnapshotStore
		if programStorageCtrl != nil {
			snapshotStore = programStorageCtrl
		}
		flightDiag := agentapi.NewFlightRecorder(agentapi.FlightRecorderConfig{
			Now: func() time.Time {
				if t, ok := de25nano.WallTime(); ok {
					return t
				}
				return time.Now()
			},
			Store:      snapshotStore,
			ConsoleLog: serial.ConsoleLog(),
		})
		targetOpts := nativefabric.TargetServiceOptions{
			Packages:            pkgStore,
			BootSwitch:          bootSwitch,
			OnBootSwitchReboot:  onBootSwitchReboot,
			StorageExpander:     programStorageCtrl,
			ConsoleLog:          serial.ConsoleLog(),
			FlightDiag:          flightDiag,
			FlightSnapshotStore: snapshotStore,
			HDMI:                hdmiCtrl,
			ContentPage:         contentPage,
			Storage:             storageMetrics,
			Watchdog:            wdtSup,
			Clock:               de25nano.WallClock(),
			SNTP:                sntpSyncer,
			GIC:                 g,
			Input:               inputDiag,
			RemoteInput:         remoteInput,
			DevInput:            devInput,
			MenuFrameCapture:    menuCapture,
			OnKitReboot:         func() { triggerReboot("KIT") },
			OnDevReboot:         func() { triggerReboot("DEV") },
		}
		attachProgramContentAndMesh(&targetOpts, func() (*http.Client, error) {
			return newProgramMeshHTTPClient(iface)
		}, spec.TargetID)
		svc, err = nativeProgramBackend.NewControllableTargetServiceWithOptions(iface, agentapi.Provisioning{
			TargetID: spec.TargetID,
			Token:    token,
			Port:     spec.Port,
		}, programNetworkBootOwner, bootID, targetOpts, func(err error) {
			fmt.Printf("FES_NATIVE_AGENT_ERROR err=%q\n", err)
		})
	} else {
		ctrl := agentapi.NewStateController(agentapi.StateControllerConfig{
			Board:   board.Name,
			Address: iface.Address(),
		})
		audioTap := audiotap.New(audiotap.Config{})
		stopAudioTap = audioTap.Stop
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
			DisplayFrame:         agentapi.NewMenuDisplayFrameController(menuCapture),
			AudioStream:          audioTap,
			Packages:             pkgStore,
			OTA:                  otaMgr,
			BootSwitch:           bootSwitch,
			OnBootSwitchReboot:   onBootSwitchReboot,
			StorageExpander:      programStorageCtrl,
			ConsoleLog:           serial.ConsoleLog(),
			HDMI:                 hdmiCtrl,
			ContentPage:          contentPage,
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
		if stopAudioTap != nil {
			stopAudioTap()
		}
		return func() {}, err
	}
	if err := svc.Start(ctx); err != nil {
		if stopAudioTap != nil {
			stopAudioTap()
		}
		return func() {}, err
	}
	fmt.Printf("FES_NATIVE_AGENT_READY addr=%s target_id=%s mdns=%t ota=%t packages=%t\n", svc.Addr(), spec.TargetID, spec.MDNS, spec.OTA, spec.Packages)
	return func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = svc.Stop(stopCtx)
		if stopAudioTap != nil {
			stopAudioTap()
		}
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
	backupAvailable     bool
	trialStatus         *agentapi.BootTrialStatus
	startupTrialOnce    sync.Once
	trialDone           chan struct{}
	startupTrialPresent bool
	startupTrial        bootconfig.TrialConfig
	startupTrialErr     error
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
	backupAvailable bool,
	trialCfg bootconfig.TrialConfig,
	trialPresent bool,
	trialErr error,
) *programBootSwitcher {
	trialDone := make(chan struct{})
	var initialTrial *agentapi.BootTrialStatus
	if !trialPresent {
		close(trialDone)
	} else if trialErr != nil {
		initialTrial = &agentapi.BootTrialStatus{
			State: trialCfg.State,
			Error: trialErr.Error(),
		}
		if initialTrial.State == "" {
			initialTrial.State = "invalid"
		}
	} else {
		initialTrial = &agentapi.BootTrialStatus{
			State:    trialCfg.State,
			Attempts: trialCfg.Attempts,
			SHA256:   trialCfg.SHA256,
		}
	}
	return &programBootSwitcher{
		vol:                 vol,
		lease:               lease,
		service:             service,
		deferRebootWrite:    service != nil,
		hasCache:            vol != nil,
		cached:              cfg,
		cachedSource:        src,
		cachedErr:           loadErr,
		backupAvailable:     backupAvailable,
		trialStatus:         initialTrial,
		trialDone:           trialDone,
		startupTrialPresent: trialPresent,
		startupTrial:        trialCfg,
		startupTrialErr:     trialErr,
	}
}

func cloneBootTrialStatus(st *agentapi.BootTrialStatus) *agentapi.BootTrialStatus {
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func (s *programBootSwitcher) waitTrialFinalized(ctx context.Context) error {
	if s == nil || s.trialDone == nil {
		return nil
	}
	select {
	case <-s.trialDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// FinalizeStartupTrial runs after MENU + agent readiness to confirm an active
// trial or restore FES/UPLOAD.BAK back onto FES/UPLOAD.BIN after a rollback.
func (s *programBootSwitcher) FinalizeStartupTrial(ctx context.Context) {
	if s == nil || !s.startupTrialPresent {
		return
	}
	s.startupTrialOnce.Do(func() {
		defer close(s.trialDone)
		if !s.startupTrialPresent || s.vol == nil {
			return
		}
		if ctx == nil {
			ctx = context.Background()
		}
		trialCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()

		var (
			nextStatus  *agentapi.BootTrialStatus
			backupAvail bool
		)
		err := s.runWithStorage(trialCtx, func(actionCtx context.Context) error {
			if s.startupTrialErr == nil && (s.startupTrial.State == bootconfig.TrialStateArmed || s.startupTrial.State == bootconfig.TrialStatePending) {
				confirmedSHA := s.startupTrial.SHA256
				if actual, shaErr := s.vol.DualBootUploadSHA256(); shaErr == nil {
					actualHex := fmt.Sprintf("%x", actual)
					if actualHex != confirmedSHA {
						fmt.Printf("FES_NATIVE_BOOT_TRIAL_WARN reason=sha_mismatch expected=%s actual=%s\n", confirmedSHA, actualHex)
						confirmedSHA = actualHex
					}
				}
				if cleared, clearErr := bootconfig.ClearTrial(actionCtx, s.vol); clearErr != nil {
					return clearErr
				} else if cleared {
					if flushErr := s.vol.Flush(); flushErr != nil {
						return flushErr
					}
				}
				backupAvail = s.vol.HasValidDualBootBackup()
				nextStatus = &agentapi.BootTrialStatus{
					State:  bootconfig.TrialStateConfirmed,
					SHA256: confirmedSHA,
				}
				fmt.Printf("FES_NATIVE_BOOT_TRIAL state=confirmed sha256=%s backup=%t\n", confirmedSHA, backupAvail)
				return nil
			}

			restored, restoreErr := s.vol.RestoreDualBootBackup(actionCtx)
			if restoreErr != nil {
				if errors.Is(restoreErr, storagepolicy.ErrBootBackupMissing) && s.startupTrialErr == nil && s.startupTrial.State == bootconfig.TrialStateRolledBack {
					// Recover an interrupted post-promotion state where UPLOAD.BAK was
					// already renamed onto UPLOAD.BIN before TRIAL.CFG could be deleted.
					if actual, shaErr := s.vol.DualBootUploadSHA256(); shaErr == nil {
						restoredHex := fmt.Sprintf("%x", actual)
						if cleared, clearErr := bootconfig.ClearTrial(actionCtx, s.vol); clearErr != nil {
							return clearErr
						} else if cleared {
							if flushErr := s.vol.Flush(); flushErr != nil {
								return flushErr
							}
						}
						backupAvail = s.vol.HasValidDualBootBackup()
						nextStatus = &agentapi.BootTrialStatus{
							State:          bootconfig.TrialStateRolledBack,
							SHA256:         s.startupTrial.SHA256,
							RestoredSHA256: restoredHex,
						}
						fmt.Printf("FES_NATIVE_BOOT_TRIAL state=rolled_back recovered_promotion=true failed_sha256=%s restored_sha256=%s\n", s.startupTrial.SHA256, restoredHex)
						return nil
					}
				}
				if s.startupTrialErr != nil && errors.Is(restoreErr, storagepolicy.ErrBootBackupMissing) {
					if _, clearErr := bootconfig.ClearTrial(actionCtx, s.vol); clearErr == nil {
						_ = s.vol.Flush()
					}
				}
				backupAvail = s.vol.HasValidDualBootBackup()
				nextStatus = &agentapi.BootTrialStatus{
					State:  bootconfig.TrialStateRolledBack,
					SHA256: s.startupTrial.SHA256,
					Error:  restoreErr.Error(),
				}
				fmt.Printf("FES_NATIVE_BOOT_TRIAL_WARN state=rolled_back err=%v\n", restoreErr)
				return nil
			}
			restoredHex := fmt.Sprintf("%x", restored)
			if cleared, clearErr := bootconfig.ClearTrial(actionCtx, s.vol); clearErr != nil {
				return clearErr
			} else if cleared {
				if flushErr := s.vol.Flush(); flushErr != nil {
					return flushErr
				}
			}
			backupAvail = s.vol.HasValidDualBootBackup()
			nextStatus = &agentapi.BootTrialStatus{
				State:          bootconfig.TrialStateRolledBack,
				SHA256:         s.startupTrial.SHA256,
				RestoredSHA256: restoredHex,
			}
			fmt.Printf("FES_NATIVE_BOOT_TRIAL state=rolled_back failed_sha256=%s restored_sha256=%s\n", s.startupTrial.SHA256, restoredHex)
			return nil
		})
		s.mu.Lock()
		if err != nil {
			fmt.Printf("FES_NATIVE_BOOT_TRIAL_WARN err=%v\n", err)
			if s.trialStatus == nil {
				s.trialStatus = &agentapi.BootTrialStatus{State: s.startupTrial.State, SHA256: s.startupTrial.SHA256}
			}
			s.trialStatus.Error = err.Error()
		} else {
			s.trialStatus = nextStatus
			s.backupAvailable = backupAvail
		}
		s.mu.Unlock()
	})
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
		Active:          bootconfig.OSFesOS,
		Default:         cfg.Default,
		Next:            cfg.Next,
		Source:          src,
		BackupAvailable: s.backupAvailable,
		Trial:           cloneBootTrialStatus(s.trialStatus),
	}
	if err != nil {
		st.Error = err.Error()
	}
	return st
}

func (s *programBootSwitcher) BootOSStatus(ctx context.Context) (agentapi.BootOSStatus, error) {
	if err := s.waitTrialFinalized(ctx); err != nil {
		return agentapi.BootOSStatus{}, err
	}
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
		Active:          bootconfig.OSFesOS,
		Default:         cfg.Default,
		Next:            cfg.Next,
		Source:          src,
		BackupAvailable: s.backupAvailable,
		Trial:           cloneBootTrialStatus(s.trialStatus),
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
	if err := s.waitTrialFinalized(ctx); err != nil {
		return agentapi.BootOSResult{}, err
	}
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
				Active:          bootconfig.OSFesOS,
				Default:         cfg.Default,
				Next:            cfg.Next,
				Source:          "file",
				BackupAvailable: s.backupAvailable,
				Trial:           cloneBootTrialStatus(s.trialStatus),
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
			Active:          bootconfig.OSFesOS,
			Default:         cfg.Default,
			Next:            cfg.Next,
			Source:          "file",
			BackupAvailable: s.backupAvailable,
			Trial:           cloneBootTrialStatus(s.trialStatus),
		},
		Selected: req.Target,
		Persist:  req.Persist,
	}, nil
}

func (s *programBootSwitcher) UploadBootImage(ctx context.Context, payload []byte, reboot bool) (agentapi.BootUploadResult, error) {
	return s.UploadBootImageChunks(ctx, [][]byte{payload}, int64(len(payload)), reboot)
}

func (s *programBootSwitcher) UploadBootImageChunks(ctx context.Context, chunks [][]byte, total int64, reboot bool) (agentapi.BootUploadResult, error) {
	if err := s.waitTrialFinalized(ctx); err != nil {
		return agentapi.BootUploadResult{}, err
	}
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
	uploadCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var digest [32]byte
	var backupAvail bool
	var nextTrial bootconfig.TrialConfig
	var cfg bootconfig.Config
	var payload []byte
	err := s.runWithStorage(uploadCtx, func(actionCtx context.Context) error {
		if payload == nil {
			payload = agentapi.FlattenBootUploadChunks(chunks, total)
		}
		curTrial, trialPresent, trialErr := bootconfig.LoadTrial(s.vol)
		preserveBackup := trialPresent && trialErr == nil &&
			(curTrial.State == bootconfig.TrialStatePending || curTrial.State == bootconfig.TrialStateArmed)
		var rErr error
		digest, rErr = s.vol.StageDualBootUpload(actionCtx, payload)
		if rErr != nil {
			return rErr
		}
		nextTrial = bootconfig.TrialConfig{
			State:    bootconfig.TrialStatePending,
			Attempts: bootconfig.DefaultTrialAttempts,
			SHA256:   fmt.Sprintf("%x", digest),
		}
		if rErr = bootconfig.SaveTrial(actionCtx, s.vol, nextTrial); rErr != nil {
			_ = s.vol.CleanupStagedDualBootUpload(actionCtx)
			return rErr
		}
		if rErr = s.vol.Flush(); rErr != nil {
			_ = s.vol.CleanupStagedDualBootUpload(actionCtx)
			return rErr
		}
		backupAvail, rErr = s.vol.PublishStagedDualBootUpload(actionCtx, preserveBackup)
		if rErr != nil {
			return rErr
		}
		if reboot {
			cfg, rErr = bootconfig.SelectOS(actionCtx, s.vol, bootconfig.OSFesOS, false)
			if rErr == nil {
				rErr = s.vol.Flush()
			}
		}
		if rErr == nil {
			fmt.Printf("FES_NATIVE_BOOT_UPLOAD bytes=%d sha256=%x backup=%t trial=%s reboot=%t\n", total, digest, backupAvail, nextTrial.State, reboot)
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
	s.backupAvailable = backupAvail
	s.trialStatus = &agentapi.BootTrialStatus{
		State:    nextTrial.State,
		Attempts: nextTrial.Attempts,
		SHA256:   nextTrial.SHA256,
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
			Active:          bootconfig.OSFesOS,
			Default:         cfg.Default,
			Next:            cfg.Next,
			Source:          "file",
			BackupAvailable: s.backupAvailable,
			Trial:           cloneBootTrialStatus(s.trialStatus),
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

func (s *programPackageStore) Deselect(ctx context.Context, coreID, expectedID string) (bool, *protocol.APIError) {
	var (
		removed bool
		apiErr  *protocol.APIError
	)
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		removed, apiErr = s.store.Deselect(runCtx, coreID, expectedID)
		return nil
	})
	if runErr != nil {
		return false, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: runErr.Error()}
	}
	return removed, apiErr
}

func (s *programPackageStore) Remove(ctx context.Context, packageID string, protectedIDs map[string]struct{}) *protocol.APIError {
	var apiErr *protocol.APIError
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		apiErr = s.store.Remove(runCtx, packageID, protectedIDs)
		return nil
	})
	if runErr != nil {
		return &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: runErr.Error()}
	}
	return apiErr
}

func (s *programPackageStore) PruneUnselected(ctx context.Context, protectedIDs map[string]struct{}) ([]string, *protocol.APIError) {
	var (
		pruned []string
		apiErr *protocol.APIError
	)
	runErr := s.service.RunWithStorage(ctx, func(runCtx context.Context) error {
		pruned, apiErr = s.store.PruneUnselected(runCtx, protectedIDs)
		return nil
	})
	if runErr != nil {
		return nil, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: runErr.Error()}
	}
	return pruned, apiErr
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
