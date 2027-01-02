// SPDX-License-Identifier: GPL-3.0-or-later

// Package de25engine implements the pure-Go DE25 Linux runtime engine and
// local Protocol-2 Unix socket server on top of platform/linux/de25 and
// platform/de25runtime (ADR 0019 Stage 2b).
package de25engine

import (
	"context"
	"github.com/fes-system/fes/platform/linux/de25/scanout"
	"image"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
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
	MenuFrame        *menuFrame             `json:"menu_frame,omitempty"`
	RuntimeInstance  *string                `json:"runtime_instance"`
	Protocol         int                    `json:"protocol"`
	OK               bool                   `json:"ok"`
	State            string                 `json:"state"`
	Execution        string                 `json:"execution"`
	System           *string                `json:"system"`
	Core             *string                `json:"core"`
	Error            *ErrorPayload          `json:"error"`
	Version          string                 `json:"version"`
	Capabilities     Capabilities           `json:"capabilities"`
	ActivePackage    *ActivePackage         `json:"active_package"`
	Generation       *uint64                `json:"generation"`
	InspectedPackage *Inspection            `json:"inspected_package"`
	MenuDisplay      *MenuDisplay           `json:"menu_display,omitempty"`
	CoreOptions      *[]protocol.CoreOption `json:"core_options,omitempty"`
}

// Request is the decoded envelope of a Protocol-2 line request.
type Request struct {
	Source  string `json:"source,omitempty"`
	Visible *bool  `json:"visible,omitempty"`
	Focus   string `json:"focus,omitempty"`

	Protocol           int       `json:"protocol"`
	Operation          string    `json:"operation"`
	RBF                string    `json:"rbf,omitempty"`
	ProgrammingProfile string    `json:"programming_profile,omitempty"`
	PackagePath        string    `json:"package_path,omitempty"`
	PackageID          string    `json:"package_id,omitempty"`
	ExpectedPackageID  string    `json:"expected_package_id,omitempty"`
	ExpectedGeneration uint64    `json:"expected_generation,omitempty"`
	Path               string    `json:"path,omitempty"`
	Size               int64     `json:"size,omitempty"`
	Extension          string    `json:"extension,omitempty"`
	Port               uint8     `json:"port,omitempty"`
	Buttons            uint16    `json:"buttons,omitempty"`
	Axes               *[4]int16 `json:"axes,omitempty"`
	Rows               [9]uint16 `json:"rows,omitempty"`
	Open               bool      `json:"open,omitempty"`
	Keypad             uint16    `json:"keypad,omitempty"`
	ID                 uint      `json:"id,omitempty"`
	Value              uint      `json:"value,omitempty"`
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
	ReadUart(maxBytes int) ([]byte, bool, error)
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
