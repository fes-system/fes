// SPDX-License-Identifier: GPL-3.0-or-later
package dreamcast

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"

	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

// The mock mailbox exposes no shortcuts to the task file. In particular,
// request completion and DMA update different counters.
type mailbox struct {
	t                                            *testing.T
	drive                                        *Drive
	cycle                                        uint64
	status, request, addr, data, reply, ack, irq uint32
	staged, pushes, consumed                     uint32
	refuse, fast                                 bool
	reads, writes                                int
	consumeAfterStatus                           bool
	fail                                         uint32
}

func (m *mailbox) Read32(reg uint32) (uint32, error) {
	m.reads++
	switch reg {
	case 0x04:
		status := m.status
		if m.consumeAfterStatus && status&4 != 0 {
			m.consumeAfterStatus = false
			m.status &^= 4
			m.consumed++
		}
		return status, nil
	case 0x08:
		return m.request, nil
	case 0x0c:
		return m.data, nil
	case 0x1c:
		return m.consumed, nil
	case 0x28:
		return m.addr, nil
	}
	m.t.Fatalf("unexpected read %#x", reg)
	return 0, nil
}

func (m *mailbox) Write32(reg, v uint32) error {
	m.writes++
	if reg == m.fail {
		return io.ErrClosedPipe
	}
	switch reg {
	case 0x10:
		m.reply = v
	case 0x14:
		if m.status&2 == 0 || (v^m.request)>>16 != 0 {
			m.t.Fatalf("bad token %#x", v)
		}
		m.ack, m.irq = v&7, v&1
		m.status &^= 2
		if m.ack&4 != 0 {
			m.status &^= 4
		}
	case 0x18:
		m.staged = v
	case 0x20, 0x24:
		if v>>16 != m.status>>16 {
			m.t.Fatalf("wrong epoch %#x", v)
		}
		if reg == 0x24 {
			m.irq = v & 1
			break
		}
		if m.status&6 != 0 {
			m.t.Fatal("DMA pushed with PIO or prior word pending")
		}
		m.pushes++
		if !m.refuse {
			if m.fast {
				m.consumed++
			} else {
				m.status |= 4
			}
		}
	default:
		m.t.Fatalf("unexpected write %#x including boot cursor/data", reg)
	}
	return nil
}

func (m *mailbox) poll(delta uint64) {
	m.t.Helper()
	m.cycle += delta
	if err := m.drive.Poll(m, m.cycle); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mailbox) access(addr, req, data uint32) uint32 {
	m.t.Helper()
	m.status |= 2
	m.request = ((m.request + 0x10000) & 0xffff0000) | req
	m.addr, m.data, m.reply = addr, data, math.MaxUint32
	m.poll(1)
	if m.status&2 != 0 {
		m.t.Fatal("guest request not completed")
	}
	return m.reply
}

func (m *mailbox) read(addr uint32) uint32  { return m.access(0x5f7000+addr, 0x21, 0) }
func (m *mailbox) write(addr, value uint32) { m.access(0x5f7000+addr, 0x31, value) }

func (m *mailbox) packet(p [12]byte) {
	m.t.Helper()
	m.write(0x9c, 0xa0)
	if m.read(0x18) != 0x80 {
		m.t.Fatal("PACKET omitted BSY")
	}
	m.poll(126)
	if m.read(0x9c) != 0x48 || m.read(0x88) != 1 {
		m.t.Fatal("missing packet request")
	}
	for i := 0; i < len(p); i += 2 {
		m.access(0x5f7080, 0x33, uint32(binary.LittleEndian.Uint16(p[i:])))
	}
}

func (m *mailbox) words(n int) []byte {
	p := make([]byte, n+1)
	for i := 0; i < n; i += 2 {
		binary.LittleEndian.PutUint16(p[i:], uint16(m.access(0x5f7080, 0x23, 0)))
	}
	if n&1 != 0 && p[n] != 0 {
		m.t.Fatal("odd reply leaked next byte")
	}
	return p[:n]
}

func mounted(t *testing.T) (*mailbox, []byte) {
	t.Helper()
	// Two high-density tracks share a file, with distinct sector widths.
	image := make([]byte, 17+2352+2048)
	raw := image[17:]
	for i := 1; i <= 10; i++ {
		raw[i] = 0xff
	}
	raw[15] = 1
	for i := 0; i < 2048; i++ {
		raw[i+16], raw[i+2352] = byte(i*7), byte(31-i)
	}
	files := map[string][]byte{"low": make([]byte, 2048), "cdda": make([]byte, 2352*5), "high": image}
	gdi := "4\n1 0 4 2048 low 0\n2 450 0 2352 cdda 0\n3 45000 4 2352 high 17\n4 45001 4 2048 high 2369\n"
	tracks, err := dc.ParseGDI([]byte(gdi), func(name string) (int64, error) { return int64(len(files[name])), nil })
	if err != nil {
		t.Fatal(err)
	}
	readers := make(map[string]io.ReaderAt)
	for name, p := range files {
		readers[name] = bytes.NewReader(p)
	}
	drive, err := New(tracks, readers)
	if err != nil {
		t.Fatal(err)
	}
	return &mailbox{t: t, drive: drive, status: 0x01230019}, raw
}

func TestNoDiscAndReset(t *testing.T) {
	drive, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := mailbox{t: t, drive: drive, status: 0x10009}
	if m.read(0x8c) != 7 || m.read(0x90) != 0x14 || m.read(0x94) != 0xeb {
		t.Fatal("empty drive signature")
	}
	m.packet([12]byte{})
	if m.read(0x18) != 0x41 || m.irq != 1 || m.read(0x9c) != 0x41 || m.irq != 0 || m.read(0x84) != 0x20 {
		t.Fatal("medium not present IRQ")
	}
	m.packet([12]byte{0x13, 4: 10})
	if got := m.words(10); got[0] != 0xf0 || got[2] != 2 || got[8] != 0x3a {
		t.Fatalf("sense %x", got)
	}
	m.write(0x18, 4)
	m.write(0x9c, 0)
	m.poll(500)
	if m.read(0x9c) != 0x80 {
		t.Fatal("NOP interrupted held reset")
	}
	m.write(0x18, 0)
	m.poll(128)
	if m.read(0x9c) != 0 || m.read(0x84) != 1 {
		t.Fatal("software reset")
	}
}

func TestTOCAndPIO(t *testing.T) {
	m, raw := mounted(t)
	m.packet([12]byte{0x14, 1, 0, 1, 0x98})
	toc := m.words(408)
	if toc[0] != 0xff || !bytes.Equal(toc[8:16], []byte{0x41, 0, 0xb0, 0x5e, 0x41, 0, 0xb0, 0x5f}) ||
		!bytes.Equal(toc[396:], []byte{0x41, 3, 0, 0, 0x41, 4, 0, 0, 0x41, 0, 0xb0, 0x60}) {
		t.Fatalf("high-density TOC %x", toc)
	}
	m.packet([12]byte{0x15, 0, 2, 0, 6})
	if !bytes.Equal(m.words(6), []byte{1, 0, 3, 0, 0xb0, 0x5e}) {
		t.Fatal("session 2")
	}
	m.packet([12]byte{0x30, 0x20, 0, 0xb0, 0x5e, 10: 2})
	if m.read(0x94) != 8 || m.read(0x9c) != 0x48 || !bytes.Equal(m.words(2048), raw[16:2064]) ||
		m.read(0x9c) != 0x48 || !bytes.Equal(m.words(2048), raw[2352:]) || m.read(0x9c) != 0x40 {
		t.Fatal("PIO user sectors")
	}
	m.packet([12]byte{0x40, 1, 0, 0, 14})
	if got := m.words(14); got[5] != 4 || got[13] != 0x5f {
		t.Fatalf("subcode cursor %x", got)
	}
	m.packet([12]byte{0x12, 0, 7, 0, 3})
	m.access(0x5f7080, 0x33, 0x0201)
	m.access(0x5f7080, 0x33, 0x0403)
	m.packet([12]byte{0x11, 0, 7, 0, 5})
	if got := m.words(5); !bytes.Equal(got, []byte{1, 2, 3, 'S', 'E'}) {
		t.Fatalf("mode %x", got)
	}
	raw[15] = 2
	m.packet([12]byte{0x30, 0x20, 0, 0xb0, 0x5e, 10: 1})
	if m.read(0x84) != 0x30 || m.read(0x9c) != 0x41 {
		t.Fatal("bad raw sync/mode accepted")
	}
}

func TestDMAOfferConfirmation(t *testing.T) {
	m, raw := mounted(t)
	m.write(0x84, 1)
	m.packet([12]byte{0x30, 0x24, 0, 0xb0, 0x5e, 10: 1})
	m.refuse = true
	reads := m.reads
	m.poll(1)
	if m.reads-reads != 2 || !m.drive.Progress().Issued {
		t.Fatal("expected only the initial status and count reads")
	}
	first := m.staged
	m.refuse = false
	// A PIO arriving at the push edge has priority. The rejected
	// offer cannot consume bytes or be retried during its reply.
	m.read(0x18)
	if m.pushes != 1 || m.drive.Progress().Issued || m.drive.Progress().DataBytes != 2048 {
		t.Fatal("rejected offer survived the PIO request")
	}
	m.poll(1)
	if m.pushes != 2 || m.staged != first {
		t.Fatal("expected the first word again")
	}
	m.consumeAfterStatus = true
	m.poll(1)
	if m.pushes != 2 || m.drive.Progress().Consumed != 1 || m.drive.Progress().Issued {
		t.Fatal("word taken between status and count was not confirmed exactly once")
	}
	m.fast = true
	reads = m.reads
	for i := 1; i <= 32; i++ {
		m.poll(1)
		if m.staged != binary.LittleEndian.Uint32(raw[16+i*4:]) || m.drive.Progress().Consumed != uint32(i) {
			t.Fatalf("word %d lost or repeated", i)
		}
	}
	if m.reads-reads != 2*32 {
		t.Fatalf("stream used %d reads", m.reads-reads)
	}
}

func TestDMAAndCancel(t *testing.T) {
	m, raw := mounted(t)
	m.consumed = math.MaxUint32
	m.write(0x84, 1)
	m.packet([12]byte{0x30, 0x24, 0, 0xb0, 0x5e, 10: 2})
	m.refuse = true
	m.poll(1)
	first := m.staged
	m.refuse = false
	m.poll(1)
	m.poll(2)
	if m.pushes != 2 || m.staged != first || first != 0x150e0700 {
		t.Fatal("stall changed first DMA word")
	}
	m.status &^= 4
	m.consumed++
	m.fast = true
	for i := 4; i < 4096; i += 4 {
		m.poll(100)
		p := raw[16+i:]
		if i >= 2048 {
			p = raw[2352+i-2048:]
		}
		if m.staged != binary.LittleEndian.Uint32(p) {
			t.Fatalf("DMA offset %d", i)
		}
	}
	m.poll(1)
	if m.irq != 1 || m.consumed != 1023 || m.read(0x9c) != 0x40 {
		t.Fatal("last DMA beat")
	}
	m.fast = false
	m.packet([12]byte{0x30, 0x20, 0, 0xb0, 0x5e, 10: 1})
	m.poll(1)
	m.write(0x9c, 0)
	if m.ack != 4 || m.status&4 != 0 {
		t.Fatal("unaccepted DMA word survived NOP")
	}
	m.poll(128)
	if m.read(0x9c) != 0x41 || m.read(0x84) != 4 {
		t.Fatal("ABRT")
	}
	m.packet([12]byte{0x30, 0x20, 0, 0xb0, 0x5e, 10: 3})
	if m.read(0x84) != 0x50 {
		t.Fatal("exposed partial transfer past leadout")
	}
}

func TestAudioPositionAndModem(t *testing.T) {
	m, _ := mounted(t)
	m.packet([12]byte{0x20, 1, 0, 2, 0x58, 8: 0, 2, 0x5d}) // FAD 600 until 605.
	checkQ := func(code, pos byte) {
		t.Helper()
		m.packet([12]byte{0x40, 1, 0, 0, 14})
		got := m.words(14)
		if got[1] != code || got[4] != 1 || got[5] != 2 || got[9] != pos || got[13] != 0x58+pos {
			t.Fatalf("Q %x", got)
		}
	}
	m.poll(8_000_000)
	checkQ(0x11, 3)
	m.packet([12]byte{0x21, 4})
	m.poll(200_000_000)
	checkQ(0x12, 3)
	m.packet([12]byte{0x20, 7})
	m.poll(8_000_000)
	checkQ(0x13, 4)
	m.access(0x600480, 0x71, 0)
	m.access(0x600480, 0x71, 1)
	if m.access(0x600468, 0x61, 0) != 0x36 {
		t.Fatal("modem controller")
	}
	m.poll(10_000_000)
	if m.access(0x600468, 0x61, 0) != 0x83 {
		t.Fatal("modem DSP")
	}
	m.poll(10_000_000)
	if m.access(0x600478, 0x61, 0) != 8 || m.access(0x1000000, 0x6f, 0) != 0 {
		t.Fatal("offline G2")
	}
}

func TestFailedPollRetiresDrive(t *testing.T) {
	m, _ := mounted(t)
	m.fail, m.status, m.request, m.addr = 0x14, m.status|2, 0x10021, 0x5f709c
	if err := m.drive.Poll(m, 1); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write failed %v", err)
	}
	m.fail = 0
	if err := m.drive.Poll(m, 2); !errors.Is(err, io.ErrClosedPipe) || m.writes != 2 {
		t.Fatal("replayed failed write")
	}
	m, _ = mounted(t)
	m.poll(1)
	m.consumed++
	if err := m.drive.Poll(m, 2); err == nil {
		t.Fatal("accepted out-of-order DMA")
	}
	m, _ = mounted(t)
	m.status &^= 8
	if err := m.drive.Poll(m, 1); err == nil {
		t.Fatal("accepted missing native AICA")
	}
}

func TestResetNewEpochAndRegisterMasks(t *testing.T) {
	m, _ := mounted(t)
	m.write(0x84, 1)
	m.packet([12]byte{0x30, 0x24, 0, 0xb0, 0x5e, 10: 1})
	m.poll(1)
	m.status = 0x01240008
	m.consumed = 17
	m.poll(1)
	m.status = 0x01250019
	m.poll(1)
	if m.pushes != 1 || m.read(0x9c) != 0 || m.read(0x84) != 1 {
		t.Fatal("pending transfer survived a change of epoch")
	}
	m.write(0x18, 2)
	m.packet([12]byte{})
	if m.irq != 0 || m.read(0x18) != 0x40 {
		t.Fatal("IRQ mask")
	}
	m.write(0x18, 0)
	if m.irq != 1 {
		t.Fatal("masked IRQ lost")
	}
	m.write(0x84, 3)
	m.write(0x88, 0x21)
	m.write(0x9c, 0xef)
	m.poll(128)
	if m.read(0x9c) != 0x40 {
		t.Fatal("SET FEATURES transfer mode")
	}
	m.status |= 2
	m.request, m.addr = 0x27, 0x5f7080
	if err := m.drive.Poll(m, m.cycle+1); err == nil {
		t.Fatal("bad word mask accepted")
	}
}

func TestReadErrorAndSources(t *testing.T) {
	m, _ := mounted(t)
	tracks := make([]dc.Track, len(m.drive.disc))
	files := map[string]io.ReaderAt{}
	for i, tr := range m.drive.disc {
		tracks[i] = tr.Track
		files[tr.Name] = tr.file
	}
	if _, err := New(tracks, nil); err == nil {
		t.Fatal("missing sources")
	}
	if _, err := New(tracks[:2], files); err == nil {
		t.Fatal("incomplete GDI")
	}
	files["high"] = bytes.NewReader(nil)
	var err error
	m.drive, err = New(tracks, files)
	if err != nil {
		t.Fatal(err)
	}
	m.write(0x84, 1)
	m.packet([12]byte{0x30, 0x24, 0, 0xb0, 0x5e, 10: 1})
	m.poll(1)
	if m.read(0x9c) != 0x41 || m.pushes != 0 {
		t.Fatal("published short sector")
	}
	m.packet([12]byte{0x13, 4: 10})
	if got := m.words(10); got[2] != 3 || got[8] != 0x11 {
		t.Fatalf("read error %x", got)
	}
}

func TestProgress(t *testing.T) {
	m, raw := mounted(t)
	m.write(0x84, 1)
	m.packet([12]byte{0x30, 0x20, 0, 0xb0, 0x5e, 10: 2})
	m.poll(1)
	first := m.drive.Progress()
	want := Progress{
		Polls: 13, Transactions: 11, Status: 0x01230019, LastAddress: 0x5f7080,
		FAD: 45150, Remaining: 2, DataBytes: 2048, Issued: true,
		Phase: uint8(dmaRead), Command: 0xa0, Packet: 0x30, TaskStatus: 0x80,
	}
	if first != want || m.drive.Progress() != first {
		t.Fatalf("snapshot %#v, want %#v", first, want)
	}
	m.status &^= 4
	m.consumed++
	m.poll(1)
	second := m.drive.Progress()
	if second.Consumed != 1 || second.DataBytes != 2044 || second.Polls != first.Polls+1 || second.Transactions != first.Transactions {
		t.Fatalf("after consumption %#v", second)
	}
	m.write(0x9c, 0)
	if p := m.drive.Progress(); p.Issued || p.DataBytes != 0 || p.Command != 0 || p.LastAddress != 0x5f709c {
		t.Fatalf("after NOP %#v", p)
	}
	m.poll(128)
	raw[15] = 2
	m.packet([12]byte{0x30, 0x20, 0, 0xb0, 0x5e, 10: 1})
	if p := m.drive.Progress(); p.ReadFailures != 1 || p.Sense != 3 || p.ASC != 0x11 || p.FAD != 45150 || p.TaskStatus != 0x41 {
		t.Fatalf("bad sector %#v", p)
	}
	m.packet([12]byte{})
	if p := m.drive.Progress(); p.ReadFailures != 1 || p.Sense != 0 || p.ASC != 0 {
		t.Fatalf("sticky count after sense cleared %#v", p)
	}
}
