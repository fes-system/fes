// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"context"
	"errors"
	"time"
)

const (
	// MENU audio PCM FIFO register at fes_pr_bridge.computer + 0x0c (1030c).
	// Read returns {16'h4d41, 2'd0, full[13], empty[12], level[11:0]}.
	// Write pushes one packed 48 kHz stereo signed-16 frame {L[15:0], R[15:0]}.
	bridgeComputerMenuAudioOffset uint32 = 0x0c
	bridgeMenuAudioMagicShift            = 16
	bridgeMenuAudioMagic          uint32 = 0x4d41
	bridgeMenuAudioFullBit        uint32 = 1 << 13
	bridgeMenuAudioEmptyBit       uint32 = 1 << 12
	bridgeMenuAudioLevelMask      uint32 = 0x0fff
	bridgeMenuAudioClearBit       uint32 = 0x01
	bridgeMenuAudioFIFODepth             = 2048

	menuAudioStreamPollInterval = 10 * time.Millisecond
	menuAudioStreamMaxStalls    = 30
)

var errMenuAudioUnsupported = errors.New("prshell: menu audio FIFO unsupported")

// MenuAudioStatus summarizes the DE25 PR-shell 48 kHz stereo MENU audio FIFO (0x4d41).
type MenuAudioStatus struct {
	SessionActive bool
	ScanoutActive bool
	Supported     bool
	Full          bool
	Empty         bool
	Level         int
	Depth         int
}

// menuAudioBatcher brackets a bounded menu-audio FIFO burst with the platform
// device-mapping guard covering offsets 0x00..0x0f.
type menuAudioBatcher interface {
	WithMenuAudioBatch(func(BridgeMMIO) error) error
}

func (g *BridgeGP) withMenuAudioPort(fn func(BridgeMMIO) error) error {
	if batch, ok := g.io.(menuAudioBatcher); ok {
		return batch.WithMenuAudioBatch(fn)
	}
	return fn(g.io)
}

func decodeMenuAudioCSR(csr uint32) (supported, full, empty bool, level int) {
	if (csr >> bridgeMenuAudioMagicShift) != bridgeMenuAudioMagic {
		return false, false, false, 0
	}
	full = (csr & bridgeMenuAudioFullBit) != 0
	empty = (csr & bridgeMenuAudioEmptyBit) != 0
	level = int(csr & bridgeMenuAudioLevelMask)
	if full || level > bridgeMenuAudioFIFODepth {
		level = bridgeMenuAudioFIFODepth
	}
	return true, full, empty, level
}

// MenuAudioStatus reads the PR-shell 0x4d41 menu audio FIFO CSR without poisoning g.
func (g *BridgeGP) MenuAudioStatus() (MenuAudioStatus, error) {
	out := MenuAudioStatus{Depth: bridgeMenuAudioFIFODepth}
	if g == nil {
		return out, errors.New("prshell: bridge unavailable")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.poisoned || g.io == nil {
		return out, errors.New("prshell: bridge unavailable")
	}
	var csr uint32
	if err := g.withMenuAudioPort(func(port BridgeMMIO) error {
		var err error
		csr, err = port.Read32(bridgeComputerMenuAudioOffset)
		return err
	}); err != nil {
		return out, err
	}
	out.Supported, out.Full, out.Empty, out.Level = decodeMenuAudioCSR(csr)
	return out, nil
}

// MenuAudioStatus reports PR-shell session gating and 0x4d41 menu audio FIFO state.
func (s *Session) MenuAudioStatus() (MenuAudioStatus, error) {
	out := MenuAudioStatus{Depth: bridgeMenuAudioFIFODepth}
	if s == nil {
		return out, errors.New("prshell: session unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out.SessionActive = s.active && !s.poisoned
	out.ScanoutActive = s.scanoutActive
	if !out.SessionActive || !out.ScanoutActive || s.gp == nil {
		return out, nil
	}
	gpStatus, err := s.gp.MenuAudioStatus()
	if err != nil {
		return out, err
	}
	out.Supported = gpStatus.Supported
	out.Full = gpStatus.Full
	out.Empty = gpStatus.Empty
	out.Level = gpStatus.Level
	out.Depth = gpStatus.Depth
	return out, nil
}

// pushMenuAudioChunk writes up to available FIFO space of 48 kHz interleaved
// stereo PCM without poisoning g. When clearFirst is true, the FIFO is reset
// before writing up to bridgeMenuAudioFIFODepth frames.
func (g *BridgeGP) pushMenuAudioChunk(pcm48kStereo []int16, clearFirst bool) (int, error) {
	if g == nil || len(pcm48kStereo) < 2 {
		return 0, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.poisoned || g.io == nil {
		return 0, errors.New("prshell: bridge unavailable")
	}
	pushed := 0
	err := g.withMenuAudioPort(func(port BridgeMMIO) error {
		csr, err := port.Read32(bridgeComputerMenuAudioOffset)
		if err != nil {
			return err
		}
		supported, _, _, level := decodeMenuAudioCSR(csr)
		if !supported {
			return errMenuAudioUnsupported
		}
		space := bridgeMenuAudioFIFODepth - level
		if clearFirst {
			if err := port.Write32(bridgeComputerStatusOffset, bridgeMenuAudioClearBit); err != nil {
				return err
			}
			space = bridgeMenuAudioFIFODepth
		}
		if space <= 0 {
			return nil
		}
		frames := len(pcm48kStereo) / 2
		if frames > space {
			frames = space
		}
		for i := 0; i < frames; i++ {
			word := uint32(uint16(pcm48kStereo[i*2]))<<16 | uint32(uint16(pcm48kStereo[i*2+1]))
			if err := port.Write32(bridgeComputerMenuAudioOffset, word); err != nil {
				return err
			}
		}
		pushed = frames
		return nil
	})
	return pushed, err
}

func (g *BridgeGP) clearMenuAudio() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.poisoned || g.io == nil {
		return nil
	}
	return g.withMenuAudioPort(func(port BridgeMMIO) error {
		csr, err := port.Read32(bridgeComputerMenuAudioOffset)
		if err != nil {
			return err
		}
		supported, _, _, _ := decodeMenuAudioCSR(csr)
		if !supported {
			return errMenuAudioUnsupported
		}
		return port.Write32(bridgeComputerStatusOffset, bridgeMenuAudioClearBit)
	})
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
	return g.withMenuAudioPort(send) == nil
}

// PlayMenuAudioPCM queues a non-blocking menu UI feedback sound burst on the
// active PR shell session. It skips playback while a stereo test stream owns
// the FIFO (audioStreamMu) so UI clicks never cut off or pollute L/R tests.
// It may fire both in the idle persona and during an in-session overlay over a
// running core; tenfoot.App gates active overlays.
func (s *Session) PlayMenuAudioPCM(pcm48kStereo []int16) bool {
	if s == nil || len(pcm48kStereo) < 2 {
		return false
	}
	if !s.audioStreamMu.TryLock() {
		return false
	}
	defer s.audioStreamMu.Unlock()
	if !s.mu.TryLock() {
		return false
	}
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.scanoutActive || s.gp == nil {
		return false
	}
	return s.gp.PlayMenuAudioPCM(pcm48kStereo)
}

// StreamMenuAudioPCM paces 48 kHz interleaved stereo signed-16 PCM frames into
// the active PR-shell 0x4d41 menu audio FIFO. It acquires s.mu only per chunk
// so the main UI loop is never blocked across poll intervals.
func (s *Session) StreamMenuAudioPCM(ctx context.Context, pcm48kStereo []int16) error {
	return s.streamMenuAudioPCM(ctx, pcm48kStereo, menuAudioStreamPollInterval)
}

func (s *Session) streamMenuAudioPCM(ctx context.Context, pcm48kStereo []int16, pollInterval time.Duration) error {
	if s == nil {
		return errors.New("prshell: session unavailable")
	}
	if len(pcm48kStereo) < 2 {
		return errors.New("prshell: audio buffer too short")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if pollInterval <= 0 {
		pollInterval = menuAudioStreamPollInterval
	}
	if !s.audioStreamMu.TryLock() {
		return errors.New("prshell: audio test already playing")
	}
	defer s.audioStreamMu.Unlock()

	totalFrames := len(pcm48kStereo) / 2
	offset := 0
	stalled := 0
	for offset < totalFrames {
		if err := ctx.Err(); err != nil {
			s.bestEffortClearMenuAudio()
			return err
		}
		pushed, err := s.pushMenuAudioChunk(pcm48kStereo[offset*2:], offset == 0)
		if err != nil {
			return err
		}
		if pushed == 0 {
			stalled++
			if stalled >= menuAudioStreamMaxStalls {
				return errors.New("prshell: menu audio FIFO stalled (no 48 kHz drain)")
			}
		} else {
			stalled = 0
			offset += pushed
		}
		if offset >= totalFrames {
			break
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			s.bestEffortClearMenuAudio()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

func (s *Session) pushMenuAudioChunk(pcm48kStereo []int16, clearFirst bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.scanoutActive || s.gp == nil {
		return 0, errors.New("prshell: menu audio session inactive")
	}
	return s.gp.pushMenuAudioChunk(pcm48kStereo, clearFirst)
}

func (s *Session) bestEffortClearMenuAudio() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.scanoutActive || s.gp == nil {
		return
	}
	_ = s.gp.clearMenuAudio()
}
