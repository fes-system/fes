package rooms

import lua "github.com/yuin/gopher-lua"

// Destination panel placements a room manifest may choose.
const (
	// PanelStrip is the compact selected-destination strip along the
	// bottom of the room. It is the default.
	PanelStrip = "strip"
	// PanelNone draws no FES panel: the room draws all of its copy and
	// actions (the Home and the first-run setup screens). Confirm still
	// uses the published destination.
	PanelNone = "none"
)

// NoPanel reports whether this room asked for no FES destination panel.
func (r *Instance) NoPanel() bool {
	return r != nil && r.pack.DestinationPanel == PanelNone
}

// Modal reports whether the room has a menu of its own open (room.modal).
// While it does, the launcher delivers Back as "back" and Y as "details" to
// the room instead of acting on them, so the menu closes in place.
func (r *Instance) Modal() bool {
	return r != nil && r.modal
}

// TextInput reports whether the room takes typed text (room.text_input).
func (r *Instance) TextInput() bool {
	return r != nil && r.textInput && r.fatal == nil && r.loaded
}

// Text delivers typed characters to the room's on_text callback.
func (r *Instance) Text(s string) {
	if r == nil || r.fatal != nil || !r.loaded || s == "" {
		return
	}
	r.callOptionalInput("on_text", lua.LString(s))
}
