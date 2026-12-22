// SPDX-License-Identifier: GPL-3.0-or-later
package dreamcast

const (
	playing = 0x11
	paused  = 0x12
	ended   = 0x13
	noAudio = 0x15
)

type playback struct {
	state, repeats       byte
	start, end, fraction uint32
	cycle                uint64
}

func (p playback) code() byte {
	if p.state == 0 {
		return noAudio
	}
	return p.state
}

func (t *taskFile) play(cycle uint64) {
	p := t.packet[:]
	if p[1] == 7 {
		if t.audio.state != paused || t.audio.end == 0 {
			t.finish(5, 0, 0x24)
			return
		}
		t.audio.state, t.audio.cycle = playing, cycle
		t.complete()
		return
	}
	start, end := fad(p[2:]), fad(p[8:])
	if end == 0 {
		end = t.disc.leadout()
	}
	if p[1] != 1 || start >= end {
		t.finish(5, 0, 0x24)
		return
	}
	if !t.disc.covers(start, end, 0) {
		t.finish(5, 0, 0x21)
		return
	}
	t.head = start
	t.audio = playback{state: playing, start: start, end: end, cycle: cycle, repeats: p[6] & 15}
	t.complete()
}

// CD-DA advances 75 sectors per second, or three every 8 million
// guest cycles. Split before multiplying to tolerate long intervals.
func (t *taskFile) advanceAudio(cycle uint64) {
	a := &t.audio
	elapsed := cycle - a.cycle
	a.cycle = cycle
	const period = 8_000_000
	parts := elapsed%period*3 + uint64(a.fraction)
	a.fraction = uint32(parts % period)
	frames := elapsed/period*3 + parts/period
	if frames == 0 {
		return
	}
	length := uint64(a.end - a.start)
	off := uint64(t.head-a.start) + frames
	if a.repeats != 15 {
		loops := off / length
		if loops > uint64(a.repeats) {
			a.repeats, a.state, t.head = 0, ended, a.end-1
			return
		}
		a.repeats -= byte(loops)
	}
	t.head = a.start + uint32(off%length)
}
