// SPDX-License-Identifier: GPL-3.0-or-later
package dreamcast

import (
	"encoding/binary"
	"fmt"
)

func (t *taskFile) driveStatus() byte {
	if len(t.disc) == 0 {
		return 7
	}
	if t.audio.state == playing {
		return 3
	}
	return 1
}

func (t *taskFile) discType() byte {
	if len(t.disc) == 0 {
		return 0
	}
	return 0x80
}

func (t *taskFile) reply(size int) {
	if size == 0 {
		t.complete()
		return
	}
	t.count, t.pos, t.end = uint16(size), 0, size
	t.phase, t.status, t.reason, t.irq = sendReply, ready|drq, 2, true
}

func putFAD(p []byte, fad uint32) {
	p[0], p[1], p[2] = byte(fad>>16), byte(fad>>8), byte(fad)
}

func fad(p []byte) uint32 { return uint32(p[0])<<16 | uint32(p[1])<<8 | uint32(p[2]) }

func (t *taskFile) toc() {
	first, last := 1, 2
	switch t.packet[1] {
	case 0:
	case 1:
		first, last = 3, len(t.disc)
	default:
		t.finish(5, 0, 0x24)
		return
	}
	r := t.response[:]
	for i := range r {
		r[i] = 0xff
	}
	for n := first; n <= last; n++ {
		track := t.disc[n-1]
		pos := (n - 1) * 4
		r[pos] = track.controlADR()
		putFAD(r[pos+1:], track.Start)
	}
	r[396], r[400], r[404] = t.disc[first-1].controlADR(), t.disc[last-1].controlADR(), 0x41
	putFAD(r[397:], uint32(first)<<16)
	putFAD(r[401:], uint32(last)<<16)
	putFAD(r[405:], t.disc[last-1].End)
	t.reply(min(len(r), int(binary.BigEndian.Uint16(t.packet[3:]))))
}

func (t *taskFile) subcode() {
	n := t.disc.trackAt(t.head)
	if t.packet[1] != 1 || n == 0 {
		t.finish(5, 0, 0x24)
		return
	}
	track := t.disc[n-1]
	r := t.response[:]
	r[1], r[3], r[4], r[5], r[6] = t.audio.code(), 14, track.controlADR(), byte(n), 1
	putFAD(r[7:], t.head-track.Start)
	putFAD(r[11:], t.head)
	t.reply(min(14, int(binary.BigEndian.Uint16(t.packet[3:]))))
}

func (t *taskFile) startRead() {
	if t.packet[1] != 0x20 && t.packet[1] != 0x24 {
		t.finish(5, 0, 0x24)
		return
	}
	start, count := fad(t.packet[2:]), fad(t.packet[8:])
	if !t.disc.covers(start, start+max(1, count), 4) {
		t.finish(5, 0, 0x21)
		return
	}
	if count == 0 {
		t.complete()
		return
	}
	t.audio, t.fad, t.remaining = playback{}, start, count
	t.phase, t.reason, t.status = pioRead, 2, busy
	if t.features&1 != 0 {
		t.phase = dmaRead
	}
	t.loadSector()
}

func (t *taskFile) execute(cycle uint64) error {
	p, r := t.packet[:], t.response[:]
	if len(t.disc) == 0 {
		switch p[0] {
		case 0, 0x14, 0x15, 0x20, 0x21, 0x30, 0x31, 0x40:
			t.finish(2, 0, 0x3a) // No medium.
			return nil
		}
	}
	clear(r)
	start, size := int(p[2]), int(p[4])
	switch p[0] {
	case 0: // TEST UNIT READY
		t.complete()
	case 0x10: // REQUEST STATUS
		r[0] = t.driveStatus()
		if len(t.disc) != 0 {
			n := t.disc.trackAt(t.head)
			if n == 0 {
				t.finish(5, 0, 0x21)
				break
			}
			r[1], r[2], r[3], r[4] = t.discType()|t.audio.repeats, t.disc[n-1].controlADR(), byte(n), 1
			putFAD(r[5:], t.head)
		}
		t.reply(copy(r[:size], r[min(start, 10):10]))
	case 0x11: // REQUEST MODE
		t.reply(copy(r[:size], t.mode[min(start, len(t.mode)):]))
	case 0x12: // SET MODE
		t.pos = min(start, 10)
		t.count = uint16(min(size, 10-t.pos))
		if t.count == 0 {
			t.complete()
			break
		}
		t.end = t.pos + int(t.count)
		t.phase, t.status, t.reason, t.irq = setMode, ready|drq, 0, true
	case 0x13: // REQUEST ERROR
		r[0], r[2], r[8] = 0xf0, t.sense, t.asc
		t.reply(min(size, 10))
	case 0x14:
		t.toc()
	case 0x15: // REQUEST SESSION
		r[0] = t.driveStatus()
		switch p[2] {
		case 0:
			r[2] = 2
			putFAD(r[3:], t.disc.leadout())
		case 1, 2:
			r[2] = p[2]*2 - 1
			putFAD(r[3:], t.disc[r[2]-1].Start)
		default:
			t.finish(5, 0, 0x24)
			return nil
		}
		t.reply(min(size, 6))
	case 0x20: // CD PLAY
		t.play(cycle)
	case 0x21: // CD SEEK, pause
		if p[1] != 4 {
			t.finish(5, 0, 0x24)
			break
		}
		if t.audio.state == ended {
			t.audio = playback{}
		}
		t.audio.state = paused
		t.complete()
	case 0x30:
		t.startRead()
	case 0x31: // CD READ2
		t.finish(5, 0, 0x24)
	case 0x40:
		t.subcode()
	case 0x70, 0x71: // GD medium check and result
		if len(t.disc) == 0 {
			t.finish(5, 0, 0x24)
		} else if p[0] == 0x70 {
			t.complete()
		} else {
			// Each result byte is preceded by its stride.
			for i := 1; i < 130; i += 3 {
				r[i] = 3
			}
			r[2] = 0x1f
			t.reply(130)
		}
	default:
		return fmt.Errorf("unsupported GD-ROM packet %#x", p[0])
	}
	return nil
}
