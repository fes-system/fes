// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/fes-system/fes/platform/de25runtime/displaymode"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

// ErrRefreshUnsupported means the loaded core outputs 60 Hz only. The rate is
// still remembered for a later core that offers it.
var ErrRefreshUnsupported = errors.New("scanout: this core outputs 60 Hz only")

// ErrResolutionUnsupported means the loaded core or bound scanout grant
// outputs 720p only. The requested 1080p preference is still remembered for a
// later 1080p-capable session with a 16 MiB dual-slot grant.
var ErrResolutionUnsupported = errors.New("scanout: this core outputs 720p only")

// OutputRefresh tracks the resolution and refresh rate of one HDMI output.
// Each FPGA configuration starts at 720p60, so the requested mode is kept here
// and given to every scanout session that opens with it.
type OutputRefresh struct {
	mu       sync.Mutex
	want50   bool
	want1080 bool
	live     []*SessionScanout
	at50     atomic.Bool
	at1080   atomic.Bool
	cap1080  atomic.Bool
}

// HDMIOutput is the board's only HDMI output.
var HDMIOutput OutputRefresh

// Hz is the refresh rate the raster was last given.
func (o *OutputRefresh) Hz() uint32 {
	if o.at50.Load() {
		return 50
	}
	return 60
}

// Mode is the active output mode the raster was last given.
func (o *OutputRefresh) Mode() displaymode.Mode {
	if o.at1080.Load() {
		if o.at50.Load() {
			return displaymode.Mode1080p50
		}
		return displaymode.Mode1080p60
	}
	if o.at50.Load() {
		return displaymode.Mode720p50
	}
	return displaymode.Mode720p60
}

// RequestedMode returns the remembered display mode preference.
func (o *OutputRefresh) RequestedMode() displaymode.Mode {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.want1080 {
		if o.want50 {
			return displaymode.Mode1080p50
		}
		return displaymode.Mode1080p60
	}
	if o.want50 {
		return displaymode.Mode720p50
	}
	return displaymode.Mode720p60
}

// Supports1080p reports whether the last adopted or updated session supports
// dual-slot 1080p output (hardware capability bit + 16 MiB DMA grant).
func (o *OutputRefresh) Supports1080p() bool {
	return o.cap1080.Load()
}

// Set remembers 50 or 60 Hz (keeping the current resolution preference) and
// applies it to open sessions at the next frame boundary.
func (o *OutputRefresh) Set(hz int) error {
	if hz != 50 && hz != 60 {
		return fmt.Errorf("%w: refresh %d Hz", ErrReaderArgument, hz)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.want50 = hz == 50
	return o.applyAllLocked(false)
}

// SetMode remembers a 720p/1080p 50/60 Hz display mode and applies it to open
// sessions at the next frame boundary without disturbing frame/slot ownership.
func (o *OutputRefresh) SetMode(mode displaymode.Mode) error {
	if !mode.Valid() {
		return fmt.Errorf("%w: mode %v", ErrReaderArgument, mode)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.want1080 = mode.Is1080p()
	o.want50 = mode.Hz() == 50
	return o.applyAllLocked(true)
}

func (o *OutputRefresh) applyAllLocked(checkRes bool) error {
	var result error
	live := o.live[:0]
	for _, s := range o.live {
		hasRefresh, has1080, open, err := s.setDisplayMode(o.want1080, o.want50)
		if !open {
			continue
		}
		live = append(live, s)
		if err := o.applied(hasRefresh, has1080, checkRes, err); err != nil && result == nil {
			result = err
		}
	}
	clear(o.live[len(live):])
	o.live = live
	return result
}

func (o *OutputRefresh) applied(hasRefresh, has1080, checkRes bool, err error) error {
	if err != nil {
		return err
	}
	o.cap1080.Store(has1080)
	o.at50.Store(hasRefresh && o.want50)
	o.at1080.Store(has1080 && o.want1080)
	if !hasRefresh && o.want50 {
		return ErrRefreshUnsupported
	}
	if checkRes && !has1080 && o.want1080 {
		return ErrResolutionUnsupported
	}
	return nil
}

// adopt gives a newly opened session the remembered mode and keeps it for Set/SetMode.
func (o *OutputRefresh) adopt(s *SessionScanout) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	hasRefresh, has1080, _, err := s.setDisplayMode(o.want1080, o.want50)
	if err := o.applied(hasRefresh, has1080, false, err); err != nil && !errors.Is(err, ErrRefreshUnsupported) {
		return err
	}
	live := o.live[:0]
	for _, old := range o.live {
		if old.open() {
			live = append(live, old)
		}
	}
	clear(o.live[len(live):])
	o.live = append(live, s)
	return nil
}

func (s *SessionScanout) open() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.stopped && !s.faulted
}

// setDisplayMode writes the mode command only to a scanout that reports it: an
// older one reads zero here and faults on a command it does not know. Dual-slot
// 1080p is enabled only when both the hardware capability bit and a 16 MiB DMA
// grant are present; otherwise the session runs at 720p.
func (s *SessionScanout) setDisplayMode(want1080, want50 bool) (hasRefresh, has1080, open bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.faulted {
		return false, false, false, nil
	}
	mode, err := s.cfg.IO.Read32(cg.FesDe25ScanoutCommandOffset)
	if err != nil || mode&cg.FesDe25ScanoutModeSupported == 0 {
		return false, false, true, err
	}
	hw1080 := mode&cg.FesDe25ScanoutMode1080pSupported != 0
	has1080 = hw1080 && s.cfg.GrantSpan == cg.FesDe25ScanoutAllocationBytes1080p
	use1080 := want1080 && has1080

	var command uint32
	switch {
	case use1080 && want50:
		command = cg.FesDe25ScanoutCommandMode1080p50
	case use1080:
		command = cg.FesDe25ScanoutCommandMode1080p60
	case want50:
		command = cg.FesDe25ScanoutCommandMode720p50
		if hw1080 {
			command |= cg.FesDe25ScanoutMode1080pSupported
		}
	default:
		command = cg.FesDe25ScanoutCommandMode720p60
		if hw1080 {
			command |= cg.FesDe25ScanoutMode1080pSupported
		}
	}
	if err := s.cfg.IO.Write32(cg.FesDe25ScanoutCommandOffset, command); err != nil {
		return true, has1080, true, err
	}
	mode, err = s.cfg.IO.Read32(cg.FesDe25ScanoutCommandOffset)
	if err != nil {
		return true, has1080, true, err
	}
	if (mode&cg.FesDe25ScanoutModeRequested720p50 != 0) != want50 {
		return true, has1080, true, fmt.Errorf("%w: refresh request not taken (mode=%#x)", ErrReaderProtocol, mode)
	}
	if hw1080 && (mode&cg.FesDe25ScanoutModeRequested1080p != 0) != use1080 {
		return true, has1080, true, fmt.Errorf("%w: 1080p mode request not taken (mode=%#x)", ErrReaderProtocol, mode)
	}
	return true, has1080, true, nil
}
