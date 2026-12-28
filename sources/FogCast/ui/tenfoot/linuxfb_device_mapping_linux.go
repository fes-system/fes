//go:build linux

package tenfoot

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"golang.org/x/sys/unix"
)

// The second result says whether a rejection is conclusive. Retry transient
// capability or identity failures even if the device node hasn't changed.
func nativeDeviceKind(fd int) (InputKind, bool) {
	var keys [96]byte
	const request = uintptr(0x80000000 | (96 << 16) | ('E' << 8) | 0x21)
	_, _, err := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), request, uintptr(unsafe.Pointer(&keys[0])))
	if err != 0 {
		return InputNone, false
	}
	var id [8]byte
	const idRequest = uintptr(0x80000000 | (8 << 16) | ('E' << 8) | 0x02)
	_, _, idErr := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), idRequest, uintptr(unsafe.Pointer(&id[0])))
	if idErr != 0 {
		return InputNone, false
	}
	var relative [8]byte
	const relativeRequest = uintptr(0x80000000 | (8 << 16) | ('E' << 8) | 0x22)
	_, _, relErr := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), relativeRequest, uintptr(unsafe.Pointer(&relative[0])))
	bus := binary.LittleEndian.Uint16(id[:2])
	name := nativeDeviceName(fd)
	if relErr == 0 && controller.EligibleMouse(bus, name, relative[0]&3 == 3, nativeHasKey(keys[:], 272) || nativeHasKey(keys[:], 273)) {
		return InputMouse, true
	}
	return nativeKindWithIdentity(keys[:], bus, name), relErr == 0 && name != ""
}

func nativeKindWithIdentity(keys []byte, bus uint16, name string) InputKind {
	buttons := nativeHasKey(keys, 304) || nativeHasKey(keys, 305)
	if controller.Eligible(bus, name, buttons) {
		return InputGamepad
	}
	if buttons {
		return InputNone
	}
	if bus == 6 || name == "FogCast Virtual Gamepad" {
		return InputNone
	}
	// Some physical pads expose the older BTN_TRIGGER/BTN_THUMB family but
	// lack BTN_SOUTH/EAST. Their readable, non-virtual identity is enough to
	// admit those game keys; the controller mapper identifies the layout.
	if bus != 0 && name != "" && nativeHasJoystickKeys(keys) {
		return InputGamepad
	}
	// Key capabilities can identify a keyboard without device metadata, but
	// they cannot establish a physical gamepad identity.
	if kind := nativeKindFromKeys(keys); kind == InputGamepad {
		return InputNone
	} else {
		return kind
	}
}

func nativeHasJoystickKeys(keys []byte) bool {
	for code := 288; code <= 318; code++ {
		if nativeHasKey(keys, code) {
			return true
		}
	}
	return false
}

func nativeHasKey(keys []byte, code int) bool {
	return code/8 < len(keys) && keys[code/8]&(1<<uint(code%8)) != 0
}

func nativeDeviceName(fd int) string {
	var name [256]byte
	const request = uintptr(0x80000000 | (256 << 16) | ('E' << 8) | 0x06)
	_, _, err := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), request, uintptr(unsafe.Pointer(&name[0])))
	if err != 0 {
		return ""
	}
	return strings.TrimRight(string(name[:]), "\x00")
}

// nativeDeviceSerial reads EVIOCGUNIQ: a pad's serial number or Bluetooth
// address, or empty where it reports none.
func nativeDeviceSerial(fd int) string {
	var serial [256]byte
	const request = uintptr(0x80000000 | (256 << 16) | ('E' << 8) | 0x08)
	if _, _, err := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), request, uintptr(unsafe.Pointer(&serial[0]))); err != 0 {
		return ""
	}
	return unix.ByteSliceToString(serial[:])
}

// nativeGamepadMapper gives the controller mapper the pad's identity, its
// EVIOCGBIT key/axis capabilities and the range of every reported axis. It
// also returns the pad's identity.
func nativeGamepadMapper(fd int, padProfile padProfileFunc) (*controller.Mapper, *inputmap.Remapper, string, controller.Device) {
	var id [8]byte
	const idRequest = uintptr(0x80000000 | (8 << 16) | ('E' << 8) | 0x02)
	_, _, err := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), idRequest, uintptr(unsafe.Pointer(&id[0])))
	if err != 0 {
		return nil, nil, "", controller.Device{}
	}
	device := controller.Device{
		Name:    nativeDeviceName(fd),
		Bus:     binary.LittleEndian.Uint16(id[0:2]),
		Vendor:  binary.LittleEndian.Uint16(id[2:4]),
		Product: binary.LittleEndian.Uint16(id[4:6]),
		Version: binary.LittleEndian.Uint16(id[6:8]),
		Keys:    make([]byte, 96),
		Abs:     make([]byte, 8),
		Axes:    map[uint16]controller.Range{},
	}
	const keysRequest = uintptr(0x80000000 | (96 << 16) | ('E' << 8) | 0x21)
	const absRequest = uintptr(0x80000000 | (8 << 16) | ('E' << 8) | 0x23)
	unix.Syscall(unix.SYS_IOCTL, uintptr(fd), keysRequest, uintptr(unsafe.Pointer(&device.Keys[0])))
	unix.Syscall(unix.SYS_IOCTL, uintptr(fd), absRequest, uintptr(unsafe.Pointer(&device.Abs[0])))
	for code := uint16(0); code < 64; code++ {
		if !nativeHasKey(device.Abs, int(code)) {
			continue
		}
		var info [24]byte
		request := uintptr(0x80000000|(24<<16)|('E'<<8)) | uintptr(0x40+code)
		if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), request, uintptr(unsafe.Pointer(&info[0]))); e == 0 {
			device.Axes[code] = controller.Range{Min: int32(binary.LittleEndian.Uint32(info[4:])), Max: int32(binary.LittleEndian.Uint32(info[8:]))}
		}
	}
	mapper, remap, mapping := padMapper(device, padProfile)
	return mapper, remap, mapping, device
}

// nativeAxisRest reads where each of a pad's axes is now, from EVIOCGABS.
func nativeAxisRest(fd int, device controller.Device) map[uint16]int32 {
	rest := map[uint16]int32{}
	for code := range device.Axes {
		var info [24]byte
		request := uintptr(0x80000000|(24<<16)|('E'<<8)) | uintptr(0x40+code)
		if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), request, uintptr(unsafe.Pointer(&info[0]))); e == 0 {
			rest[code] = int32(binary.LittleEndian.Uint32(info[0:]))
		}
	}
	return rest
}

// padMapper reads a pad through its mapping and the profile saved for its
// GUID, and logs the GUID a profile is saved under. It returns the
// step-by-step mapping the mapper reads, if any.
func padMapper(device controller.Device, padProfile padProfileFunc) (*controller.Mapper, *inputmap.Remapper, string) {
	guid := device.GUID()
	var (
		profile inputmap.Profile
		notes   []string
	)
	if padProfile != nil {
		var err error
		if profile, err = padProfile(guid); err != nil {
			notes = append(notes, "saved profile ignored: "+err.Error())
			profile = inputmap.Profile{}
		}
	}
	mapper, mapping, err := compilePadMapping(device, profile.Mapping)
	if err != nil {
		notes = append(notes, "saved mapping ignored: "+err.Error())
	}
	remap, err := profileRemap(profile)
	if err != nil {
		notes = append(notes, "saved profile ignored: "+err.Error())
	} else if remap != nil {
		notes = append(notes, "saved profile")
	}
	name := mapper.Mapping()
	if name == "" {
		name = "fallback layout"
	}
	if device.Tested() {
		notes = append(notes, "tested")
	}
	for _, note := range notes {
		name += "; " + note
	}
	fmt.Fprintf(os.Stderr, "tenfoot: gamepad %q %04x:%04x v%04x bus %d guid %s: %s; %s glyphs\n",
		device.Name, device.Vendor, device.Product, device.Version, device.Bus, guid, name, device.Family())
	return mapper, remap, mapping
}

// compilePadMapping reads a pad through the mapping its player made step
// by step, or through its own mapping when there is none or it does not
// compile. It returns the step-by-step mapping in use.
func compilePadMapping(device controller.Device, mapping string) (*controller.Mapper, string, error) {
	if mapping == "" {
		return controller.NewMapper(device), "", nil
	}
	mapper, err := controller.NewLearnedMapper(device, mapping)
	if err != nil {
		return controller.NewMapper(device), "", err
	}
	return mapper, mapping, nil
}

func nativeKindFromKeys(keys []byte) InputKind {
	has := func(code int) bool { return code/8 < len(keys) && keys[code/8]&(1<<uint(code%8)) != 0 }
	if has(304) || has(305) || (has(288) && has(289)) {
		return InputGamepad
	}
	if has(30) && has(44) && has(28) {
		return InputKeyboard
	}
	return InputNone
}
