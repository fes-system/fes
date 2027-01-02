// SPDX-License-Identifier: GPL-3.0-or-later
package atapicd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/generated"
)

func makeISO(sectors uint32, tag byte) []byte {
	iso := make([]byte, int(sectors)*SectorBytes)
	for lba := uint32(0); lba < sectors; lba++ {
		off := int(lba) * SectorBytes
		iso[off] = tag
		iso[off+1] = byte(lba)
	}
	return iso
}

func readLE64(buf []byte, off uint32) uint64 {
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&buf[off])))
}

func writeLE64(buf []byte, off uint32, v uint64) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&buf[off])), v)
}

func sendPacketClean(ctrl []byte, seq uint32, cdb [12]byte, bcl uint16) {
	lo := binary.LittleEndian.Uint64(cdb[:8])
	hi := uint64(binary.LittleEndian.Uint32(cdb[8:12]))
	writeLE64(ctrl, generated.FesPc386AtapiCdRequestOffset+8, lo)
	writeLE64(ctrl, generated.FesPc386AtapiCdRequestOffset+16, hi)
	w0 := uint64(seq) | (uint64(bcl) << 32)
	writeLE64(ctrl, generated.FesPc386AtapiCdRequestOffset, w0)
}

func waitFinal(t *testing.T, ctrl []byte, seq uint32) uint64 {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w0 := readLE64(ctrl, generated.FesPc386AtapiCdFinalOffset)
		if uint32(w0) == seq {
			return w0
		}
		time.Sleep(200 * time.Microsecond)
	}
	t.Fatalf("timed out waiting for seq=%d final response", seq)
	return 0
}

// waitReported waits for the service to report ok. The guest's answer is in the
// window before the worker copies the drive's state and counts to the service.
func waitReported(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("the service does not report %s", what)
		}
		time.Sleep(200 * time.Microsecond)
	}
}

func TestServiceLifecycleAndGuestLock(t *testing.T) {
	ctrl := make([]byte, generated.FesComputerAtapiCdWindowBytes)
	disc1, err := FromBytes(makeISO(4, 0x11))
	if err != nil {
		t.Fatalf("FromISOBytes: %v", err)
	}
	svc, err := Open(ctrl, nil, disc1)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer svc.Stop()

	if !svc.Running() || !svc.HasDisc() || svc.IsLocked() {
		t.Fatalf("unexpected initial service state: running=%v hasDisc=%v locked=%v", svc.Running(), svc.HasDisc(), svc.IsLocked())
	}

	host0 := readLE64(ctrl, generated.FesPc386AtapiCdHostStatusOffset)
	if uint32(host0) != generated.FesPc386AtapiCdMagic || (host0>>32)&uint64(generated.FesPc386AtapiCdMediaPresentBit) == 0 {
		t.Fatalf("unexpected host status word 0x%x", host0)
	}

	// 1. First command after initial insertion reports UNIT ATTENTION (06/28/00).
	sendPacketClean(ctrl, 1, [12]byte{}, 2048)
	fw0 := waitFinal(t, ctrl, 1)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusCheck || ((fw0>>40)&0x0f) != 0x06 {
		t.Fatalf("expected UNIT ATTENTION on first command, got fw0=0x%x", fw0)
	}

	// 2. READ(10) LBA 2.
	sendPacketClean(ctrl, 2, [12]byte{0x28, 0, 0, 0, 0, 2, 0, 0, 1}, 2048)
	fw0 = waitFinal(t, ctrl, 2)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("READ(10) failed fw0=0x%x", fw0)
	}
	ring := ctrl[ringBaseOffset : ringBaseOffset+generated.FesPc386AtapiCdRingBytes]
	if ring[0] != 0x11 || ring[1] != 0x02 {
		t.Fatalf("unexpected ring sector bytes: %x %x", ring[0], ring[1])
	}
	writeLE64(ctrl, generated.FesPc386AtapiCdConsumedOffset, (uint64(2)<<32)|2048)

	// 3. Guest locks medium via PREVENT/ALLOW MEDIUM REMOVAL.
	sendPacketClean(ctrl, 3, [12]byte{0x1e, 0, 0, 0, 1}, 2048)
	fw0 = waitFinal(t, ctrl, 3)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("lock failed fw0=0x%x", fw0)
	}
	if err := svc.EjectDisc(false); !errors.Is(err, ErrTrayLocked) {
		t.Fatalf("expected ErrTrayLocked on locked eject, got %v", err)
	}
	if !svc.IsLocked() {
		t.Fatal("expected IsLocked() == true")
	}
	disc2, err := FromBytes(makeISO(2, 0x22))
	if err != nil {
		t.Fatalf("FromISOBytes 2: %v", err)
	}
	if err := svc.InsertDisc(disc2, false); !errors.Is(err, ErrTrayLocked) {
		t.Fatalf("expected ErrTrayLocked on locked insert, got %v", err)
	}

	// 4. Guest unlocks medium -> Eject and Insert succeed cleanly.
	sendPacketClean(ctrl, 4, [12]byte{0x1e, 0, 0, 0, 0}, 2048)
	fw0 = waitFinal(t, ctrl, 4)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("unlock failed fw0=0x%x", fw0)
	}
	if err := svc.EjectDisc(false); err != nil || svc.HasDisc() {
		t.Fatalf("EjectDisc after unlock failed: err=%v hasDisc=%v", err, svc.HasDisc())
	}
	disc3, err := FromBytes(makeISO(2, 0x33))
	if err != nil {
		t.Fatalf("FromISOBytes 3: %v", err)
	}
	if err := svc.InsertDisc(disc3, false); err != nil || !svc.HasDisc() {
		t.Fatalf("InsertDisc after unlock failed: err=%v hasDisc=%v", err, svc.HasDisc())
	}

	// 5. UNIT ATTENTION then READ(10) reads new disc.
	sendPacketClean(ctrl, 5, [12]byte{}, 2048)
	fw0 = waitFinal(t, ctrl, 5)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusCheck || ((fw0>>40)&0x0f) != 0x06 {
		t.Fatalf("expected UNIT ATTENTION after swap, got fw0=0x%x", fw0)
	}
	sendPacketClean(ctrl, 6, [12]byte{0x28, 0, 0, 0, 0, 0, 0, 0, 1}, 2048)
	fw0 = waitFinal(t, ctrl, 6)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("READ(10) on swapped disc failed fw0=0x%x", fw0)
	}
	if got := ring[0]; got != 0x33 {
		t.Fatalf("expected swapped disc sector tag 0x33 at ring[0], got 0x%x", got)
	}
	waitReported(t, "6 commands", func() bool { return svc.Stats().CommandCount >= 6 })
	svc.Stop()
	if svc.Running() {
		t.Fatal("expected Running() == false after Stop()")
	}
}

func TestDeviceMMCCommandsAndModeSelectDataOut(t *testing.T) {
	dev := NewDevice()
	var id [256]uint16
	FillIdentifyPacket(&id)
	if id[0] != 0x85c0 || id[49] != 0x0200 {
		t.Fatalf("unexpected IDENTIFY words[0]=0x%x words[49]=0x%x", id[0], id[49])
	}

	iso := makeISO(16, 0xaa)
	disc, err := FromBytes(iso)
	if err != nil {
		t.Fatalf("FromISOBytes: %v", err)
	}
	dev.InsertDisc(disc)

	// UNIT ATTENTION consumed cleanly via REQUEST SENSE.
	res := dev.ExecutePacket([12]byte{0x00})
	if res.Status != uint8(generated.FesPc386AtapiCdStatusCheck) || res.SenseKey != 0x06 {
		t.Fatalf("expected UNIT ATTENTION, got %+v", res)
	}
	sense := dev.ExecutePacket([12]byte{0x03, 0, 0, 0, 18})
	if sense.Status != 0 || len(sense.DataIn) != 18 || sense.DataIn[2] != 0x06 || sense.DataIn[12] != 0x28 {
		t.Fatalf("unexpected REQUEST SENSE: %+v", sense)
	}

	// INQUIRY
	inq := dev.ExecutePacket([12]byte{0x12, 0, 0, 0, 36})
	if inq.Status != 0 || !bytes.Contains(inq.DataIn, []byte("FES     pc386 CD-ROM    1.0 ")) {
		t.Fatalf("unexpected INQUIRY: %q", inq.DataIn)
	}

	// READ CAPACITY(10)
	capRes := dev.ExecutePacket([12]byte{0x25})
	if len(capRes.DataIn) != 8 || binary.BigEndian.Uint32(capRes.DataIn[0:4]) != 15 || binary.BigEndian.Uint32(capRes.DataIn[4:8]) != 2048 {
		t.Fatalf("unexpected READ CAPACITY: %x", capRes.DataIn)
	}

	// READ TOC format 0 (LBA and MSF) & format 2
	toc := dev.ExecutePacket([12]byte{0x43, 0, 0, 0, 0, 0, 1, 0, 32})
	if toc.Status != 0 || len(toc.DataIn) != 20 || binary.BigEndian.Uint32(toc.DataIn[16:20]) != 16 {
		t.Fatalf("unexpected READ TOC fmt 0: %x", toc.DataIn)
	}
	tocMSF := dev.ExecutePacket([12]byte{0x43, 0x02, 0x02, 0, 0, 0, 0, 0, 64})
	if tocMSF.Status != 0 || len(tocMSF.DataIn) < 37 {
		t.Fatalf("unexpected READ TOC fmt 2 MSF: len=%d status=%d", len(tocMSF.DataIn), tocMSF.Status)
	}

	// MODE SENSE(10) & MODE SELECT(10) Data-Out for audio volume
	ms := dev.ExecutePacket([12]byte{0x5a, 0, 0x2a, 0, 0, 0, 0, 0, 64})
	if ms.Status != 0 || ms.DataIn[2] != 0x70 || ms.DataIn[8] != 0x2a {
		t.Fatalf("unexpected MODE SENSE(10): %x", ms.DataIn)
	}
	selReq := dev.ExecutePacket([12]byte{0x55, 0x10, 0, 0, 0, 0, 0, 0, 24})
	if !selReq.ExpectsDataOut || selReq.TotalBytes != 24 {
		t.Fatalf("expected MODE SELECT(10) Data-Out 24 bytes, got %+v", selReq)
	}
	payload := make([]byte, 24)
	payload[8] = 0x0e
	payload[9] = 14
	payload[16], payload[17] = 0x01, 0x80
	payload[18], payload[19] = 0x02, 0x40
	selDone := dev.FinishDataOut([12]byte{0x55}, payload)
	if selDone.Status != 0 || dev.AudioControl().Volume[0] != 0x80 || dev.AudioControl().Volume[1] != 0x40 {
		t.Fatalf("unexpected MODE SELECT result/audio control: %+v %+v", selDone, dev.AudioControl())
	}

	// READ CD synthesized raw Mode 1 sector
	rawRes := dev.ExecutePacket([12]byte{0xbe, 0, 0, 0, 0, 3, 0, 0, 1, 0xf8})
	rawBytes := readResultBytes(t, rawRes)
	if rawRes.Status != 0 || len(rawBytes) != RawSectorBytes {
		t.Fatalf("unexpected READ CD raw length=%d status=%d", len(rawBytes), rawRes.Status)
	}
	if rawBytes[0] != 0 || rawBytes[1] != 0xff || rawBytes[15] != 0x01 || rawBytes[16] != 0xaa || rawBytes[17] != 0x03 {
		t.Fatalf("unexpected synthesized Mode 1 sector header/user bytes: %x", rawBytes[:20])
	}

	// GET CONFIGURATION + GET EVENT STATUS NOTIFICATION
	cfg := dev.ExecutePacket([12]byte{0x46, 0, 0, 0, 0, 0, 0, 0, 64})
	if cfg.Status != 0 || binary.BigEndian.Uint16(cfg.DataIn[6:8]) != 0x0008 {
		t.Fatalf("unexpected GET CONFIGURATION: %x", cfg.DataIn)
	}
	evt := dev.ExecutePacket([12]byte{0x4a, 0, 0, 0, 0x10, 0, 0, 0, 8})
	if evt.Status != 0 || evt.DataIn[4] != 2 || evt.DataIn[5] != 0x02 {
		t.Fatalf("unexpected GET EVENT STATUS: %x", evt.DataIn)
	}

	// START STOP UNIT eject without lock
	ej := dev.ExecutePacket([12]byte{0x1b, 0, 0, 0, 0x02})
	if ej.Status != 0 || dev.HasDisc() || !dev.TrayOpen() {
		t.Fatalf("expected eject via START STOP UNIT: status=%d hasDisc=%v trayOpen=%v", ej.Status, dev.HasDisc(), dev.TrayOpen())
	}
}

type readerAtBacking struct {
	r    *bytes.Reader
	size int64
}

func (b *readerAtBacking) ReadAt(p []byte, off int64) (int, error) { return b.r.ReadAt(p, off) }
func (b *readerAtBacking) Size() int64                             { return b.size }
func (b *readerAtBacking) Close() error                            { return nil }

func TestWindowServiceAbortModeSelectAndRingWrap(t *testing.T) {
	// 2100 sectors = 4,300,800 bytes > FesPc386AtapiCdRingBytes (0x3f0000 = 4,128,768 bytes)
	const sectors = 2100
	iso := makeISO(sectors, 0x5a)
	disc, err := FromISOImage(&readerAtBacking{r: bytes.NewReader(iso), size: int64(len(iso))})
	if err != nil {
		t.Fatalf("FromISOImage: %v", err)
	}
	ctrl := make([]byte, generated.FesComputerAtapiCdWindowBytes)
	svc, err := Open(ctrl, nil, disc)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer svc.Stop()

	// Clear initial UNIT ATTENTION and verify Abort clears lock.
	sendPacketClean(ctrl, 1, [12]byte{0x1e, 0, 0, 0, 1}, 2048)
	waitFinal(t, ctrl, 1)
	waitReported(t, "lock before abort", svc.IsLocked)
	abortW0 := uint64(2) | (uint64(generated.FesPc386AtapiCdReqFlagAbort) << 48)
	writeLE64(ctrl, generated.FesPc386AtapiCdRequestOffset, abortW0)
	fw0 := waitFinal(t, ctrl, 2)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("abort failed fw0=0x%x", fw0)
	}
	if err := svc.EjectDisc(false); !errors.Is(err, nil) {
		t.Fatalf("expected abort to unlock tray, eject err=%v", err)
	}
	disc2, err := FromISOImage(&readerAtBacking{r: bytes.NewReader(iso), size: int64(len(iso))})
	if err != nil {
		t.Fatalf("FromISOImage 2: %v", err)
	}
	if err := svc.InsertDisc(disc2, false); err != nil {
		t.Fatalf("InsertDisc: %v", err)
	}
	// Consume UNIT ATTENTION.
	sendPacketClean(ctrl, 3, [12]byte{}, 2048)
	waitFinal(t, ctrl, 3)

	// READ(10) 2100 sectors (> ring size) in two chunks around ring wrap.
	ring := ctrl[ringBaseOffset : ringBaseOffset+generated.FesPc386AtapiCdRingBytes]
	sendPacketClean(ctrl, 4, [12]byte{0x28, 0, 0, 0, 0, 0, 0, byte(uint16(sectors) >> 8), byte(uint16(sectors) & 0xff)}, 2048)
	deadline := time.Now().Add(2 * time.Second)
	for {
		pw := readLE64(ctrl, generated.FesPc386AtapiCdProducedOffset)
		if uint32(pw>>32) == 4 && uint32(pw) == generated.FesPc386AtapiCdRingBytes {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for ring fill, pw=0x%x", pw)
		}
		time.Sleep(200 * time.Microsecond)
	}
	if ring[0] != 0x5a || ring[0] != iso[0] {
		t.Fatalf("unexpected ring start byte: 0x%x", ring[0])
	}
	writeLE64(ctrl, generated.FesPc386AtapiCdConsumedOffset, (uint64(4)<<32)|uint64(generated.FesPc386AtapiCdRingBytes))
	fw0 = waitFinal(t, ctrl, 4)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("large READ(10) failed fw0=0x%x", fw0)
	}
	rem := sectors*SectorBytes - int(generated.FesPc386AtapiCdRingBytes)
	lastSectorInRem := rem - SectorBytes
	if got := ring[lastSectorInRem]; got != 0x5a {
		t.Fatalf("expected wrapped tail tag 0x5a at ring[%d], got 0x%x", lastSectorInRem, got)
	}

	// MODE SELECT(10) Data-Out via ring.
	sendPacketClean(ctrl, 5, [12]byte{0x55, 0x10, 0, 0, 0, 0, 0, 0, 24}, 24)
	deadline = time.Now().Add(2 * time.Second)
	for {
		rw := readLE64(ctrl, generated.FesPc386AtapiCdResponseOffset)
		if uint32(rw) == 5 && uint32(rw>>32) == generated.FesPc386AtapiCdDirOut {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for DirOut response, rw=0x%x", rw)
		}
		time.Sleep(200 * time.Microsecond)
	}
	modePayload := make([]byte, 24)
	modePayload[8] = 0x0e
	modePayload[9] = 14
	modePayload[16], modePayload[17] = 0x01, 0x77
	copy(ring[:24], modePayload)
	writeLE64(ctrl, generated.FesPc386AtapiCdConsumedOffset, (uint64(5)<<32)|24)
	fw0 = waitFinal(t, ctrl, 5)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("MODE SELECT(10) Data-Out failed fw0=0x%x", fw0)
	}
}

func readResultBytes(t *testing.T, res CommandResult) []byte {
	t.Helper()
	if res.Stream == nil {
		return res.DataIn
	}
	out := make([]byte, 0, res.TotalBytes)
	var scratch [16 * 1024]byte
	for uint32(len(out)) < res.TotalBytes {
		n, errRes := res.Stream.Fill(scratch[:])
		if errRes != nil {
			t.Fatalf("unexpected stream error: %+v", *errRes)
		}
		if n == 0 {
			break
		}
		out = append(out, scratch[:n]...)
	}
	return out
}

type sparsePatternBacking struct {
	sectors uint32
}

func (b *sparsePatternBacking) ReadAt(p []byte, off int64) (int, error) {
	for i := range p {
		abs := off + int64(i)
		lba := uint32(abs / int64(SectorBytes))
		inSec := int(abs % int64(SectorBytes))
		switch inSec {
		case 0:
			p[i] = byte(lba)
		case 1:
			p[i] = byte(lba >> 8)
		case 2:
			p[i] = byte(lba >> 16)
		default:
			p[i] = 0xa5
		}
	}
	return len(p), nil
}

func (b *sparsePatternBacking) Size() int64  { return int64(b.sectors) * int64(SectorBytes) }
func (b *sparsePatternBacking) Close() error { return nil }

func TestWindowServiceStreamsLargeRead12WithoutFullBuffer(t *testing.T) {
	// 300 MiB = 153600 sectors (exceeds TamaGo's 256 MiB Go RAM budget if materialized).
	const totalSectors = 153600
	disc, err := FromISOImage(&sparsePatternBacking{sectors: totalSectors})
	if err != nil {
		t.Fatalf("FromISOImage(300MiB): %v", err)
	}
	ctrl := make([]byte, generated.FesComputerAtapiCdWindowBytes)
	svc, err := Open(ctrl, nil, disc)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer svc.Stop()

	// Clear UNIT ATTENTION.
	sendPacketClean(ctrl, 1, [12]byte{}, 2048)
	waitFinal(t, ctrl, 1)

	runtime.GC()
	var beforeMem runtime.MemStats
	runtime.ReadMemStats(&beforeMem)

	// READ(12) across the entire 300 MiB image.
	var cdb12 [12]byte
	cdb12[0] = 0xa8
	binary.BigEndian.PutUint32(cdb12[6:10], totalSectors)
	sendPacketClean(ctrl, 2, cdb12, 2048)

	// Wait for total_bytes response (300 MiB) and initial ring fill without allocating 300 MiB.
	deadline := time.Now().Add(2 * time.Second)
	for {
		rw := readLE64(ctrl, generated.FesPc386AtapiCdResponseOffset)
		tb := readLE64(ctrl, generated.FesPc386AtapiCdResponseOffset+8)
		if uint32(rw) == 2 {
			if uint32(tb) != uint32(totalSectors*SectorBytes) {
				t.Fatalf("unexpected READ(12) total bytes: got %d, want %d", tb, totalSectors*SectorBytes)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for READ(12) response")
		}
		time.Sleep(200 * time.Microsecond)
	}

	ring := ctrl[ringBaseOffset : ringBaseOffset+generated.FesPc386AtapiCdRingBytes]
	consumed := uint32(0)
	for wrap := 0; wrap < 3; wrap++ {
		targetProduced := consumed + generated.FesPc386AtapiCdRingBytes
		deadline = time.Now().Add(3 * time.Second)
		for {
			pw := readLE64(ctrl, generated.FesPc386AtapiCdProducedOffset)
			if uint32(pw>>32) == 2 && uint32(pw) >= targetProduced {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out at wrap=%d waiting for produced>=%d (pw=0x%x)", wrap, targetProduced, pw)
			}
			time.Sleep(200 * time.Microsecond)
		}
		if wrap == 0 && (ring[0] != 0x00 || ring[1] != 0x00 || ring[SectorBytes] != 0x01) {
			t.Fatalf("unexpected LBA0/LBA1 pattern in ring: %x %x / %x", ring[0], ring[1], ring[SectorBytes])
		}
		consumed += generated.FesPc386AtapiCdRingBytes
		writeLE64(ctrl, generated.FesPc386AtapiCdConsumedOffset, (uint64(2)<<32)|uint64(consumed))
	}

	var afterMem runtime.MemStats
	runtime.ReadMemStats(&afterMem)
	if afterMem.HeapAlloc > beforeMem.HeapAlloc+16<<20 {
		t.Fatalf("unexpected heap growth during 300 MiB streaming read: before=%d after=%d", beforeMem.HeapAlloc, afterMem.HeapAlloc)
	}

	// Abort clears active transfer and raises UNIT ATTENTION (06/29/00); consume it.
	writeLE64(ctrl, generated.FesPc386AtapiCdRequestOffset, uint64(3)|(uint64(generated.FesPc386AtapiCdReqFlagAbort)<<48))
	fw0 := waitFinal(t, ctrl, 3)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("abort of streaming READ(12) failed fw0=0x%x", fw0)
	}
	sendPacketClean(ctrl, 4, [12]byte{}, 2048)
	fw0 = waitFinal(t, ctrl, 4)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusCheck || ((fw0>>40)&0x0f) != 0x06 {
		t.Fatalf("expected UNIT ATTENTION after abort reset, got fw0=0x%x", fw0)
	}

	// READ CD (0xbe) over 2100 raw sectors (> ring size) streams cleanly across wrap.
	const rawSectors = 2100
	sendPacketClean(ctrl, 5, [12]byte{0xbe, 0, 0, 0, 0, 0, 0, byte(rawSectors >> 8), byte(rawSectors & 0xff), 0xf8}, 2048)
	deadline = time.Now().Add(2 * time.Second)
	for {
		pw := readLE64(ctrl, generated.FesPc386AtapiCdProducedOffset)
		if uint32(pw>>32) == 5 && uint32(pw) == generated.FesPc386AtapiCdRingBytes {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for READ CD ring fill, pw=0x%x", pw)
		}
		time.Sleep(200 * time.Microsecond)
	}
	writeLE64(ctrl, generated.FesPc386AtapiCdConsumedOffset, (uint64(5)<<32)|uint64(generated.FesPc386AtapiCdRingBytes))
	fw0 = waitFinal(t, ctrl, 5)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusGood {
		t.Fatalf("streaming READ CD failed fw0=0x%x", fw0)
	}
}

type failingSectorBacking struct {
	sectors    uint32
	failSector uint32
}

func (b *failingSectorBacking) ReadAt(p []byte, off int64) (int, error) {
	startLBA := uint32(off / int64(SectorBytes))
	endLBA := uint32((off + int64(len(p)) - 1) / int64(SectorBytes))
	if b.failSector >= startLBA && b.failSector <= endLBA {
		return 0, errors.New("injected read error")
	}
	for i := range p {
		p[i] = 0x7e
	}
	return len(p), nil
}

func (b *failingSectorBacking) Size() int64  { return int64(b.sectors) * int64(SectorBytes) }
func (b *failingSectorBacking) Close() error { return nil }

func TestWindowServiceStreamErrorCompletesWithoutHang(t *testing.T) {
	const sectors = 64 // 128 KiB (> 64 KiB single Fill chunk)
	disc, err := FromISOImage(&failingSectorBacking{sectors: sectors, failSector: 40})
	if err != nil {
		t.Fatalf("FromISOImage: %v", err)
	}
	ctrl := make([]byte, generated.FesComputerAtapiCdWindowBytes)
	svc, err := Open(ctrl, nil, disc)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer svc.Stop()

	// Clear UNIT ATTENTION.
	sendPacketClean(ctrl, 1, [12]byte{}, 2048)
	waitFinal(t, ctrl, 1)

	// Immediate first-chunk error reading LBA 40 directly -> DirNone + CHECK CONDITION.
	sendPacketClean(ctrl, 2, [12]byte{0x28, 0, 0, 0, 0, 40, 0, 0, 1}, 2048)
	fw0 := waitFinal(t, ctrl, 2)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusCheck {
		t.Fatalf("expected immediate CHECK CONDITION on failing LBA 40, got fw0=0x%x", fw0)
	}
	if tb := readLE64(ctrl, generated.FesPc386AtapiCdResponseOffset+8); tb != 0 {
		t.Fatalf("expected TotalBytes=0 on immediate stream error, got %d", tb)
	}

	// Mid-stream error starting at LBA 0 for 64 sectors (sector 40 fails on second 64 KiB chunk):
	// produced must still reach 128 KiB (zero-padded) and finalize with CHECK CONDITION.
	sendPacketClean(ctrl, 3, [12]byte{0x28, 0, 0, 0, 0, 0, 0, 0, sectors}, 2048)
	deadline := time.Now().Add(2 * time.Second)
	for {
		pw := readLE64(ctrl, generated.FesPc386AtapiCdProducedOffset)
		if uint32(pw>>32) == 3 && uint32(pw) == uint32(sectors*SectorBytes) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for error-padded produced=%d, pw=0x%x", sectors*SectorBytes, pw)
		}
		time.Sleep(200 * time.Microsecond)
	}
	writeLE64(ctrl, generated.FesPc386AtapiCdConsumedOffset, (uint64(3)<<32)|uint64(sectors*SectorBytes))
	fw0 = waitFinal(t, ctrl, 3)
	if uint32((fw0>>32)&0xff) != generated.FesPc386AtapiCdStatusCheck || ((fw0>>40)&0x0f) != 0x05 {
		t.Fatalf("expected CHECK CONDITION (sense 0x05) on mid-stream failure, got fw0=0x%x", fw0)
	}
}
