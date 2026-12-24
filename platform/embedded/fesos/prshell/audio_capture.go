// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import "errors"

const (
	// Generic FPGA->CPU audio capture FIFO registers at
	// fes_pr_bridge.computer + 0x28 (CSR) and + 0x2c (pop data).
	// Read 0x28: {16'h4143, 1'b0, overflow, full, empty, level[11:0]}.
	// Write 0x28 bit 0: clear FIFO and overflow flag (W1S).
	// Read 0x2c: pop one packed 48 kHz stereo signed-16 frame {L[15:0], R[15:0]}.
	bridgeComputerAudioCapCSROffset uint32 = 0x28
	bridgeComputerAudioCapPopOffset uint32 = 0x2c
	bridgeAudioCapMagicShift               = 16
	bridgeAudioCapMagic             uint32 = 0x4143
	bridgeAudioCapClearBit          uint32 = 0x01
	bridgeAudioCapOverflowBit       uint32 = 0x4000
	bridgeAudioCapLevelMask         uint32 = 0x0fff
)

// AudioCaptureStatus reports the outcome of a non-blocking capture FIFO poll.
type AudioCaptureStatus int

const (
	// AudioCaptureUnavailable indicates no 0x4143 capture FIFO is active or MMIO failed.
	AudioCaptureUnavailable AudioCaptureStatus = iota
	// AudioCaptureBusy indicates temporary lock contention; callers preserve state and retry.
	AudioCaptureBusy
	// AudioCaptureOK indicates a healthy 0x4143 FIFO poll (even when 0 frames were queued).
	AudioCaptureOK
	// AudioCaptureOverflowed indicates the FIFO had overflowed before this drain completed
	// and was cleared after draining all queued samples so subsequent reads mark a gap.
	AudioCaptureOverflowed
)

var errAudioCaptureUnsupported = errors.New("prshell: audio capture FIFO unsupported")

// audioCaptureBatcher brackets a bounded capture FIFO drain with the platform
// device-mapping guard covering offsets 0x00..0x2f.
type audioCaptureBatcher interface {
	WithAudioCaptureBatch(func(BridgeMMIO) error) error
}

// ReadAudioCapturePCM performs a non-blocking drain of interleaved 48 kHz stereo
// signed-16 PCM frames into dst from the DE25 PR-shell 0x4143 capture FIFO.
// Returns the number of stereo frames written (dst receives 2*frames int16s)
// and the poll status. It uses TryLock and never poisons g on unsupported
// legacy 32-byte bridges or transient MMIO errors.
func (g *BridgeGP) ReadAudioCapturePCM(dst []int16, clearFirst bool) (int, AudioCaptureStatus) {
	if g == nil || len(dst) < 2 {
		return 0, AudioCaptureUnavailable
	}
	maxFrames := len(dst) / 2
	if !g.mu.TryLock() {
		return 0, AudioCaptureBusy
	}
	defer g.mu.Unlock()
	if g.poisoned || g.io == nil {
		return 0, AudioCaptureUnavailable
	}

	got := 0
	overflowed := false
	readFn := func(port BridgeMMIO) error {
		csr, err := port.Read32(bridgeComputerAudioCapCSROffset)
		if err != nil {
			return err
		}
		if (csr >> bridgeAudioCapMagicShift) != bridgeAudioCapMagic {
			return errAudioCaptureUnsupported
		}
		if clearFirst {
			if err := port.Write32(bridgeComputerAudioCapCSROffset, bridgeAudioCapClearBit); err != nil {
				return err
			}
			g.audioCapOverflowRemaining = 0
			csr, err = port.Read32(bridgeComputerAudioCapCSROffset)
			if err != nil {
				return err
			}
			if (csr >> bridgeAudioCapMagicShift) != bridgeAudioCapMagic {
				return errAudioCaptureUnsupported
			}
		}
		level := int(csr & bridgeAudioCapLevelMask)
		preLoss := g.audioCapOverflowRemaining > 0 || (csr&bridgeAudioCapOverflowBit) != 0
		if g.audioCapOverflowRemaining == 0 && (csr&bridgeAudioCapOverflowBit) != 0 {
			g.audioCapOverflowRemaining = level
		}
		limit := level
		if preLoss && g.audioCapOverflowRemaining < limit {
			limit = g.audioCapOverflowRemaining
		}
		count := limit
		if count > maxFrames {
			count = maxFrames
		}
		for i := 0; i < count; i++ {
			word, err := port.Read32(bridgeComputerAudioCapPopOffset)
			if err != nil {
				break
			}
			dst[i*2] = int16(word >> 16)
			dst[i*2+1] = int16(word & 0xffff)
			got++
		}
		// Preserve the original pre-loss snapshot boundary across partial drains so
		// post-loss samples accepted after space opens never precede the FESA gap.
		if preLoss {
			g.audioCapOverflowRemaining -= got
			if g.audioCapOverflowRemaining <= 0 || got == level {
				g.audioCapOverflowRemaining = 0
				if err := port.Write32(bridgeComputerAudioCapCSROffset, bridgeAudioCapClearBit); err == nil {
					overflowed = true
				}
			}
		}
		return nil
	}

	var err error
	if batch, ok := g.io.(audioCaptureBatcher); ok {
		err = batch.WithAudioCaptureBatch(readFn)
	} else {
		err = readFn(g.io)
	}
	if err != nil {
		return 0, AudioCaptureUnavailable
	}
	if overflowed {
		return got, AudioCaptureOverflowed
	}
	return got, AudioCaptureOK
}

// ReadAudioCapturePCM performs a non-blocking drain of interleaved 48 kHz stereo
// signed-16 PCM frames from the active PR shell session's 0x4143 capture FIFO.
func (s *Session) ReadAudioCapturePCM(dst []int16, clearFirst bool) (int, AudioCaptureStatus) {
	if s == nil || len(dst) < 2 {
		return 0, AudioCaptureUnavailable
	}
	if !s.mu.TryLock() {
		return 0, AudioCaptureBusy
	}
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.scanoutActive || s.gp == nil {
		return 0, AudioCaptureUnavailable
	}
	return s.gp.ReadAudioCapturePCM(dst, clearFirst)
}
