package agent

import (
	"context"
	"io"
	"reflect"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/flightdiag"
	"github.com/fes-system/fes/sources/software/internal/hdmiprshell"
	"github.com/fes-system/fes/sources/software/internal/misterruntime"

	"github.com/fes-system/fes/sources/software/internal/sessiondisplayipc"
	"github.com/fes-system/fes/sources/software/protocol"
)

type Runtime interface {
	Health(string) protocol.Health
	Reconcile(context.Context) protocol.Status
	LoadDevelopmentRBF(context.Context, int64, io.Reader) (observed string, dispatchAttempted bool, apiErr *protocol.APIError)
	RecoverDevelopment(context.Context) (observed string, apiErr *protocol.APIError)
	Stop(context.Context) (string, *protocol.APIError)
}

type idleConfirmingRuntime interface {
	ConfirmIdle(context.Context) bool
}

type stopReadyRuntime interface {
	StopReady() bool
}

type ownedDevelopmentRuntime interface {
	LoadDevelopmentRBFOwned(context.Context, context.Context, context.Context, int64, io.Reader) (observed string, dispatchAttempted bool, apiErr *protocol.APIError)
}

type ownedDevelopmentRecoveryRuntime interface {
	LoadDevelopmentRBFOwnedWithRecovery(context.Context, context.Context, context.Context, int64, io.Reader) (observed, recovery string, dispatchAttempted bool, apiErr *protocol.APIError)
}

type ownedCoreRuntime interface {
	LoadCoreOwned(context.Context, context.Context, context.Context, int64, io.Reader) (misterruntime.CoreActivation, bool, *protocol.APIError)
}

type coreInspectingRuntime interface {
	InspectCore(context.Context, int64, io.Reader) (protocol.CoreInspection, *protocol.APIError)
}

type ownedStopRuntime interface {
	StopOwned(context.Context, context.Context) (observed string, apiErr *protocol.APIError)
}

type ownedStopRecoveryRuntime interface {
	StopOwnedWithRecovery(context.Context, context.Context) (observed, recovery string, apiErr *protocol.APIError)
}

// idleRecoveryRuntime programs idle again without rebooting the board.
type idleRecoveryRuntime interface {
	RecoverIdle(context.Context) (idle bool, apiErr *protocol.APIError)
}

type CoordinatorOption func(*Coordinator)

// WithOperationContext roots already-admitted runtime mutations in the agent
// process lifetime instead of the lifetime of one HTTP connection.
func WithOperationContext(ctx context.Context) CoordinatorOption {
	return func(coordinator *Coordinator) {
		if ctx != nil {
			coordinator.operationContext = ctx
		}
	}
}

func WithEventSink(sink flightdiag.Sink) CoordinatorOption {
	return func(coordinator *Coordinator) { coordinator.events = sink }
}

// WithCoreLoadTimeout allows package admission, including target-side ROM
// composition, to have a longer observation budget than raw-RBF diagnostics.
func WithCoreLoadTimeout(timeout time.Duration) CoordinatorOption {
	return func(coordinator *Coordinator) {
		if timeout > 0 {
			coordinator.coreLoadTimeout = timeout
		}
	}
}

// WithArtifacts attaches the sealed target identity reported on Health.
func WithArtifacts(artifacts *protocol.Artifacts) CoordinatorOption {
	return func(coordinator *Coordinator) {
		coordinator.artifacts = cloneArtifacts(artifacts)
	}
}

// WithSessionDisplayIPC connects the existing target transition to the local
// launcher's display ownership. An empty socket leaves the existing direct path.
func WithSessionDisplayIPC(launcherSocket, targetID string) CoordinatorOption {
	return func(coordinator *Coordinator) {
		coordinator.launcherDisplaySocket = launcherSocket
		coordinator.launcherDisplayTargetID = targetID
	}
}

// WithKitReboot attaches the idle-kit reboot validation and execution hooks.
func WithKitReboot(prepare, run func(context.Context) error) CoordinatorOption {
	return func(coordinator *Coordinator) {
		coordinator.kitRebootPrepare = prepare
		coordinator.kitRebootRun = run
	}
}

// WithKitShutdown attaches the idle-kit shutdown validation and execution hooks.
func WithKitShutdown(prepare, run func(context.Context) error) CoordinatorOption {
	return func(coordinator *Coordinator) {
		coordinator.kitShutdownPrepare = prepare
		coordinator.kitShutdownRun = run
	}
}

const defaultReadWaitTimeout = 2 * time.Second

type Coordinator struct {
	directMedia              sessiondisplayipc.DirectMedia // owned by the exclusive transition slot
	captureMu                sync.Mutex
	capture                  *nativeCaptureSession
	runtime                  Runtime
	operationContext         context.Context
	launchTimeout            time.Duration
	coreLoadTimeout          time.Duration
	stopTimeout              time.Duration
	readWaitTimeout          time.Duration
	mu                       sync.RWMutex
	transitionActive         bool
	readActive               bool
	readDone                 chan struct{}
	transitionEpoch          uint64
	transitionEpochExhausted bool
	status                   protocol.Status
	hdmiPrShellStore         *hdmiprshell.Store
	hdmiPrShellVerifyOpts    hdmiprshell.VerifyOptions
	hdmiPrShellActive        bool
	hdmiPrShellActivePkg     string
	updateBlocked            bool
	events                   flightdiag.Sink
	artifacts                *protocol.Artifacts
	launcherDisplaySocket    string
	launcherDisplayTargetID  string
	kitRebootPrepare         func(context.Context) error
	kitRebootRun             func(context.Context) error
	kitShutdownPrepare       func(context.Context) error
	kitShutdownRun           func(context.Context) error
}

func (c *Coordinator) record(kind, severity string, detail map[string]any) {
	if c.events == nil {
		return
	}
	c.events.Append(flightdiag.Event{
		Layer:    flightdiag.LayerRuntime,
		Kind:     kind,
		Severity: severity,
		Detail:   detail,
	})
}

func New(runtime Runtime, launchTimeout, stopTimeout time.Duration, options ...CoordinatorOption) *Coordinator {
	coordinator := &Coordinator{
		runtime:          runtime,
		operationContext: context.Background(),
		launchTimeout:    launchTimeout,
		coreLoadTimeout:  launchTimeout,
		stopTimeout:      stopTimeout,
		readWaitTimeout:  defaultReadWaitTimeout,
		status:           protocol.Status{State: protocol.StateIdle},
	}
	for _, option := range options {
		if option != nil {
			option(coordinator)
		}
	}
	return coordinator
}

func (c *Coordinator) begin() bool {
	return c.beginContext(context.Background())
}

// beginContext reserves the exclusive transition slot immediately so no new
// read-only runtime access can start, then waits briefly for any single
// in-flight read to release the runtime before returning.
func (c *Coordinator) beginContext(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if c.transitionActive {
		c.mu.Unlock()
		return false
	}
	c.transitionActive = true
	if c.transitionEpoch == ^uint64(0) {
		c.transitionEpochExhausted = true
	} else {
		c.transitionEpoch++
	}
	wait := c.readDone
	timeout := c.readWaitTimeout
	c.mu.Unlock()
	if wait == nil {
		return true
	}
	if timeout <= 0 {
		timeout = defaultReadWaitTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-wait:
		return true
	case <-ctx.Done():
		c.end()
		return false
	case <-timer.C:
		c.end()
		return false
	}
}

func (c *Coordinator) end() {
	c.mu.Lock()
	c.transitionActive = false
	c.mu.Unlock()
}

// beginRead reserves the read-only runtime hold without taking the transition
// slot. Reads yield immediately to any active or waiting transition, and
// serialize against one another briefly so libmister-runtime's exclusive busy_
// flag never rejects concurrent shelf polls.
func (c *Coordinator) beginRead(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	var timer *time.Timer
	for {
		c.mu.Lock()
		if c.transitionActive {
			c.mu.Unlock()
			if timer != nil {
				timer.Stop()
			}
			return false
		}
		if !c.readActive {
			c.readActive = true
			c.readDone = make(chan struct{})
			c.mu.Unlock()
			if timer != nil {
				timer.Stop()
			}
			return true
		}
		wait := c.readDone
		timeout := c.readWaitTimeout
		c.mu.Unlock()
		if timer == nil {
			if timeout <= 0 {
				timeout = defaultReadWaitTimeout
			}
			timer = time.NewTimer(timeout)
		}
		select {
		case <-wait:
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
			return false
		}
	}
}

func (c *Coordinator) endRead() {
	c.mu.Lock()
	done := c.readDone
	c.readActive = false
	c.readDone = nil
	c.mu.Unlock()
	if done != nil {
		close(done)
	}
}

func (c *Coordinator) set(status protocol.Status) {
	c.mu.Lock()
	c.status = cloneStatus(status)
	if status.State == protocol.StateActive && status.CorePackage != nil &&
		status.CorePackage.ProgrammingProfile == "de25-hdmi-pr-shell-v1" {
		c.hdmiPrShellActive = true
		if status.CorePackage.PackageID != "" {
			c.hdmiPrShellActivePkg = status.CorePackage.PackageID
		}
	}
	c.mu.Unlock()
}

func (c *Coordinator) Status() protocol.Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneStatus(c.status)
}

type runtimeStatusObserver interface {
	ObserveRuntimeStatus(context.Context) (protocol.Status, error)
}

type capabilitiesRuntime interface {
	Capabilities(context.Context) (protocol.TargetCapabilities, *protocol.APIError)
}

// Capabilities queries the runtime's live board and contract capabilities under
// a bounded read hold so concurrent core transitions cannot race it.
func (c *Coordinator) Capabilities(ctx context.Context) (protocol.TargetCapabilities, *protocol.APIError) {
	if !c.beginRead(ctx) {
		if ctx != nil && ctx.Err() != nil {
			return protocol.TargetCapabilities{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target status is unavailable"}
		}
		return protocol.TargetCapabilities{}, &protocol.APIError{Code: protocol.CodeBusy, Message: "another launch or stop transition is running"}
	}
	defer c.endRead()
	capRT, ok := c.runtime.(capabilitiesRuntime)
	if !ok {
		return protocol.TargetCapabilities{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "target capabilities are unavailable"}
	}
	return capRT.Capabilities(ctx)
}

// StatusWithRuntimeInput publishes the input identity only from a fresh,
// bounded observation while no coordinator transition is in flight. It does
// not reserve the transition slot or delay controls. An epoch detects even a
// completed transition that starts and ends during the observation. It
// never replaces cached session identity with an unrelated runtime result.
func (c *Coordinator) StatusWithRuntimeInput(ctx context.Context) protocol.Status {
	c.mu.RLock()
	status := cloneStatus(c.status)
	epoch, transitioning := c.transitionEpoch, c.transitionActive || c.transitionEpochExhausted
	c.mu.RUnlock()
	status.RuntimeInput = nil
	// A local dreamcast-launch can run while the agent still has idle
	// cached. Read the fault even then, without adopting a local session.
	dreamcast := status.CorePackage != nil && status.CorePackage.ProgrammingProfile == "de25-linux-dreamcast-v1"
	previousFault := status.LastError != nil && status.LastError.Code == protocol.CodeDreamcastMemoryFault
	local := status.State == protocol.StateIdle || previousFault ||
		(status.State == protocol.StateFailed && status.CorePackage == nil && status.LastError != nil && status.LastError.Code == protocol.CodeMiSTerUnavailable)
	if ctx == nil || transitioning || (status.State != protocol.StateActive && !local) {
		return status
	}
	observer, ok := c.runtime.(runtimeStatusObserver)
	if !ok {
		return status
	}
	bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	live, err := observer.ObserveRuntimeStatus(bounded)
	c.mu.RLock()
	current := cloneStatus(c.status)
	transitioned := c.transitionEpochExhausted || c.transitionEpoch != epoch || c.transitionActive
	c.mu.RUnlock()
	current.RuntimeInput = nil
	if transitioned || !reflect.DeepEqual(status, current) {
		return current
	}
	if err != nil || bounded.Err() != nil {
		return status
	}
	if live.LastError != nil && live.LastError.Code == protocol.CodeDreamcastMemoryFault && (local || dreamcast) {
		return live
	}
	if live.State == protocol.StateIdle && (previousFault || dreamcast) {
		return protocol.Status{State: protocol.StateIdle}
	}
	if previousFault && live.State == protocol.StateActive && status.State == protocol.StateIdle {
		status.LastError = nil
	}
	identity := live.RuntimeInput
	if status.State != protocol.StateActive || live.State != protocol.StateActive || identity == nil || identity.Validate() != nil {
		return status
	}
	if (identity.Kind == protocol.RuntimeInputDescribed && status.CorePackage != nil && status.CorePackage.PackageID == identity.PackageID && status.CorePackage.Generation == identity.Generation) ||
		(identity.Kind == protocol.RuntimeInputDevelopment && status.Development && status.CorePackage == nil) {
		copy := *identity
		status.RuntimeInput = &copy
	}
	return status
}

func (c *Coordinator) Health(version string) protocol.Health {
	health := c.runtime.Health(version)
	c.mu.RLock()
	blocked := c.updateBlocked
	artifacts := cloneArtifacts(c.artifacts)
	c.mu.RUnlock()
	if artifacts != nil {
		health.Artifacts = artifacts
	}
	if blocked {
		health.Ready = false
	}
	status := c.Status()
	if status.State == protocol.StateFailed {
		if runtime, ok := c.runtime.(idleConfirmingRuntime); ok {
			// Startup reconciliation can race a temporarily unavailable local
			// runtime socket. A later health probe must be allowed to recover,
			// but only after independently confirming physical idle.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			idle := runtime.ConfirmIdle(ctx)
			cancel()
			if idle {
				c.mu.Lock()
				if c.status.State == protocol.StateFailed {
					c.status = protocol.Status{State: protocol.StateIdle}
				}
				health.Ready = !c.updateBlocked
				c.mu.Unlock()
			} else {
				health.Ready = false
			}
		} else if status.LastError != nil && status.LastError.Code == protocol.CodeMiSTerUnavailable {
			health.Ready = false
		}
	}
	return health
}

func cloneArtifacts(artifacts *protocol.Artifacts) *protocol.Artifacts {
	if artifacts == nil {
		return nil
	}
	copy := *artifacts
	if artifacts.Cores != nil {
		copy.Cores = make(map[string]string, len(artifacts.Cores))
		for system, digest := range artifacts.Cores {
			copy.Cores[system] = digest
		}
	}
	return &copy
}
