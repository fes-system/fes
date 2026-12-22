// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// ErrRefreshUnsupported means the loaded core outputs 60 Hz only. The rate is
// still remembered for a later core that offers it.
var ErrRefreshUnsupported = errors.New("scanout: this core outputs 60 Hz only")

// OutputRefresh is the refresh rate of one HDMI output. Each FPGA
// configuration starts at 60 Hz, so the rate is kept here and given to every
// scanout session that opens with it.
type OutputRefresh struct {
	mu     sync.Mutex
	want50 bool
	live   []*SessionScanout
	at50   atomic.Bool
}

// HDMIOutput is the board's only HDMI output.
var HDMIOutput OutputRefresh

// Hz is the rate the raster was last given.
func (o *OutputRefresh) Hz() uint32 {
	if o.at50.Load() {
		return 50
	}
	return 60
}

// Set remembers 50 or 60 Hz and applies it to the open sessions. The raster
// changes at its next frame boundary; no frame or slot is disturbed.
func (o *OutputRefresh) Set(hz int) error {
	if hz != 50 && hz != 60 {
		return fmt.Errorf("%w: refresh %d Hz", ErrReaderArgument, hz)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.want50 = hz == 50
	var result error
	live := o.live[:0]
	for _, s := range o.live {
		supported, open, err := s.setRefresh50(o.want50)
		if !open {
			continue
		}
		live = append(live, s)
		if err := o.applied(supported, err); err != nil && result == nil {
			result = err
		}
	}
	clear(o.live[len(live):])
	o.live = live
	return result
}

func (o *OutputRefresh) applied(supported bool, err error) error {
	if err != nil {
		return err
	}
	o.at50.Store(supported && o.want50)
	if !supported && o.want50 {
		return ErrRefreshUnsupported
	}
	return nil
}

// adopt gives a newly opened session the remembered rate and keeps it for Set.
func (o *OutputRefresh) adopt(s *SessionScanout) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	supported, _, err := s.setRefresh50(o.want50)
	if err := o.applied(supported, err); err != nil && !errors.Is(err, ErrRefreshUnsupported) {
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

// setRefresh50 writes the mode command only to a scanout that reports it: an
// older one reads zero here and faults on a command it does not know.
func (s *SessionScanout) setRefresh50(want bool) (supported, open bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.faulted {
		return false, false, nil
	}
	mode, err := s.cfg.IO.Read32(cg.FesDe25ScanoutCommandOffset)
	if err != nil || mode&cg.FesDe25ScanoutModeSupported == 0 {
		return false, true, err
	}
	command := cg.FesDe25ScanoutCommandMode720p60
	if want {
		command = cg.FesDe25ScanoutCommandMode720p50
	}
	if err := s.cfg.IO.Write32(cg.FesDe25ScanoutCommandOffset, command); err != nil {
		return true, true, err
	}
	mode, err = s.cfg.IO.Read32(cg.FesDe25ScanoutCommandOffset)
	if err != nil {
		return true, true, err
	}
	if (mode&cg.FesDe25ScanoutModeRequested720p50 != 0) != want {
		return true, true, fmt.Errorf("%w: refresh request not taken (mode=%#x)", ErrReaderProtocol, mode)
	}
	return true, true, nil
}
