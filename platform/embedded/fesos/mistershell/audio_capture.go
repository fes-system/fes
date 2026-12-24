// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
)

// ReadAudioCapturePCM performs a non-blocking drain of interleaved 48 kHz stereo
// signed-16 PCM frames into dst from the MiSTer shell 1.10+ 0x4143 capture FIFO
// (CSR at 0x38, pop data at 0x3c). Returns the number of stereo frames written
// (dst receives 2*frames int16s) and the poll status. It uses TryLock and never
// fails or poisons d on older shells or transient MMIO errors.
func (d *Driver) ReadAudioCapturePCM(dst []int16, clearFirst bool) (int, prshell.AudioCaptureStatus) {
	if d == nil || len(dst) < 2 {
		return 0, prshell.AudioCaptureUnavailable
	}
	maxFrames := len(dst) / 2
	if !d.mu.TryLock() {
		return 0, prshell.AudioCaptureBusy
	}
	defer d.mu.Unlock()
	if d.io == nil || !d.running || d.minor < 10 {
		return 0, prshell.AudioCaptureUnavailable
	}

	got := 0
	overflowed := false
	err := withBatch(d.io, func(io IO) error {
		csr, err := io.Read32(g.FesMisterShellAudioCapCsrOffset)
		if err != nil {
			return err
		}
		if (csr >> 16) != g.FesMisterShellAudioCapMagic {
			return ErrProtocol
		}
		if clearFirst {
			if err := io.Write32(g.FesMisterShellAudioCapCsrOffset, g.FesMisterShellAudioCapClear); err != nil {
				return err
			}
			csr, err = io.Read32(g.FesMisterShellAudioCapCsrOffset)
			if err != nil {
				return err
			}
			if (csr >> 16) != g.FesMisterShellAudioCapMagic {
				return ErrProtocol
			}
		}
		level := int(csr & g.FesMisterShellAudioCapLevelMask)
		count := level
		if count > maxFrames {
			count = maxFrames
		}
		for i := 0; i < count; i++ {
			word, err := io.Read32(g.FesMisterShellAudioCapPopOffset)
			if err != nil {
				break
			}
			dst[i*2] = int16(word >> 16)
			dst[i*2+1] = int16(word & 0xffff)
			got++
		}
		// The FIFO drops new samples once full, so the loss follows what it held.
		if got == level && (csr&g.FesMisterShellAudioCapOverflow) != 0 {
			if err := io.Write32(g.FesMisterShellAudioCapCsrOffset, g.FesMisterShellAudioCapClear); err == nil {
				overflowed = true
			}
		}
		return nil
	})
	if err != nil {
		return 0, prshell.AudioCaptureUnavailable
	}
	if overflowed {
		return got, prshell.AudioCaptureOverflowed
	}
	return got, prshell.AudioCaptureOK
}
