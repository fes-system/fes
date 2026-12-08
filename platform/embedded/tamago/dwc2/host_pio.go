// SPDX-License-Identifier: GPL-3.0-or-later

package dwc2

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/usb"
)

func (h *Host) begin(ep uint8, mps uint16, kind uint32, in bool, pid uint32, out []byte, limit int, deadline time.Time) error {
	if err := h.link(); err != nil {
		return err
	}
	if err := h.pio(); err != nil {
		return err
	}
	if h.pending.active || h.io.Read32(hcchar)&channelEnable != 0 {
		return fmt.Errorf("dwc2: channel not retired")
	}
	if mps == 0 || mps > 64 || limit < 0 || limit > int(mps) || len(out) > int(mps) {
		return fmt.Errorf("dwc2: invalid packet bounds")
	}
	queue := h.io.Read32(nptxstatus)
	if kind == 3 {
		queue = h.io.Read32(ptxstatus)
	}
	if (queue>>16)&255 == 0 || (!in && int(queue&65535) < (len(out)+3)/4) {
		return fmt.Errorf("dwc2: FIFO/request queue unavailable")
	}
	size := uint32(len(out))
	if in {
		size = uint32(mps)
	}
	flags := uint32(mps) | uint32(ep&15)<<11 | kind<<18 | 1<<20 | h.address<<22
	if in {
		flags |= 1 << 15
	}
	if h.speed == 2 {
		flags |= 1 << 17
	}
	split := h.route.hub != 0
	if split && (h.rootSpeed != 0 || h.speed == 0 || h.route.port == 0 || h.route.hub > 127 || h.route.port > 127) {
		return fmt.Errorf("dwc2: invalid transaction translator route")
	}
	if split && kind == 3 {
		flags = (flags &^ uint32(3<<20)) | 3<<20
	}
	h.packetSequence++
	h.irqTimestampNS.Store(0)
	h.pending = packet{active: true, in: in, pid: pid, limit: limit, deadline: deadline, split: split, char: flags, transferSize: size, outLen: len(out)}
	copy(h.pending.outBuf[:], out)
	if split {
		h.pending.waiting = true
		return nil
	}
	return h.armPacket(false)
}

func (h *Host) pio() error {
	if !h.irqMode.Load() {
		if h.io.Read32(gahb)&(1<<5|1) != 0 || h.io.Read32(gintmask) != 0 || h.io.Read32(hcfg)&(1<<23) != 0 {
			return fmt.Errorf("dwc2: PIO/interrupt ownership changed")
		}
		return nil
	}
	h.irqMu.Lock()
	defer h.irqMu.Unlock()
	ahb := h.io.Read32(gahb)
	mask := h.io.Read32(gintmask)
	cfg := h.io.Read32(hcfg)
	chMask := h.io.Read32(haintmsk)
	if ahb&(1<<5) != 0 || cfg&(1<<23) != 0 {
		return fmt.Errorf("dwc2: PIO/interrupt ownership changed")
	}
	if h.irqActive.Load() {
		if ahb&gahbGlobalIRQ == 0 || (mask != 0 && mask != irqMask && mask != irqMaskSOF) || chMask != haintCh0 {
			return fmt.Errorf("dwc2: PIO/interrupt ownership changed")
		}
		return nil
	}
	if ahb&gahbGlobalIRQ != 0 || mask != 0 || chMask != 0 {
		return fmt.Errorf("dwc2: PIO/interrupt ownership changed")
	}
	return nil
}

// step consumes a fixed number of RX entries and register reads. Completion
// includes channel retirement; it never hands a still-owned buffer to callers.
func (h *Host) step() (done bool, data []byte, nak bool, err error) {
	defer func() {
		if err != nil {
			p := &h.pending
			err = fmt.Errorf("dwc2: packet address=%d endpoint=%d in=%t pid=%d split=%t complete_split=%t received=%t done=%t nak=%t halting=%t polls=%d toggle_rx=%d toggle_irqs=%d ack_irqs=%d nak_irqs=%d continuations=%d interval=%s last_continue={%s} service={last_gap_ns=%d max_gap_ns=%d}: %w",
				h.address, (p.char>>11)&15, p.in, p.pid, p.split, p.completeSplit, p.received, p.done, p.nak, p.halting, p.polls, p.toggleRX, p.toggleIRQs, p.ackIRQs, p.nakIRQs, p.continuations, h.interval, p.lastContinue, p.stepGapNS, p.maxStepGapNS, err)
			if p.firstToggle != nil {
				err = fmt.Errorf("%w; first toggle observation: %v", err, p.firstToggle)
			}
			err = fmt.Errorf("%w; channel_commands={%s}", err, h.channelCommands)
		}
	}()
	if err := h.pio(); err != nil {
		return false, nil, false, err
	}
	p := &h.pending
	if !p.active {
		return false, nil, false, fmt.Errorf("dwc2: no active packet")
	}
	p.polls++
	if p.polls > 1000000 {
		return false, nil, false, fmt.Errorf("dwc2: packet timeout")
	}
	now := h.io.Now()
	if !p.lastStep.IsZero() {
		p.stepGapNS = now.Sub(p.lastStep).Nanoseconds()
		if p.stepGapNS > p.maxStepGapNS {
			p.maxStepGapNS = p.stepGapNS
		}
	}
	p.lastStep = now
	if !now.Before(p.deadline) {
		return false, nil, false, fmt.Errorf("dwc2: packet timeout")
	}
	if err := h.link(); err != nil {
		return false, nil, false, err
	}
	if p.toggleRetry {
		return false, nil, false, h.rearmPeriodicToggle()
	}

	if p.waiting {
		frame := uint16(h.io.Read32(hfnum))
		if !p.completeSplit {
			// Start early in a USB frame, leaving time for TT work and completion.
			if frame&7 > 1 {
				return false, nil, false, nil
			}
			p.startFrame = frame
			if (p.char>>18)&3 == 3 {
				p.startFrame++
			}
		} else {
			age := uint16(frame - p.startFrame)
			if age >= 0x8000 {
				return false, nil, false, nil
			}
			if age > 7 || frame>>3 != p.startFrame>>3 || (p.char>>18)&3 == 3 && frame&7 == 7 {
				return false, nil, false, fmt.Errorf("dwc2: split completion missed its frame")
			}
			if uint16(frame-p.nextFrame) >= 0x8000 {
				return false, nil, false, nil
			}
		}
		p.waiting = false
		err := h.armPacket(p.completeSplit)
		return false, nil, false, err
	}
	for n := 0; n < 8; n++ {
		irq := h.io.Read32(gint)
		if irq&(1<<4) == 0 {
			break
		}
		// GRXSTSR observes the queue head without consuming it. Retain both
		// this sample and the destructive read if hardware returns a status
		// outside the PIO contract. Neither observation authorizes a retry.
		peek := h.io.Read32(rxpeek)
		v := h.io.Read32(rxpop)
		count := int((v >> 4) & 2047)
		kind := (v >> 17) & 15
		if v&15 != 0 {
			return false, nil, false, h.rxFault("unexpected RX channel", irq, peek, v)
		}
		switch kind {
		case 2:
			if !p.in || p.received || count > p.limit || (v>>15)&3 != p.pid || p.split && !p.completeSplit {
				return false, nil, false, h.rxFault("invalid RX size/PID/ownership", irq, peek, v)
			}
			p.received = true
			p.inLen = count
			for i := 0; i < count; i += 4 {
				var word [4]byte
				binary.LittleEndian.PutUint32(word[:], h.io.Read32(fifo))
				copy(p.inBuf[i:count], word[:min(4, count-i)])
			}
		case 3, 7:
			// Transfer-complete and channel-halted entries carry no FIFO
			// payload. BCNT/DPID are meaningful for IN-data status2 only;
			// hardware may retain the preceding packet's values here.
			// HCINT and channel retirement still govern completion below.
		case 5:
			// DWC2 discards an IN packet with an unexpected data toggle. This
			// record has no payload; the armed transfer can still receive the
			// expected packet. Do not rearm, advance PID or extend its deadline.
			// A translator may need TT clearing, outside this direct-IN path.
			if !p.in || p.split || p.received || p.done || p.halting {
				return false, nil, false, h.rxFault("unexpected data-toggle notification", irq, peek, v)
			}
			p.toggleRX++
			if p.firstToggle == nil {
				p.firstToggle = h.rxFault("IN data-toggle notification", irq, peek, v)
			}
		default:
			return false, nil, false, h.rxFault(fmt.Sprintf("unsupported RX status %d", kind), irq, peek, v)
		}
	}
	if h.io.Read32(gint)&(1<<4) != 0 {
		return false, nil, false, nil
	}
	ints := h.io.Read32(hcint)
	fatal := fatalChannel
	if p.in && !p.split {
		fatal &^= dataToggle
	}
	if p.split {
		fatal &^= 1 << 6
	}
	if ints&fatal != 0 {
		return false, nil, false, h.channelFault(ints)
	}
	if ints&dataToggle != 0 {
		p.toggleIRQs++
		h.io.Write32(hcint, dataToggle) // W1C only this notification.
		ints &^= dataToggle
	}
	// Non-split IN ACK-after-error notifications are not completion. Clear
	// only that notification so it cannot indefinitely block PIO continuation.
	// Split ACK keeps its translator state machine below; OUT/PING is unchanged.
	if p.in && !p.split && ints&(1<<5) != 0 {
		p.ackIRQs++
		h.io.Write32(hcint, 1<<5)
		ints &^= 1 << 5
	}
	// Slave-mode direct control IN queues tokens within the same transfer.
	// A NAK is a notification from one token, not that transfer's outcome:
	// another queued token can supply data/completion before we poll again.
	// Linux's slave control-IN mask likewise excludes NAK. Acknowledge only
	// this bit; real RX, completion and channel retirement remain mandatory.
	// Periodic, split and OUT NAKs keep their existing retirement semantics.
	if p.in && !p.split && (p.char>>18)&3 == 0 && ints&(1<<4) != 0 {
		p.nakIRQs++
		h.io.Write32(hcint, 1<<4)
		ints &^= 1 << 4
	}
	if ints&1 != 0 {
		p.done = true
	}
	if ints&(1<<4) != 0 {
		p.nak = true
	}
	if p.split {
		p.ack = p.ack || ints&(1<<5) != 0
		p.nyet = p.nyet || ints&(1<<6) != 0
	}
	if (p.done || p.received) && p.nak || p.ack && (p.done || p.received || p.nak || p.nyet) || p.nyet && (p.done || p.received || p.nak) {
		return false, nil, false, fmt.Errorf("dwc2: contradictory completion")
	}
	if p.done || p.nak || p.ack || p.nyet {
		if h.io.Read32(hcchar)&channelEnable != 0 {
			if !p.halting {
				h.writeChannel("retire", h.io.Read32(hcchar)|channelEnable|channelDisable)
				p.halting = true
			}
			return false, nil, false, nil
		}
		h.io.Write32(hcint, 0x7ff)
		if p.split && p.ack {
			if p.completeSplit {
				return false, nil, false, fmt.Errorf("dwc2: ACK during complete split")
			}
			p.completeSplit = true
			p.nextFrame = p.startFrame + 2
			p.waiting = true
			p.ack = false
			p.halting = false
			return false, nil, false, nil
		}
		if p.split && p.nyet {
			if !p.completeSplit {
				return false, nil, false, fmt.Errorf("dwc2: NYET during start split")
			}
			p.nextFrame = uint16(h.io.Read32(hfnum)) + 1
			p.waiting = true
			p.nyet = false
			p.halting = false
			return false, nil, false, nil
		}
		if p.split && p.done && !p.completeSplit {
			return false, nil, false, fmt.Errorf("dwc2: start split completed without ACK")
		}
		if p.done && p.in && !p.received {
			return false, nil, false, fmt.Errorf("dwc2: completion without RX packet")
		}
		p.active = false
		p.toggleRetiring, p.toggleRetry = false, false
		return true, p.inBuf[:p.inLen], p.nak, nil
	}
	if ints&(1<<1) != 0 && !p.periodicTogglePending() {
		return false, nil, false, fmt.Errorf("dwc2: unexplained channel halt")
	}

	return false, nil, false, h.continueIN()
}

func (h *Host) transfer(in bool, pid uint32, out []byte, limit int, deadline time.Time) ([]byte, error) {
	for retries := 0; retries < 1000; retries++ {
		if err := h.begin(0, h.ep0, 0, in, pid, out, limit, deadline); err != nil {
			return nil, err
		}
		for polls := 0; polls < 1000000; polls++ {
			done, data, nak, err := h.step()
			if err != nil {
				return nil, err
			}
			if done {
				if !nak {
					return data, nil
				}
				break
			}
			if polls&255 == 255 {
				runtime.Gosched()
			}
		}
		if h.pending.active {
			return nil, fmt.Errorf("dwc2: control poll budget exhausted")
		}
	}
	return nil, fmt.Errorf("dwc2: control NAK budget exhausted")
}

func (h *Host) request(requestType, request byte, value, index uint16, length int) (result []byte, err error) {
	phase, offset := "admit", 0
	defer func() {
		if err != nil {
			err = fmt.Errorf("dwc2: control address=%d type=%#02x request=%#02x value=%#04x index=%#04x length=%d phase=%s offset=%d ep0=%d: %w",
				h.address, requestType, request, value, index, length, phase, offset, h.ep0, err)
		}
	}()
	if length < 0 || length > usb.MaxConfigurationBytes || (length != 0 && requestType&0x80 == 0) {
		return nil, fmt.Errorf("dwc2: unsupported control request")
	}
	setup := []byte{requestType, request, byte(value), byte(value >> 8), byte(index), byte(index >> 8), byte(length), byte(length >> 8)}
	deadline := h.controlDeadline(h.io.Now().Add(2 * time.Second))
	phase = "setup"
	if _, err := h.transfer(false, 3, setup, 0, deadline); err != nil {
		return nil, err
	}
	var data []byte
	pid := uint32(2)
	for len(data) < length {
		phase, offset = "data", len(data)
		packet, err := h.transfer(true, pid, nil, min(int(h.ep0), length-len(data)), deadline)
		if err != nil {
			return nil, err
		}
		data = append(data, packet...)
		pid ^= 2
		if len(packet) < int(h.ep0) {
			break
		}
	}
	// No-data requests use IN status; control reads use OUT status. DATA1.
	phase, offset = "status", len(data)
	if _, err := h.transfer(length == 0, 2, nil, 0, deadline); err != nil {
		return nil, err
	}
	return data, nil
}

func (h *Host) enumerate() error {
	return h.discover()
}
