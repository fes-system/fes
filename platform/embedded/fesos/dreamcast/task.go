// SPDX-License-Identifier: GPL-3.0-or-later
package dreamcast

import (
	"encoding/binary"
	"fmt"
	"math"
)

type phase uint8

const (
	idle phase = iota
	resetting
	commandBusy
	receivePacket
	sendReply
	dmaRead
	pioRead
	setMode
)

const (
	taskBase     = 0x005f7000
	ready        = 0x40
	busy         = 0x80
	drq          = 8
	check        = 1
	nop          = 0
	deviceReset  = 8
	commandDelay = 128
)

type taskFile struct {
	disc                                               disc
	phase                                              phase
	deadline                                           uint64
	status, errorReg, reason, device, command, control byte
	features, sectorCount, sense, asc                  byte
	count                                              uint16
	irq                                                bool
	packet                                             [12]byte
	response                                           [408]byte
	mode                                               [32]byte
	pos, end                                           int
	// The reported head stays on the last sector delivered. The data
	// cursor can already point at the next track.
	head, fad, remaining uint32
	raw                  [rawBytes]byte
	data                 []byte
	readFailures         uint64

	audio playback
}

func (t *taskFile) resetTask() {
	t.phase, t.irq, t.audio, t.head = idle, false, playback{}, 150
	t.status, t.errorReg, t.reason, t.device, t.count = 0, 1, 1, 0xa0, 0xeb14
	t.sense, t.features, t.sectorCount, t.asc = 0, 0, 0, 0
}

func (t *taskFile) interrupt() uint32 {
	if t.irq && t.control&2 == 0 {
		return 1
	}
	return 0
}

func (t *taskFile) finish(sense, flags, asc byte) {
	t.sense, t.asc, t.errorReg = sense, asc, sense<<4|flags
	t.status = ready
	if sense != 0 || flags != 0 {
		t.status |= check
	}
	t.reason, t.irq, t.phase = 3, true, idle
}

func (t *taskFile) complete() { t.finish(0, 0, 0) }

func (t *taskFile) tick(cycle uint64) error {
	if t.audio.state == playing && cycle > t.audio.cycle {
		t.advanceAudio(cycle)
	}
	if cycle < t.deadline {
		return nil
	}
	if t.phase == resetting {
		t.resetTask()
		return nil
	}
	if t.phase != commandBusy {
		return nil
	}
	switch t.command {
	case nop:
		t.finish(t.sense, 4, t.asc) // ABRT retains the current sense key.
	case deviceReset:
		t.resetTask()
	case 0xef: // SET FEATURES
		mode := t.sectorCount
		pio := mode <= 1 || mode >= 8 && mode <= 12
		dma := mode >= 0x20 && mode <= 0x22
		if t.features == 3 && (pio || dma) {
			t.complete()
		} else {
			t.finish(0, 4, 0)
		}
	case 0x90:
		t.finish(0, 1, 0)
	case 0xa0:
		t.phase, t.status, t.reason, t.pos = receivePacket, ready|drq, 1, 0
	default:
		return fmt.Errorf("unsupported GD-ROM command %#x", t.command)
	}
	return nil
}

func (t *taskFile) loadSector() {
	t.data = t.disc.read(t.fad, &t.raw)
	if t.data == nil {
		t.readFailures++
		t.finish(3, 0, 0x11)
		return
	}
	if t.phase == pioRead {
		t.count, t.status, t.irq = dataBytes, ready|drq, true
	}
}

func (t *taskFile) advance(n int) {
	t.data = t.data[n:]
	if len(t.data) == 0 {
		t.head = t.fad
		t.fad++
		t.remaining--
		if t.remaining == 0 {
			t.complete()
		} else {
			t.loadSector()
		}
	}
}

func (t *taskFile) word(cycle uint64, write bool, value uint32) (uint32, error) {
	switch {
	case write && t.phase == receivePacket:
		binary.LittleEndian.PutUint16(t.packet[t.pos:], uint16(value))
		t.pos += 2
		if t.pos == len(t.packet) {
			return 0, t.execute(cycle)
		}
	case write && t.phase == setMode:
		t.mode[t.pos] = byte(value)
		t.pos++
		if t.pos < t.end {
			t.mode[t.pos] = byte(value >> 8)
			t.pos++
		}
		if t.pos == t.end {
			t.complete()
		}
	case !write && t.phase == pioRead:
		w := binary.LittleEndian.Uint16(t.data)
		t.advance(2)
		return uint32(w), nil
	case !write && t.phase == sendReply:
		w := uint32(t.response[t.pos])
		t.pos++
		if t.pos < t.end {
			w |= uint32(t.response[t.pos]) << 8
			t.pos++
		}
		if t.pos == t.end {
			t.complete()
		}
		return w, nil
	}
	return 0, nil
}

func (t *taskFile) access(addr uint32, cycle uint64, mask uint32, write bool, value uint32) (uint32, error) {
	if addr == taskBase+0x80 && mask == 3 {
		return t.word(cycle, write, value)
	}
	if mask != 1 {
		return 0, fmt.Errorf("unexpected GD-ROM byte mask %#x at %#x", mask, addr)
	}
	v := byte(value)
	switch addr {
	case taskBase + 0x18: // Device control and alternate status (keeps IRQ).
		if write {
			wasReset := t.control&4 != 0
			t.control = v & 6
			if t.control&4 != 0 {
				t.audio, t.phase, t.status, t.irq = playback{}, resetting, busy, false
				t.deadline = math.MaxUint64
			} else if wasReset {
				t.deadline = cycle + commandDelay
			}
		}
		return uint32(t.status), nil
	case taskBase + 0x84:
		if write {
			t.features = v
		}
		return uint32(t.errorReg), nil
	case taskBase + 0x88:
		if write {
			t.sectorCount = v
		}
		return uint32(t.reason), nil
	case taskBase + 0x8c:
		return uint32(t.discType() | t.driveStatus()), nil
	case taskBase + 0x90:
		if write {
			t.count = t.count&0xff00 | uint16(v)
		}
		return uint32(t.count & 0xff), nil
	case taskBase + 0x94:
		if write {
			t.count = t.count&0xff | uint16(v)<<8
		}
		return uint32(t.count >> 8), nil
	case taskBase + 0x98:
		if write {
			t.device = v
		}
		return uint32(t.device), nil
	case taskBase + 0x9c: // Only primary status acknowledges the IRQ.
		resetActive := t.phase == resetting || t.phase == commandBusy && t.command == deviceReset
		if !write {
			t.irq = false
		} else if t.phase == idle || v == deviceReset && t.phase != resetting || v == nop && !resetActive {
			// NOP and DEVICE RESET cancel a data phase immediately. The
			// mailbox must discard the unconsumed word on this very poll.
			t.irq, t.command = false, v
			if v == deviceReset {
				t.audio = playback{}
			}
			t.deadline, t.phase, t.status = cycle+commandDelay, commandBusy, busy
		}
		return uint32(t.status), nil
	default:
		return 0, fmt.Errorf("unsupported GD-ROM register %#x", addr)
	}
}
