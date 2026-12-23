// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"encoding/binary"
	"errors"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// ErrEDIDUnavailable means the display's EDID cannot be read now: no open
// scanout reads it, or a newly connected display is still answering.
var ErrEDIDUnavailable = errors.New("scanout: display EDID not available now")

// EDID is what the display gave the FPGA, unchecked, or nil when the display
// has none.
func (o *OutputRefresh) EDID() ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range o.live {
		if raw, err := s.readEDID(); !errors.Is(err, ErrEDIDUnavailable) {
			return raw, err
		}
	}
	return nil, ErrEDIDUnavailable
}

// readEDID touches the EDID registers only of a scanout that reports them: any
// other faults on the access.
func (s *SessionScanout) readEDID() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.faulted {
		return nil, ErrEDIDUnavailable
	}
	io := s.cfg.IO
	mode, err := io.Read32(cg.FesDe25ScanoutCommandOffset)
	if err != nil {
		return nil, err
	}
	if mode&cg.FesDe25ScanoutEdidSupported == 0 {
		return nil, ErrEDIDUnavailable
	}
	status, err := io.Read32(cg.FesDe25ScanoutGuardEdidStatusOffset)
	if err != nil {
		return nil, err
	}
	switch status & cg.FesDe25ScanoutEdidResultMask {
	case cg.FesDe25ScanoutEdidResultNone, cg.FesDe25ScanoutEdidResultNoAcknowledge:
		return nil, nil
	}
	if status&cg.FesDe25ScanoutEdidValid == 0 {
		return nil, ErrEDIDUnavailable
	}
	raw := make([]byte, cg.FesDe25ScanoutEdidBytes)
	for at := uint32(0); at < cg.FesDe25ScanoutEdidBytes; at += 4 {
		if err := io.Write32(cg.FesDe25ScanoutGuardEdidStatusOffset, at); err != nil {
			return nil, err
		}
		word, err := io.Read32(cg.FesDe25ScanoutGuardEdidDataOffset)
		if err != nil {
			return nil, err
		}
		binary.LittleEndian.PutUint32(raw[at:], word)
	}
	// The pass number changes when the display does.
	after, err := io.Read32(cg.FesDe25ScanoutGuardEdidStatusOffset)
	if err != nil {
		return nil, err
	}
	if after != status {
		return nil, ErrEDIDUnavailable
	}
	return raw, nil
}
