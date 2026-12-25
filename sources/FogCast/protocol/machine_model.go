package protocol

import (
	"fmt"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

// MachineModelSettingsHeader carries a fes.machine.model settings update as
// two decimals: model,memory.
const MachineModelSettingsHeader = "X-FogCast-Machine-Model-Settings"

// MachineModelInterface is the fes.machine.model 1.0 contract.
func MachineModelInterface() RuntimeContract {
	return RuntimeContract{
		ID:    generated.FesComputerInterfaceMachineModelID,
		Major: generated.FesComputerInterfaceMachineModelMajor,
		Minor: generated.FesComputerInterfaceMachineModelMinor,
	}
}

// DeclaresMachineModel reports a fes.computer 1.1 descriptor of a core that is
// a family of machines, whose persistence words hold the model and memory size.
func DeclaresMachineModel(descriptor corepackage.Descriptor) bool {
	return descriptor.ABI.ID == ComputerABIID && descriptor.ABI.Major == 1 && descriptor.ABI.Minor == 1 &&
		declaresRequired(descriptor, PersistenceWordsInterface()) && declaresRequired(descriptor, MachineModelInterface())
}

// MachineModelSettings are words 0..1 of the fes.machine.model record that
// FogCast writes for the next launch. The core's options name the values.
type MachineModelSettings struct {
	Model  uint16 `json:"model"`
	Memory uint16 `json:"memory"`
}

// Valid applies the layout's own limits. The core also refuses a value above
// its last model or memory size.
func (m MachineModelSettings) Valid() bool {
	return uint32(m.Model) <= generated.FesComputerMachineModelModelMax &&
		uint32(m.Memory) <= generated.FesComputerMachineModelMemoryMax
}

// String is the MachineModelSettingsHeader form.
func (m MachineModelSettings) String() string {
	return fmt.Sprintf("%d,%d", m.Model, m.Memory)
}

// ParseMachineModelSettings reads the MachineModelSettingsHeader form; Valid still applies.
func ParseMachineModelSettings(value string) (MachineModelSettings, bool) {
	fields, ok := parseSettingsPair(value)
	return MachineModelSettings{Model: fields[0], Memory: fields[1]}, ok
}
