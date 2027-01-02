// SPDX-License-Identifier: GPL-3.0-or-later
// Package displaymode provides a shared pure-Go HDMI output mode selector
// (720p60/50, 1080p60/50), EDID VIC check, and 15-second confirm/revert timer
// for DE25 Linux and TamaGo FesOS (ADR 0018 / ADR 0019, Issue #877).
package displaymode

import (
	"errors"
	"fmt"
	"sync"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/edid"
)

// DefaultRevertTimeout matches the 15-second unconfirmed mode revert used for 50 Hz.
const DefaultRevertTimeout = 15 * time.Second

// CSR command / capability bits for 720p/1080p 60/50 Hz (de25-scanout 1.3).
const (
	CommandMode720p60  uint32 = cg.FesDe25ScanoutCommandMode720p60
	CommandMode720p50  uint32 = cg.FesDe25ScanoutCommandMode720p50
	CommandMode1080p60 uint32 = cg.FesDe25ScanoutCommandMode1080p60
	CommandMode1080p50 uint32 = cg.FesDe25ScanoutCommandMode1080p50

	StatusModeSupported      uint32 = cg.FesDe25ScanoutModeSupported
	StatusEDIDSupported      uint32 = cg.FesDe25ScanoutEdidSupported
	StatusMode1080pSupported uint32 = cg.FesDe25ScanoutMode1080pSupported

	ModeReq50Bit    uint32 = cg.FesDe25ScanoutModeRequested720p50
	ModeActive50Bit uint32 = cg.FesDe25ScanoutModeActive720p50
	ModeReq1080Bit  uint32 = cg.FesDe25ScanoutModeRequested1080p
	ModeActive1080  uint32 = cg.FesDe25ScanoutModeActive1080p
)

var (
	// ErrUnsupported indicates the loaded scanout endpoint does not advertise the requested mode.
	ErrUnsupported = errors.New("displaymode: mode not supported by loaded scanout")
	// ErrInvalidMode indicates an unknown mode value.
	ErrInvalidMode = errors.New("displaymode: invalid output mode")
)

// Mode identifies one supported DE25 ADV7513 HDMI progressive output mode.
type Mode uint8

const (
	Mode720p60 Mode = iota
	Mode720p50
	Mode1080p60
	Mode1080p50
)

// Spec summarizes timing, VIC, and DMA geometry for one output mode.
type Spec struct {
	Name          string
	Width         int
	Height        int
	Hz            int
	VIC           uint8
	PixelClockHz  uint32
	HTotal        int
	VTotal        int
	CropWidth     int
	CropHeight    int
	SlotBytes     uint32
	GrantBytes    uint32
	MinFIFOBits   int
	Command       uint32
}

var modeSpecs = map[Mode]Spec{
	Mode720p60: {
		Name: "720p60", Width: 1280, Height: 720, Hz: 60, VIC: 4,
		PixelClockHz: 74_250_000, HTotal: 1650, VTotal: 750,
		CropWidth: 960, CropHeight: 720,
		SlotBytes: 4 << 20, GrantBytes: 8 << 20, MinFIFOBits: 12,
		Command: CommandMode720p60,
	},
	Mode720p50: {
		Name: "720p50", Width: 1280, Height: 720, Hz: 50, VIC: 19,
		PixelClockHz: 74_250_000, HTotal: 1980, VTotal: 750,
		CropWidth: 960, CropHeight: 720,
		SlotBytes: 4 << 20, GrantBytes: 8 << 20, MinFIFOBits: 12,
		Command: CommandMode720p50,
	},
	Mode1080p60: {
		Name: "1080p60", Width: 1920, Height: 1080, Hz: 60, VIC: 16,
		PixelClockHz: 148_500_000, HTotal: 2200, VTotal: 1125,
		CropWidth: 1440, CropHeight: 1080,
		SlotBytes: 8 << 20, GrantBytes: 16 << 20, MinFIFOBits: 13,
		Command: CommandMode1080p60,
	},
	Mode1080p50: {
		Name: "1080p50", Width: 1920, Height: 1080, Hz: 50, VIC: 31,
		PixelClockHz: 148_500_000, HTotal: 2640, VTotal: 1125,
		CropWidth: 1440, CropHeight: 1080,
		SlotBytes: 8 << 20, GrantBytes: 16 << 20, MinFIFOBits: 13,
		Command: CommandMode1080p50,
	},
}

// Spec returns the timing and memory specification for m.
func (m Mode) Spec() (Spec, bool) {
	s, ok := modeSpecs[m]
	return s, ok
}

// Valid reports whether m is a recognized DE25 HDMI display mode.
func (m Mode) Valid() bool {
	_, ok := modeSpecs[m]
	return ok
}

// Is1080p reports whether m outputs a 1920x1080 progressive raster.
func (m Mode) Is1080p() bool {
	s, ok := modeSpecs[m]
	return ok && s.Height == 1080
}

// Hz returns the nominal vertical refresh rate (50 or 60), or 0 if invalid.
func (m Mode) Hz() int {
	s, ok := modeSpecs[m]
	if !ok {
		return 0
	}
	return s.Hz
}

func (m Mode) String() string {
	if s, ok := modeSpecs[m]; ok {
		return s.Name
	}
	return fmt.Sprintf("Mode(%d)", m)
}

// SupportedByEDID checks whether rawEDID advertises m. A nil/unreadable EDID
// returns (false, false) meaning unknown — callers may still allow trying m
// guarded by the 15-second confirm/revert fallback.
func SupportedByEDID(m Mode, rawEDID []byte) (supported, known bool) {
	s, ok := modeSpecs[m]
	if !ok || len(rawEDID) == 0 {
		return false, false
	}
	parsed, err := edid.Parse(rawEDID)
	if err != nil {
		return false, false
	}
	if s.Height == 1080 {
		return parsed.Supports1080p(s.Hz), true
	}
	return parsed.Supports720p(s.Hz), true
}

// Backend abstracts the OS scanout command register (FesOS MMIO or Linux ioctl).
type Backend interface {
	ReadModeWord() (uint32, error)
	WriteModeCommand(cmd uint32) error
	ReadEDID() ([]byte, error)
}

// Status reports the confirmed, active, and pending trial state.
type Status struct {
	Confirmed       Mode
	Active          Mode
	TrialPending    bool
	TrialExpiresAt  time.Time
	EDIDKnown       bool
	EDIDSupported   bool
}

// Controller manages mode switches with EDID visibility and a 15-second revert.
type Controller struct {
	mu            sync.Mutex
	backend       Backend
	now           func() time.Time
	revertTimeout time.Duration
	confirmed     Mode
	active        Mode
	trialPending  bool
	trialDeadline time.Time
	edidKnown     bool
	edidSupported bool
}

// NewController creates a Controller starting at confirmed Mode720p60.
func NewController(backend Backend, now func() time.Time, revertTimeout time.Duration) *Controller {
	if now == nil {
		now = time.Now
	}
	if revertTimeout <= 0 {
		revertTimeout = DefaultRevertTimeout
	}
	return &Controller{
		backend:       backend,
		now:           now,
		revertTimeout: revertTimeout,
		confirmed:     Mode720p60,
		active:        Mode720p60,
	}
}

func modeCommand(spec Spec, modeWord uint32) uint32 {
	if spec.Height == 720 && modeWord&StatusMode1080pSupported != 0 {
		return spec.Command | StatusMode1080pSupported
	}
	return spec.Command
}

// RequestSwitch checks scanout capability and EDID (informational), switches
// to target, and starts the 15-second revert timer unless target equals the
// already-confirmed mode.
func (c *Controller) RequestSwitch(target Mode) (Status, error) {
	spec, ok := target.Spec()
	if !ok {
		return Status{}, ErrInvalidMode
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.backend == nil {
		return c.statusLocked(), ErrUnsupported
	}
	word, err := c.backend.ReadModeWord()
	if err != nil {
		return c.statusLocked(), err
	}
	if spec.Height == 1080 {
		if word&StatusMode1080pSupported == 0 {
			return c.statusLocked(), ErrUnsupported
		}
	} else if spec.Hz == 50 {
		if word&StatusModeSupported == 0 {
			return c.statusLocked(), ErrUnsupported
		}
	}

	var edidKnown, edidOK bool
	if word&StatusEDIDSupported != 0 {
		if raw, err := c.backend.ReadEDID(); err == nil && len(raw) > 0 {
			edidOK, edidKnown = SupportedByEDID(target, raw)
		}
	}
	if err := c.backend.WriteModeCommand(modeCommand(spec, word)); err != nil {
		return c.statusLocked(), err
	}
	c.active = target
	c.edidKnown = edidKnown
	c.edidSupported = edidOK
	if target == c.confirmed {
		c.trialPending = false
		c.trialDeadline = time.Time{}
	} else {
		c.trialPending = true
		c.trialDeadline = c.now().Add(c.revertTimeout)
	}
	return c.statusLocked(), nil
}

// Confirm accepts the active trial mode permanently.
func (c *Controller) Confirm() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.trialPending {
		c.confirmed = c.active
		c.trialPending = false
		c.trialDeadline = time.Time{}
	}
	return c.statusLocked()
}

// RevertNow cancels an active trial and immediately restores the confirmed mode.
func (c *Controller) RevertNow() (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revertLocked()
}

// Tick checks whether an unconfirmed trial has exceeded the revert timeout.
// Returns reverted=true when it switched back to the confirmed mode.
func (c *Controller) Tick() (st Status, reverted bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.trialPending || c.now().Before(c.trialDeadline) {
		return c.statusLocked(), false, nil
	}
	st, err = c.revertLocked()
	return st, err == nil, err
}

func (c *Controller) revertLocked() (Status, error) {
	if !c.trialPending {
		return c.statusLocked(), nil
	}
	spec := modeSpecs[c.confirmed]
	word, err := c.backend.ReadModeWord()
	if err != nil {
		return c.statusLocked(), err
	}
	if err := c.backend.WriteModeCommand(modeCommand(spec, word)); err != nil {
		return c.statusLocked(), err
	}
	c.active = c.confirmed
	c.trialPending = false
	c.trialDeadline = time.Time{}
	return c.statusLocked(), nil
}

func (c *Controller) statusLocked() Status {
	return Status{
		Confirmed:      c.confirmed,
		Active:         c.active,
		TrialPending:   c.trialPending,
		TrialExpiresAt: c.trialDeadline,
		EDIDKnown:      c.edidKnown,
		EDIDSupported:  c.edidSupported,
	}
}
