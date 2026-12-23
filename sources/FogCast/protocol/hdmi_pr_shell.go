package protocol

import (
	"path"
	"strings"
)

const (
	CodeHdmiPrShellStoreUnavailable ErrorCode = "HDMI_PR_SHELL_STORE_UNAVAILABLE"
	CodeHdmiPrShellNotFound         ErrorCode = "HDMI_PR_SHELL_NOT_FOUND"
	CodeHdmiPrShellSelected         ErrorCode = "HDMI_PR_SHELL_SELECTED"
	CodeHdmiPrShellInUse            ErrorCode = "HDMI_PR_SHELL_IN_USE"
)

// HdmiPrShellRequest controls the opt-in DE25 persistent HDMI+PR shell
// (Tier 1) session on an idle DE25 target.
type HdmiPrShellRequest struct {
	Action            string      `json:"action"`
	BundlePath        string      `json:"bundle_path,omitempty"`
	PackageID         string      `json:"package_id,omitempty"`
	Persona           string      `json:"persona,omitempty"`
	FirmwarePath      string      `json:"firmware_path,omitempty"`
	RequiresHpsWindow bool        `json:"requires_hps_window,omitempty"`
	GameID            string      `json:"game_id,omitempty"`
	ATADisk           *StagedDisk `json:"ata_disk,omitempty"`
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

func validShellAbsPath(p string) bool {
	return len(p) <= 4095 && strings.HasPrefix(p, "/") &&
		!strings.ContainsRune(p, 0) && path.Clean(p) != "/"
}

// Valid reports whether r carries a well-formed persistent HDMI+PR shell
// action and only the fields permitted for that action.
func (r HdmiPrShellRequest) Valid() bool {
	switch r.Action {
	case "status", "stop_to_idle", "shutdown":
		return r.BundlePath == "" && r.PackageID == "" && r.Persona == "" && r.FirmwarePath == "" && !r.RequiresHpsWindow && r.GameID == "" && r.ATADisk == nil
	case "start":
		if r.Persona != "" || r.FirmwarePath != "" || r.RequiresHpsWindow || r.GameID != "" || r.ATADisk != nil {
			return false
		}
		if r.BundlePath != "" && !validShellAbsPath(r.BundlePath) {
			return false
		}
		if r.PackageID != "" && ValidateDigest(r.PackageID) != nil {
			return false
		}
		return true
	case "switch":
		if r.BundlePath != "" || r.PackageID != "" || !validShellPersonaName(r.Persona) {
			return false
		}
		if r.FirmwarePath != "" && !validShellAbsPath(r.FirmwarePath) {
			return false
		}
		if (r.ATADisk == nil) != (r.GameID == "") || (r.ATADisk != nil && (!ValidMediaGameID(r.GameID) || !r.ATADisk.Valid())) {
			return false
		}
		return true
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
	PackageID       string   `json:"package_id,omitempty"`
	SignatureKeyID  string   `json:"signature_key_id,omitempty"`
	ActivePersona   string   `json:"active_persona"`
	ActiveCoreID    string   `json:"active_core_id"`
	Personas        []string `json:"personas"`
}

// HdmiPrShellBundleInfo summarizes one verified DE25 persistent HDMI+PR shell
// bundle stored on the target (factory or installed).
type HdmiPrShellBundleInfo struct {
	PackageID      string   `json:"package_id"`
	BuildID        string   `json:"build_id"`
	ControlBuildID string   `json:"control_build_id"`
	Personas       []string `json:"personas"`
	Signed         bool     `json:"signed"`
	SignatureKeyID string   `json:"signature_key_id,omitempty"`
	Source         string   `json:"source"`
}

// KitHdmiPrShellInventory lists installed/factory persistent shell bundles and
// the target's active selection & Ed25519 trust policy.
type KitHdmiPrShellInventory struct {
	Bundles           []HdmiPrShellBundleInfo `json:"bundles"`
	SelectedPackageID string                  `json:"selected_package_id,omitempty"`
	RequireSignature  bool                    `json:"require_signature"`
	TrustedKeyIDs     []string                `json:"trusted_key_ids"`
}

// KitHdmiPrShellInstall reports the outcome of POST /v1/hdmi-pr-shells.
type KitHdmiPrShellInstall struct {
	Bundle  HdmiPrShellBundleInfo `json:"bundle"`
	Created bool                  `json:"created"`
}

// KitHdmiPrShellSelectionRequest selects an installed or factory persistent shell
// bundle by package_id.
type KitHdmiPrShellSelectionRequest struct {
	PackageID string `json:"package_id"`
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
