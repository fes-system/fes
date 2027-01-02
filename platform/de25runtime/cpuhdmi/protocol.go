// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import "github.com/fes-system/fes/sources/software/protocol"

// ConfigFromRequest translates validated presentation settings for either OS.
func ConfigFromRequest(req protocol.CpuHdmiRequest) (Config, error) {
	cfg := DefaultConfig()
	mode, err := ParsePresentMode(req.Mode)
	if err != nil {
		return cfg, err
	}
	scale, err := ParseScaleMode(req.Scale)
	if err != nil {
		return cfg, err
	}
	crt, err := ParseCRTMode(req.CRT)
	if err != nil {
		return cfg, err
	}
	cfg.Mode = mode
	cfg.Scale = scale
	cfg.CRT = crt
	if req.Stripes != 0 {
		cfg.Stripes = req.Stripes
	}
	if req.PollUS != 0 {
		cfg.PollUS = req.PollUS
	}
	if req.CPU != nil {
		cfg.CPU = *req.CPU
	}
	if req.Realtime != nil {
		cfg.Realtime = *req.Realtime
	}
	return cfg, nil
}

// ProtocolStatus exposes identical worker counters on Linux and FesOS.
func ProtocolStatus(s Status) protocol.CpuHdmiStatus {
	convertStats := func(st StageStats) protocol.CpuHdmiStageStats {
		return protocol.CpuHdmiStageStats{
			Calls:   st.Calls,
			TotalNS: st.TotalNS,
			MinNS:   st.MinNS,
			MaxNS:   st.MaxNS,
		}
	}
	return protocol.CpuHdmiStatus{
		State:                  s.State,
		Error:                  s.Error,
		Scale:                  s.Scale,
		Mode:                   s.Mode,
		Stripes:                s.Stripes,
		CRT:                    s.CRT,
		CPU:                    s.CPU,
		RealtimeActive:         s.RealtimeActive,
		HardwareStripeProgress: s.HardwareStripeProgress,
		HardwareRasterBeacon:   s.HardwareRasterBeacon,
		PollUS:                 s.PollUS,
		SourceWidth:            s.SourceWidth,
		SourceHeight:           s.SourceHeight,
		DeinterlacedEven:       s.DeinterlacedEven,
		DeinterlacedOdd:        s.DeinterlacedOdd,
		WallNS:                 s.WallNS,
		FramesPresented:        s.FramesPresented,
		SourceFramesObserved:   s.SourceFramesObserved,
		SourceFramesSkipped:    s.SourceFramesSkipped,
		SlotRaces:              s.SlotRaces,
		Underflows:             s.Underflows,
		StripesRendered:        s.StripesRendered,
		BeamWaits:              s.BeamWaits,
		MinBeamMarginLines:     s.MinBeamMarginLines,
		LastSourceSequence:     s.LastSourceSequence,
		LastDisplayedSequence:  s.LastDisplayedSequence,
		LastRasterV:            s.LastRasterV,
		CaptureWait:            convertStats(s.CaptureWait),
		ScaleWrite:             convertStats(s.ScaleWrite),
		Publish:                convertStats(s.Publish),
		ScanoutWait:            convertStats(s.ScanoutWait),
		CaptureToPublish:       convertStats(s.CaptureToPublish),
		CaptureToDisplayed:     convertStats(s.CaptureToDisplayed),
		FrameInterval:          convertStats(s.FrameInterval),
		StripeWait:             convertStats(s.StripeWait),
		BeamWait:               convertStats(s.BeamWait),
		StripeToScanout:        convertStats(s.StripeToScanout),
	}
}
