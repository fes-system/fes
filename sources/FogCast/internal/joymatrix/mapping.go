// Package joymatrix maps a pad onto the keyboard-matrix joystick a core
// declares with fes.joystick.keyboard-matrix.
package joymatrix

import (
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/zx81keys"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

const AxisDeadzone int16 = 8000

// InterfaceID is the optional declaration (1.0) of a core that reads a
// joystick from fes.keyboard: directions on Shift/Z/X/C and fire on V. The
// host turns pad input into those keys.
const InterfaceID = "fes.joystick.keyboard-matrix"

// Layout is the declared matrix joystick, if any.
type Layout uint8

const (
	None Layout = iota
	Joystick
)

// Declared returns the matrix joystick a package declares (any 1.x).
func Declared(interfaces []corepackage.Interface) Layout {
	for _, contract := range interfaces {
		if contract.ID == InterfaceID && contract.Major == 1 {
			return Joystick
		}
	}
	return None
}

// Maps reports whether layout turns code into a matrix key.
func (l Layout) Maps(code remoteinput.Code) bool {
	if l == None {
		return false
	}
	_, ok := ButtonKey(code)
	return ok
}

func ButtonKey(code remoteinput.Code) (remoteinput.Code, bool) {
	switch code {
	case remoteinput.ButtonDPadUp:
		return zx81keys.KeyShift, true
	case remoteinput.ButtonDPadRight:
		return zx81keys.Letter('Z'), true
	case remoteinput.ButtonDPadDown:
		return zx81keys.Letter('X'), true
	case remoteinput.ButtonDPadLeft:
		return zx81keys.Letter('C'), true
	case remoteinput.ButtonA:
		return zx81keys.Letter('V'), true
	}
	return 0, false
}

func AxisKey(code remoteinput.Code, value int16) (remoteinput.Code, bool) {
	switch code {
	case remoteinput.AxisLeftX:
		if value < -AxisDeadzone {
			return zx81keys.Letter('C'), true
		}
		if value > AxisDeadzone {
			return zx81keys.Letter('Z'), true
		}
	case remoteinput.AxisLeftY:
		if value < -AxisDeadzone {
			return zx81keys.KeyShift, true
		}
		if value > AxisDeadzone {
			return zx81keys.Letter('X'), true
		}
	}
	return 0, false
}

// Desired contains only matrix controls. Start, Select, and unrelated pad
// buttons have no keyboard meaning.
func Desired(layout Layout, snapshot remoteinput.Snapshot) map[remoteinput.Code]bool {
	desired := make(map[remoteinput.Code]bool)
	if layout == None {
		return desired
	}
	for _, code := range snapshot.Pressed {
		if !layout.Maps(code) {
			continue
		}
		if key, ok := ButtonKey(code); ok {
			desired[key] = true
		}
	}
	for code, value := range snapshot.Axes {
		if key, ok := AxisKey(code, value); ok {
			desired[key] = true
		}
	}
	return desired
}
