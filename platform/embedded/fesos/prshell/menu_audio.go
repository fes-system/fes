// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import "errors"

const (
	// MENU audio PCM FIFO register at fes_pr_bridge.computer + 0x0c (1030c).
	// Read returns {16'h4d41, 2'd0, full[13], empty[12], level[11:0]}.
	// Write pushes one packed 48 kHz stereo signed-16 frame {L[15:0], R[15:0]}.
	bridgeComputerMenuAudioOffset uint32 = 0x0c
	bridgeMenuAudioMagicShift            = 16
	bridgeMenuAudioMagic          uint32 = 0x4d41
	bridgeMenuAudioClearBit       uint32 = 0x01
	bridgeMenuAudioFIFODepth             = 2048
)

var errMenuAudioUnsupported = errors.New("prshell: menu audio FIFO unsupported")

// menuAudioBatcher brackets a bounded menu-audio FIFO burst with the platform
// device-mapping guard covering offsets 0x00..0x0f.
type menuAudioBatcher interface {
	WithMenuAudioBatch(func(BridgeMMIO) error) error
}

// PlayMenuAudioPCM writes a single non-blocking burst of 48 kHz interleaved
// stereo signed-16 PCM frames to the DE25 PR-shell MENU audio FIFO. It uses
// TryLock so UI sounds never stall the 60 Hz event loop and never poisons g
// on MMIO or unsupported-bitstream errors.
func (g *BridgeGP) PlayMenuAudioPCM(pcm48kStereo []int16) bool {
	if g == nil || len(pcm48kStereo) < 2 {
		return false
	}
	frames := len(pcm48kStereo) / 2
	if frames > bridgeMenuAudioFIFODepth {
		frames = bridgeMenuAudioFIFODepth
	}
	if !g.mu.TryLock() {
		return false
	}
	defer g.mu.Unlock()
	if g.poisoned || g.io == nil {
		return false
	}
	send := func(port BridgeMMIO) error {
		csr, err := port.Read32(bridgeComputerMenuAudioOffset)
		if err != nil {
			return err
		}
		if (csr >> bridgeMenuAudioMagicShift) != bridgeMenuAudioMagic {
			return errMenuAudioUnsupported
		}
		if err := port.Write32(bridgeComputerStatusOffset, bridgeMenuAudioClearBit); err != nil {
			return err
		}
		for i := 0; i < frames; i++ {
			word := uint32(uint16(pcm48kStereo[i*2]))<<16 | uint32(uint16(pcm48kStereo[i*2+1]))
			if err := port.Write32(bridgeComputerMenuAudioOffset, word); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	if batch, ok := g.io.(menuAudioBatcher); ok {
		err = batch.WithMenuAudioBatch(send)
	} else {
		err = send(g.io)
	}
	return err == nil
}

// PlayMenuAudioPCM queues a non-blocking menu UI feedback sound burst on the
// active PR shell session. It may fire both in the idle persona and during an
// in-session overlay over a running core; tenfoot.App gates active overlays.
func (s *Session) PlayMenuAudioPCM(pcm48kStereo []int16) bool {
	if s == nil || len(pcm48kStereo) < 2 {
		return false
	}
	if !s.mu.TryLock() {
		return false
	}
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.scanoutActive || s.gp == nil {
		return false
	}
	return s.gp.PlayMenuAudioPCM(pcm48kStereo)
}
