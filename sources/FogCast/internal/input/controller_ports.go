package input

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/internal/joymatrix"
	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/internal/playhid"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// ControllerBinding is observed from the runtime while the input lifecycle
// excludes core replacement. Every write retains this exact identity.
type ControllerBinding struct {
	PackageID  string
	Generation uint64
	Keypad     bool
	// Shoulders: the core's pads also have X, Y, L and R.
	Shoulders bool
	// Analog: the core declares fes.gamepad.analog. Its pads also have L2, R2,
	// L3, R3 and both sticks, and the left stick no longer presses the D-pad.
	Analog bool
}

// CoreObservation is what mister-agent can learn from the runtime without a
// host session: whether a core is bound, whether it wants the keyboard matrix,
// and the controller-port identity when that contract is active.
type CoreObservation struct {
	Active   bool
	Keyboard bool
	CoreID   string
	// Matrix is the keyboard-matrix joystick the active package declares.
	Matrix joymatrix.Layout
	// RuntimeInstance is the validated authority observed with this core.
	RuntimeInstance string
	// IdleConfirmed requires an explicit successful idle runtime response;
	// absence of an active binding alone is not retirement evidence.
	IdleConfirmed bool
	PackageID     string
	// Generation distinguishes a reload of the same matrix core.
	Generation uint64
	// KeyboardHID names the generation when fes.keyboard.hid 1.0 is active.
	KeyboardHID *KeyboardHIDBinding
	Mouse       *MouseBinding
	Binding     *ControllerBinding
}

type ControllerPoster func(context.Context, string, uint64, uint8, uint16, uint16) error

// AnalogControllerPoster posts a snapshot with sticks for an Analog binding:
// sixteen buttons and the axes left X, left Y, right X, right Y.
type AnalogControllerPoster func(context.Context, string, uint64, uint8, uint16, [4]int16) error

type portLevel struct {
	buttons uint16
	keypad  uint16
	axes    [4]int16
	known   bool
}

type controllerPortsSink struct {
	mu          sync.Mutex
	publishOnce sync.Once
	publish     sync.Cond
	fallback    bridge.Sink
	poster      ControllerPoster
	analog      AnalogControllerPoster
	binding     *ControllerBinding
	sources     [sourceCount]remoteinput.State
	localClaim  [controllerPortCount]bool
	level       [controllerPortCount]portLevel
	dirty       [controllerPortCount]bool
	// publishSeq is the newest set_controller decision for a port.
	// inflight counts poster calls that have not rejoined mu.
	// haltPublish rejects new posts while ReleaseAll neutralizes.
	publishSeq  [controllerPortCount]uint64
	inflight    [controllerPortCount]int
	haltPublish bool
	keyboard    bool
	coreID      string
	matrix      joymatrix.Layout
	localMatrix remoteinput.State
	localKeys   map[remoteinput.Code]bool
	// A disconnected raw pad reader cannot prove that a held control was
	// released. Those mapped keys stay quarantined until authoritative source
	// recovery exists; unrelated keys and no-held disconnects remain usable.
	localMatrixOrphans   map[remoteinput.Code]bool
	departurePending     bool
	departurePlayer      uint8
	departureCore        string
	departureGeneration  uint64
	departureBinding     *MatrixBinding
	departureWitness     *localhid.MatrixWitness
	pendingMatrixNeutral bool
	// localMatrixUnconfirmed means a pad-to-matrix post returned an error
	// after the sink had already taken that state. localKeys can no longer
	// describe the runtime, so the next publish sends the full desired matrix.
	localMatrixUnconfirmed bool
	coreGeneration         uint64
	keyboardHID            bool
	hidBinding             *KeyboardHIDBinding
	matrixBinding          *MatrixBinding
	coreActive             bool
	observed               bool
	observedAt             time.Time
	displayFocused         bool
	displayFocusEpoch      uint64
	keys                   *KeyboardSink
	hid                    *keyboardHIDSink
	mouse                  *mouseSink
	pads                   *padMerge
}

func (s *controllerPortsSink) bind(binding *ControllerBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if binding != nil && s.binding != nil && sameBinding(s.binding, binding) {
		return nil
	}
	if s.dirty[0] || s.dirty[1] {
		return errors.New("controller state needs release")
	}
	if binding != nil {
		if binding.PackageID == "" || binding.Generation == 0 || s.poster == nil {
			return errors.New("invalid controller binding")
		}
		copy := *binding
		binding = &copy
	}
	s.binding = binding
	s.resetSourcesLocked()
	return nil
}

func sameBinding(left, right *ControllerBinding) bool {
	return left.PackageID == right.PackageID && left.Generation == right.Generation && left.Keypad == right.Keypad && left.Shoulders == right.Shoulders && left.Analog == right.Analog
}

func (s *controllerPortsSink) setObservation(obs CoreObservation) {
	_ = s.setObservationContext(context.Background(), obs)
}

func (s *controllerPortsSink) setObservationContext(ctx context.Context, obs CoreObservation) error {
	return s.updateObservationContext(ctx, obs, true)
}

func (s *controllerPortsSink) invalidateObservationContext(ctx context.Context) error {
	return s.updateObservationContext(ctx, CoreObservation{}, false)
}

func (s *controllerPortsSink) updateObservationContext(ctx context.Context, obs CoreObservation, confirmed bool) error {
	if err := lockInputMutex(ctx, &s.mu); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if s.mouse != nil {
		if err := s.mouse.bindContext(ctx, obs.Mouse); err != nil {
			return err
		}
	}
	// An unconfirmed probe has not shown that this generation ended. Keep the
	// HID binding and its held keys. deliverLocal posts a kit-local release
	// for that generation anyway; a press stays gated until a probe confirms it.
	if confirmed && s.hid != nil && !sameHIDBinding(s.hidBinding, obs.KeyboardHID) {
		if err := s.hid.bindContext(ctx, obs.KeyboardHID); err != nil {
			return err
		}
		s.hidBinding = nil
		if obs.KeyboardHID != nil {
			copy := *obs.KeyboardHID
			s.hidBinding = &copy
		}
	}
	sameMatrixCore := obs.Active && obs.Keyboard && obs.CoreID == s.coreID && obs.Matrix == s.matrix && obs.Generation == s.coreGeneration
	if confirmed && s.keys != nil {
		var next *MatrixBinding
		if obs.Active && obs.Keyboard && obs.RuntimeInstance != "" && obs.Generation != 0 {
			next = &MatrixBinding{RuntimeInstance: obs.RuntimeInstance, PackageID: obs.PackageID, Generation: obs.Generation}
		}
		idle := obs.IdleConfirmed && !obs.Active && obs.Generation == 0 && obs.PackageID == ""
		active := obs.Active && !obs.IdleConfirmed && obs.Generation != 0
		oldRetired := s.matrixBinding != nil && validObservedMatrixInstance(obs.RuntimeInstance) &&
			(idle || active && (obs.RuntimeInstance != s.matrixBinding.RuntimeInstance || obs.Generation != s.matrixBinding.Generation || obs.PackageID != s.matrixBinding.PackageID))
		updateBinding := next != nil || oldRetired
		if err := s.keys.bindContext(ctx, next, oldRetired, updateBinding, !sameMatrixCore); err != nil {
			s.observed = false
			return err
		}
		if updateBinding {
			s.matrixBinding = next
		}
	}
	if (len(s.localKeys) != 0 || len(s.localMatrixKeysLocked()) != 0 || s.pendingMatrixNeutral) &&
		(!confirmed || !sameMatrixCore || s.pendingMatrixNeutral) {
		// Stop replaying old pad holds as soon as observation becomes uncertain.
		// A failed neutral post still needs retry on the same observed core.
		if (!confirmed || sameMatrixCore) && s.keys != nil {
			s.pendingMatrixNeutral = true
			if err := s.keys.releaseSourceContext(ctx, sourceLocalMatrix); err != nil {
				s.observed = false
				return err
			}
		}
		if confirmed && obs.Active && obs.Keyboard && s.keys != nil {
			desired := s.localMatrixKeysLocked()
			if err := s.keys.suppressMappedKeys(ctx, desired); err != nil {
				s.observed = false
				return err
			}
			s.localKeys = desired
		}
		s.pendingMatrixNeutral = false
		s.localMatrixUnconfirmed = false
	}
	if confirmed {
		s.keyboard = obs.Keyboard
		s.coreID = obs.CoreID
		s.matrix = obs.Matrix
		s.coreGeneration = obs.Generation
		s.keyboardHID = obs.KeyboardHID != nil && s.hid != nil
	}
	s.coreActive = obs.Active
	// A negative result can still be cached once no neutral write is pending.
	// Failed neutral writes return above with the cache invalidated.
	s.observed = true
	s.observedAt = time.Now()
	return nil
}

func sameHIDBinding(left, right *KeyboardHIDBinding) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func sameMatrixBinding(left, right *MatrixBinding) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

// retainedHIDRelease is a key-up for a generation an unconfirmed probe kept.
// Confirmed idle and replacement clear the binding, so the release is not
// applied to the next core. Presses are not retained.
func (s *controllerPortsSink) retainedHIDRelease(f protocol.InputFrame) bool {
	if s == nil || f.Action != uint8(remoteinput.ActionRelease) || !keyboardFrame(f) {
		return false
	}
	if _, ok := hidkeys.Usage(remoteinput.Code(f.Code)); !ok {
		if _, ok := hidkeys.FromLegacy(remoteinput.Code(f.Code)); !ok {
			return false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keyboardHID && s.hidBinding != nil && s.hid != nil
}

// keyboardModeLocked selects the keyboard shaping from the observed contract.
func (s *controllerPortsSink) keyboardModeLocked() playhid.KeyboardMode {
	switch {
	case s.keyboardHID:
		return playhid.HIDKeys
	case s.keyboard:
		return playhid.MatrixKeys
	default:
		return playhid.NativeKeys
	}
}

func (s *controllerPortsSink) hasBinding() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.binding != nil
}

// replayUnconfirmedHID posts the HID union when its last write failed, for
// the generation this sink still holds. The controller-port lock is not held
// across the runtime write. A nil binding or a generation that no longer
// matches is left for a confirming observation.
func (s *controllerPortsSink) replayUnconfirmedHID(ctx context.Context) error {
	if s == nil || s.hid == nil {
		return nil
	}
	s.mu.Lock()
	binding := s.hidBinding
	var copied KeyboardHIDBinding
	if binding != nil {
		copied = *binding
	}
	hid := s.hid
	s.mu.Unlock()
	if binding == nil {
		return nil
	}
	return hid.replayUnconfirmed(ctx, &copied)
}

func (s *controllerPortsSink) cachedObservation() (active, fresh bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.coreActive, s.observed && time.Since(s.observedAt) < localCoreObserveTTL
}

func (s *controllerPortsSink) resetSourcesLocked() {
	s.sources[sourceRemote].ReleaseAll()
	s.sources[sourceLocal].ReleaseAll()
	s.localClaim = [controllerPortCount]bool{}
	s.level = [controllerPortCount]portLevel{}
}
