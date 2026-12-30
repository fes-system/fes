package protocol

// MisterShellABIID is the DE25 shell a MiSTer port runs behind. Its
// fes.gamepad is one twelve-button pad on each of the two controller ports.
const MisterShellABIID = "fes.mister-shell"

// GamepadAnalogInterfaceID is what a MiSTer port declares to take a pad with
// its sticks: both sticks as axes and L2, R2, L3 and R3 beside the twelve
// buttons. Without it the left stick presses the D-pad.
const GamepadAnalogInterfaceID = "fes.gamepad.analog"

// IsGamepad reports whether this active interface sets the session's Gamepad
// flag. ControllerPorts separately determines how to deliver the buttons.
func (i RuntimeInterface) IsGamepad() bool {
	if i.ID == "fes.gamepad" || i.ID == "fes.gamepad.ports" {
		return i.Major == 1 && i.Minor == 0
	}
	return i == RuntimeInterface(CoreInputGamepadInterface())
}

// GamepadAnalog reports whether the running core takes a pad with its sticks.
func GamepadAnalog(core *CorePackageStatus) bool {
	if core == nil || core.ABI.ID != MisterShellABIID {
		return false
	}
	for _, contract := range core.ActiveInterfaces {
		if contract.ID == GamepadAnalogInterfaceID && contract.Major == 1 && contract.Minor == 0 {
			return true
		}
	}
	return false
}

// ControllerPorts reports only exact negotiated controller contracts.
func ControllerPorts(core *CorePackageStatus) (ports, keypad bool) {
	if core == nil {
		return
	}
	for _, contract := range core.ActiveInterfaces {
		if contract.Major != 1 || contract.Minor != 0 {
			continue
		}
		switch contract.ID {
		case "fes.gamepad.ports", "fes.input.gamepad":
			ports = true
		case "fes.gamepad":
			ports = ports || core.ABI.ID == MisterShellABIID
		case "fes.keypad.ports", "fes.input.keypad":
			keypad = true
		}
	}
	return ports, ports && keypad
}
