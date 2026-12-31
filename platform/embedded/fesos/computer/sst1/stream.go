// Package sst1 posts little-endian SST-1 BAR records to the private DE25
// Voodoo feeder. The session owner supplies an ordered, bounded MMIO view
// of this slave only. The driver never opens a bridge or changes execution.
package sst1

import (
	"encoding/binary"
	"errors"
)

const (
	PeripheralOffset = 0x10340
	Span             = 32
	Capacity         = 2048
	identity         = 0x31545353
)

// IO offsets are relative to the feed slave, not the GP mailbox.
type IO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

var (
	ErrSession = errors.New("SST-1 stream unavailable or interrupted")
	ErrRecord  = errors.New("invalid SST-1 record")
)

// Producer is single-owner. Discard it on hold, reconfiguration or any
// failed transaction. A partial write cannot be retried unambiguously.
type Producer struct {
	io      IO
	count   uint32
	started bool
}

// Open requires a published boot surface and a fresh feeder.
func Open(io IO) (*Producer, error) {
	if io == nil {
		return nil, ErrSession
	}
	p := &Producer{io: io}
	id, err := io.Read32(0)
	if err != nil {
		return nil, err
	}
	if id != identity {
		return nil, ErrSession
	}
	if _, err = p.check(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Producer) check() (uint32, error) {
	if p.io == nil {
		return 0, ErrSession
	}
	state, err := p.io.Read32(16)
	if err != nil {
		return 0, err
	}
	want := uint32(1)
	if p.started {
		want = 3
	}
	if state&15 != want {
		return 0, ErrSession
	}
	accepted, err := p.io.Read32(20)
	if err != nil {
		return 0, err
	}
	if p.count != accepted {
		return 0, ErrSession
	}
	return state, nil
}

// Post prefills up to 16 KiB on the first call, then posts as many complete
// pairs as fit. A short count with nil error means yield and retry the suffix.
// Reads of the accepted counter order the previous MMIO writes.
func (p *Producer) Post(b []byte) (sent int, err error) {
	defer func() {
		if err != nil {
			p.io = nil
		}
	}()
	if len(b)%8 != 0 {
		return 0, ErrRecord
	}
	if _, err = p.check(); err != nil {
		return 0, err
	}
	room, err := p.io.Read32(4)
	if err != nil {
		return 0, err
	}
	if room > Capacity {
		return 0, ErrSession
	}
	for sent < len(b) && room != 0 {
		addr := binary.LittleEndian.Uint32(b[sent:])
		if addr&0xff000003 != 0 {
			return sent, ErrRecord
		}
		if err = p.io.Write32(8, addr); err != nil {
			return sent, err
		}
		if err = p.io.Write32(12, binary.LittleEndian.Uint32(b[sent+4:])); err != nil {
			return sent, err
		}
		sent += 8
		p.count++
		room--
	}
	if sent != 0 && !p.started {
		if err = p.io.Write32(16, 1); err != nil {
			return sent, err
		}
		p.started = true
	}
	_, err = p.check()
	return sent, err
}

// Drained reports that the submitted records have left staging, the card
// FIFO is empty and all rendering, swaps and memory responses have retired.
func (p *Producer) Drained() (bool, error) {
	state, err := p.check()
	if err != nil {
		p.io = nil
		return false, err
	}
	issued, err := p.io.Read32(24)
	if err != nil {
		p.io = nil
		return false, err
	}
	return state&16 == 0 && issued == p.count, nil
}

// Status samples the card only after all posted records have entered
// its FIFO. A busy card can return a valid sample before it drains.
func (p *Producer) Status() (uint32, bool, error) {
	if _, err := p.check(); err != nil {
		return 0, false, err
	}
	issued, err := p.io.Read32(24)
	if err != nil || issued != p.count {
		return 0, false, err
	}
	status, err := p.io.Read32(28)
	if err != nil {
		return 0, false, err
	}
	if _, err = p.check(); err != nil {
		return 0, false, err
	}
	return status, true, nil
}

const (
	SnapshotRequest = 0xfffffffe
	CounterCount    = 23
)

// Read the frozen bank only while the producer owns a drained session.
// Discard the whole sample if the aperture or session changes during readout.
func (p *Producer) snapshot(dst *[CounterCount * 4]byte) error {
	if err := readSnapshot(p.io, dst[:], 0x31504600|CounterCount); err != nil {
		return err
	}
	_, err := p.check()
	return err
}

func readSnapshot(bus IO, dst []byte, expected uint32) error {
	id, err := bus.Read32(8)
	if err != nil {
		return err
	}
	if id != expected {
		return ErrSession
	}
	for i := 0; i < len(dst)/4; i++ {
		v, e := bus.Read32(12)
		if e != nil {
			return e
		}
		binary.LittleEndian.PutUint32(dst[i*4:], v)
	}
	return nil
}
