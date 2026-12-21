// SPDX-License-Identifier: GPL-3.0-or-later
package dreamcast

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// These offsets belong to fes_dreamcast_gdrom. With the HPS loader, 0x34
// and 0x38 writes always select the boot cursor and boot data, even when
// the status word advertises a CD-DA FIFO. Use the elapsed transport clock
// for PLAY and subcode. The native AICA mixer is independent of these writes.
const (
	statusReg    = 0x04
	requestReg   = 0x08
	writeReg     = 0x0c
	replyReg     = 0x10
	completeReg  = 0x14
	dmaDataReg   = 0x18
	consumedReg  = 0x1c
	dmaPushReg   = 0x20
	interruptReg = 0x24
	addressReg   = 0x28

	epochMask  = 0xffff0000
	running    = 1
	pending    = 2
	dmaPending = 4
	nativeAICA = 8
)

// Poll handles at most one guest request or DMA word. The caller must
// retire the session after an error, as a write may already have reached
// the FPGA. A failed transfer is never replayed.
func (d *Drive) Poll(bus Bus, cycle uint64) error {
	if d.fault == nil {
		d.fault = d.poll(bus, cycle)
	}
	return d.fault
}

func (d *Drive) poll(bus Bus, cycle uint64) error {
	d.polls++
	status, err := bus.Read32(statusReg)
	if err != nil {
		return err
	}
	d.mailboxStatus = status
	if epoch := status & epochMask; d.epoch != epoch {
		n, err := bus.Read32(consumedReg)
		if err != nil {
			return err
		}
		d.epoch, d.consumed, d.issued, d.publishedIRQ = epoch, n, false, 0
		d.modem = modem{}
		d.resetTask()
		d.control = 0
	}
	if status&running == 0 {
		return nil
	}
	if status&nativeAICA == 0 {
		return errors.New("Dreamcast drive requires native AICA")
	}
	if err := d.tick(cycle); err != nil {
		return err
	}
	n, err := bus.Read32(consumedReg)
	if err != nil {
		return err
	}
	if n != d.consumed {
		if !d.issued || n != d.consumed+1 || d.phase != dmaRead {
			return fmt.Errorf("unexpected GD-ROM consumption %d after %d", n, d.consumed)
		}
		d.advance(4)
		d.consumed, d.issued = n, false
	} else if status&dmaPending == 0 {
		// The status read precedes the count read. An accepted word
		// stays pending until the same edge that increments consumed.
		// An unchanged count and an empty slot mean that a competing
		// request blocked the push. Service that request before retrying.
		d.issued = false
	}
	if status&pending != 0 {
		return d.transaction(bus, cycle)
	}
	if irq := d.interrupt(); irq != d.publishedIRQ {
		d.publishedIRQ = irq
		if err := bus.Write32(interruptReg, d.epoch|irq); err != nil {
			return err
		}
	}
	if status&dmaPending != 0 || d.phase != dmaRead {
		return nil
	}
	if err := bus.Write32(dmaDataReg, binary.LittleEndian.Uint32(d.data)); err != nil {
		return err
	}
	if err := bus.Write32(dmaPushReg, d.epoch); err != nil {
		return err
	}
	// Resolve the offer at the next poll using its ordered status and
	// count reads. Never advance on the write acknowledgement alone.
	d.issued = true
	return nil
}

func (d *Drive) transaction(bus Bus, cycle uint64) error {
	req, err := bus.Read32(requestReg)
	if err != nil {
		return err
	}
	addr, err := bus.Read32(addressReg)
	if err != nil {
		return err
	}
	write, mask := req&0x10 != 0, req&15
	var data, reply uint32
	if write {
		data, err = bus.Read32(writeReg)
		if err != nil {
			return err
		}
	}
	wasDMA := d.phase == dmaRead
	if req&0x40 != 0 {
		reply, err = d.modem.access(cycle, addr, req&0x20 != 0, write, mask, data)
	} else {
		reply, err = d.access(addr, cycle, mask, write, data)
	}
	if err != nil {
		return err
	}
	if err := bus.Write32(replyReg, reply); err != nil {
		return err
	}
	d.publishedIRQ = d.interrupt()
	// The PIO transaction token identifies this completion.
	word := req&epochMask | d.publishedIRQ
	if wasDMA && d.phase != dmaRead {
		word |= 4
		d.issued = false
	}
	if err := bus.Write32(completeReg, word); err != nil {
		return err
	}
	d.transactions++
	d.lastAddress = addr
	return nil
}
