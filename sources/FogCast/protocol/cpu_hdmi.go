package protocol

// CpuHdmiCapable reports whether an active package exposes the DE25 CPU-driven
// HDMI capture-to-scanout path (session display on allocated de25-scanout 1.3
// plus pc386 or native capture on supported DE25 profiles).
func CpuHdmiCapable(p *CorePackageStatus) bool {
	if p == nil ||
		!activeInterface(p, RuntimeContract{ID: "fes.video.session-display", Major: 1, Minor: 0}) ||
		!activeInterface(p, RuntimeContract{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3}) {
		return false
	}
	if p.ProgrammingProfile == DreamcastProfile && p.CoreID == DreamcastCore && applicationMachine(p) {
		return activeInterface(p, RuntimeContract{ID: "fes.capture.de25-native", Major: 1})
	}
	if p.ABI.ID == ComputerABIID && p.ABI.Major == 1 && (p.ABI.Minor == 0 || p.ABI.Minor == 1) &&
		(p.ProgrammingProfile == "" || p.ProgrammingProfile == "de25-linux-computer-v1" ||
			p.ProgrammingProfile == "de25-hdmi-pr-shell-v1") {
		return activeInterface(p, RuntimeContract{ID: "fes.capture.pc386-native", Major: 1, Minor: 0}) ||
			activeInterface(p, RuntimeContract{ID: "fes.capture.de25-native", Major: 1, Minor: 0})
	}
	if p.ProgrammingProfile == "de25-hdmi-pr-shell-v1" && p.ABI.Major == 1 && p.ABI.Minor == 0 &&
		(p.ABI.ID == "fes.application" || p.ABI.ID == "fes.simple-computer" || p.ABI.ID == "fes.simple-game") {
		return activeInterface(p, RuntimeContract{ID: "fes.capture.de25-native", Major: 1, Minor: 0})
	}
	if p.ABI.ID == "fes.mister-shell" && p.ABI.Major == 1 && p.ABI.Minor >= 3 &&
		(p.ProgrammingProfile == "" || p.ProgrammingProfile == "de25-mister-shell-v1") {
		return activeInterface(p, RuntimeContract{ID: "fes.capture.de25-native", Major: 1, Minor: 0})
	}
	return false
}

// CpuHdmiRequest controls the DE25 CPU HDMI capture-to-scanout worker on the
// active pc386 session. Start-only options must remain omitted on status/stop.
type CpuHdmiRequest struct {
	Action   string `json:"action"`
	Mode     string `json:"mode,omitempty"`
	Scale    string `json:"scale,omitempty"`
	CRT      string `json:"crt,omitempty"`
	Stripes  uint32 `json:"stripes,omitempty"`
	CPU      *int   `json:"cpu,omitempty"`
	Realtime *bool  `json:"realtime,omitempty"`
	PollUS   uint32 `json:"poll_us,omitempty"`
}

func (r CpuHdmiRequest) Valid() bool {
	switch r.Action {
	case "status", "stop":
		return r.Mode == "" && r.Scale == "" && r.CRT == "" &&
			r.Stripes == 0 && r.CPU == nil && r.Realtime == nil && r.PollUS == 0
	case "start":
		switch r.Mode {
		case "", "frame", "stripe", "beam":
		default:
			return false
		}
		switch r.Scale {
		case "", "nearest", "bilinear":
		default:
			return false
		}
		switch r.CRT {
		case "", "none", "scanlines", "grille", "shadow_mask", "crt_full":
		default:
			return false
		}
		if r.Stripes != 0 && (r.Stripes < 1 || r.Stripes > 16) {
			return false
		}
		if r.CPU != nil && (*r.CPU < 0 || *r.CPU > 63) {
			return false
		}
		if r.PollUS != 0 && (r.PollUS < 10 || r.PollUS > 5000) {
			return false
		}
		return true
	default:
		return false
	}
}

type CpuHdmiStageStats struct {
	Calls   uint64 `json:"calls"`
	TotalNS uint64 `json:"total_ns"`
	MinNS   uint64 `json:"min_ns"`
	MaxNS   uint64 `json:"max_ns"`
}

type CpuHdmiStatus struct {
	State                  string            `json:"state"`
	Error                  string            `json:"error,omitempty"`
	Scale                  string            `json:"scale"`
	Mode                   string            `json:"mode"`
	Stripes                uint32            `json:"stripes"`
	CRT                    string            `json:"crt"`
	CPU                    int               `json:"cpu"`
	RealtimeActive         bool              `json:"realtime_active"`
	HardwareStripeProgress bool              `json:"hardware_stripe_progress"`
	HardwareRasterBeacon   bool              `json:"hardware_raster_beacon"`
	PollUS                 uint32            `json:"poll_us"`
	SourceWidth            uint32            `json:"source_width"`
	DeinterlacedEven       uint64            `json:"deinterlaced_even,omitempty"`
	DeinterlacedOdd        uint64            `json:"deinterlaced_odd,omitempty"`
	SourceHeight           uint32            `json:"source_height"`
	WallNS                 uint64            `json:"wall_ns"`
	FramesPresented        uint64            `json:"frames_presented"`
	SourceFramesObserved   uint64            `json:"source_frames_observed"`
	SourceFramesSkipped    uint64            `json:"source_frames_skipped"`
	SlotRaces              uint64            `json:"slot_races"`
	Underflows             uint64            `json:"underflows"`
	StripesRendered        uint64            `json:"stripes_rendered"`
	BeamWaits              uint64            `json:"beam_waits"`
	MinBeamMarginLines     int32             `json:"min_beam_margin_lines"`
	LastSourceSequence     uint32            `json:"last_source_sequence"`
	LastDisplayedSequence  uint32            `json:"last_displayed_sequence"`
	LastRasterV            uint32            `json:"last_raster_v"`
	CaptureWait            CpuHdmiStageStats `json:"capture_wait"`
	ScaleWrite             CpuHdmiStageStats `json:"scale_write"`
	Publish                CpuHdmiStageStats `json:"publish"`
	ScanoutWait            CpuHdmiStageStats `json:"scanout_wait"`
	CaptureToPublish       CpuHdmiStageStats `json:"capture_to_publish"`
	CaptureToDisplayed     CpuHdmiStageStats `json:"capture_to_displayed"`
	FrameInterval          CpuHdmiStageStats `json:"frame_interval"`
	StripeWait             CpuHdmiStageStats `json:"stripe_wait"`
	BeamWait               CpuHdmiStageStats `json:"beam_wait"`
	StripeToScanout        CpuHdmiStageStats `json:"stripe_to_scanout"`
}

func (s CpuHdmiStatus) Valid() bool {
	switch s.State {
	case "idle", "running", "stopped", "failed":
		return true
	default:
		return false
	}
}

func (b DevelopmentMediaBinding) MatchesCpuHdmi(s Status) bool {
	return b.Valid() && !b.Stream && s.State == StateActive && s.Development &&
		s.Recovery == "" && s.LastError == nil && s.CorePackage != nil &&
		CpuHdmiCapable(s.CorePackage) &&
		s.CorePackage.PackageID == b.PackageID && s.CorePackage.Generation == b.Generation
}

func CpuHdmiRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "CPU HDMI request requires a valid action, options and package generation", Phase: "display"}
}

func CpuHdmiIdentityError() *APIError {
	return &APIError{Code: CodeBusy, Message: "CPU HDMI requires the current active DE25 capture-capable package generation", Phase: "admission"}
}
