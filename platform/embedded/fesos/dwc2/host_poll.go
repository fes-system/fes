// SPDX-License-Identifier: GPL-3.0-or-later

package dwc2

import (
	"fmt"
	"time"
)

// PollKeyboard never spins waiting for device input. NAK retires the current
// attempt and preserves the interrupt data toggle. Call regularly to progress.
func (h *Host) PollKeyboard() ([]byte, error) {
	if h.gamepadMode {
		return nil, fmt.Errorf("dwc2: gamepad cannot supply keyboard reports")
	}
	return h.pollInput()
}

// PollKeyboardInto is the zero-allocation fast path for PollKeyboard. When a
// report completes it copies the 8-byte snapshot into dst and returns (8, nil);
// when no report is ready it returns (0, nil).
func (h *Host) PollKeyboardInto(dst []byte) (int, error) {
	if h.gamepadMode {
		return 0, fmt.Errorf("dwc2: gamepad cannot supply keyboard reports")
	}
	if len(dst) < 8 {
		return 0, fmt.Errorf("dwc2: keyboard report buffer too small")
	}
	r, err := h.pollInputRaw()
	if err != nil || r == nil {
		return 0, err
	}
	if len(r) == 0 || len(r) > len(dst) {
		return 0, fmt.Errorf("dwc2: invalid keyboard report length %d for buffer %d", len(r), len(dst))
	}
	return copy(dst, r), nil
}

func (h *Host) pollInput() ([]byte, error) {
	r, err := h.pollInputRaw()
	if err != nil || r == nil {
		return nil, err
	}
	return append([]byte(nil), r...), nil
}

func (h *Host) pollInputRaw() ([]byte, error) {
	if h.fault != nil {
		return nil, h.fault
	}
	if h.pollingPaused {
		return nil, nil
	}
	if h.irqSuspended {
		if err := h.pio(); err != nil {
			return nil, h.fail(err)
		}
		if err := h.link(); err != nil {
			return nil, h.fail(err)
		}
		h.resumeIRQ()
	}
	if h.healthStage != 0 || !h.pending.active && len(h.path) > 0 && !h.io.Now().Before(h.healthNext) {
		until := h.io.Now().Add(2 * time.Millisecond)
		for n := 0; n < 8; n++ {
			_, err := h.pollHubHealth()
			if err != nil {
				return nil, h.fail(err)
			}
			if h.healthStage == 0 || !h.io.Now().Before(until) {
				break
			}
		}
		if !h.draining {
			h.armIRQ()
		}
		return nil, nil
	}
	if !h.pending.active {
		if h.io.Now().Before(h.next) {
			if !h.draining {
				h.armIRQ()
			}
			return nil, nil
		}
		limit := 8
		if h.gamepadMode {
			limit = h.gamepad.MaxReportBytes()
		}
		if err := h.begin(h.config.Endpoint, h.config.MaxPacketSize, 3, true, h.toggle, nil, limit, h.io.Now().Add(500*time.Millisecond)); err != nil {
			return nil, h.fail(err)
		}
		if !h.draining {
			h.armIRQ()
		}
		return nil, nil
	}
	done, data, nak, err := h.pollStep()
	if err != nil {
		return nil, h.fail(err)
	}
	if !done {
		if !h.draining {
			h.armIRQ()
		}
		return nil, nil
	}
	h.next = h.io.Now().Add(h.interval)
	if nak {
		if !h.draining {
			h.armIRQ()
		}
		return nil, nil
	}
	if h.gamepadMode {
		if _, _, err := h.gamepad.Feed(data); err != nil {
			return nil, h.fail(err)
		}
	} else if len(data) != 8 {
		return nil, h.fail(fmt.Errorf("dwc2: short boot keyboard report"))
	}
	h.toggle ^= 2
	if irqTS := h.irqTimestampNS.Swap(0); irqTS > 0 {
		h.latency.record(h.io.Now().UnixNano() - irqTS)
	}
	if !h.draining {
		h.armIRQ()
	}
	return data, nil
}
