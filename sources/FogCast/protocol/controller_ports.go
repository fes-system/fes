package protocol

// MisterShellABIID is the DE25 shell a MiSTer port runs behind. Its
// fes.gamepad is one twelve-button pad on each of the two controller ports.
const MisterShellABIID = "fes.mister-shell"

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
