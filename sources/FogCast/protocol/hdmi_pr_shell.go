package protocol

import (
	"path"
	"strings"
)

// HdmiPrShellRequest controls the opt-in DE25 persistent HDMI+PR shell
// (Tier 1) session on an idle DE25 target.
type HdmiPrShellRequest struct {
	Action            string `json:"action"`
	BundlePath        string `json:"bundle_path,omitempty"`
	Persona           string `json:"persona,omitempty"`
	RequiresHpsWindow bool   `json:"requires_hps_window,omitempty"`
}

func validShellPersonaName(persona string) bool {
	if len(persona) == 0 || len(persona) > 128 {
		return false
	}
	for i := 0; i < len(persona); i++ {
		c := persona[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Valid reports whether r carries a well-formed persistent HDMI+PR shell
// action and only the fields permitted for that action.
func (r HdmiPrShellRequest) Valid() bool {
	switch r.Action {
	case "status", "stop_to_idle", "shutdown":
		return r.BundlePath == "" && r.Persona == "" && !r.RequiresHpsWindow
	case "start":
		if r.Persona != "" || r.RequiresHpsWindow || r.BundlePath == "" || len(r.BundlePath) > 4095 {
			return false
		}
		if !strings.HasPrefix(r.BundlePath, "/") || strings.ContainsRune(r.BundlePath, 0) {
			return false
		}
		return path.Clean(r.BundlePath) != "/"
	case "switch":
		return r.BundlePath == "" && validShellPersonaName(r.Persona)
	default:
		return false
	}
}

// HdmiPrShellStatus describes the observed DE25 persistent HDMI+PR shell
// session reported by mister-runtime.
type HdmiPrShellStatus struct {
	Supported       bool     `json:"supported"`
	Active          bool     `json:"active"`
	Poisoned        bool     `json:"poisoned"`
	ScanoutActive   bool     `json:"scanout_active"`
	WindowOpen      bool     `json:"window_open"`
	CoreRunning     bool     `json:"core_running"`
	ActivePersonaID uint32   `json:"active_persona_id"`
	ObservedCaps    uint16   `json:"observed_caps"`
	HotSwapCount    uint64   `json:"hot_swap_count"`
	BuildID         string   `json:"build_id"`
	ControlBuildID  string   `json:"control_build_id"`
	ActivePersona   string   `json:"active_persona"`
	ActiveCoreID    string   `json:"active_core_id"`
	Personas        []string `json:"personas"`
}

// Valid reports whether s obeys core persistent HDMI+PR shell invariants.
func (s HdmiPrShellStatus) Valid() bool {
	if !s.Active && !s.Poisoned && (s.CoreRunning || s.WindowOpen) {
		return false
	}
	if s.ActivePersona != "" && !validShellPersonaName(s.ActivePersona) {
		return false
	}
	return true
}

func HdmiPrShellRequestError() *APIError {
	return &APIError{
		Code:    CodeBadRequest,
		Message: "HDMI+PR shell request is invalid",
		Phase:   "admission",
	}
}
