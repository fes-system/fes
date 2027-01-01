//go:build linux

package tenfoot

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"golang.org/x/sys/unix"
)

type nativeInput struct {
	fd   int
	path string
	kind InputKind
	// player is this pad's controller port, or noLocalPlayer. Keyboards and
	// mice never hold one.
	player int8
	// id is the pad's PadInfo.ID.
	id string
	// yields marks a pad that gives its port to any other pad (yieldsPort).
	yields   bool
	pending  []byte
	shifts   map[uint16]bool
	commands map[uint16]Command
	axes     map[uint16]Command
	controls map[uint16]Command
	hatHeld  map[uint16]Button
	padHeld  map[padKey]remoteinput.Event
	// padSent is what each held button pressed on the port. Several buttons
	// can send one control: it goes down with the first of them and up with
	// the last.
	padSent map[Button]padKey
	// stickSent is where the machine last heard this pad's sticks are, for
	// a machine that takes them as sticks. sticksMoved marks a pad whose
	// sticks may have moved since.
	stickSent   [4]int32
	sticksMoved bool
	keysHeld    map[uint16]string
	// padDown is each of a pad's evdev keys last read as down.
	padDown map[uint16]bool
	// localKeyboardUI is used only by the opt-in delegated native keyboard
	// boundary. Ordinary input keeps its existing handling.
	localKeyboardUI *nativeKeyboardUIState
	localKeyboardID localhid.DeviceID
	mapper          *controller.Mapper
	// remap is the profile saved for this pad, applied after mapper.
	remap *inputmap.Remapper
	// device is the pad's evdev identity, and mapping the step-by-step
	// mapping its mapper reads, if any.
	device  controller.Device
	mapping string
	// learner reads the pad's raw controls while Settings › Controllers
	// maps it step by step. Nothing it reads reaches menus or a core.
	learner *controller.Learner
	// info is what Settings › Controllers shows for a real pad; its GUID is
	// empty for anything else.
	info PadInfo
	// profileGen is the App profile generation remap was read at.
	profileGen uint64
	// ledSynced and ledPlayer track the last player-port LED state pushed to sysfs.
	ledSynced bool
	ledPlayer int
	// settingsCombo enables Select+Start in menus to toggle Settings, and its
	// menu* fields track chord/unwind state while the pad isn't owned by a core.
	settingsCombo     bool
	menuSelectDown    bool
	menuSelectPending bool
	menuStartDown     bool
	menuStartPending  bool
	menuChordFired    bool
	menuDeferred      []Command
}

type nativeInputs struct {
	devices   []*nativeInput
	rejected  map[string]nativeNode
	held      map[Command]bool
	automatic bool
	label     string
	dir       string
	lastScan  time.Time
	scanEvery time.Duration
	// menuSuppressed drops held menu edges once while a local core owns
	// the pad, and once more when that core returns the menu.
	menuSuppressed bool
	// padProfile reads the profile saved for a pad's GUID. Nil reads every
	// pad as its mapping does.
	padProfile padProfileFunc
	// profileGen is the App profile generation every pad's remap is at.
	profileGen uint64
	// kindOf and openFile are nil in production. Tests substitute them
	// because a fixture node cannot answer EVIOCGBIT.
	kindOf   func(fd int) InputKind
	openFile func(path string) (int, error)
	// padID stands in for EVIOCGID where kindOf does: it gives a test pad's
	// vendor and product. Nil reads every test pad as 0000:0000.
	padID func(fd int) (vendor, product uint16)
	// padSerial stands in for EVIOCGUNIQ where kindOf does.
	padSerial func(fd int) string
	// heldKeys stands in for the EVIOCGKEY ioctl on a test mouse or pad, and
	// padAxes for EVIOCGABS on a test pad.
	heldKeys func(fd int, request uintptr, bitmap []byte) (int, error)
	padAxes  func(fd int) map[uint16]int32
	// padPlayer reads the player chosen for a pad's id, or 0. Nil keeps no
	// choices.
	padPlayer func(id string) int
	// ports are the player changes Settings › Controllers asked for.
	ports padPortRequests
	// sysClassInput overrides /sys/class/input in tests for deterministic LED checks.
	sysClassInput string
	// Nil in production until a reviewed authority/snapshot integration
	// explicitly installs the gate. A keyboard never falls back if installed.
	localKeyboardGate  *nativeKeyboardGate
	localKeyboardNewID func() (localhid.DeviceID, error)
}

// installNativeKeyboardGate is intentionally not called by production yet.
// Its future caller must first latch App v2 quarantine and prove any previous
// guest source retired. It fences event dispatch, then adopts every already-
// open keyboard; partial failure leaves the gate installed so no descriptor
// can fall back to legacy input.
func (ins *nativeInputs) installNativeKeyboardGate(g *nativeKeyboardGate) error {
	if g == nil || ins.localKeyboardGate != nil {
		return errors.New("native keyboard gate already installed or invalid")
	}
	ins.localKeyboardGate = g
	for _, in := range ins.devices {
		if in != nil && in.kind == InputKeyboard {
			if err := ins.adoptNativeKeyboard(in); err != nil {
				return err
			}
		}
	}
	return nil
}

func (ins *nativeInputs) adoptNativeKeyboard(in *nativeInput) error {
	if ins.localKeyboardGate == nil || in == nil || in.kind != InputKeyboard {
		return errors.New("invalid native keyboard gate adoption")
	}
	// Legacy repeat ownership has no per-device identity. Do not discard a
	// previously held keyboard command and leave its aggregate repeat alive;
	// activation must occur before dispatch or after proven legacy retirement.
	heldShift := false
	for _, down := range in.shifts {
		heldShift = heldShift || down
	}
	if len(in.keysHeld) != 0 || len(in.commands) != 0 || heldShift {
		ins.localKeyboardGate.fault(nativeFaultAuthority)
		return errors.New("legacy keyboard holds require retirement")
	}
	newID := ins.localKeyboardNewID
	if newID == nil {
		newID = func() (localhid.DeviceID, error) {
			var id localhid.DeviceID
			_, err := rand.Read(id[:])
			return id, err
		}
	}
	id, err := newID()
	if err != nil || id == (localhid.DeviceID{}) {
		ins.localKeyboardGate.fault(nativeFaultAuthority)
		return errors.New("native keyboard incarnation unavailable")
	}
	if err = ins.localKeyboardGate.add(id, in); err != nil {
		return err
	}
	in.localKeyboardID = id
	return nil
}

// gatedKeyboardRecord owns all keyboard records while a gate is installed.
// The bool means handled; errors must never fall back to the legacy path.
func (ins *nativeInputs) gatedKeyboardRecord(in *nativeInput, typ, code uint16, value int32, now time.Time) (bool, bool, error) {
	if ins.localKeyboardGate == nil || in.kind != InputKeyboard {
		return false, false, nil
	}
	if in.localKeyboardID == (localhid.DeviceID{}) {
		ins.localKeyboardGate.fault(nativeFaultAuthority)
		return true, false, errors.New("native keyboard is not registered")
	}
	_, quit, err := ins.localKeyboardGate.dispatch(in.localKeyboardID, typ, code, value, now)
	return true, quit, err
}

// padProfileFunc reads the profile saved for a pad's GUID: the zero
// Profile when there is none.
type padProfileFunc func(guid string) (inputmap.Profile, error)

func openNativeInputs(spec, label string, padProfile padProfileFunc) (*nativeInputs, error) {
	return openNativeInputsDir(spec, label, "/dev/input", padProfile)
}

func openNativeInputsDir(spec, label, dir string, padProfile padProfileFunc) (*nativeInputs, error) {
	var paths []string
	spec = strings.TrimSpace(spec)
	automatic := spec == "" || spec == "auto"
	switch spec {
	case "none":
		return &nativeInputs{}, nil
	case "", "auto":
		var err error
		paths, err = filepath.Glob(filepath.Join(dir, "event*"))
		if err != nil {
			return nil, err
		}
	default:
		paths = strings.Split(spec, ",")
	}
	result := &nativeInputs{
		automatic:  automatic,
		label:      label,
		dir:        dir,
		scanEvery:  time.Second,
		lastScan:   time.Now(),
		padProfile: padProfile,
	}
	for _, path := range paths {
		if err := result.openPath(nil, strings.TrimSpace(path)); err != nil {
			result.close()
			return nil, err
		}
	}
	// Automatic mode paints with whatever is plugged in, including nothing.
	// Explicit nodes are still required to open.
	if !automatic && len(result.devices) == 0 {
		return nil, fmt.Errorf("%s: no readable supported keyboard/gamepad evdev inputs (use -input none for a display-only check)", label)
	}
	return result, nil
}

func (ins *nativeInputs) openPath(app *App, path string) error {
	if ins.hasPath(path) {
		return nil
	}
	var (
		fd  int
		err error
	)
	if ins.openFile != nil {
		fd, err = ins.openFile(path)
	} else {
		fd, err = unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		if ins.automatic {
			return nil
		}
		return fmt.Errorf("%s input %s: %w", ins.label, path, err)
	}
	kind, complete := ins.deviceKind(fd)
	if ins.automatic && kind == InputNone {
		// Record the opened node, even if a replacement already has its path.
		var st unix.Stat_t
		if complete && unix.Fstat(fd, &st) == nil {
			if ins.rejected == nil {
				ins.rejected = make(map[string]nativeNode)
			}
			ins.rejected[path] = nodeIdentity(&st)
		}
		unix.Close(fd)
		return nil
	}
	in := &nativeInput{fd: fd, path: path, kind: kind, player: noLocalPlayer}
	if ins.localKeyboardGate != nil && kind == InputKeyboard {
		if err := ins.adoptNativeKeyboard(in); err != nil {
			unix.Close(fd)
			return fmt.Errorf("%s input: %w", ins.label, err)
		}
	}
	if kind == InputMouse {
		in.mapper = controller.NewMouseMapper()
	}
	if kind == InputGamepad {
		var vendor, product uint16
		if ins.kindOf == nil {
			var device controller.Device
			in.mapper, in.remap, in.mapping, device = nativeGamepadMapper(fd, ins.padProfile)
			vendor, product = device.Vendor, device.Product
			if in.mapper != nil {
				in.device = device
				in.info = PadInfo{Name: strings.TrimSpace(device.Name), GUID: device.GUID(), Vendor: vendor, Product: product,
					Family: promptFamily(device.Family()), Recognised: device.Recognised(), Bluetooth: device.Bluetooth(), Tested: device.Tested(),
					NoGuide: !in.mapper.HasGuide()}
				in.profileGen = app.PadProfileGeneration()
				if ins.padProfile != nil {
					if profile, err := ins.padProfile(in.info.GUID); err == nil {
						in.settingsCombo = padSettingsComboEnabled(in.info, profile)
					} else {
						in.settingsCombo = in.info.NoGuide
					}
				} else {
					in.settingsCombo = in.info.NoGuide
				}
			}
		} else if ins.padID != nil {
			vendor, product = ins.padID(fd)
		}
		in.yields = yieldsPort(vendor, product)
		serial := ""
		if ins.padSerial != nil {
			serial = ins.padSerial(fd)
		} else if ins.kindOf == nil {
			serial = nativeDeviceSerial(fd)
		}
		in.id = padIdentity(vendor, product, serial, in.info.GUID)
		in.info.ID = in.id
	}
	// A pad takes a controller port. So does a node named with -input that
	// the classifier could not place; automatic mode never keeps one.
	if kind == InputGamepad || kind == InputNone {
		what := "gamepad"
		if kind == InputNone {
			what = "input"
		}
		ins.devices = append(ins.devices, in)
		ins.placePad(app, in)
		if in.player == noLocalPlayer {
			fmt.Fprintf(os.Stderr, "%s: %s %s: both controller ports are taken; menu only\n", ins.label, what, path)
		} else {
			fmt.Fprintf(os.Stderr, "%s: %s %s: controller port %d\n", ins.label, what, path, in.player+1)
		}
	} else {
		ins.devices = append(ins.devices, in)
	}
	if app != nil {
		ins.publishPads(app)
		app.AttachInput(kind, fd)
	}
	return nil
}
