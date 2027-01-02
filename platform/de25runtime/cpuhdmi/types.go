// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

var (
	// ErrCaptureBusy is returned when too many frame capture waiters are queued.
	ErrCaptureBusy = errors.New("cpuhdmi: too many concurrent frame capture requests")
	// ErrCaptureStopped is returned when the CPU-HDMI worker is not running or stops before fulfilling a capture.
	ErrCaptureStopped = errors.New("cpuhdmi: worker stopped before frame capture")
	// ErrCaptureInvalidSource is returned for unknown frame capture source selectors.
	ErrCaptureInvalidSource = errors.New("cpuhdmi: frame capture source must be auto, raw, or display")
)

const (
	CaptureSlotCount         = 3
	CaptureSlotBytes         = 2 << 20
	CaptureWindowOffset      = 0x00A00000
	CaptureTrailerOffset     = CaptureSlotBytes - 64
	CapturePaletteByteOffset = 0x1FF800
	CapturePaletteWordOffset = CapturePaletteByteOffset / 4

	CaptureStrideWordsBGRX   = 800
	CaptureStrideWordsRGB565 = 400
	CaptureStrideWordsIndex8 = 200
	CaptureStrideWordsBGR888 = 600

	NDSWidth  = 256
	NDSHeight = 192

	CaptureMagicBGRX   uint32 = 0x31435646 // "FVC1"
	CaptureMagicRGB565 uint32 = 0x36355646 // "FV56"
	CaptureMagicIndex8 uint32 = 0x31495646 // "FVI1"
	CaptureMagicBGR888 uint32 = 0x34325646 // "FV24"
	RasterBeaconMagic  uint32 = 0x52415354 // "RAST"

	trailerSeqWord  = 0
	trailerDimsWord = 1

	// CaptureDimsWidthMask extracts the 10-bit width from trailer word 1.
	// Writers store width in bits 9:0 and height in bits 25:16. Bits 10 and
	// 11 carry interlaced and field parity; older bitstreams leave them zero.
	CaptureDimsWidthMask  = 0x3FF
	CaptureDimsHeightMask = 0x3FF
	CaptureDimsInterlaced = 1 << 10
	CaptureDimsFieldOdd   = 1 << 11
	trailerMagicWord      = 4
	progressLoWord        = 6
	progressHiWord        = 7
	beaconWord            = 8
	beaconMagicWord       = 9
	formatTokenWord       = 10
	formatMagicWord       = 11
	rasterTotalLines      = 750
	beamHazardTimeout     = 25 * time.Millisecond

	ScanoutSlotCount = 2
	ScanoutSlotBytes = 4 << 20
	OutWidth         = kernels.CpuHdmiOutWidth
	OutHeight        = kernels.CpuHdmiOutHeight
	PictureLeft      = kernels.CpuHdmiPictureLeft
	PictureWidth     = kernels.CpuHdmiPictureWidth
	PictureHeight    = kernels.CpuHdmiPictureHeight
)

type ScaleMode uint8

const (
	ScaleNearest ScaleMode = iota
	ScaleBilinear
)

func (m ScaleMode) String() string {
	switch m {
	case ScaleNearest:
		return "nearest"
	case ScaleBilinear:
		return "bilinear"
	default:
		return "unknown"
	}
}

func ParseScaleMode(s string) (ScaleMode, error) {
	switch s {
	case "", "bilinear":
		return ScaleBilinear, nil
	case "nearest":
		return ScaleNearest, nil
	default:
		return ScaleNearest, fmt.Errorf("cpuhdmi: invalid scale mode %q", s)
	}
}

type CRTMode uint8

const (
	CRTNone CRTMode = iota
	CRTScanlines
	CRTGrille
	CRTShadowMask
	CRTFull
)

func (m CRTMode) String() string {
	switch m {
	case CRTNone:
		return "none"
	case CRTScanlines:
		return "scanlines"
	case CRTGrille:
		return "grille"
	case CRTShadowMask:
		return "shadow_mask"
	case CRTFull:
		return "crt_full"
	default:
		return "unknown"
	}
}

func ParseCRTMode(s string) (CRTMode, error) {
	switch s {
	case "", "none":
		return CRTNone, nil
	case "scanlines":
		return CRTScanlines, nil
	case "grille":
		return CRTGrille, nil
	case "shadow_mask":
		return CRTShadowMask, nil
	case "crt_full":
		return CRTFull, nil
	default:
		return CRTNone, fmt.Errorf("cpuhdmi: invalid CRT mode %q", s)
	}
}

type PresentMode uint8

const (
	ModeFrame PresentMode = iota
	ModeStripe
	ModeBeam
)

func (m PresentMode) String() string {
	switch m {
	case ModeFrame:
		return "frame"
	case ModeStripe:
		return "stripe"
	case ModeBeam:
		return "beam"
	default:
		return "unknown"
	}
}

func ParsePresentMode(s string) (PresentMode, error) {
	switch s {
	case "", "frame":
		return ModeFrame, nil
	case "stripe":
		return ModeStripe, nil
	case "beam":
		return ModeBeam, nil
	default:
		return ModeFrame, fmt.Errorf("cpuhdmi: invalid delivery mode %q", s)
	}
}

type CaptureFormat uint8

const (
	FormatBGRX8888 CaptureFormat = iota
	FormatRGB565
	FormatIndex8
	FormatBGR888
	// FormatDirect is copied as it is; the scaler never sees it.
	FormatDirect
)

func CaptureStrideWords(format CaptureFormat) uint64 {
	switch format {
	case FormatBGR888:
		return CaptureStrideWordsBGR888
	case FormatIndex8:
		return CaptureStrideWordsIndex8
	case FormatRGB565:
		return CaptureStrideWordsRGB565
	default:
		return CaptureStrideWordsBGRX
	}
}

// ParseCaptureDims unpacks trailer word 1. Zero flag bits mean progressive,
// matching every bitstream that predates interlaced capture metadata.
func ParseCaptureDims(dims uint32) (width, height int, interlaced, fieldOdd bool) {
	width = int(dims & CaptureDimsWidthMask)
	height = int((dims >> 16) & CaptureDimsHeightMask)
	interlaced = dims&CaptureDimsInterlaced != 0
	fieldOdd = dims&CaptureDimsFieldOdd != 0
	return width, height, interlaced, fieldOdd
}

// PackCaptureDims builds trailer word 1. Progressive frames leave the flag
// bits clear so the packed value matches the historical (height<<16)|width.
func PackCaptureDims(width, height int, interlaced, fieldOdd bool) uint32 {
	dims := uint32(width&CaptureDimsWidthMask) | uint32(height&CaptureDimsHeightMask)<<16
	if interlaced {
		dims |= CaptureDimsInterlaced
		if fieldOdd {
			dims |= CaptureDimsFieldOdd
		}
	}
	return dims
}

func CaptureFormatFromMagic(magic uint32) (CaptureFormat, bool) {
	switch magic {
	case CaptureMagicBGR888:
		return FormatBGR888, true
	case CaptureMagicBGRX:
		return FormatBGRX8888, true
	case CaptureMagicRGB565:
		return FormatRGB565, true
	case CaptureMagicIndex8:
		return FormatIndex8, true
	case CaptureMagicDirect:
		return FormatDirect, true
	default:
		return FormatBGRX8888, false
	}
}

// CaptureFormatName returns the canonical lowercase wire name for format.
func CaptureFormatName(format CaptureFormat) string {
	switch format {
	case FormatBGR888:
		return "fv24"
	case FormatIndex8:
		return "fvi1"
	case FormatRGB565:
		return "fv56"
	case FormatDirect:
		return "fvd1"
	default:
		return "fvc1"
	}
}

// CapturedFrame holds a tightly packed RGB24 snapshot captured from either a
// core's raw capture slot or the presented scanout display slot.
type CapturedFrame struct {
	Source        string
	CaptureFormat string
	Width         uint32
	Height        uint32
	Stride        uint32
	Sequence      uint32
	MonotonicNS   uint64
	RGB24         []byte
}

// NDSLayout selects dual-panel DS LCD arrangement for CPU-HDMI presentation and auto capture.
type NDSLayout uint8

const (
	NDSLayoutNone NDSLayout = iota
	NDSLayoutStacked
	NDSLayoutSideBySide
)

// Config configures CpuHdmiWorker capture polling, scaling, and scanout pacing.
type Config struct {
	Mode      PresentMode
	Scale     ScaleMode
	CRT       CRTMode
	Stripes   uint32
	PollUS    uint32
	CPU       int
	Realtime  bool
	NDSLayout NDSLayout
}

// DefaultConfig returns the default production CPU-HDMI runtime settings.
func DefaultConfig() Config {
	return Config{
		Mode:     ModeFrame,
		Scale:    ScaleBilinear,
		CRT:      CRTNone,
		Stripes:  8,
		PollUS:   250,
		CPU:      0,
		Realtime: true,
	}
}

func (c Config) normalized() Config {
	out := c
	if out.Stripes == 0 {
		out.Stripes = 8
	}
	if out.Stripes > 16 {
		out.Stripes = 16
	}
	if out.PollUS == 0 {
		out.PollUS = 250
	}
	if out.NDSLayout != NDSLayoutNone {
		// Keep both panels as complete nearest-neighbor captures without blending across their seam.
		out.Mode = ModeFrame
		out.Scale = ScaleNearest
		out.CRT = CRTNone
		out.Stripes = 1
	}
	return out
}

// OverlayView describes a premultiplied ARGB8888 1280x720 menu overlay snapshot.
type OverlayView struct {
	Pixels            uintptr
	StrideWords       uint32
	LeftNonEmpty      bool
	RightNonEmpty     bool
	CenterNonEmpty    bool
	RowCenterNonEmpty [OutHeight]uint8
	// Picture selects a programming layout in HDMI coordinates. Zero and
	// unknown layouts retain the normal centered 960x720 picture.
	Picture image.Rectangle
}

// ProgrammingPicture is the live HDMI area above a core's keyboard.
// Other cores have no programming layout.
func ProgrammingPicture(coreID string) image.Rectangle {
	switch coreID {
	case "fes.spectrum":
		return image.Rect(320, 0, 960, 480)
	case "fes.zx81":
		return image.Rect(280, 0, 1000, 540)
	case "fes.c64":
		// 2× PAL's 384×272 raster. Keep the same keyboard position for
		// 384×247 NTSC and let the vertical filter fit the full frame.
		return image.Rect(256, 0, 1024, 544)
	case "fes.nds":
		return image.Rect(400, 0, 880, 720)
	}
	return image.Rectangle{}
}

func (v *OverlayView) picture() image.Rectangle {
	if v != nil {
		switch v.Picture {
		case ProgrammingPicture("fes.spectrum"), ProgrammingPicture("fes.zx81"), ProgrammingPicture("fes.c64"):
			if v.Pixels != 0 {
				return v.Picture
			}
		case portraitPicture, ProgrammingPicture("fes.nds"), image.Rect(160, 180, 1120, 540):
			return v.Picture
		}
	}
	return image.Rect(PictureLeft, 0, PictureLeft+PictureWidth, PictureHeight)
}

// StageStats tracks nanosecond latency statistics for one pipeline stage.
type StageStats struct {
	Calls   uint64 `json:"calls"`
	TotalNS uint64 `json:"total_ns"`
	MinNS   uint64 `json:"min_ns"`
	MaxNS   uint64 `json:"max_ns"`
}

func (s *StageStats) Record(ns uint64) {
	if s.Calls == 0 || ns < s.MinNS {
		s.MinNS = ns
	}
	if ns > s.MaxNS {
		s.MaxNS = ns
	}
	s.Calls++
	s.TotalNS += ns
}

// Status mirrors runtime telemetry for /v1/session/cpu-hdmi.
type Status struct {
	State                  string     `json:"state"`
	Error                  string     `json:"error,omitempty"`
	Scale                  string     `json:"scale"`
	Mode                   string     `json:"mode"`
	Stripes                uint32     `json:"stripes"`
	CRT                    string     `json:"crt"`
	CPU                    int        `json:"cpu"`
	RealtimeActive         bool       `json:"realtime_active"`
	HardwareStripeProgress bool       `json:"hardware_stripe_progress"`
	HardwareRasterBeacon   bool       `json:"hardware_raster_beacon"`
	PollUS                 uint32     `json:"poll_us"`
	SourceWidth            uint32     `json:"source_width"`
	DeinterlacedEven       uint64     `json:"deinterlaced_even,omitempty"`
	DeinterlacedOdd        uint64     `json:"deinterlaced_odd,omitempty"`
	SourceHeight           uint32     `json:"source_height"`
	WallNS                 uint64     `json:"wall_ns"`
	FramesPresented        uint64     `json:"frames_presented"`
	SourceFramesObserved   uint64     `json:"source_frames_observed"`
	SourceFramesSkipped    uint64     `json:"source_frames_skipped"`
	SlotRaces              uint64     `json:"slot_races"`
	Underflows             uint64     `json:"underflows"`
	StripesRendered        uint64     `json:"stripes_rendered"`
	BeamWaits              uint64     `json:"beam_waits"`
	MinBeamMarginLines     int32      `json:"min_beam_margin_lines"`
	LastSourceSequence     uint32     `json:"last_source_sequence"`
	LastDisplayedSequence  uint32     `json:"last_displayed_sequence"`
	LastRasterV            uint32     `json:"last_raster_v"`
	CaptureWait            StageStats `json:"capture_wait"`
	ScaleWrite             StageStats `json:"scale_write"`
	Publish                StageStats `json:"publish"`
	ScanoutWait            StageStats `json:"scanout_wait"`
	CaptureToPublish       StageStats `json:"capture_to_publish"`
	CaptureToDisplayed     StageStats `json:"capture_to_displayed"`
	FrameInterval          StageStats `json:"frame_interval"`
	StripeWait             StageStats `json:"stripe_wait"`
	BeamWait               StageStats `json:"beam_wait"`
	StripeToScanout        StageStats `json:"stripe_to_scanout"`
}

// ScanoutInfo summarizes one session scanout commit or poll result.
type ScanoutInfo struct {
	// WaitDisplayed, when non-nil, fences an accepted flip. Only a
	// successful wait confirms the returned sequence is on screen.
	WaitDisplayed     func() (uint32, error)
	DisplayedSequence uint32
	Underflows        uint32
	CleanUS           uint32
	SubmitUS          uint32
	ScanoutWaitUS     uint32
}

// Mapping holds base addresses for the 3 capture slots and 2 scanout slots.
type Mapping struct {
	CaptureSlots [CaptureSlotCount]uintptr
	ScanoutSlots [ScanoutSlotCount]uintptr
	// DirectFrames is window offset DirectWindowOffset, or 0 where a backend
	// has no direct frames.
	DirectFrames uintptr
}

// Backend abstracts memory access, display scanout flips, and GP crop controls
// so Worker runs identically on DE25 hardware and in host -race unit tests.
type Backend interface {
	Open() (Mapping, error)
	Close()
	ReadTrailerWord(slot, wordIdx int) uint32
	ReadPalette(slot int, dst *[256]uint32)
	BackSlot() (uint8, error)
	PublishScanoutSlot(slot uint8) (ScanoutInfo, error)
	PollScanout() (ScanoutInfo, error)
	SetScanoutCrop(crop960 bool) error
	// RefreshHz is the output raster's rate, 50 or 60.
	RefreshHz() uint32
	SetPresenterSuppressed(suppressed bool) error
	CleanScanoutRange(slot int, byteLen uintptr)
	WriteFence()
	Now() time.Time
}
