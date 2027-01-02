// SPDX-License-Identifier: GPL-3.0-or-later

// Package de25engine implements the pure-Go DE25 Linux runtime engine and
// local Protocol-2 Unix socket server on top of platform/linux/de25 and
// platform/de25runtime (ADR 0019 Stage 2b).
package de25engine

import (
	"context"
	"encoding/json"
	"github.com/fes-system/fes/platform/linux/de25/scanout"
	"image"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// ProtocolVersion is the local runtime RPC protocol version implemented by this engine.
	ProtocolVersion = 2
	// EngineVersion identifies the shared Go DE25 runtime engine.
	EngineVersion = "de25-go-0.1"
	// MaxLineBytes matches misterruntime.MaximumLineBytes.
	MaxLineBytes = 65536
	// FeatureFlagEnv gates the Stage 2b Go runtime daemon during DE25 Linux qualification.
	FeatureFlagEnv = "FES_DE25_GO_RUNTIME"
)

// ErrorPayload matches misterruntime.Protocol2Error on the wire.
type ErrorPayload struct {
	Code     string  `json:"code"`
	Message  string  `json:"message"`
	Phase    string  `json:"phase"`
	Expected *string `json:"expected,omitempty"`
	Observed *string `json:"observed,omitempty"`
}

// Interface matches misterruntime.Protocol2Interface.
type Interface struct {
	ID    string `json:"id"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

// ABI matches misterruntime.Protocol2ABI.
type ABI struct {
	ID         string      `json:"id"`
	Major      uint16      `json:"major"`
	Minor      uint16      `json:"minor"`
	Interfaces []Interface `json:"interfaces"`
}

// Capabilities matches misterruntime.Protocol2Capabilities.
type Capabilities struct {
	MediaStream         *protocol.MediaStreamCapability `json:"media_stream,omitempty"`
	PadActions          map[string]string               `json:"pad_actions,omitempty"`
	ProgrammingProfiles []string                        `json:"programming_profiles"`
	ABIs                []ABI                           `json:"abis"`
	ActiveInterfaces    []Interface                     `json:"active_interfaces"`
	MediaUnits          []protocol.MediaUnitStatus      `json:"media_units,omitempty"`
}

// AudioCapture matches Protocol-2 audio_capture metadata on the wire.
type AudioCapture struct {
	Source        string `json:"source"`
	SampleRate    uint32 `json:"sample_rate"`
	Channels      uint16 `json:"channels"`
	SampleFormat  string `json:"sample_format"`
	Frames        uint32 `json:"frames"`
	ByteCount     int    `json:"byte_count"`
	FirstSequence uint32 `json:"first_sequence"`
	Sequence      uint32 `json:"sequence"`
	MonotonicNS   uint64 `json:"monotonic_ns"`
}

// FrameCapture matches Protocol-2 frame_capture metadata on the wire.
type FrameCapture struct {
	Source        string `json:"source"`
	CaptureFormat string `json:"capture_format"`
	PixelFormat   string `json:"pixel_format"`
	Width         uint32 `json:"width"`
	Height        uint32 `json:"height"`
	Stride        uint32 `json:"stride"`
	ByteCount     int    `json:"byte_count"`
	Sequence      uint32 `json:"sequence"`
	MonotonicNS   uint64 `json:"monotonic_ns"`
}

// DisplayEDID matches Protocol-2 display_edid on the wire.
type DisplayEDID struct {
	Result  string `json:"result"`
	EDIDHex string `json:"edid_hex,omitempty"`
}

// Transmitter matches misterruntime.Protocol2MenuDisplayTransmitter.
type Transmitter struct {
	HotPlug bool   `json:"hot_plug"`
	RxSense bool   `json:"rx_sense"`
	PLLLock bool   `json:"pll_lock"`
	VIC     uint64 `json:"vic"`
}

// MenuDisplayLive matches misterruntime.Protocol2MenuDisplayLive.
type MenuDisplayLive struct {
	ScanoutFrame      string       `json:"scanout_frame,omitempty"`
	Enabled           bool         `json:"enabled"`
	Faulted           bool         `json:"faulted"`
	Quiesced          bool         `json:"quiesced"`
	DisplayedSequence uint64       `json:"displayed_sequence"`
	UnderflowsTotal   uint64       `json:"underflows_total"`
	RecoveryAbandoned bool         `json:"recovery_abandoned"`
	Transmitter       *Transmitter `json:"transmitter,omitempty"`
}

// MenuDisplay matches misterruntime.Protocol2MenuDisplay.
type MenuDisplay struct {
	Focus          string `json:"focus,omitempty"`
	Session        bool   `json:"session,omitempty"`
	CoreGeneration uint64 `json:"core_generation,omitempty"`
	Picture        []int  `json:"picture,omitempty"`

	Available         bool             `json:"available"`
	PackageID         *string          `json:"package_id"`
	Generation        uint64           `json:"generation"`
	Width             uint64           `json:"width"`
	Height            uint64           `json:"height"`
	Stride            uint64           `json:"stride"`
	ByteCount         uint64           `json:"byte_count"`
	SlotBytes         uint64           `json:"slot_bytes"`
	Slots             uint64           `json:"slots"`
	Format            string           `json:"format"`
	DisplayedSequence uint64           `json:"displayed_sequence"`
	Underflows        uint64           `json:"underflows"`
	Live              *MenuDisplayLive `json:"live,omitempty"`
	Error             *ErrorPayload    `json:"error"`
}

// ObservedIdentity matches misterruntime.Protocol2Observed (nil fields for de25-mister-shell-v1).
type ObservedIdentity struct {
	ABI     *Interface `json:"abi"`
	BuildID *string    `json:"build_id"`
}

// ActivePackage matches misterruntime.Protocol2ActivePackage on the wire.
type ActivePackage struct {
	PackageID       string                 `json:"package_id"`
	Descriptor      corepackage.Descriptor `json:"descriptor"`
	PersistenceMode string                 `json:"persistence_mode"`
	Observed        ObservedIdentity       `json:"observed"`
}

// Inspection matches misterruntime.Protocol2Inspection on the wire.
type Inspection struct {
	PackageID          string                 `json:"package_id"`
	Descriptor         corepackage.Descriptor `json:"descriptor"`
	PersistenceLayout  *Interface             `json:"persistence_layout"`
	Compatible         bool                   `json:"compatible"`
	CompatibilityError *ErrorPayload          `json:"compatibility_error"`
}

// Response matches misterruntime.Protocol2Response on the wire.
type Response struct {
	RuntimeInstance  *string                     `json:"runtime_instance"`
	Protocol         int                         `json:"protocol"`
	OK               bool                        `json:"ok"`
	State            string                      `json:"state"`
	Execution        string                      `json:"execution"`
	System           *string                     `json:"system"`
	Core             *string                     `json:"core"`
	Error            *ErrorPayload               `json:"error"`
	Version          string                      `json:"version"`
	Capabilities     Capabilities                `json:"capabilities"`
	ActivePackage    *ActivePackage              `json:"active_package"`
	Generation       *uint64                     `json:"generation"`
	InspectedPackage *Inspection                 `json:"inspected_package"`
	MenuDisplay      *MenuDisplay                `json:"menu_display,omitempty"`
	CoreOptions      *[]protocol.CoreOption      `json:"core_options,omitempty"`
	AudioCapture     *AudioCapture               `json:"audio_capture,omitempty"`
	FrameCapture     *FrameCapture               `json:"frame_capture,omitempty"`
	DisplayEDID      *DisplayEDID                `json:"display_edid,omitempty"`
	CoreData         *CoreData                   `json:"core_data,omitempty"`
	MediaData        *MediaDataInspection        `json:"media_data,omitempty"`
	CaptureID        string                      `json:"capture_id,omitempty"`
	CaptureState     string                      `json:"capture_state,omitempty"`
	CaptureError     string                      `json:"capture_error,omitempty"`
	CPUHDMI          *protocol.CpuHdmiStatus     `json:"cpu_hdmi,omitempty"`
	HDMIPRShell      *protocol.HdmiPrShellStatus `json:"hdmi_pr_shell,omitempty"`
	MenuFrame        *MenuFrameReply             `json:"menu_frame,omitempty"`
}

// MenuFrameReply matches the menu_frame envelope returned by menu_frame_begin
// and menu_frame_commit (and checked by FogCast ui/menudisplay).
type MenuFrameReply struct {
	Generation        uint64  `json:"generation"`
	Slot              *int    `json:"slot,omitempty"`
	Format            string  `json:"format,omitempty"`
	Slots             int     `json:"slots,omitempty"`
	SlotBytes         int     `json:"slot_bytes,omitempty"`
	Preparation       uint64  `json:"preparation,omitempty"`
	DisplayedSequence *uint64 `json:"displayed_sequence,omitempty"`
	Underflows        uint64  `json:"underflows"`
}

// Request is the decoded envelope of a Protocol-2 line request.
type Request struct {
	Protocol           int             `json:"protocol"`
	Operation          string          `json:"operation"`
	RBF                string          `json:"rbf,omitempty"`
	ProgrammingProfile string          `json:"programming_profile,omitempty"`
	PackagePath        string          `json:"package_path,omitempty"`
	PackageID          string          `json:"package_id,omitempty"`
	ExpectedPackageID  string          `json:"expected_package_id,omitempty"`
	ExpectedGeneration uint64          `json:"expected_generation,omitempty"`
	Path               string          `json:"path,omitempty"`
	Size               int64           `json:"size,omitempty"`
	Extension          string          `json:"extension,omitempty"`
	Port               uint16          `json:"port,omitempty"`
	Buttons            uint16          `json:"buttons,omitempty"`
	Axes               *[4]int16       `json:"axes,omitempty"`
	Rows               [9]uint16       `json:"rows,omitempty"`
	Open               bool            `json:"open,omitempty"`
	Keypad             uint16          `json:"keypad,omitempty"`
	ID                 uint            `json:"id,omitempty"`
	Value              uint            `json:"value,omitempty"`
	AfterSeq           uint32          `json:"after_seq,omitempty"`
	Unit               uint8           `json:"unit,omitempty"`
	Source             string          `json:"source,omitempty"`
	RuntimeInstance    string          `json:"runtime_instance,omitempty"`
	Matrix             *uint64         `json:"matrix,omitempty"`
	DX                 *int64          `json:"dx,omitempty"`
	DY                 *int64          `json:"dy,omitempty"`
	X                  *int64          `json:"x,omitempty"`
	Y                  *int64          `json:"y,omitempty"`
	Down               *bool           `json:"down,omitempty"`
	DataRoot           string          `json:"data_root,omitempty"`
	CoreID             string          `json:"core_id,omitempty"`
	GameID             string          `json:"game_id,omitempty"`
	BaseMediaID        string          `json:"base_media_id,omitempty"`
	ExpectedRevision   string          `json:"expected_revision,omitempty"`
	PaddleSpeed        *int64          `json:"paddle_speed,omitempty"`
	Machine            json.RawMessage `json:"machine,omitempty"`
	PCXTMachine        json.RawMessage `json:"pcxt_machine,omitempty"`
	MachineModel       json.RawMessage `json:"machine_model,omitempty"`
	Composition        json.RawMessage `json:"composition,omitempty"`
	Expansions         json.RawMessage `json:"expansions,omitempty"`
	ExpansionPath      string          `json:"expansion_path,omitempty"`
	PayloadPath        string          `json:"payload_path,omitempty"`
	Parts              json.RawMessage `json:"parts,omitempty"`
	ProgrammedPath     string          `json:"programmed_path,omitempty"`
	ProgrammedSHA256   string          `json:"programmed_sha256,omitempty"`
	FirmwarePath       string          `json:"firmware_path,omitempty"`
	ROMLink            json.RawMessage `json:"rom_link,omitempty"`
	ROMLinks           json.RawMessage `json:"rom_links,omitempty"`
	InitialMedia       json.RawMessage `json:"initial_media,omitempty"`
	ATADisk            json.RawMessage `json:"ata_disk,omitempty"`
	Floppies           json.RawMessage `json:"floppies,omitempty"`
	CDImage            json.RawMessage `json:"cd_image,omitempty"`
	MIDI               json.RawMessage `json:"midi,omitempty"`
	Serial             json.RawMessage `json:"serial,omitempty"`
	Net                json.RawMessage `json:"net,omitempty"`
	WriteProtected     *bool           `json:"write_protected,omitempty"`
	ImagePath          string          `json:"image_path,omitempty"`
	BIOSPath           string          `json:"bios_path,omitempty"`
	GDIPath            string          `json:"gdi_path,omitempty"`
	FlashPath          string          `json:"flash_path,omitempty"`
	SaveBytes          *int64          `json:"save_bytes,omitempty"`
	BIOS7Path          string          `json:"bios7_path,omitempty"`
	BIOS9Path          string          `json:"bios9_path,omitempty"`
	CaptureID          string          `json:"capture_id,omitempty"`
	CoreGeneration     uint64          `json:"core_generation,omitempty"`
	Address            string          `json:"address,omitempty"`
	Ticket             string          `json:"ticket,omitempty"`
	Scale              string          `json:"scale,omitempty"`
	Mode               string          `json:"mode,omitempty"`
	Stripes            *int64          `json:"stripes,omitempty"`
	CRT                string          `json:"crt,omitempty"`
	CPU                *int64          `json:"cpu,omitempty"`
	Realtime           *bool           `json:"realtime,omitempty"`
	PollUS             *int64          `json:"poll_us,omitempty"`
	BundlePath         string          `json:"bundle_path,omitempty"`
	Persona            string          `json:"persona,omitempty"`
	RequiresHPSWindow  *bool           `json:"requires_hps_window,omitempty"`
	Visible            *bool           `json:"visible,omitempty"`
	Focus              string          `json:"focus,omitempty"`
	FrameMapping       bool            `json:"frame_mapping,omitempty"`
	Generation         uint64          `json:"generation,omitempty"`
	Slot               *int64          `json:"slot,omitempty"`
	PCMB64             string          `json:"pcm_b64,omitempty"`
	RefreshHZ          *uint64         `json:"refresh_hz,omitempty"`
}

// FPGABackend abstracts DE25 fpga_manager operations (satisfied by *fpgamgr.Manager).
type FPGABackend interface {
	VerifyBoardModel() error
	AcquireLease(ctx context.Context) error
	ReleaseLease() error
	StageFirmware(filename string, rbf []byte) error
	ApplyOverlay(overlayName string, dtbo []byte) error
	RemoveOverlay(overlayName string) error
	State() (string, error)
}

// ShellSession abstracts an active fes.mister-shell session (satisfied by *mistershell.Driver).
type ShellSession interface {
	PadActions() map[string]string
	CoreName() string
	Start(ctx context.Context) error
	WaitVideoReady(ctx context.Context) error
	Quiesce(ctx context.Context) error
	StopDisc()
	SetButtons(ctx context.Context, mask uint16) error
	SetButtonsForPort(ctx context.Context, port uint8, mask uint16) error
	SetAnalog(ctx context.Context, port uint8, leftX, leftY, rightX, rightY int8) error
	SetOsd(ctx context.Context, open bool) error
	LoadCartridge(ctx context.Context, cartridge mistershell.Cartridge, extension string, resolve mistershell.OptionResolver) error
	LoadArcade(ctx context.Context, stream, save []byte) error
	LoadNeoGeo(ctx context.Context, container []byte) error
	LoadN64(ctx context.Context, cartridge mistershell.Cartridge, extension string, resolve mistershell.OptionResolver) (mistershell.N64Game, error)
	CoreOptions(ctx context.Context) ([]protocol.CoreOption, error)
	SetCoreOption(ctx context.Context, id, value uint) ([]protocol.CoreOption, error)
	ReadBackup(ctx context.Context) ([]byte, error)
	ReadAudioCapturePCM(dst []int16, clearFirst bool) (int, prshell.AudioCaptureStatus)
	ReadUart(maxBytes int) ([]byte, bool, error)
}

// AudioCapturer captures 48 kHz stereo s16le chunks (satisfied by *audiotap.Tap).
type AudioCapturer interface {
	CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError)
}

// AdvancedLoaderRequest carries validated payloads for the 9 M13 loader/media RPCs.
type AdvancedLoaderRequest struct {
	Operation          string
	PackagePath        string
	PackageID          string
	ExpectedPackageID  string
	ExpectedGeneration uint64
	Path               string
	Size               uint32
	Unit               uint8
	BaseMediaID        string
	WriteProtected     bool
	DataRoot           string
	GameID             string
	FirmwarePath       string
	ProgrammedPath     string
	ProgrammedSHA256   string
	ExpansionPath      string
	PayloadPath        string
	Composition        json.RawMessage
	Expansions         json.RawMessage
	Parts              json.RawMessage
	ROMLink            json.RawMessage
	ROMLinks           json.RawMessage
	InitialMedia       json.RawMessage
	ATADisk            json.RawMessage
	Floppies           json.RawMessage
	CDImage            json.RawMessage
	MIDI               json.RawMessage
	Serial             json.RawMessage
	Net                json.RawMessage
}

// AdvancedLoadSession carries the active runtime ownership established by a
// successful M13 core load so Engine publishes state atomically under e.mu.
type AdvancedLoadSession struct {
	ActivePackage    *ActivePackage
	ActiveInterfaces []Interface
	MediaUnits       []protocol.MediaUnitStatus
	Shell            ShellSession
	Overlay          string
}

// AdvancedLoaderBackend backs load_composed_core, load_rom_*, load_initialized_*,
// load_library_core, and insert_library_media (ADR 0019 Stage 2b M13).
type AdvancedLoaderBackend interface {
	HandleAdvancedLoad(ctx context.Context, req AdvancedLoaderRequest) (*AdvancedLoadSession, *ErrorPayload)
	InsertLibraryMedia(ctx context.Context, req AdvancedLoaderRequest) *ErrorPayload
}

// DreamcastLaunchFiles mirrors mister::DreamcastLaunchFiles (staged or local mode).
type DreamcastLaunchFiles struct {
	BIOSPath  string
	GDIPath   string
	FlashPath string
	ImagePath string
}

// NDSLaunchFiles mirrors mister::NdsLaunchFiles.
type NDSLaunchFiles struct {
	ImagePath    string
	SaveBytes    uint32
	FirmwarePath string
	BIOS7Path    string
	BIOS9Path    string
	DataRoot     string
	GameID       string
}

// Model3LaunchFiles mirrors mister::Model3LaunchFiles.
type Model3LaunchFiles struct {
	ImagePath string
	DataRoot  string
	GameID    string
}

// SpecializedCoreBackend backs load_dreamcast_core, load_nds_core,
// load_model3_core, dreamcast_framebuffer, and stop_dreamcast (ADR 0019 Stage 2b M12).
type SpecializedCoreBackend interface {
	LoadDreamcastCore(ctx context.Context, packagePath, packageID string, files DreamcastLaunchFiles) (*ActivePackage, *ErrorPayload)
	LoadNDSCore(ctx context.Context, packagePath, packageID string, files NDSLaunchFiles) (*ActivePackage, *ErrorPayload)
	LoadModel3Core(ctx context.Context, packagePath, packageID string, files Model3LaunchFiles) (*ActivePackage, *ErrorPayload)
	CaptureDreamcastFrame(ctx context.Context, instanceID, packageID string, generation uint64) ([]byte, *ErrorPayload)
	StopDreamcast(ctx context.Context) *ErrorPayload
}

// FrameCapturer captures one RGB24 frame for Protocol-2 capture_frame.
type FrameCapturer interface {
	CaptureFrame(ctx context.Context, source string) (FrameCapture, []byte, *ErrorPayload)
}

// ComputerInput abstracts FES computer keyboard-matrix and relative-mouse input.
type ComputerInput interface {
	SetKeyboardMatrix(ctx context.Context, matrix uint64) error
	SendMouseRelative(ctx context.Context, dx, dy int16, buttons uint8) error
}

// NDSTouch abstracts DS stylus input delivery.
type NDSTouch interface {
	SetTouch(ctx context.Context, x, y uint16, down bool) error
}

// ZX81Tape abstracts ZX81 tape capture and acknowledgement.
type ZX81Tape interface {
	CaptureZX81Tape(ctx context.Context) ([]byte, error)
	AcknowledgeZX81Tape(ctx context.Context) error
}

// MediaDataInspection matches Protocol-2 media_data on the wire.
type MediaDataInspection struct {
	State    string `json:"state"`
	Revision string `json:"revision"`
	Bytes    uint64 `json:"bytes"`
	Changed  bool   `json:"changed"`
}

// PC386MachineSettings matches Protocol-2 machine settings for pc386 cores.
type PC386MachineSettings struct {
	Preset      uint16 `json:"preset"`
	Frequency   uint16 `json:"frequency"`
	CodeProfile uint16 `json:"code_profile"`
	Turbo       uint16 `json:"turbo"`
	SBBase      uint16 `json:"sb_base"`
	SBIRQ       uint16 `json:"sb_irq"`
	SBDMA       uint16 `json:"sb_dma"`
	Gameport    uint16 `json:"gameport,omitempty"`
}

// PCXTMachineSettings matches Protocol-2 pcxt_machine settings.
type PCXTMachineSettings struct {
	VideoCard uint16 `json:"video_card"`
	MonoTint  uint16 `json:"mono_tint"`
}

// MachineModelSettings matches Protocol-2 machine_model settings.
type MachineModelSettings struct {
	Model  uint16 `json:"model"`
	Memory uint16 `json:"memory"`
}

// CoreData matches Protocol-2 core_data on the wire (AppendCoreData).
type CoreData struct {
	PackageID    string                `json:"package_id"`
	CoreID       string                `json:"core_id"`
	Layout       *Interface            `json:"layout"`
	Mode         string                `json:"mode"`
	Revision     string                `json:"revision"`
	GameID       string                `json:"game_id,omitempty"`
	PaddleSpeed  *uint16               `json:"paddle_speed,omitempty"`
	BestRally    *uint32               `json:"best_rally,omitempty"`
	Machine      *PC386MachineSettings `json:"machine,omitempty"`
	PCXTMachine  *PCXTMachineSettings  `json:"pcxt_machine,omitempty"`
	MachineModel *MachineModelSettings `json:"machine_model,omitempty"`
}

// MediaDataQuery identifies a persisted media record.
type MediaDataQuery struct {
	DataRoot    string
	CoreID      string
	GameID      string
	BaseMediaID string
	Unit        uint8
}

// CoreDataQuery identifies a persisted core-data record.
type CoreDataQuery struct {
	PackagePath string
	PackageID   string
	DataRoot    string
	GameID      string
}

// CoreSettingsUpdate carries one validated update_core_settings payload.
type CoreSettingsUpdate struct {
	CoreDataQuery
	ExpectedRevision string
	PaddleSpeed      *uint16
	Machine          *PC386MachineSettings
	PCXTMachine      *PCXTMachineSettings
	MachineModel     *MachineModelSettings
}

// MediaDataStore backs inspect_media_data, discard_media_data, and export_media_data.
type MediaDataStore interface {
	InspectMediaData(ctx context.Context, q MediaDataQuery) (MediaDataInspection, *ErrorPayload)
	DiscardMediaData(ctx context.Context, q MediaDataQuery, expectedRevision string) (MediaDataInspection, *ErrorPayload)
	ExportMediaData(ctx context.Context, q MediaDataQuery, expectedRevision, exportPath string) (MediaDataInspection, *ErrorPayload)
}

// CoreDataStore backs inspect_core_data and update_core_settings.
type CoreDataStore interface {
	InspectCoreData(ctx context.Context, q CoreDataQuery) (CoreData, *ErrorPayload)
	UpdateCoreSettings(ctx context.Context, u CoreSettingsUpdate) (CoreData, *ErrorPayload)
}

// NativeCaptureRequest describes one validated native_capture_* RPC.
type NativeCaptureRequest struct {
	Action     string
	CaptureID  string
	PackageID  string
	Generation uint64
	Instance   string
	Address    string
	Port       uint16
	Ticket     string
}

// CPUHDMIStartOptions carries validated cpu_hdmi_start parameters.
type CPUHDMIStartOptions struct {
	Scale    string
	Mode     string
	Stripes  uint32
	CRT      string
	CPU      int
	HasCPU   bool
	Realtime bool
	PollUS   uint32
}

// HDMIPRShellRequest describes one validated hdmi_pr_shell_* RPC.
type HDMIPRShellRequest struct {
	Action            string
	BundlePath        string
	PackageID         string
	Persona           string
	FirmwarePath      string
	RequiresHPSWindow bool
	GameID            string
	ATADisk           json.RawMessage
}

// NativeCaptureControl backs native_capture_{start,status,stop,abort}.
type NativeCaptureControl interface {
	HandleNativeCapture(ctx context.Context, req NativeCaptureRequest) (protocol.NativeCaptureResult, *ErrorPayload)
}

// CPUHDMIControl backs cpu_hdmi_{start,status,stop}.
type CPUHDMIControl interface {
	StartCPUHDMI(ctx context.Context, opts CPUHDMIStartOptions) (*protocol.CpuHdmiStatus, *ErrorPayload)
	CPUHDMIStatus(ctx context.Context) (*protocol.CpuHdmiStatus, *ErrorPayload)
	StopCPUHDMI(ctx context.Context) (*protocol.CpuHdmiStatus, *ErrorPayload)
}

// HDMIPRShellControl backs hdmi_pr_shell_{status,start,switch,stop_to_idle,shutdown}.
type HDMIPRShellControl interface {
	HandleHDMIPRShell(ctx context.Context, req HDMIPRShellRequest) (*protocol.HdmiPrShellStatus, *ErrorPayload)
}

// MenuFramePreparation holds a prepared frame across menu_frame_begin and
// menu_frame_commit on one Unix connection. Abort releases it if uncommitted.
type MenuFramePreparation interface {
	Reply() MenuFrameReply
	Commit(ctx context.Context, generation uint64, slot uint8) (MenuFrameReply, *ErrorPayload)
	Abort()
}

// MenuDisplayControl backs configure_menu, menu_frame_*, menu_audio, session_display, and display_refresh.
type MenuDisplayControl interface {
	ConfigureMenu(ctx context.Context, packagePath, packageID string) *ErrorPayload
	MenuFrameGrant(ctx context.Context, generation uint64, frameMapping bool) *ErrorPayload
	MenuFrameBegin(ctx context.Context, generation uint64) (MenuFramePreparation, *ErrorPayload)
	MenuFrameCommit(ctx context.Context, generation uint64, slot uint8) (MenuFrameReply, *ErrorPayload)
	MenuAudio(ctx context.Context, pcm []int16) *ErrorPayload
	SessionDisplay(ctx context.Context, packageID string, generation uint64, visible, launcherFocus bool) *ErrorPayload
	DisplayRefresh(ctx context.Context, refreshHZ uint32) *ErrorPayload
}

// ShellOpener opens a MiSTer shell session after an FPGA overlay is applied.
type ShellOpener func(ctx context.Context) (ShellSession, error)

// TransmitterReader reads live ADV7513 transmitter health.
type TransmitterReader func(ctx context.Context) (*Transmitter, error)

// OverlayBuilder builds an FDT v17 DTBO blob for the development RBF overlay.
type OverlayBuilder func() ([]byte, error)

// Config configures a DE25 runtime Engine instance.
type Config struct {
	StartMenu         func(context.Context) (IdleDisplay, error)
	MenuPath          string
	MenuID            string
	BuildShellOverlay func(corepackage.Descriptor) ([]byte, error)

	// StartArcadeDisplay owns the shell Start call, after granting capture memory.
	StartArcadeDisplay func(context.Context, ShellSession) (ArcadeSession, error)
	FPGA               FPGABackend
	OpenShell          ShellOpener
	ReadTransmitter    TransmitterReader
	BuildOverlay       OverlayBuilder
	OverlayName        string
	FirmwareName       string
	MaxFirmwareBytes   int
	SkipBoardCheck     bool
	ReadFile           func(path string) ([]byte, error)
	InspectPackage     func(dir string) (corepackage.Inspection, error)
	Now                func() time.Time
	RuntimeInstanceID  string // optional 32-char non-zero lowercase hex for tests
	// ServiceKeyboard overrides keyboard FIFO emission when testing with a fake ShellSession.
	ServiceKeyboard func(ctx context.Context, k *mistershell.Keyboard, nowMs uint64, deadline time.Time) error
	// AudioTap provides live 48 kHz stereo s16le capture for Protocol-2 capture_audio.
	AudioTap AudioCapturer
	// FrameTap provides live RGB24 frame capture for Protocol-2 capture_frame.
	FrameTap FrameCapturer
	// ReadEDID reads sink EDID status/bytes for Protocol-2 display_edid.
	ReadEDID func(ctx context.Context) (DisplayEDID, error)
	// SaveBackup persists core backup RAM read via ShellSession.ReadBackup on save_media.
	SaveBackup func(ctx context.Context, coreID, packageID string, generation uint64, unit uint8, data []byte) (protocol.MediaUnitStatus, error)
	// ComputerInput handles set_keyboard and send_mouse_relative when an FES computer core is active.
	ComputerInput ComputerInput
	// NDSTouch handles set_nds_touch when a DS core is active.
	NDSTouch NDSTouch
	// ZX81Tape handles capture_zx81_tape and acknowledge_zx81_tape when ZX81 tape save is active.
	ZX81Tape ZX81Tape
	// MediaData backs inspect_media_data, discard_media_data, and export_media_data.
	MediaData MediaDataStore
	// CoreData backs inspect_core_data and update_core_settings.
	CoreData CoreDataStore
	// AdvancedLoaders backs composed, ROM, initialized, and library loader RPCs.
	AdvancedLoaders AdvancedLoaderBackend
	// SpecializedCores backs Dreamcast, NDS, and Model 3 Protocol-2 RPCs.
	SpecializedCores SpecializedCoreBackend
	// NativeCapture backs native_capture_{start,status,stop,abort}.
	NativeCapture NativeCaptureControl
	// CPUHDMI backs cpu_hdmi_{start,status,stop}.
	CPUHDMI CPUHDMIControl
	// HDMIPRShell backs hdmi_pr_shell_*.
	HDMIPRShell HDMIPRShellControl
	// MenuDisplay backs configure_menu, menu_frame_*, menu_audio, session_display, and display_refresh.
	MenuDisplay MenuDisplayControl
	// MenuFramePrepTimeout optionally overrides the default 5s menu_frame_begin/commit deadline.
	MenuFramePrepTimeout time.Duration
}

// Compile-time check that *mistershell.Driver satisfies ShellSession.
var _ ShellSession = (*mistershell.Driver)(nil)

// ArcadeDisplay consumes premultiplied BGRA frames in HDMI coordinates.
// Submit takes ownership of the supplied pixels until the next update.
type IdleDisplay interface {
	ArcadeDisplay
	ScanoutState() (scanout.Info, error)
}

type ArcadeDisplay interface {
	Close() error
	Picture() image.Rectangle
	Submit(context.Context, []byte) error
}

// ArcadeSession owns shell RUN. Close stops the presenter, quiesces the
// shell and only then releases the capture and scanout grants.
type ArcadeSession interface {
	ArcadeDisplay
	RefreshTurn()
}
