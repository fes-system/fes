//go:build linux

// Package menudisplay presents RGBA frames through the local runtime. The
// runtime grants both menu slots of the FPGA scanout window; the client maps
// them cached, writes each frame into the slot scanout is not showing, and
// commits it. The runtime writes back those lines and controls the FPGA.
package menudisplay

import (
	"encoding/json"
	"sync"
)

const (
	Width      = 1280
	Height     = 720
	Stride     = Width * 4
	FrameBytes = Stride * Height
	SlotBytes  = 4 << 20
	Slots      = 2
	// Format is the slot pixel layout: XRGB8888 words, B, G, R, X bytes. The
	// client writes each pixel's alpha as X: idle MENU ignores it and a session
	// plane blends with it as premultiplied alpha.
	Format   = "bgrx8888"
	maxReply = 64 << 10
)

// Client serializes presents; one MenuDisplay worker drives it.
type Client struct {
	Path   string
	mu     sync.Mutex
	window *window
}

// window is one generation's grant, mapped once: both slots, and on a
// blitter grant the list region and texture heap too.
type window struct {
	generation   uint64
	mapping      []byte
	frameMapping bool
	// held[s] is the displayed sequence of the frame slot s holds, zero
	// when unknown. damage is the shown frame's damage against the frame
	// before it, nil for a whole frame.
	held   [Slots]uint64
	damage []Rect
	// heap is the textures resident in a blitter grant's heap. Every socket
	// peer shares that heap, so it holds only while no other peer has begun
	// a frame: prepared is this client's last preparation of the generation.
	heap     *blitHeap
	prepared uint64
	// minor is a blitter grant's menu-blitter minor.
	minor int
}

type Status struct {
	Available         bool       `json:"available"`
	FrameMapping      bool       `json:"frame_mapping"`
	Session           bool       `json:"session"`
	Focus             string     `json:"focus"`
	Error             *MenuError `json:"error"`
	availablePresent  bool
	PackageID         string `json:"package_id"`
	CoreGeneration    uint64 `json:"core_generation"`
	Generation        uint64 `json:"generation"`
	Width             int    `json:"width"`
	Height            int    `json:"height"`
	Stride            int    `json:"stride"`
	ByteCount         int    `json:"byte_count"`
	SlotBytes         int    `json:"slot_bytes"`
	Slots             int    `json:"slots"`
	Format            string `json:"format"`
	DisplayedSequence uint64 `json:"displayed_sequence"`
	Underflows        uint64 `json:"underflows"`
	// Picture is a session plane's machine picture as x, y, width and height.
	Picture []int `json:"picture"`
	// Paused is the pad button that ends an arcade game's own pause ("l"),
	// empty while the game runs.
	Paused string `json:"paused"`
	// Live is the runtime's periodic re-read of the idle display, absent
	// from runtimes that do not perform one.
	Live *Live `json:"live"`
}

// MenuError is the runtime's display-specific failure, distinct from its
// transport or overall status error.
type MenuError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Phase   string `json:"phase"`
}

// UnmarshalJSON remembers whether availability was explicitly reported.
// Startup must not mistake a missing field for a confirmed closed plane.
func (s *Status) UnmarshalJSON(data []byte) error {
	type plain Status
	var raw struct {
		plain
		Available *bool `json:"available"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = Status(raw.plain)
	if raw.Available != nil {
		s.Available = *raw.Available
		s.availablePresent = true
	}
	return nil
}

// StartupStatus is an identity-bound snapshot of the local runtime and its
// optional session plane. No host or guest acceptance is inferred from it.
type StartupStatus struct {
	State        string
	PackageID    string
	Generation   uint64
	Plane        *Status
	RuntimePID   int
	RuntimeStart string
}

// The runtime's verdicts on whether scanout is showing the frame it has
// committed. Only ScanoutFrameMismatched is a loss: ScanoutFrameUnknown
// costs at most one more probe interval before the next health check speaks,
// and that is the direction to err in, because the other direction is a
// complete frame uploaded to recover a display that was never lost.
const (
	ScanoutFrameUnknown    = "unknown"
	ScanoutFrameMatching   = "matching"
	ScanoutFrameMismatched = "mismatched"
)

// Live is what the runtime last measured on the display registers and the
// HDMI transmitter themselves, rather than what the last present set up. It
// is absent when the runtime has measured nothing, which is not the same as
// a healthy display.
type Live struct {
	Enabled  bool `json:"enabled"`
	Faulted  bool `json:"faulted"`
	Quiesced bool `json:"quiesced"`
	// DisplayedSequence is the register as that check read it, for logs and
	// diagnostics. It is a sample, not something to compare against the
	// sequence this client's own present returned: the present happens after
	// the check, so the two describe different instants and a healthy display
	// would read as lost on every frame. ScanoutFrame is that comparison,
	// made by the runtime where both numbers are read together.
	DisplayedSequence uint64 `json:"displayed_sequence"`
	// ScanoutFrame is the runtime's verdict on whether scanout is showing the
	// committed frame: ScanoutFrameMatching, ScanoutFrameMismatched, or
	// ScanoutFrameUnknown when no measurement describes the frame now on the
	// wire, which every present makes true until the next check. Empty from a
	// runtime that does not publish a verdict at all.
	ScanoutFrame string `json:"scanout_frame"`
	// UnderflowsTotal is the absolute hardware counter since the display was
	// programmed. The per-present one-scanline cap does not apply to it.
	UnderflowsTotal uint64 `json:"underflows_total"`
	// RecoveryAbandoned says the runtime has given this loss up: a
	// reactivation already failed for this reason, or its bounded budget is
	// spent. Older runtimes never send it, so false also means "not said".
	RecoveryAbandoned bool `json:"recovery_abandoned"`
	// Transmitter is present only when the runtime owns the ADV7513, and
	// carries all four reads or none.
	Transmitter *Transmitter `json:"transmitter"`
}

// Transmitter is one set of ADV7513 reads taken by the same health check.
type Transmitter struct {
	HotPlug bool `json:"hot_plug"`
	RxSense bool `json:"rx_sense"`
	PLLLock bool `json:"pll_lock"`
	VIC     int  `json:"vic"`
}

type Result struct {
	Generation        uint64 `json:"generation"`
	DisplayedSequence uint64 `json:"displayed_sequence"`
	Underflows        uint64 `json:"underflows"`
	// Timing is where this present's time went (diagnostics only).
	Timing Timing `json:"-"`
}

type reply struct {
	OK            bool    `json:"ok"`
	State         string  `json:"state"`
	Generation    *uint64 `json:"generation"`
	ActivePackage *struct {
		PackageID string `json:"package_id"`
	} `json:"active_package"`
	MenuDisplay *Status `json:"menu_display"`
	DisplayEDID *struct {
		Result string `json:"result"`
		Hex    string `json:"edid_hex"`
	} `json:"display_edid"`
	MenuFrame *struct {
		Generation        uint64  `json:"generation"`
		FrameMapping      bool    `json:"frame_mapping"`
		Slot              *int    `json:"slot"`
		Preparation       uint64  `json:"preparation"`
		Format            string  `json:"format"`
		Slots             int     `json:"slots"`
		SlotBytes         int     `json:"slot_bytes"`
		DisplayedSequence *uint64 `json:"displayed_sequence"`
		Underflows        uint64  `json:"underflows"`
		Blitter           *struct {
			Minor        int `json:"minor"`
			ListOffset   int `json:"list_offset"`
			Commands     int `json:"commands"`
			CommandBytes int `json:"command_bytes"`
			HeapOffset   int `json:"heap_offset"`
			HeapBytes    int `json:"heap_bytes"`
		} `json:"blitter"`
		Timing *struct {
			CleanUS       int64 `json:"clean_us"`
			BlitUS        int64 `json:"blit_us"`
			SubmitUS      int64 `json:"submit_us"`
			ScanoutWaitUS int64 `json:"scanout_wait_us"`
		} `json:"timing"`
	} `json:"menu_frame"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func New(path string) *Client { return &Client{Path: path} }
