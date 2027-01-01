package protocol

import (
	"unicode"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

const maxKitHostModelNameBytes = 64

// KitHostModel is the model of a family core that a kit host's start asks for.
// The zero value is the core's default model.
type KitHostModel struct {
	Value uint16 `json:"value"`
	// Name tells the title started on this model from the same one on another.
	Name string `json:"name"`
}

// Valid reports whether the model is the default or a named one.
func (m KitHostModel) Valid() bool {
	if m.Value == 0 {
		return m.Name == ""
	}
	if uint32(m.Value) > generated.FesComputerMachineModelModelMax || m.Name == "" || len(m.Name) > maxKitHostModelNameBytes || !utf8.ValidString(m.Name) {
		return false
	}
	for _, r := range m.Name {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
