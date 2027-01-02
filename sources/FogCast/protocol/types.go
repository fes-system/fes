package protocol

import (
	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
)

const MaxDevelopmentRBFBytes int64 = 32 << 20

const RecoveryRebootRequired = "reboot_required"

type System string

const (
	SystemPong            System = "pong"
	SystemMegaDrive       System = "megadrive"
	SystemSNES            System = "snes"
	SystemNES             System = "nes"
	SystemSMS             System = "sms"
	SystemGameBoy         System = "gb"
	SystemGameBoyColor    System = "gbc"
	SystemGBA             System = "gba"
	SystemPCE             System = "pce"
	SystemGameGear        System = "gg"
	SystemAtari2600       System = "a2600"
	SystemAtari7800       System = "a7800"
	SystemColecoVision    System = "coleco"
	SystemSG1000          System = "sg1000"
	SystemAtariLynx       System = "lynx"
	SystemWonderSwan      System = "ws"
	SystemWonderSwanColor System = "wsc"
	SystemIntellivision   System = "intv"
)

type State string

const (
	StateIdle      State = "idle"
	StateLaunching State = "launching"
	StateActive    State = "active"
	StateStopping  State = "stopping"
	StateFailed    State = "failed"
)

type ErrorCode string

const (
	CodeBadRequest           ErrorCode = "BAD_REQUEST"
	CodeUnauthorized         ErrorCode = "UNAUTHORIZED"
	CodeROMNotFound          ErrorCode = "ROM_NOT_FOUND"
	CodeBusy                 ErrorCode = "BUSY"
	CodeUpdateNoSpace        ErrorCode = "UPDATE_NO_SPACE"
	CodeUnavailable          ErrorCode = "UNAVAILABLE"
	CodeUnsupportedSystem    ErrorCode = "UNSUPPORTED_SYSTEM"
	CodeUnsupportedOperation ErrorCode = "UNSUPPORTED_OPERATION"
	CodeInvalidROMPath       ErrorCode = "INVALID_ROM_PATH"
	CodeMiSTerUnavailable    ErrorCode = "MISTER_UNAVAILABLE"
	CodeDreamcastMemoryFault ErrorCode = "DREAMCAST_MEMORY_FAULT"
	CodeCoreTimeout          ErrorCode = "CORE_TIMEOUT"
	CodeInternal             ErrorCode = "INTERNAL"
	CodeUnrecognizedCore     ErrorCode = "UNRECOGNIZED_CORE"
	CodeSourceUnavailable    ErrorCode = "SOURCE_UNAVAILABLE"
	CodeInvalidArchive       ErrorCode = "INVALID_ARCHIVE"
	CodeTransferFailed       ErrorCode = "TRANSFER_FAILED"
	CodeDigestMismatch       ErrorCode = "DIGEST_MISMATCH"
	CodeContentNotCached     ErrorCode = "CONTENT_NOT_CACHED"
	CodeCacheFull            ErrorCode = "CACHE_FULL"
	CodeKitLeaseDenied       ErrorCode = "KIT_LEASE_DENIED"
	CodeKitLeaseBusy         ErrorCode = "KIT_LEASE_BUSY"
	CodeVersionMismatch      ErrorCode = "VERSION_MISMATCH"
	CodeTargetNotFound       ErrorCode = "TARGET_NOT_FOUND"
	// CodeKitQuiet refuses a monitor stream while a performance test has the kit.
	CodeKitQuiet ErrorCode = "KIT_QUIET"
	// CodeKitStarting refuses a monitor stream while the kit's software starts.
	CodeKitStarting ErrorCode = "KIT_STARTING"
)

// DreamcastMemoryNotice gives the same safe guidance on status and session
// surfaces. Only a verified return to idle permits a fresh launch.
func DreamcastMemoryNotice(state State) string {
	switch state {
	case StateStopping:
		return "Dreamcast memory fault. Returning to MENU."
	case StateIdle:
		return "Dreamcast memory fault. Launch again to restart from the beginning."
	case StateFailed:
		return "Dreamcast memory fault. MENU recovery failed. Restart your FES."
	}
	return ""
}

type APIError struct {
	Cause error `json:"-"`
	// StatusCode is set by clients that decode an HTTP error response. It is
	// intentionally omitted from the wire envelope.
	StatusCode int `json:"-"`
	// ForUser marks a Message this program worded for the user from its own
	// fixed text, such as which chip file to add. It holds no path and nothing
	// a package or remote supplied, and is never decoded.
	ForUser bool      `json:"-"`
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Phase   string    `json:"phase,omitempty"`
	// NoChange is true only when a failed media mutation guarantees no mount change.
	NoChange bool   `json:"no_change,omitempty"`
	Expected string `json:"expected,omitempty"`
	Observed string `json:"observed,omitempty"`
}

func (e *APIError) Error() string {
	return string(e.Code) + ": " + e.Message
}

func (e *APIError) Unwrap() error { return e.Cause }

type ErrorEnvelope struct {
	Error APIError `json:"error"`
}

// CoreInspection is the target runtime's read-only compatibility observation
// for one exact core package.
type CoreInspection struct {
	PersistenceLayout  *RuntimeContract       `json:"persistence_layout,omitempty"`
	PackageID          string                 `json:"package_id"`
	Descriptor         corepackage.Descriptor `json:"descriptor"`
	Compatible         bool                   `json:"compatible"`
	CompatibilityError *APIError              `json:"compatibility_error"`
}

type Health struct {
	TargetID     string     `json:"target_id,omitempty"`
	APIVersion   string     `json:"api_version"`
	AgentVersion string     `json:"agent_version"`
	Ready        bool       `json:"ready"`
	BootID       string     `json:"boot_id,omitempty"`
	Artifacts    *Artifacts `json:"artifacts,omitempty"`
	Software     *Identity  `json:"software,omitempty"`
}

// Identity is the kit software identity reported by authenticated agent health.
// Operation details remain on the kit software control endpoint.
type Identity struct {
	ActiveBundle string `json:"active_bundle"`
	BaseIdentity string `json:"base_identity"`
	Selected     string `json:"selected"`
	Generation   uint64 `json:"generation"`
}

// Artifacts identifies the sealed build inputs; absent fields are not live hashes.
type Artifacts struct {
	RecordSHA256  string            `json:"record_sha256,omitempty"`
	RuntimeCommit string            `json:"runtime_commit,omitempty"`
	AgentSHA256   string            `json:"agent_sha256,omitempty"`
	AgentRevision string            `json:"agent_revision,omitempty"`
	KitSHA256     string            `json:"kit_sha256,omitempty"`
	ImageSHA256   string            `json:"image_sha256,omitempty"`
	IdleSHA256    string            `json:"idle_sha256,omitempty"`
	ABI           string            `json:"abi,omitempty"`
	PackageID     string            `json:"package_id,omitempty"`
	Cores         map[string]string `json:"cores,omitempty"`
}

type RuntimeContract struct {
	ID    string `json:"id"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

type RuntimeInterface struct {
	ID    string `json:"id"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

// ExpansionSocketEmpty is CorePackageStatus.ExpansionSocket for a verified
// empty rear expansion socket.
const ExpansionSocketEmpty = "empty"

type CorePackageStatus struct {
	StaticComposition *expansion.StaticComposition  `json:"static_composition,omitempty"`
	PartsComposition  *expansion.PartsComposition   `json:"parts_composition,omitempty"`
	ROMLink           *corepackage.ROMLinkIdentity  `json:"rom_link,omitempty"`
	ROMLinks          *corepackage.ROMLinksIdentity `json:"rom_links,omitempty"`
	Composition       *expansion.Composition        `json:"composition,omitempty"`
	SlotComposition   *expansion.SlotComposition    `json:"slot_composition,omitempty"`
	// ExpansionSocket is ExpansionSocketEmpty when the loaded package has an
	// optional rear expansion socket and this load staged and echoed no
	// composition for it. It is omitted otherwise, including by agents that predate it, so
	// a reader without it must treat the running setup as unknown.
	ExpansionSocket    string                 `json:"expansion_socket,omitempty"`
	MediaStream        *MediaStreamCapability `json:"media_stream,omitempty"`
	MediaUnits         []MediaUnitStatus      `json:"media_units,omitempty"`
	PersistenceMode    string                 `json:"persistence_mode,omitempty"`
	PackageID          string                 `json:"package_id"`
	CoreID             string                 `json:"core_id,omitempty"`
	ProgrammingProfile string                 `json:"programming_profile,omitempty"`
	CaptureSourceClock string                 `json:"capture_source_clock,omitempty"`
	ImageSHA256        string                 `json:"image_sha256,omitempty"`
	Generation         uint64                 `json:"generation"`
	ABI                RuntimeContract        `json:"abi"`
	BuildID            string                 `json:"build_id"`
	ActiveInterfaces   []RuntimeInterface     `json:"active_interfaces"`
	Gamepad            bool                   `json:"gamepad"`
	// PadActions names the loaded core’s actions by logical gamepad control.
	PadActions map[string]string `json:"pad_actions,omitempty"`
}

type Status struct {
	State        State              `json:"state"`
	GameID       *string            `json:"game_id"`
	System       *System            `json:"system"`
	ExpectedCore *string            `json:"expected_core"`
	ObservedCore *string            `json:"observed_core"`
	LastError    *APIError          `json:"last_error"`
	Development  bool               `json:"development,omitempty"`
	Recovery     string             `json:"recovery,omitempty"`
	CorePackage  *CorePackageStatus `json:"core_package,omitempty"`
	// RuntimeInput binds input admission to one runtime observation. Absence
	// means that no restart-safe input identity is available.
	RuntimeInput       *RuntimeInputIdentity `json:"runtime_input,omitempty"`
	InputAgentInstance string                `json:"input_agent_instance,omitempty"`
	// QuietJob names the performance test that has paused the kit's streams.
	QuietJob string `json:"quiet_job,omitempty"`
}

// ValidPadAction reports whether the Protocol 2 guide can represent a
// logical button and its printable action name.
func ValidPadAction(key, label string) bool {
	switch key {
	case "a", "b", "x", "y", "l", "r", "start", "select":
	default:
		return false
	}
	if len(label) == 0 || len(label) > 32 {
		return false
	}
	for _, c := range label {
		if c < 32 || c > 126 {
			return false
		}
	}
	return true
}
