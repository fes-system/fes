// SPDX-License-Identifier: GPL-3.0-or-later

// Package dreamcast serves the DE25 GD-ROM mailbox during a native AICA
// session. A single worker owns the drive and handles one ordered poll at a
// time. The 200 MHz cycle counter includes the time between polls.
package dreamcast

import (
	"encoding/binary"
	"errors"
	"io"
	"math"

	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

// Bus addresses are byte offsets from the GD-ROM mailbox.
type Bus interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

// Drive binds one mounted disc to the current FPGA mailbox epoch.
type Drive struct {
	taskFile
	modem                         modem
	epoch, consumed, publishedIRQ uint32
	issued                        bool
	fault                         error
	polls, transactions           uint64
	mailboxStatus, lastAddress    uint32
}

// Progress is a copy of the drive worker's state. Status is the mailbox
// word sampled at poll entry. Consumed counts acknowledged 32-bit DMA
// words, and Transactions counts completed task-file and G2 requests.
// Issued marks a DMA offer awaiting confirmation on the next poll.
// FAD and Remaining retain the last sector cursor after an error.
type Progress struct {
	Polls, Transactions, ReadFailures uint64
	Status, Consumed, LastAddress     uint32
	FAD, Remaining, DataBytes         uint32
	Phase, Command, Packet            uint8
	Sense, ASC, TaskStatus            uint8
	Issued                            bool
}

// Progress must be serialized with Poll. It performs no bus access.
func (d *Drive) Progress() Progress {
	p := Progress{
		Polls: d.polls, Transactions: d.transactions, ReadFailures: d.readFailures,
		Status: d.mailboxStatus, Consumed: d.consumed, LastAddress: d.lastAddress,
		FAD: d.fad, Remaining: d.remaining, Issued: d.issued,
		Phase: uint8(d.phase), Command: d.command, Packet: d.packet[0],
		Sense: d.sense, ASC: d.asc, TaskStatus: d.status,
	}
	if d.phase == dmaRead || d.phase == pioRead {
		p.DataBytes = uint32(len(d.data))
	}
	return p
}

type track struct {
	dc.Track
	file io.ReaderAt
}

func (t track) controlADR() byte { return byte(t.Control<<4) | 1 }

type disc []track

// New retains the validated track table and its read-only sources. The
// caller owns their lifetime through the last Poll. Pass nil, nil to boot
// the BIOS with no medium.
func New(tracks []dc.Track, files map[string]io.ReaderAt) (*Drive, error) {
	if len(tracks) != 0 && (len(tracks) < 3 || len(tracks) > 99) {
		return nil, errors.New("invalid GD-ROM track count")
	}
	d := &Drive{epoch: math.MaxUint32}
	d.disc = make(disc, len(tracks))
	var prevEnd uint32
	for i, t := range tracks {
		// ParseGDI checks session layout. Also bound the sizes and byte
		// offsets used by the sector reader independently of its backend.
		validSize := t.Stride == rawBytes || t.Stride == dataBytes && t.Control == 4
		if files[t.Name] == nil || !validSize || t.Control != 4 && t.Control != 0 ||
			t.Start < prevEnd || t.Start >= t.End || t.End > 0xffffff ||
			t.Offset < 0 || t.Offset > math.MaxInt64-int64(t.End-t.Start)*int64(t.Stride) {
			return nil, errors.New("invalid GD-ROM source")
		}
		d.disc[i] = track{t, files[t.Name]}
		prevEnd = t.End
	}
	d.resetTask()
	d.mode = [32]byte{5: 0xb4, 6: 0x19, 9: 8}
	copy(d.mode[10:], "SE      Rev 6.43990408")
	return d, nil
}

func (m disc) leadout() uint32 {
	if len(m) == 0 {
		return 0
	}
	return m[len(m)-1].End
}

// trackAt returns a one-based track number. Gaps are not addressable.
func (m disc) trackAt(fad uint32) int {
	for i := len(m) - 1; i >= 0; i-- {
		if fad >= m[i].Start {
			if fad < m[i].End {
				return i + 1
			}
			break
		}
	}
	return 0
}

// Validate every sector before raising DRQ, including the first sector of
// a zero-length read. A read may span contiguous tracks of the same type.
func (m disc) covers(start, end, control uint32) bool {
	for start < end {
		n := m.trackAt(start)
		if n == 0 || m[n-1].Control != control {
			return false
		}
		start = m[n-1].End
	}
	return true
}

const (
	rawBytes  = 2352
	dataBytes = 2048
)

// read returns the data portion of a cooked or raw Mode 1 sector.
func (m disc) read(fad uint32, buf *[rawBytes]byte) []byte {
	n := m.trackAt(fad)
	if n == 0 {
		return nil
	}
	t := m[n-1]
	p := buf[:t.Stride]
	off := t.Offset + int64(fad-t.Start)*int64(t.Stride)
	got, err := t.file.ReadAt(p, off)
	if got != len(p) || err != nil && err != io.EOF {
		return nil
	}
	if len(p) == rawBytes {
		// Mode 1 sync marker, MSF and mode byte precede the user data.
		if p[0] != 0 || binary.LittleEndian.Uint64(p[1:]) != math.MaxUint64 ||
			p[9] != 0xff || p[10] != 0xff || p[11] != 0 || p[15] != 1 {
			return nil
		}
		p = p[16:]
	}
	return p[:dataBytes]
}
