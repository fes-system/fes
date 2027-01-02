package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"

	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/internal/agentconfig"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/internal/applianceupdate"
	"github.com/fes-system/fes/sources/software/internal/buildinputs"
	"github.com/fes-system/fes/sources/software/internal/kitmemory"

	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/internal/flightdiag"
	"github.com/fes-system/fes/sources/software/internal/hdmiprshell"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/internal/joymatrix"
	"github.com/fes-system/fes/sources/software/internal/kitcontent"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/internal/kitquiet"
	"github.com/fes-system/fes/sources/software/internal/kitstarting"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/internal/sessiondisplayipc"
	"github.com/fes-system/fes/sources/software/internal/targetcache"
	"github.com/fes-system/fes/sources/software/internal/version"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	targetCacheRoot         = "/media/fat/fogcast/cache"
	targetCacheActiveRecord = "/run/fogcast-active.json"
	meshContentRoot         = "/media/fat/fogcast/mesh-content"
	launcherConfigPath      = "/media/fat/fogcast/launcher.json"
	installedSelectionRoot  = "/usr/share/mister-runtime/selections"
	developmentRBFPath      = "/tmp/fogcast-development/core.rbf"
	developmentCoreRoot     = "/tmp/fogcast-development/core-packages"
	targetIDFile            = "/media/fat/fogcast/target-id"
	rebootCommand           = "/sbin/reboot"
	poweroffCommand         = "/sbin/poweroff"
	// poweroffNotice leaves the menu, which the shutdown stops first, up long
	// enough to read when the power can be switched off.
	poweroffNotice        = 5 * time.Second
	bootIDFile            = "/proc/sys/kernel/random/boot_id"
	maintenanceMarkerFile = "/run/fogcast/kit-maintenance.json"
	maintenanceLockFile   = "/run/fogcast/kit-maintenance.lock"
	maintenanceContract   = "fes-kit-maintenance-v1"
	localKeyboardV2Env    = "FOGCAST_LOCAL_KEYBOARD_V2"
	softwareManagedEnv    = "FES_SOFTWARE_MANAGED"
	// Release staging accepts multi-gigabyte raw images; this exceeds the
	// operator's five-minute transport timeout by a bounded margin while the
	// header timeout still limits slow request setup.
	applianceRequestTimeout = 6 * time.Minute
	// This budget includes immutable package/ROM staging before the physical
	// load is dispatched. Large closed ROM maps can exceed a minute on the kit.
	defaultCoreLoadTimeout = 180 * time.Second
	maxCoreLoadTimeout     = 10 * time.Minute
)

var errDataPartitionAbsent = errors.New("appliance data partition absent")

type runDependencies struct {
	prepareDataPartition  func() error
	openCorePackages      func() (*kitpackages.Store, error)
	openCache             func(targetcache.Config, ...targetcache.Option) (agent.ContentStore, error)
	newRuntime            func(agentconfig.Config) agent.Runtime
	configureRuntime      func(agent.Runtime, httpapi.InputController) error
	newInput              func(agentconfig.Config) (httpapi.InputController, error)
	inputBeforeInitialize bool
	announceQuiet         func() error
	serve                 func(*http.Server) error
	advertise             func(context.Context, string, int) error
	targetIDPath          string
	meshContentRoot       string
	// packageRoots are the directories the node document scans for
	// described packages. Nil uses the installed and development roots.
	packageRoots []string
	// hdmiPrShellRoot and hdmiPrShellFactoryRoot override the default store
	// directories in tests so parallel runs stay isolated from /tmp.
	hdmiPrShellRoot        string
	hdmiPrShellFactoryRoot string
	newUpdate              func(*agent.Coordinator, func(context.Context) error) (*applianceupdate.Service, error)
	// localControlSocket is the root-only kit-local HTTP socket.
	// Empty leaves it off. Tests stay empty; production main passes the flag.
	localControlSocket    string
	displayControl        bool
	localKeyboardV2       bool
	coreLoadTimeout       time.Duration
	maintenanceFile       string
	maintenanceLock       string
	maintenanceBootIDFile string
}

func run(ctx context.Context, configPath string, logger *slog.Logger, localControlSocket string) error {
	return runWithCoreLoadTimeout(ctx, configPath, logger, localControlSocket, defaultCoreLoadTimeout)
}

func runWithCoreLoadTimeout(ctx context.Context, configPath string, logger *slog.Logger, localControlSocket string, timeout time.Duration) error {
	if err := validateCoreLoadTimeout(timeout); err != nil {
		return err
	}
	localKeyboardV2, err := localKeyboardV2Enabled(os.LookupEnv)
	if err != nil {
		return err
	}
	dependencies, err := productionRunDependencies()
	if err != nil {
		return err
	}
	dependencies.localControlSocket = localControlSocket
	dependencies.displayControl = localControlSocket != ""
	dependencies.localKeyboardV2 = localKeyboardV2
	dependencies.coreLoadTimeout = timeout
	return runWithDependencies(ctx, configPath, logger, dependencies)
}

func productionRunDependencies() (runDependencies, error) {
	return runtimeDependencies(nil)
}

func runtimeDependencies(nativeControl misterruntime.Control) (runDependencies, error) {
	dependencies := runDependencies{
		openCorePackages: func() (*kitpackages.Store, error) { return kitpackages.OpenPersistent(kitpackages.DefaultRoot) },
		openCache: func(config targetcache.Config, options ...targetcache.Option) (agent.ContentStore, error) {
			return targetcache.Open(config, options...)
		},
		newInput: func(cfg agentconfig.Config) (httpapi.InputController, error) {
			return input.NewTargetControllerWithConfig(cfg.InputListenAddress, cfg.InputUInputPath), nil
		},
		announceQuiet:         kitquiet.Announce,
		serve:                 func(server *http.Server) error { return server.ListenAndServe() },
		advertise:             discovery.Advertise,
		targetIDPath:          targetIDFile,
		meshContentRoot:       meshContentRoot,
		maintenanceFile:       maintenanceMarkerFile,
		maintenanceLock:       maintenanceLockFile,
		maintenanceBootIDFile: bootIDFile,
	}
	if nativeControl == nil {
		nativeControl = misterruntime.NewClient(misterruntime.DefaultSocketPath)
	}
	dependencies.newRuntime = func(agentconfig.Config) agent.Runtime {
		return newNativeRuntime(nativeControl, rebootCommand)
	}
	dependencies.newInput = func(cfg agentconfig.Config) (httpapi.InputController, error) {
		return input.NewNativeTargetControllerWithConfig(cfg.InputListenAddress, cfg.InputUInputPath)
	}
	dependencies.configureRuntime = func(runtime agent.Runtime, controller httpapi.InputController) error {
		nativeRuntime, ok := runtime.(*misterruntime.Runtime)
		if !ok {
			return errors.New("native runtime cannot accept the input replacement barrier")
		}
		barrier, ok := controller.(misterruntime.CoreReplacementBarrier)
		if !ok {
			return errors.New("native input controller cannot fence core replacement")
		}
		nativeRuntime.ConfigureCoreReplacementBarrier(barrier)
		if focus, ok := controller.(misterruntime.SessionDisplayFocus); ok {
			nativeRuntime.ConfigureSessionDisplayFocus(focus)
		} else {
			return errors.New("native input controller cannot fence session display focus")
		}
		if ports, ok := controller.(interface {
			ConfigureControllerPorts(func(context.Context) (*input.ControllerBinding, error), input.ControllerPoster)
			ObserveCore(func(context.Context) (input.CoreObservation, error))
		}); ok {
			ports.ObserveCore(func(ctx context.Context) (input.CoreObservation, error) {
				return observeRuntimeInput(ctx, nativeRuntime)
			})
			ports.ConfigureControllerPorts(func(ctx context.Context) (*input.ControllerBinding, error) {
				obs, err := observeRuntimeInput(ctx, nativeRuntime)
				if err != nil {
					return nil, err
				}
				return obs.Binding, nil
			}, func(ctx context.Context, packageID string, generation uint64, port uint8, buttons, keypad uint16) error {
				if ctx == nil {
					ctx = context.Background()
				}
				// Host posts arrive without a deadline. Keep that 2s bound.
				// A kit-local frame already carries localCoreWriteTimeout;
				// WithTimeout keeps the sooner of the two.
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				return nativeRuntime.SetController(ctx, misterruntime.ControllerRequest{PackageID: packageID, Generation: generation, Port: port, Buttons: buttons, Keypad: keypad})
			})
		}
		if analog, ok := controller.(interface {
			SetAnalogControllerPoster(input.AnalogControllerPoster)
		}); ok {
			analog.SetAnalogControllerPoster(func(ctx context.Context, packageID string, generation uint64, port uint8, buttons uint16, axes [4]int16) error {
				if ctx == nil {
					ctx = context.Background()
				}
				// The same bound as a snapshot without sticks.
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				return nativeRuntime.SetController(ctx, misterruntime.ControllerRequest{PackageID: packageID, Generation: generation, Port: port, Buttons: buttons, Axes: &axes})
			})
		}
		if touch, ok := controller.(interface{ SetNDSTouchPoster(input.NDSTouchPoster) }); ok {
			touch.SetNDSTouchPoster(nativeRuntime.SetNDSTouch)
		}
		if mouse, ok := controller.(interface{ SetMousePoster(input.MousePoster) }); ok {
			mouse.SetMousePoster(func(ctx context.Context, packageID string, generation uint64, dx, dy int16, buttons uint8) error {
				if ctx == nil {
					ctx = context.Background()
				}
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				return nativeRuntime.SendMouseRelative(ctx, packageID, generation, dx, dy, buttons)
			})
		}
		if hid, ok := controller.(interface {
			SetKeyboardHIDPoster(input.KeyboardHIDPoster)
		}); ok {
			hid.SetKeyboardHIDPoster(func(ctx context.Context, instance, packageID string, generation uint64, rows hidkeys.Rows) error {
				if ctx == nil {
					ctx = context.Background()
				}
				// Host posts arrive without a deadline; kit-local frames already
				// carry the shorter local write bound.
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				return nativeRuntime.SetKeyboardHID(ctx, instance, packageID, generation, misterruntime.KeyboardHIDRows(rows))
			})
		}
		if keys, ok := controller.(interface {
			SetKeyboardPoster(input.MatrixPoster)
		}); ok {
			keys.SetKeyboardPoster(func(ctx context.Context, post localhid.MatrixPost, matrix uint64) error {
				if ctx == nil {
					ctx = context.Background()
				}
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				return nativeRuntime.SetKeyboard(ctx, post, matrix)
			})
		}
		if keys, ok := controller.(interface{ SetKeyboardRetirer(input.MatrixRetirer) }); ok {
			keys.SetKeyboardRetirer(nativeRuntime.RetireMatrixUncertainty)
		}
		if keys, ok := controller.(interface {
			SetKeyboardMatrixAdmission(func(context.Context, string, string, uint64, func(context.Context) error) error)
		}); ok {
			keys.SetKeyboardMatrixAdmission(nativeRuntime.CheckMatrixAdmission)
		}
		if keys, ok := controller.(interface {
			SetKeyboardMediaRetirement(func(context.Context) (localhid.MatrixMediaWitness, bool, error), func(context.Context, localhid.MatrixMediaRetirement) error, func(context.Context, localhid.MatrixMediaNeutral) error)
		}); ok {
			keys.SetKeyboardMediaRetirement(nativeRuntime.MatrixMediaUncertainty, nativeRuntime.RetireMatrixMediaUncertainty, nativeRuntime.NeutralMatrixMediaUncertainty)
		}
		return nil
	}
	dependencies.inputBeforeInitialize = true
	dependencies.newUpdate = loadApplianceUpdate
	return dependencies, nil
}

func bindApplianceData(logger *slog.Logger) error {
	result, err := appliancedata.Prepare(appliancedata.ProductionConfig())
	if err != nil {
		logger.Error("appliance data partition bind failed", "error", err, "skipped", result.Skipped)
		return err
	}
	if result.Skipped != "" {
		logger.Info("appliance data partition bind skipped", "reason", result.Skipped, "device", result.Device)
		if result.Skipped == appliancedata.SkipAbsent {
			return errDataPartitionAbsent
		}
		return fmt.Errorf("appliance data partition unavailable: %s", result.Skipped)
	}
	if len(result.Bound) > 0 {
		logger.Info("appliance data partition bound", "device", result.Device, "paths", result.Bound)
	}
	return nil
}

func observeRuntimeInput(ctx context.Context, runtime *misterruntime.Runtime) (input.CoreObservation, error) {
	status, err := runtime.ControllerStatus(ctx)
	if err != nil {
		return input.CoreObservation{}, err
	}
	var ports, shell, dreamcast, nds, model3, analog, keypad, keyboard, keyboardHID, mouse bool
	for _, contract := range status.Capabilities.ActiveInterfaces {
		if contract.Major != 1 || contract.Minor != 0 {
			continue
		}
		switch contract.ID {
		case "fes.gamepad.ports":
			ports = true
			dreamcast = status.ActivePackage != nil && protocol.DeclaresDreamcast(status.ActivePackage.Descriptor)
			nds = status.ActivePackage != nil && protocol.DeclaresNDS(status.ActivePackage.Descriptor)
			model3 = status.ActivePackage != nil && protocol.DeclaresModel3(status.ActivePackage.Descriptor)
		case "fes.input.gamepad":
			ports = true
		case "fes.gamepad":
			// The MiSTer shell takes a twelve-button pad on both ports.
			shell = status.ActivePackage != nil && status.ActivePackage.Descriptor.ABI.ID == protocol.MisterShellABIID
			ports = ports || shell
		case protocol.GamepadAnalogInterfaceID:
			// A MiSTer port that takes the pad's sticks and four more buttons.
			analog = status.ActivePackage != nil && status.ActivePackage.Descriptor.ABI.ID == protocol.MisterShellABIID
		case "fes.keypad.ports", "fes.input.keypad":
			keypad = true
		case "fes.keyboard":
			keyboard = true
		case "fes.mouse.relative", "fes.input.pointer":
			mouse = true
		case "fes.keyboard.hid", "fes.keyboard.events", "fes.input.keyboard":
			keyboardHID = true
		}
	}
	instance := ""
	if status.RuntimeInstance != nil {
		identity := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDevelopment, RuntimeInstance: *status.RuntimeInstance, Generation: 1}
		if identity.Validate() == nil {
			instance = *status.RuntimeInstance
		}
	}
	active := status.OK && status.Error == nil && status.State == "running_development" && status.Execution == "development" && instance != "" && status.Generation != nil && *status.Generation != 0
	idle := status.OK && status.State == "idle" && status.ActivePackage == nil && status.Generation == nil && instance != "" &&
		(status.Error == nil || status.RecoveredDreamcastIdle())
	observation := input.CoreObservation{Active: active, IdleConfirmed: idle, Keyboard: keyboard}
	if active || idle {
		observation.RuntimeInstance = instance
	}
	if active {
		if status.ActivePackage != nil {
			observation.CoreID = status.ActivePackage.Descriptor.Core.ID
			observation.PackageID = status.ActivePackage.PackageID
			observation.NDSTouch = status.NDSTouchActive()
			observation.Matrix = joymatrix.Declared(status.ActivePackage.Descriptor.Interfaces)
		}
		observation.Generation = *status.Generation
	}
	if active && status.ActivePackage != nil && keyboardHID && protocol.KeyboardHIDABI(status.ActivePackage.Descriptor.ABI.ID, status.ActivePackage.Descriptor.ABI.Major, status.ActivePackage.Descriptor.ABI.Minor) {
		observation.KeyboardHID = &input.KeyboardHIDBinding{RuntimeInstance: *status.RuntimeInstance, PackageID: status.ActivePackage.PackageID, Generation: *status.Generation}
	}
	if active && status.ActivePackage != nil && mouse && protocol.ComputerABI(status.ActivePackage.Descriptor.ABI.ID, status.ActivePackage.Descriptor.ABI.Major, status.ActivePackage.Descriptor.ABI.Minor) {
		observation.Mouse = &input.MouseBinding{PackageID: status.ActivePackage.PackageID, Generation: *status.Generation}
	}
	if !ports {
		return observation, nil
	}
	if !active || status.ActivePackage == nil {
		return observation, errors.New("controller package is not active")
	}
	observation.Binding = &input.ControllerBinding{
		PackageID:  status.ActivePackage.PackageID,
		Generation: *status.Generation,
		Keypad:     keypad,
		XY:         shell || dreamcast || nds || model3,
		Shoulders:  shell || nds || model3,
		Analog:     shell && analog,
	}
	return observation, nil
}

func newNativeRuntime(control misterruntime.Control, rebootPath string) *misterruntime.Runtime {
	_ = os.MkdirAll(developmentCoreRoot, 0o700)
	// A crash between spooling a launch body and closing it leaves the
	// spool in tmpfs. Nothing is launching yet, so every spool is stale.
	_ = corepackage.RemoveSpools(developmentCoreRoot)
	// The fixed target data root outlives package staging and image updates.
	// The runtime validates storage access and refuses launch/update if this failed.
	_ = os.MkdirAll(misterruntime.CoreDataRoot, 0o700)
	_ = os.MkdirAll(misterruntime.MediaDataRoot, 0o700)
	return misterruntime.NewRuntime(control, bootIDFile, 25*time.Millisecond, 250*time.Millisecond,
		misterruntime.WithDevelopmentRBFPath(developmentRBFPath),
		misterruntime.WithCorePackageRoot(developmentCoreRoot),
		misterruntime.WithCoreOptionsRoot(misterruntime.CoreOptionsRoot),
		misterruntime.WithDiscStaging(func(ctx context.Context) (string, error) {
			dir := filepath.Join(appliancedata.DefaultMountPoint, "disc-staging")
			return dir, appliancedata.CheckPersistentContext(ctx, dir)
		}),
		misterruntime.WithRecoveryReboot(func(ctx context.Context) error {
			return startRecoveryReboot(ctx, rebootPath)
		}))
}

func validateCoreLoadTimeout(timeout time.Duration) error {
	if timeout <= 0 || timeout > maxCoreLoadTimeout {
		return errors.New("core-load timeout must be positive and at most 10m")
	}
	return nil
}

func runWithDependencies(ctx context.Context, configPath string, logger *slog.Logger, dependencies runDependencies) error {
	if dependencies.coreLoadTimeout == 0 {
		dependencies.coreLoadTimeout = defaultCoreLoadTimeout
	}
	if err := validateCoreLoadTimeout(dependencies.coreLoadTimeout); err != nil {
		return err
	}
	cfg, err := agentconfig.Load(configPath)
	if err != nil {
		if _, retired := agentconfig.RetiredSettingsMessage(err); retired {
			return err
		}
		return errors.New("target configuration could not be loaded")
	}
	targetID := cfg.TargetID
	if dependencies.targetIDPath != "" {
		targetID, err = loadOrCreateTargetID(dependencies.targetIDPath, cfg.TargetID)
		if err != nil {
			logger.Error("target discovery disabled", "error", err)
			targetID = ""
		}
	}
	if dependencies.prepareDataPartition == nil {
		dependencies.prepareDataPartition = func() error {
			return bindApplianceData(logger)
		}
	}
	var packages *kitpackages.Store
	var coreLibraryError error
	type packageOpenResult struct {
		store *kitpackages.Store
		err   error
	}
	var packageReady chan packageOpenResult
	if err := dependencies.prepareDataPartition(); err != nil {
		logger.Error("appliance data partition bind failed", "error", err)
		// An absent or blocked FESDATA3 never opens the package store.
		coreLibraryError = err
	} else if dependencies.openCorePackages != nil {
		packageReady = make(chan packageOpenResult, 1)
		go func(result chan<- packageOpenResult) {
			store, err := dependencies.openCorePackages()
			result <- packageOpenResult{store, err}
		}(packageReady)
	}
	// An early cache/input/boot failure must still join recovery, so no worker
	// continues changing package publications after startup has returned.
	defer func() {
		if packageReady != nil {
			<-packageReady
		}
	}()
	cache, err := dependencies.openCache(targetcache.Config{
		Root:         targetCacheRoot,
		ActiveRecord: targetCacheActiveRecord,
		MaxBytes:     cfg.CacheMaxBytes,
	}, targetcache.WithLogger(logger))
	if err != nil {
		return errors.New("target cache could not be opened")
	}
	var inputController httpapi.InputController
	if dependencies.inputBeforeInitialize && dependencies.newInput != nil {
		inputController, err = dependencies.newInput(cfg)
		if err != nil || inputController == nil {
			return errors.New("remote input controller could not be configured")
		}
		defer inputController.Close()
	}
	diagnostics := flightdiag.NewRecorder(flightdiag.DefaultVaultRoot)
	runtime := dependencies.newRuntime(cfg)
	if configurable, ok := runtime.(interface{ ConfigureDiagnostics(flightdiag.Sink) }); ok {
		configurable.ConfigureDiagnostics(diagnostics)
	}
	if dependencies.configureRuntime != nil {
		if err := dependencies.configureRuntime(runtime, inputController); err != nil {
			return errors.New("native input replacement barrier could not be configured")
		}
	}
	// Signal cancellation closes admission and serving first. Keep already-owned
	// mutations alive until the deferred lease Close drains them and stops the
	// runtime; every operation keeps its existing deadline.
	operationContext, cancelOperations := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelOperations()
	coordinatorOptions := []agent.CoordinatorOption{
		agent.WithCoreLoadTimeout(dependencies.coreLoadTimeout),
		agent.WithOperationContext(operationContext), agent.WithEventSink(diagnostics),
		agent.WithArtifacts(buildinputs.Snapshot(buildinputs.Paths{}, version.Revision)),
		agent.WithKitReboot(
			func(ctx context.Context) error { return checkRebootCommand(ctx, rebootCommand) },
			func(ctx context.Context) error { return guardedRebootFor(ctx, rebootCommand, "kit") },
		),
		// No reboot backstop here: its watchdog would start the kit again.
		agent.WithKitShutdown(
			func(ctx context.Context) error { return checkRebootCommand(ctx, poweroffCommand) },
			func(ctx context.Context) error {
				time.Sleep(poweroffNotice)
				return exec.CommandContext(context.WithoutCancel(ctx), poweroffCommand).Run()
			},
		),
	}
	if dependencies.displayControl {
		coordinatorOptions = append(coordinatorOptions, agent.WithSessionDisplayIPC(sessiondisplayipc.LauncherSocket, targetID))
	}
	coordinator := agent.New(runtime, 10*time.Second, 5*time.Second, coordinatorOptions...)
	content := agent.NewContentController(coordinator, cache)
	startup, cancel := context.WithTimeout(ctx, 40*time.Second)
	coordinator.Initialize(startup)
	cancel()
	options := []httpapi.Option{httpapi.WithContent(content), httpapi.WithDevelopment(coordinator), httpapi.WithKitReboot(coordinator), httpapi.WithKitShutdown(coordinator), httpapi.WithQuiet(kitquiet.Job), httpapi.WithStarting(kitstarting.Watch(ctx))}
	if targetID != "" {
		options = append(options, httpapi.WithTargetID(targetID), httpapi.WithLauncherPairing(launcherConfigPath))
	}
	if !dependencies.inputBeforeInitialize && dependencies.newInput != nil {
		inputController, err = dependencies.newInput(cfg)
		if err != nil || inputController == nil {
			return errors.New("remote input controller could not be configured")
		}
		defer inputController.Close()
	}
	if inputController != nil {
		if err := configureLocalTargetIdentity(inputController, targetID, bootIDFile); err != nil {
			logger.Warn("local keyboard recovery identity is unavailable", "error", err)
		}
		options = append(options, httpapi.WithInput(inputController))
	}
	cleanupPeripherals := func(cleanup context.Context) error {
		var cleanupErr error
		if inputController != nil {
			if releaser, ok := inputController.(interface{ ReleaseAll(context.Context) error }); ok {
				cleanupErr = errors.Join(cleanupErr, releaser.ReleaseAll(cleanup))
			} else {
				cleanupErr = errors.Join(cleanupErr, errors.New("input controller cannot release kit ownership"))
			}
		}
		return cleanupErr
	}
	var localUpdater *applianceupdate.Service
	if dependencies.newUpdate != nil {
		updater, updateErr := dependencies.newUpdate(coordinator, cleanupPeripherals)
		if updateErr != nil {
			return errors.New("appliance boot identity could not be verified")
		}
		if updater != nil {
			options = append(options, httpapi.WithUpdate(updater))
		}
		localUpdater = updater
	}
	// Durable package recovery and boot-image byte verification use independent
	// stores. Both must finish before any HTTP admission or listener is exposed.
	if packageReady != nil {
		result := <-packageReady
		packageReady = nil
		packages, coreLibraryError = result.store, result.err
		if coreLibraryError != nil {
			logger.Error("durable core packages unavailable", "error", coreLibraryError)
			packages = nil
		}
	}
	options = append(options, httpapi.WithCorePackages(packages, coordinator.InspectCore))
	shellVerifyOpts, shellStore, shellErr := openHdmiPrShellStore(cfg, packages != nil, dependencies.hdmiPrShellRoot, dependencies.hdmiPrShellFactoryRoot)
	if shellErr != nil {
		logger.Error("HDMI+PR shell store unavailable", "error", shellErr)
		shellStore = nil
	}
	coordinator.SetHdmiPrShellStore(shellStore, shellVerifyOpts)
	options = append(options, httpapi.WithHdmiPrShellStore(shellStore))
	if dependencies.meshContentRoot != "" && targetID != "" {
		// The kit store is served for this node's id. Pull and link are
		// kit-lease mutations and their bodies stay empty. mesh_content
		// defaults on: the source reads the host through the provisioned
		// launcher credential. The node document reads installed and
		// staged package manifests on each request, so a stage published
		// after startup is included and a removed stage is not.
		// mesh_content = false keeps a nil source and an empty ABI list.
		var source kitcontent.Source
		if cfg.MeshContent {
			opened, sourceErr := kitcontent.OpenLauncherSource(launcherConfigPath)
			switch {
			case sourceErr == nil:
				source = opened
			case errors.Is(sourceErr, os.ErrNotExist):
			default:
				logger.Error("mesh content source unavailable", "error", sourceErr)
			}
		}
		meshStore, meshErr := kitcontent.Open(dependencies.meshContentRoot, targetID, source, nil)
		if meshErr != nil {
			logger.Error("mesh content store unavailable", "error", meshErr)
		} else {
			if cfg.MeshContent {
				roots := dependencies.packageRoots
				if roots == nil {
					roots = []string{kitpackages.FactoryRoot, developmentCoreRoot}
				}
				meshStore.SetPackageRoots(roots)
				if packages != nil {
					meshStore.SetPackageInventory(func() ([]meshcontent.EligibleABI, []string) { return durableMeshInventory(ctx, roots, packages) })
				}
			}
			options = append(options, httpapi.WithMeshContent(meshStore))
		}
	}
	leaseOptions, err := maintenanceLeaseOptions(dependencies)
	if err != nil {
		return errors.New("maintenance boot identity could not be verified")
	}
	leaseOptions = append(leaseOptions, kitlease.WithEventSink(diagnostics))
	leases := kitlease.New(90*time.Second, func(cleanup context.Context) error {
		var probe func(context.Context) bool
		native, _ := runtime.(*misterruntime.Runtime)
		if native != nil {
			probe = native.RuntimeSocketOpen
		}
		cleanupErr := kitLeaseCleanup(cleanup, probe, 2*time.Second, cleanupPeripherals, func(ctx context.Context) (protocol.Status, *protocol.APIError) {
			return coordinator.Stop(ctx)
		})
		if errors.Is(cleanupErr, kitlease.ErrRuntimeUnreachable) {
			slog.Warn("kit ownership cleanup: runtime socket unavailable")
		} else if cleanupErr != nil {
			slog.Error("kit lease cleanup failed", "err", cleanupErr)
		} else {
			// Only successful peripheral cleanup and Stop-to-idle can certify
			// retirement of this lease's local input source.
			kitlease.ConfirmInputCleanup(cleanup)
		}
		return cleanupErr
	}, leaseOptions...)
	defer leases.Close()
	if feed, ok := inputController.(*input.TargetController); ok && feed != nil {
		if err := startLocalInputFeed(ctx, feed, leases, dependencies.localKeyboardV2, logger); err != nil {
			return err
		}
	} else if dependencies.localKeyboardV2 {
		return errors.New("local keyboard v2 input controller is unavailable")
	}
	options = append(options, httpapi.WithKitLease(leases), httpapi.WithDiagnostics(diagnostics))
	softwareFence, err := startSoftwareAdmission(ctx, leases, coordinator, localUpdater)
	if err != nil {
		return err
	}
	if softwareFence != nil {
		options = append(options, httpapi.WithKitSoftware("/run/fogcast/software.sock"))
	}

	if dependencies.localControlSocket != "" {
		cores := localcores.New(localcores.Roots{Selections: installedSelectionRoot, Packages: kitpackages.FactoryRoot})
		if read := localCoreInventory(ctx, packages, coreLibraryError); read != nil {
			cores.SetInventory(read)
		}
		// The store is open. Fill the factory catalog and the durable
		// verification cache off the request path. Warm returns before the
		// scan, so the control socket and the bearer listener are not held
		// for it. An unavailable store is not warmed and does not read
		// factory bytes.
		if packages != nil {
			cores.Warm()
		}
		defer cores.Close()
		go func() {
			err := localcores.Serve(ctx, dependencies.localControlSocket, localcores.HandlerWithIdentity(cores, targetID))
			if err != nil && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("kit-local control socket stopped", "error", err)
			}
		}()
	}
	handler := httpapi.New(coordinator, cfg.Token, version.Version, logger, options...)
	if softwareFence != nil {
		handler = softwareFence.Guard(handler)
	}
	server := &http.Server{
		Addr:              cfg.ListenAddress,
		Handler:           handler,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       applianceRequestTimeout,
		WriteTimeout:      applianceRequestTimeout,
		IdleTimeout:       30 * time.Second,
	}
	advertisePort, advertiseOnLAN := discoveryListener(cfg.ListenAddress)
	if targetID != "" && dependencies.advertise != nil && advertiseOnLAN {
		stopAdvertisement := startAdvertisement(ctx, targetID, advertisePort, logger, dependencies.advertise)
		defer stopAdvertisement()
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if dependencies.announceQuiet != nil {
		if err := dependencies.announceQuiet(); err != nil {
			logger.Warn("quiet mode is not announced", "error", err)
		}
	}
	err = dependencies.serve(server)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Managed kit bundles always use the recovery protocol. The diagnostic
// setting can opt unmanaged agents in, but cannot disable a managed kit.
// A typo must not silently select a different input path.
func localKeyboardV2Enabled(lookup func(string) (string, bool)) (bool, error) {
	value, present := lookup(localKeyboardV2Env)
	if present && value != "0" && value != "1" {
		return false, fmt.Errorf("%s must be 0 or 1", localKeyboardV2Env)
	}
	managed, _ := lookup(softwareManagedEnv)
	return managed == "1" || value == "1", nil
}

type localInputFeed interface {
	SetLocalLeaseManager(*kitlease.Manager)
	EnableLocalInputRecovery() error
	ServeLocalInput(context.Context, string) error
}

// Enable the target fence synchronously, before any local reader can accept
// traffic. An incomplete sender remains unavailable instead of using raw keys.
func startLocalInputFeed(ctx context.Context, feed localInputFeed, leases *kitlease.Manager, recovery bool, logger *slog.Logger) error {
	feed.SetLocalLeaseManager(leases)
	if recovery {
		if err := feed.EnableLocalInputRecovery(); err != nil {
			return fmt.Errorf("enable local keyboard recovery: %w", err)
		}
	}
	go func() {
		err := feed.ServeLocalInput(ctx, input.DefaultLocalInputSocket)
		if err != nil && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
			logger.Error("kit-local input feed stopped", "error", err)
		}
	}()
	return nil
}

func configureLocalTargetIdentity(controller any, targetID, bootPath string) error {
	local, ok := controller.(interface{ SetLocalTargetIdentity(string, string) error })
	if !ok {
		return nil
	}
	boot, err := os.ReadFile(bootPath)
	if err != nil {
		return err
	}
	return local.SetLocalTargetIdentity(targetID, strings.TrimSpace(string(boot)))
}

func startAdvertisement(parent context.Context, id string, port int, logger *slog.Logger, advertise func(context.Context, string, int) error) func() {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := advertise(ctx, id, port); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("target discovery advertisement stopped", "error", err)
		}
	}()
	return func() {
		cancel()
		workers.Wait()
	}
}

func discoveryListener(address string) (int, bool) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return port, false
	}
	return port, true
}

func hdmiPrShellVerifyOptions(cfg agentconfig.Config) (hdmiprshell.VerifyOptions, error) {
	opts := hdmiprshell.VerifyOptions{
		RequireSignature: cfg.HdmiPrShellRequireSignature || len(cfg.HdmiPrShellTrustKeys) > 0,
	}
	keys := make([]ed25519.PublicKey, 0, len(cfg.HdmiPrShellTrustKeys))
	for _, encoded := range cfg.HdmiPrShellTrustKeys {
		pub, err := hdmiprshell.ParsePublicKey(encoded)
		if err != nil {
			opts.RequireSignature = true
			opts.TrustedKeys = nil
			return opts, err
		}
		keys = append(keys, pub)
	}
	opts.TrustedKeys = keys
	return opts, nil
}

func openHdmiPrShellStore(cfg agentconfig.Config, persistent bool, installedOverride, factoryOverride string) (hdmiprshell.VerifyOptions, *hdmiprshell.Store, error) {
	opts, err := hdmiPrShellVerifyOptions(cfg)
	if err != nil {
		return opts, nil, err
	}
	installedRoot := installedOverride
	if installedRoot == "" {
		if persistent {
			installedRoot = hdmiprshell.PersistentRoot
		} else {
			installedRoot = hdmiprshell.DevelopmentRoot
		}
	}
	factoryRoot := factoryOverride
	if factoryRoot == "" {
		factoryRoot = hdmiprshell.FactoryRoot
	}
	store, err := hdmiprshell.OpenStore(installedRoot, factoryRoot, opts)
	return opts, store, err
}

func main() {
	configPath := flag.String("config", "/media/fat/fogcast/agent.toml", "target configuration path")
	localControl := flag.String("local-control", localcores.DefaultSocket, "root-only kit-local control socket; empty disables")
	coreLoadTimeout := flag.Duration("core-load-timeout", defaultCoreLoadTimeout, "package/ROM staging and core-load observation budget; positive, at most 10m")
	printMaintenanceContract := flag.Bool("print-maintenance-contract", false, "print the enforced kit maintenance contract and exit")
	flag.Parse()
	if flag.NArg() != 0 {
		_, _ = fmt.Fprintln(os.Stderr, "usage: mister-agent [--config path] [--local-control path] [--core-load-timeout duration] [--print-maintenance-contract]")
		os.Exit(2)
	}
	if *printMaintenanceContract {
		_, _ = fmt.Fprintln(os.Stdout, maintenanceContract)
		return
	}
	kitmemory.SetLimit(kitmemory.Agent)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runWithCoreLoadTimeout(ctx, *configPath, logger, *localControl, *coreLoadTimeout); err != nil {
		message := "startup failed"
		if validateCoreLoadTimeout(*coreLoadTimeout) != nil {
			message = "core-load timeout must be positive and at most 10m"
		}
		if migration, ok := agentconfig.RetiredSettingsMessage(err); ok {
			message = migration
		}
		_, _ = fmt.Fprintln(os.Stderr, "mister-agent: "+message)
		os.Exit(1)
	}
}
