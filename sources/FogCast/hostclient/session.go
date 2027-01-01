// Package hostclient contains UI-independent contracts for the FogCast host API.
package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/protocol"
)

var (
	ErrResponseTooLarge  = errors.New("host response exceeds maximum size")
	ErrResponseTruncated = errors.New("host response is truncated")
)

// SessionProgress is the optional progress object returned by a session
// operation.
type SessionProgress struct {
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

// SessionInput is the read-only remote-input state. SessionID binds a kit
// stream to the persistent host session that owns it.
type SessionInput struct {
	LocalKeyboard string `json:"local_keyboard,omitempty"`
	State         string `json:"state"`
	Ready         bool   `json:"ready"`
	SessionID     string `json:"session_id,omitempty"`
}

// SessionCoreInterface is one versioned interface advertised by a package.
type SessionCoreInterface struct {
	ID    string `json:"id"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

// IsKeyboard reports the exact keyboard interface supported by session clients.
// Other versions are not assumed to be compatible with fes.keyboard 1.0.
func (i SessionCoreInterface) IsKeyboard() bool {
	return i.ID == "fes.keyboard" && i.Major == 1 && i.Minor == 0
}

// IsKeyboardHID reports the exact fes.keyboard.hid 1.0 interface, or
// fes.keyboard.events 1.0, which the runtime feeds from the same key state:
// clients forward every physical key as a USB HID usage and keep no chrome
// keys.
func (i SessionCoreInterface) IsKeyboardHID() bool {
	return (i.ID == "fes.keyboard.hid" || i.ID == "fes.keyboard.events") && i.Major == 1 && i.Minor == 0
}

// IsGamepadAnalog reports the exact fes.gamepad.analog 1.0 interface: the core
// takes a pad's sticks as sticks, with L2, R2, L3 and R3.
func (i SessionCoreInterface) IsGamepadAnalog() bool {
	return i.ID == protocol.GamepadAnalogInterfaceID && i.Major == 1 && i.Minor == 0
}

// SessionCoreABI is the versioned ABI object on a session core_package.
type SessionCoreABI struct {
	ID    string `json:"id"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

// SessionCorePackage is the package capability projection attached to a
// session. Generation is deliberately uint64 so the wire value is lossless.
// PackageID and ABI are present on the host wire for live-media binding;
// older fixture bodies may omit them.
type SessionCorePackage struct {
	// CartridgeLoaded is presentation state for this generation only.
	CartridgeLoaded bool                       `json:"cartridge_loaded,omitempty"`
	CoreID          string                     `json:"core_id,omitempty"`
	PackageID       string                     `json:"package_id,omitempty"`
	MediaUnits      []protocol.MediaUnitStatus `json:"media_units,omitempty"`
	PersistenceMode string                     `json:"persistence_mode,omitempty"`
	Composition     *SessionComposition        `json:"composition,omitempty"`
	// The Stop deadline depends on the active native package profile.
	ProgrammingProfile string `json:"programming_profile,omitempty"`
	// ExpansionSocket is "empty" when the kit staged and its runtime echoed no
	// composition for the rear socket on this load. Absent means not reported, not empty.
	ExpansionSocket   string                       `json:"expansion_socket,omitempty"`
	PartsComposition  *expansion.PartsComposition  `json:"parts_composition,omitempty"`
	StaticComposition *expansion.StaticComposition `json:"static_composition,omitempty"`
	Generation        uint64                       `json:"generation"`
	Gamepad           bool                         `json:"gamepad"`
	ABI               SessionCoreABI               `json:"abi"`
	ActiveInterfaces  []SessionCoreInterface       `json:"active_interfaces"`
	// ROMLink is the single ROM linked into this load, such as a cartridge.
	ROMLink *SessionROMLink `json:"rom_link,omitempty"`
	// ROMLinks are the two sources of a format-4 load: BIOS, then cartridge.
	ROMLinks *SessionROMLinks `json:"rom_links,omitempty"`
}

// SessionROMLinks identifies the ordered ROM sources linked into the running
// bitstream.
type SessionROMLinks struct {
	Sources []SessionROMSource `json:"sources"`
}

// SessionROMSource is one linked ROM source.
type SessionROMSource struct {
	ID           string `json:"id"`
	Role         string `json:"role"`
	SourceSHA256 string `json:"source_sha256"`
	SourceSize   int64  `json:"source_size"`
}

// SessionROMLink identifies the ROM bytes linked into the running bitstream.
type SessionROMLink struct {
	ROMID        string `json:"rom_id"`
	Role         string `json:"role,omitempty"`
	SourceSHA256 string `json:"source_sha256"`
	SourceSize   int64  `json:"source_size"`
}

// SessionComposition is the expansion identity verified for the active load.
// It must never be reconstructed from the mutable library setup.
type SessionComposition struct {
	PackageID   string `json:"package_id"`
	ExpansionID string `json:"expansion_id"`
}

// MountedMedium is the native launcher's top-level media observation. It is
// presentation only. Only CorePackage.MediaUnits can grant live media actions.
type MountedMedium struct {
	Unit    uint8  `json:"unit"`
	Mounted bool   `json:"mounted"`
	Format  string `json:"format"`
}

// SessionResult is the common host response for session reads and mutations.
type SessionResult struct {
	NoticeCode              protocol.ErrorCode
	HTTPStatus              int
	ID                      string
	Target                  string
	TargetID                string
	State                   string
	GameID                  string
	System                  string
	MediaSystem             protocol.System
	Execution               string
	Media                   string
	MediaName               string
	MediaNames              map[uint8]string
	MountedMedia            []MountedMedium
	MediaEjected            bool
	Progress                *SessionProgress
	Input                   *SessionInput
	Development             bool
	DevelopmentSessionState string
	CorePackage             *SessionCorePackage
	RuntimeInput            *protocol.RuntimeInputIdentity
	InputAgentInstance      string
	CoreKeyboard            bool
	// CoreKeyboardHID is set for fes.computer packages and MiSTer ports with
	// fes.keyboard.hid 1.0.
	CoreKeyboardHID bool
	CoreMouse       bool
	// HPSFramebuffer is set when the session JSON includes hps_framebuffer.
	// Nil means the host did not say whether this idle enables SPI 0x002f.
	HPSFramebuffer *bool
	ErrorCode      string
	ErrorMessage   string
	ErrorPhase     string
	ErrorNoChange  bool
	// StopStage is the host stop_stage on an error. lease_release means
	// cleanup reached idle and the kit grant is still renewing.
	StopStage string
	FlightID  string
}

// ReadResponseBody reads one bounded HTTP response body. It rejects a body
// larger than maxBytes and a body shorter than its declared Content-Length.
// It does not close response.Body; the caller retains ownership of the HTTP
// response lifecycle.
func ReadResponseBody(response *http.Response, maxBytes int64) ([]byte, error) {
	if response == nil || response.Body == nil {
		return nil, fmt.Errorf("%w: body unavailable", ErrResponseTruncated)
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid response limit %d", maxBytes)
	}
	if response.ContentLength > maxBytes {
		return nil, fmt.Errorf("%w: content length %d exceeds %d", ErrResponseTooLarge, response.ContentLength, maxBytes)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: %v", ErrResponseTruncated, err)
		}
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%w: read more than %d bytes", ErrResponseTooLarge, maxBytes)
	}
	if response.ContentLength >= 0 && int64(len(body)) < response.ContentLength {
		return nil, fmt.Errorf("%w: read %d of %d bytes", ErrResponseTruncated, len(body), response.ContentLength)
	}
	return body, nil
}

// GetSession performs the host session read using the caller-provided HTTP
// client and response bound. The client's transport, redirect policy, and
// deadline are preserved exactly.
func GetSession(ctx context.Context, client *http.Client, baseURL string, maxBytes int64) (SessionResult, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/session", http.NoBody)
	if err != nil {
		return SessionResult{}, err
	}
	request.Header.Set("Accept", "application/json")
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return SessionResult{}, err
	}
	defer response.Body.Close()
	result := SessionResult{HTTPStatus: response.StatusCode}
	body, err := ReadResponseBody(response, maxBytes)
	if err != nil {
		return result, fmt.Errorf("session response: %w", err)
	}
	result, err = DecodeSession(response.StatusCode, body)
	if err != nil {
		return result, fmt.Errorf("session response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		if result.ErrorCode != "" {
			return result, fmt.Errorf("host API %d %s: %s", response.StatusCode, result.ErrorCode, result.ErrorMessage)
		}
		return result, APIStatusError(response.StatusCode, body)
	}
	return result, nil
}

// DecodeSession decodes a session response without applying a caller-specific
// response-size bound or transport policy.
func DecodeSession(status int, body []byte) (SessionResult, error) {
	result := SessionResult{HTTPStatus: status}
	if len(bytes.TrimSpace(body)) == 0 {
		return result, fmt.Errorf("empty body")
	}
	var wire struct {
		ID                      string                         `json:"id"`
		Target                  string                         `json:"target"`
		TargetID                string                         `json:"target_id"`
		State                   string                         `json:"state"`
		NoticeCode              protocol.ErrorCode             `json:"notice_code"`
		GameID                  *string                        `json:"game_id"`
		System                  *string                        `json:"system"`
		MediaSystem             protocol.System                `json:"media_system"`
		Execution               string                         `json:"execution"`
		Media                   string                         `json:"media"`
		MediaName               string                         `json:"media_name"`
		MediaNames              map[uint8]string               `json:"media_names"`
		MountedMedia            []MountedMedium                `json:"media_units"`
		MediaEjected            bool                           `json:"media_ejected"`
		Progress                *SessionProgress               `json:"progress"`
		Input                   *SessionInput                  `json:"input"`
		FlightID                string                         `json:"flight_id"`
		Development             *bool                          `json:"development"`
		DevelopmentActive       *bool                          `json:"development_active"`
		DevelopmentSessionState string                         `json:"development_session_state"`
		CorePackage             *SessionCorePackage            `json:"core_package"`
		RuntimeInput            *protocol.RuntimeInputIdentity `json:"runtime_input"`
		InputAgentInstance      string                         `json:"input_agent_instance"`
		HPSFramebuffer          *bool                          `json:"hps_framebuffer"`
		Error                   *struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			Phase     string `json:"phase"`
			NoChange  bool   `json:"no_change"`
			StopStage string `json:"stop_stage"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return result, err
	}
	result.ID = strings.TrimSpace(wire.ID)
	result.Target = strings.TrimSpace(wire.Target)
	result.TargetID = strings.TrimSpace(wire.TargetID)
	result.State = wire.State
	result.NoticeCode = wire.NoticeCode
	if wire.GameID != nil {
		result.GameID = strings.TrimSpace(*wire.GameID)
	}
	if wire.System != nil {
		result.System = strings.TrimSpace(*wire.System)
	}
	switch wire.MediaSystem {
	case "", protocol.PsxPlatform, protocol.MegaCDPlatform, protocol.Sega32XPlatform, protocol.PceCDPlatform:
		result.MediaSystem = wire.MediaSystem
	default:
		return SessionResult{}, errors.New("invalid session media_system")
	}
	result.Execution = strings.TrimSpace(wire.Execution)
	result.Media = strings.TrimSpace(wire.Media)
	result.MediaName = wire.MediaName
	result.MountedMedia = wire.MountedMedia
	if len(wire.MediaNames) > 0 {
		result.MediaNames = wire.MediaNames
	}
	result.MediaEjected = wire.MediaEjected
	result.FlightID = strings.TrimSpace(wire.FlightID)
	result.Progress = wire.Progress
	result.Input = wire.Input
	result.DevelopmentSessionState = strings.TrimSpace(wire.DevelopmentSessionState)
	result.CorePackage = wire.CorePackage
	result.HPSFramebuffer = wire.HPSFramebuffer
	switch {
	case wire.DevelopmentActive != nil:
		result.Development = *wire.DevelopmentActive
	case wire.Development != nil:
		result.Development = *wire.Development
	default:
		result.Development = result.Execution == "fpga_development"
	}
	if wire.InputAgentInstance != "" && !protocol.ValidInputAgentInstance(wire.InputAgentInstance) {
		return SessionResult{}, errors.New("invalid input agent instance")
	}
	result.InputAgentInstance = wire.InputAgentInstance
	if wire.RuntimeInput != nil {
		identity := *wire.RuntimeInput
		coherent := result.State == "active" &&
			((identity.Kind == protocol.RuntimeInputDescribed && wire.CorePackage != nil && wire.CorePackage.PackageID == identity.PackageID && wire.CorePackage.Generation == identity.Generation) ||
				(identity.Kind == protocol.RuntimeInputDevelopment && result.Development && wire.CorePackage == nil))
		if !coherent {
			return result, fmt.Errorf("session runtime input identity does not match session")
		}
		result.RuntimeInput = &identity
	}
	if wire.CorePackage != nil {
		computer := protocol.ComputerABI(wire.CorePackage.ABI.ID, int64(wire.CorePackage.ABI.Major), int64(wire.CorePackage.ABI.Minor))
		keyboardHID := protocol.KeyboardHIDABI(wire.CorePackage.ABI.ID, int64(wire.CorePackage.ABI.Major), int64(wire.CorePackage.ABI.Minor))
		for _, contract := range wire.CorePackage.ActiveInterfaces {
			if contract.IsKeyboard() {
				result.CoreKeyboard = true
			}
			if computer && contract.ID == "fes.mouse.relative" && contract.Major == 1 && contract.Minor == 0 {
				result.CoreMouse = true
			}
			if keyboardHID && contract.IsKeyboardHID() {
				result.CoreKeyboardHID = true
			}
		}
	}
	if result.Development && result.Execution == "" {
		switch result.State {
		case "active", "launching":
			result.Execution = "fpga_development"
		}
	}
	if wire.Error != nil {
		result.ErrorCode = wire.Error.Code
		result.ErrorMessage = wire.Error.Message
		result.ErrorPhase = wire.Error.Phase
		result.ErrorNoChange = wire.Error.NoChange
		result.StopStage = strings.TrimSpace(wire.Error.StopStage)
		return result, nil
	}
	if !validSessionState(wire.State) {
		return result, fmt.Errorf("invalid session state %q", wire.State)
	}
	return result, nil
}

// MediaNameForUnit returns the last confirmed basename for unit, falling back
// to MediaName for unit 0 on hosts that emit only the legacy single field.
func (s SessionResult) MediaNameForUnit(unit uint8) string {
	if name := s.MediaNames[unit]; name != "" {
		return name
	}
	if unit == 0 {
		return s.MediaName
	}
	return ""
}

func validSessionState(state string) bool {
	switch state {
	case "idle", "launching", "active", "stopping", "failed":
		return true
	default:
		return false
	}
}

// HTTPStatusError retains the status of an unsuccessful host API response.
type HTTPStatusError struct {
	StatusCode int
	Code       string
	// Message is the host's own words, without "host API 400 CODE: ".
	Message string
	text    string
}

func (e *HTTPStatusError) Error() string { return e.text }

// APIStatusError formats a structured or plain host API error response.
func APIStatusError(status int, body []byte) error {
	var wire struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &wire); err == nil && wire.Error.Code != "" {
		return &HTTPStatusError{
			StatusCode: status,
			Code:       wire.Error.Code,
			Message:    wire.Error.Message,
			text:       fmt.Sprintf("host API %d %s: %s", status, wire.Error.Code, wire.Error.Message),
		}
	}
	return &HTTPStatusError{StatusCode: status, text: fmt.Sprintf("host API status %d", status)}
}
