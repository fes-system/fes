// SPDX-License-Identifier: GPL-3.0-or-later
package atapicd

import (
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// The CD-DA half of the control page. The service fills a ring of raw audio
// sectors ahead of the core's 44.1 kHz player and follows the position that the
// player reports. The protocol is the one of AtapiCdWindowService in
// sources/libmister-runtime/src/native/atapi_cd.cpp: every range has a
// generation, and words that the core tagged with another one are ignored.

type cddaState uint8

const (
	cddaIdle     cddaState = iota
	cddaStarting           // PLAY is set; the core hasn't taken over the range yet
	cddaPlaying
	cddaPaused
	cddaStopping // PLAY is clear; the core hasn't gone idle yet
	cddaStoppingForStart
)

const (
	cddaRingOffset = uint32(generated.FesPc386AtapiCdCddaOffset - generated.FesPc386AtapiCdControlOffset)
	// cddaRefillSectors bounds the storage reads between two looks at the packet mailbox.
	cddaRefillSectors = 16
	cddaStopTimeout   = 100 * time.Millisecond
	cddaStopPoll      = 250 * time.Microsecond
)

type cddaPump struct {
	state       cddaState
	startPaused bool
	gen         uint16
	start       uint32
	length      uint32 // sectors
	produced    uint32
	consumed    uint32
	playSeq     uint32 // the device's counters that the pump has acted on
	epoch       uint32
}

func (c *cddaPump) reset(d *Device) {
	*c = cddaPump{playSeq: d.audioPlaySeq, epoch: d.audioEpoch}
}

func (c *cddaPump) sync(d *Device) {
	c.playSeq = d.audioPlaySeq
	c.epoch = d.audioEpoch
}

func (c *cddaPump) writeControl(r regionMem, d *Device, play, pause bool) {
	val := uint64(d.audioControl.Volume[0])<<8 |
		uint64(d.audioControl.Volume[1])<<16 |
		uint64(d.audioControl.OutPortSel[0]&0x0f)<<24 |
		uint64(d.audioControl.OutPortSel[1]&0x0f)<<28 |
		uint64(c.gen)<<32
	if play {
		val |= uint64(generated.FesPc386AtapiCdCddaCtlPlayBit)
	}
	if pause {
		val |= uint64(generated.FesPc386AtapiCdCddaCtlPauseBit)
	}
	r.store64(generated.FesPc386AtapiCdCddaCtlOffset, val)
}

// refill writes up to limit sectors that the core has room for. A sector that
// can't be read plays as silence.
func (c *cddaPump) refill(r regionMem, d *Device, limit uint32) bool {
	if d.disc == nil {
		return false
	}
	written := uint32(0)
	for written < limit && c.produced < c.length && c.produced-c.consumed < generated.FesPc386AtapiCdCddaSlots {
		off := cddaRingOffset + c.produced%generated.FesPc386AtapiCdCddaSlots*generated.FesPc386AtapiCdRawSectorBytes
		dst := r.buf[off : off+generated.FesPc386AtapiCdRawSectorBytes]
		if !d.disc.ReadRaw2352(c.start+c.produced, dst) {
			clear(dst)
		}
		c.produced++
		written++
	}
	if written == 0 {
		return false
	}
	r.store64(generated.FesPc386AtapiCdCddaProducedOffset, uint64(c.produced)|uint64(c.gen)<<32)
	return true
}

func (c *cddaPump) startRange(r regionMem, d *Device) {
	c.gen++
	if c.gen == 0 {
		c.gen = 1
	}
	c.start = d.audioStartLBA
	c.length = d.audioEndLBA - d.audioStartLBA
	c.produced = 0
	c.consumed = 0
	c.startPaused = d.audioStatus == AudioPaused
	r.store64(generated.FesPc386AtapiCdCddaRangeOffset, uint64(c.start)|uint64(c.length)<<32)
	r.store64(generated.FesPc386AtapiCdCddaProducedOffset, uint64(c.gen)<<32)
	c.refill(r, d, generated.FesPc386AtapiCdCddaStartWatermark)
	c.writeControl(r, d, true, c.startPaused)
	c.state = cddaStarting
	c.sync(d)
}

// coreStatus returns what the player says about the current generation.
func (c *cddaPump) coreStatus(r regionMem) (seen, idle, done bool) {
	word := r.load64(generated.FesPc386AtapiCdCddaStatusOffset)
	seen = uint16(word>>32) == c.gen
	flags := uint32(word >> 48)
	return seen, seen && flags&generated.FesPc386AtapiCdCddaStatusIdleBit != 0,
		seen && flags&generated.FesPc386AtapiCdCddaStatusDoneBit != 0
}

// poll moves the pump on by one step.
func (c *cddaPump) poll(r regionMem, d *Device) bool {
	if c.state == cddaIdle && c.playSeq == d.audioPlaySeq && c.epoch == d.audioEpoch {
		return false
	}
	seen, idle, done := c.coreStatus(r)
	wantPlay := d.HasDisc() && (d.audioStatus == AudioPlaying || d.audioStatus == AudioPaused)
	newPlay := c.playSeq != d.audioPlaySeq
	newEpoch := c.epoch != d.audioEpoch
	progressed := false

	switch c.state {
	case cddaStopping, cddaStoppingForStart:
		if !wantPlay {
			c.state = cddaStopping
		} else if newPlay {
			c.state = cddaStoppingForStart
		}
		if !idle {
			return false
		}
		if c.state == cddaStoppingForStart {
			c.startRange(r, d)
		} else {
			c.state = cddaIdle
			c.sync(d)
		}
		return true
	case cddaStarting:
		if !seen {
			// PLAY has to stay set until the core has taken over this generation:
			// it ignores a stop before that.
			return c.refill(r, d, cddaRefillSectors)
		}
		progressed = true
		if idle {
			if done && !newPlay && wantPlay {
				c.finish(d)
			}
			c.writeControl(r, d, false, false)
			c.state = cddaIdle
		} else if c.startPaused {
			c.state = cddaPaused
		} else {
			c.state = cddaPlaying
		}
	}

	if c.state == cddaPlaying || c.state == cddaPaused {
		word := r.load64(generated.FesPc386AtapiCdCddaPositionOffset)
		if uint16(word>>48) == c.gen {
			consumed := min(uint32(word), c.length)
			completed := done || consumed >= c.length
			if consumed != c.consumed || completed {
				c.consumed = consumed
				progressed = true
				if completed {
					if !newPlay && wantPlay {
						c.finish(d)
					}
					c.writeControl(r, d, false, false)
					c.state = cddaIdle
				} else if !newPlay && wantPlay {
					d.syncAudioPosition(c.start+consumed, false)
				}
			}
		}
	}

	if newPlay || newEpoch {
		progressed = true
		switch {
		case wantPlay && c.state == cddaIdle && !newPlay:
			c.sync(d) // The range ended in the same step as a pause or a new volume.
		case wantPlay && c.state == cddaIdle:
			c.startRange(r, d)
			return true
		case wantPlay && newPlay:
			c.writeControl(r, d, false, false)
			c.state = cddaStoppingForStart
			c.sync(d)
			return true
		case wantPlay:
			paused := d.audioStatus == AudioPaused
			c.writeControl(r, d, true, paused)
			c.state = cddaPlaying
			if paused {
				c.state = cddaPaused
			}
			c.epoch = d.audioEpoch
		default:
			if c.state == cddaPlaying || c.state == cddaPaused {
				c.writeControl(r, d, false, false)
				c.state = cddaStopping
			}
			c.sync(d)
		}
	}
	if c.state == cddaPlaying || c.state == cddaPaused {
		progressed = c.refill(r, d, cddaRefillSectors) || progressed
	}
	return progressed
}

// finish tells the device that the range has played to its end.
func (c *cddaPump) finish(d *Device) {
	c.consumed = c.length
	d.syncAudioPosition(c.start+max(c.length, 1)-1, true)
}

// stop ends playback and waits until the core no longer reads the ring, so that
// the disc can go. It reports whether the core went idle in time.
func (c *cddaPump) stop(r regionMem, d *Device) bool {
	if c.state == cddaIdle {
		return true
	}
	deadline := time.Now().Add(cddaStopTimeout)
	for {
		seen, idle, _ := c.coreStatus(r)
		if c.state != cddaStarting || seen {
			c.writeControl(r, d, false, false)
			c.state = cddaStopping
			if idle {
				c.state = cddaIdle
				c.sync(d)
				return true
			}
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(cddaStopPoll)
	}
}
