// Package input owns target-side remote-input leases and streams.
package input

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/protocol"
)

const streamDialTimeout = 2 * time.Second

type Spec struct {
	NDSTouch *protocol.RuntimeInputIdentity
	Session  uint64
	Token    []byte
	Core     string
	// ExecutionGeneration is internal target authority, never supplied in the
	// attach body. The guarded request context selects it.
	ExecutionGeneration string
}

type Controller interface {
	Attach(context.Context, Spec) error
	Detach(context.Context, uint64) error
	OpenStream(context.Context, uint64) (net.Conn, error)
	Close() error
}

type TargetController struct {
	lifecycle         sync.Mutex
	transitionPending atomic.Int32
	transitionEpoch   atomic.Uint64
	mu                sync.Mutex
	active            *lease
	listenAddress     string
	listen            func(network, address string) (net.Listener, error)
	uinputPath        string
	persistent        bridge.Sink
	keyboard          *KeyboardSink
	ports             *controllerPortsSink
	portsBinding      func(context.Context) (*ControllerBinding, error)
	observe           func(context.Context) (CoreObservation, error)
	mediaUncertainty  func(context.Context) (localhid.MatrixMediaWitness, bool, error)
	mediaRetirer      func(context.Context, localhid.MatrixMediaRetirement) error
	mediaNeutral      func(context.Context, localhid.MatrixMediaNeutral) error
	matrixAdmission   func(context.Context, string, string, uint64, func(context.Context) error) error
	needsRelease        bool
	unrecoveredCloseErr error
	closed              bool
	localMu           sync.Mutex
	localLn           net.Listener
	localStarting     bool
	localConn         net.Conn
	localPath         string
	localClosed       bool
	localDrops        atomic.Uint64
	// Once v2 is attempted, raw keyboard stays fenced across connections
	// until an acknowledged physical-state handoff is implemented.
	localV2Guard atomic.Bool
	// Disabled until the native sender and startup recovery path are ready.
	localRecoveryEnabled atomic.Bool
	// Protected by localMu. Once serving starts the selected mode cannot change.
	localRecoveryFrozen bool
	localReported       uint64
	localWarning        time.Time
	localLeases         *kitlease.Manager
	localKeyboardGrant  *localKeyboardGrant
	pending             *lease
	closeOnce           sync.Once
	closeErr            error
	localInstanceOnce   sync.Once
	localInstance       string
	localInstanceErr    error
	localEntropy        io.Reader
	localRecoveryMu     sync.Mutex
	localRecoverySeen   bool
	localRecoveryReady  bool
	localRecoveryStart  MatrixBinding
	localTargetID          string
	localBootID            string
	localQueueLease        string
	localQueueEpochs       map[string]uint64
	onLocalLifecycleLocked func()
}

// EnableLocalInputRecovery selects the acknowledged local input path before
// the listener starts. The sender, target identity and physical-state handoff
// must be configured separately; missing prerequisites remain unavailable. No
// production caller enables this while that integration is incomplete.
func (c *TargetController) EnableLocalInputRecovery() error {
	if c == nil {
		return errors.New("input controller is closed")
	}
	c.localMu.Lock()
	defer c.localMu.Unlock()
	if c.localClosed || c.localStarting || c.localLn != nil || c.localRecoveryFrozen {
		return errors.New("local input listener has started or closed")
	}
	c.localRecoveryEnabled.Store(true)
	return nil
}

// reserveLocalQueue tombstones each accepted publisher/epoch within the
// validated execution lease. A failed BEGIN consumes its epoch as well.
func (c *TargetController) reserveLocalQueue(leaseGeneration, publisher string, epoch uint64) bool {
	if !localIdentity.MatchString(leaseGeneration) || !validObservedMatrixInstance(publisher) || epoch == 0 || epoch == ^uint64(0) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.localQueueLease != leaseGeneration {
		c.localQueueLease = leaseGeneration
		c.localQueueEpochs = make(map[string]uint64)
	}
	old, exists := c.localQueueEpochs[publisher]
	if (exists && epoch <= old) || (!exists && len(c.localQueueEpochs) >= 1024) {
		return false
	}
	c.localQueueEpochs[publisher] = epoch
	return true
}

// SetLocalTargetIdentity installs the immutable configured target and boot
// identity before local recovery is exposed. Missing or changed identity fails
// closed for v2 recovery without affecting menu or Stop.
func (c *TargetController) SetLocalTargetIdentity(targetID, bootID string) error {
	if c == nil || !localhid.ValidRecoveryIdentity(targetID) || !localhid.ValidRecoveryIdentity(bootID) {
		return errLocalRecoveryPending
	}
	c.localRecoveryMu.Lock()
	defer c.localRecoveryMu.Unlock()
	if c.localTargetID != "" && (c.localTargetID != targetID || c.localBootID != bootID) {
		return errLocalRecoveryPending
	}
	c.localTargetID, c.localBootID = targetID, bootID
	return nil
}

// LocalAgentInstance names this input authority, not the boot or runtime. A
// new controller gets a fresh value; entropy failure never invents an identity.
func (c *TargetController) LocalAgentInstance() (string, error) {
	if c == nil {
		return "", errors.New("input controller is closed")
	}
	c.localInstanceOnce.Do(func() {
		source := c.localEntropy
		if source == nil {
			source = rand.Reader
		}
		var value [16]byte
		if _, err := io.ReadFull(source, value[:]); err != nil {
			c.localInstanceErr = err
			return
		}
		if value == ([16]byte{}) {
			c.localInstanceErr = errors.New("invalid input authority identity")
			return
		}
		c.localInstance = hex.EncodeToString(value[:])
	})
	return c.localInstance, c.localInstanceErr
}

// SetLocalLeaseManager supplies the authority for generation-bound physical
// input received from the kit's root-only local socket. Configure it before
// starting the listener.
func (c *TargetController) SetLocalLeaseManager(leases *kitlease.Manager) {
	if c != nil {
		c.localLeases = leases
	}
}

type lease struct {
	ndsTouch            protocol.RuntimeInputIdentity
	session             uint64
	token               []byte
	core                string
	server              *bridge.Server
	cancel              context.CancelFunc
	executionGeneration string
	keyboardBinding     *KeyboardHIDBinding
	// lifetime is the admitting execution lease's lifetime. The bridge is
	// cancelled when that lease is revoked, independently of the request.
	lifetime context.Context
}

type localKeyboardGrant struct {
	executionGeneration string
	binding             KeyboardHIDBinding
}

func NewTargetController() *TargetController {
	return NewTargetControllerWithConfig("127.0.0.1:18183", "/dev/uinput")
}

func NewTargetControllerWithConfig(listenAddress, uinputPath string) *TargetController {
	if listenAddress == "" {
		listenAddress = "127.0.0.1:18183"
	}
	if uinputPath == "" {
		uinputPath = "/dev/uinput"
	}
	return &TargetController{listenAddress: listenAddress, uinputPath: uinputPath}
}

func NewNativeTargetControllerWithConfig(listenAddress, uinputPath string) (*TargetController, error) {
	pads, err := bridge.CreateUInputGamepad(uinputPath)
	if err != nil {
		return nil, err
	}
	keys := NewKeyboardSink()
	merged := newPadMerge(pads)
	ports := &controllerPortsSink{fallback: muxSink{keys: keys, pads: merged}, keys: keys, hid: &keyboardHIDSink{}, mouse: &mouseSink{}, pads: merged}
	controller := newTargetControllerWithSink(listenAddress, ports)
	controller.ports = ports
	controller.keyboard = keys
	return controller, nil
}

func (c *TargetController) ConfigureControllerPorts(binding func(context.Context) (*ControllerBinding, error), poster ControllerPoster) {
	if c == nil || c.ports == nil {
		return
	}
	c.portsBinding = binding
	c.ports.poster = poster
}

// ObserveCore stores the runtime read used by Attach and the kit-local feed.
// It does not require a host input lease.
func (c *TargetController) ObserveCore(observe func(context.Context) (CoreObservation, error)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.observe = observe
	c.mu.Unlock()
}

// SetAnalogControllerPoster wires set_controller with sticks for a core that
// declares fes.gamepad.analog. Without it such a core gets plain snapshots.
func (c *TargetController) SetAnalogControllerPoster(poster AnalogControllerPoster) {
	if c == nil || c.ports == nil {
		return
	}
	c.ports.mu.Lock()
	defer c.ports.mu.Unlock()
	c.ports.analog = poster
}

// SetKeyboardHIDPoster wires set_keyboard_hid for fes.keyboard.hid sessions.
func (c *TargetController) SetKeyboardHIDPoster(poster KeyboardHIDPoster) {
	if c == nil || c.ports == nil || c.ports.hid == nil {
		return
	}
	c.ports.hid.setPoster(poster)
}

func (c *TargetController) SetMousePoster(poster MousePoster) {
	if c == nil || c.ports == nil || c.ports.mouse == nil {
		return
	}
	c.ports.mouse.mu.Lock()
	defer c.ports.mouse.mu.Unlock()
	c.ports.mouse.poster = poster
}

func (c *TargetController) SetKeyboardPoster(poster MatrixPoster) {
	if c == nil || c.keyboard == nil {
		return
	}
	c.keyboard.SetPoster(poster)
}

func (c *TargetController) SetKeyboardRetirer(retirer MatrixRetirer) {
	if c == nil || c.keyboard == nil {
		return
	}
	c.keyboard.SetRetirer(retirer)
}

func (c *TargetController) SetKeyboardMatrixAdmission(admit func(context.Context, string, string, uint64, func(context.Context) error) error) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.matrixAdmission = admit
}

func (c *TargetController) SetKeyboardMediaRetirement(query func(context.Context) (localhid.MatrixMediaWitness, bool, error), retire func(context.Context, localhid.MatrixMediaRetirement) error, neutral func(context.Context, localhid.MatrixMediaNeutral) error) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mediaUncertainty, c.mediaRetirer, c.mediaNeutral = query, retire, neutral
}

// retireMediaObserved is called under lifecycle. The witness is captured
// before a fresh observation and matched again by the adapter under its lock.
func retireMediaObserved(ctx context.Context, observe func(context.Context) (CoreObservation, error), query func(context.Context) (localhid.MatrixMediaWitness, bool, error), retire func(context.Context, localhid.MatrixMediaRetirement) error, validate func(context.Context) error) error {
	if query == nil || retire == nil {
		return nil
	}
	witness, pending, err := query(ctx)
	if err != nil || !pending {
		return err
	}
	if observe == nil {
		return errMatrixUnconfirmed
	}
	probe, cancel := context.WithTimeout(ctx, localCoreObserveTimeout)
	obs, err := observe(probe)
	if err == nil {
		err = probe.Err()
	}
	cancel()
	if err != nil {
		return err
	}
	if !matrixObservationRetires(obs, witness.RuntimeInstance, witness.PackageID, witness.Generation) {
		return errMatrixUnconfirmed
	}
	return retire(ctx, localhid.MatrixMediaRetirement{RetireOf: witness,
		ObservedRuntimeInstance: obs.RuntimeInstance, ObservedPackageID: obs.PackageID,
		ObservedGeneration: obs.Generation, Idle: obs.IdleConfirmed, Validate: validate})
}

func newTargetControllerWithSink(listenAddress string, sink bridge.Sink) *TargetController {
	if listenAddress == "" {
		listenAddress = "127.0.0.1:18183"
	}
	return &TargetController{listenAddress: listenAddress, persistent: sink}
}

func validCore(core string) bool {
	if core == "" || len(core) > 128 {
		return false
	}
	for _, char := range core {
		if char < 0x20 || char == 0x7f || char == '/' || char == '\\' {
			return false
		}
	}
	return true
}

var _ Controller = (*TargetController)(nil)
