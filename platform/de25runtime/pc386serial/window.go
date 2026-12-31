// SPDX-License-Identifier: GPL-3.0-or-later

// Package pc386serial implements the DE25 PC386 COM1 NS16550A serial bridge
// (fes.fabric.pc386-serial v1.0), Hayes AT command modem, and TCP service.
package pc386serial

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"unsafe"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

const (
	// RequiredRegionBytes is the size of the pc386-serial HPS DDR window at
	// FesPc386SerialWindowOffset (0x02580000..0x0258FFFF).
	RequiredRegionBytes = uint32(cg.FesPc386SerialWindowBytes)

	controlZeroBytes = 0x100
	txRingSlots      = uint32(cg.FesPc386SerialTxRingSlots)
	rxRingSlots      = uint32(cg.FesPc386SerialRxRingSlots)
)

var (
	// ErrInvalidRegion reports a nil, undersized, or unaligned HPS window slice.
	ErrInvalidRegion = errors.New("pc386serial: invalid HPS window region")
	// ErrInvalidGen reports a zero generation counter.
	ErrInvalidGen = errors.New("pc386serial: generation must be non-zero")
	// ErrInvalidConfig reports an invalid SerialSettings configuration.
	ErrInvalidConfig = errors.New("pc386serial: invalid serial configuration")
	// ErrAlreadyRunning reports calling Start on an already-running Service.
	ErrAlreadyRunning = errors.New("pc386serial: service already running")
)

// Stats captures transport counters, modem lines, and state for the current session.
type Stats struct {
	TxBytes    uint64
	RxBytes    uint64
	DTR        bool
	RTS        bool
	CTS        bool
	DSR        bool
	RI         bool
	DCD        bool
	TxOverflow bool
	Connected  bool
	GenAcked   bool
	State      string
}

func packHostCtl(gen uint16, enable, cts, dsr, ri, dcd, turboBaud bool) uint64 {
	v := uint64(cg.FesPc386SerialMagic) | (uint64(gen) << 32)
	var flags uint32
	if enable {
		flags |= cg.FesPc386SerialHostCtlEnableBit
	}
	if cts {
		flags |= cg.FesPc386SerialHostCtlCtsBit
	}
	if dsr {
		flags |= cg.FesPc386SerialHostCtlDsrBit
	}
	if ri {
		flags |= cg.FesPc386SerialHostCtlRiBit
	}
	if dcd {
		flags |= cg.FesPc386SerialHostCtlDcdBit
	}
	if turboBaud {
		flags |= cg.FesPc386SerialHostCtlTurboBaudBit
	}
	return v | (uint64(flags) << 48)
}

func packGenCursor(gen uint16, cursor uint32) uint64 {
	return uint64(cursor) | (uint64(gen) << 32)
}

func hasInvalidHostChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return true
		}
	}
	return false
}

func parsePortNumber(s string) (uint16, bool) {
	if len(s) == 0 || len(s) > 5 {
		return 0, false
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	var val uint32
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		val = val*10 + uint32(s[i]-'0')
	}
	if val < 1 || val > 65535 {
		return 0, false
	}
	return uint16(val), true
}

func trimSpacesTabs(s string) string {
	return strings.Trim(s, " \t")
}

// ParseHostPort parses host:port or [ipv6]:port matching ParseSerialHostPort in
// native/pc386_serial.cpp. When defaultPort != 0, omitting :port is permitted.
func ParseHostPort(raw string, defaultPort uint16) (host string, port uint16, ok bool) {
	input := trimSpacesTabs(raw)
	if input == "" || hasInvalidHostChar(input) {
		return "", 0, false
	}

	parsedPort := defaultPort
	var parsedHost string

	if input[0] == '[' {
		closeIdx := strings.IndexByte(input, ']')
		if closeIdx <= 1 {
			return "", 0, false
		}
		parsedHost = input[1:closeIdx]
		if strings.ContainsAny(parsedHost, "[]") {
			return "", 0, false
		}
		if closeIdx+1 == len(input) {
			if defaultPort == 0 {
				return "", 0, false
			}
		} else {
			if input[closeIdx+1] != ':' {
				return "", 0, false
			}
			p, valid := parsePortNumber(input[closeIdx+2:])
			if !valid {
				return "", 0, false
			}
			parsedPort = p
		}
	} else {
		colon := strings.LastIndexByte(input, ':')
		if colon < 0 {
			if defaultPort == 0 {
				return "", 0, false
			}
			parsedHost = input
		} else {
			if strings.IndexByte(input, ':') != colon {
				return "", 0, false
			}
			parsedHost = input[:colon]
			p, valid := parsePortNumber(input[colon+1:])
			if !valid {
				return "", 0, false
			}
			parsedPort = p
		}
	}

	if parsedHost == "" || hasInvalidHostChar(parsedHost) || parsedPort == 0 {
		return "", 0, false
	}
	return parsedHost, parsedPort, true
}

// Window is a lock-free protocol view over the 64 KiB fes.fabric.pc386-serial DDR region.
type Window struct {
	buf          []byte
	barrier      func()
	gen          uint16
	active       bool
	turboBaud    bool
	cts          bool
	dsr          bool
	ri           bool
	dcd          bool
	lastDTR      bool
	lastRTS      bool
	lastOverflow bool
	genAcked     bool
	txConsumed   uint32
	rxProduced   uint32
	totalTxBytes uint64
	totalRxBytes uint64
}

func (w *Window) load64(off uint32) uint64 {
	ptr := (*uint64)(unsafe.Pointer(&w.buf[off]))
	v := atomic.LoadUint64(ptr)
	if w.barrier != nil {
		w.barrier()
	}
	return v
}

func (w *Window) store64(off uint32, v uint64) {
	if w.barrier != nil {
		w.barrier()
	}
	ptr := (*uint64)(unsafe.Pointer(&w.buf[off]))
	atomic.StoreUint64(ptr, v)
}

func (w *Window) writeHostCtl() {
	w.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialHostCtlOffset,
		packHostCtl(w.gen, w.active, w.cts, w.dsr, w.ri, w.dcd, w.turboBaud))
}

// Init zeroes the control page and publishes HostCtl for gen.
func (w *Window) Init(buf []byte, barrier func(), gen uint16, turboBaud, cts, dsr, ri, dcd bool) error {
	if len(buf) < int(RequiredRegionBytes) {
		return fmt.Errorf("%w: got %d bytes, need %d", ErrInvalidRegion, len(buf), RequiredRegionBytes)
	}
	if uintptr(unsafe.Pointer(&buf[0]))%8 != 0 {
		return fmt.Errorf("%w: region base not 8-byte aligned", ErrInvalidRegion)
	}
	if gen == 0 {
		return ErrInvalidGen
	}

	*w = Window{
		buf:       buf,
		barrier:   barrier,
		gen:       gen,
		turboBaud: turboBaud,
		cts:       cts,
		dsr:       dsr,
		ri:        ri,
		dcd:       dcd,
	}

	clear(buf[cg.FesPc386SerialControlOffset : cg.FesPc386SerialControlOffset+controlZeroBytes])
	w.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialHostTxConsumedOffset, packGenCursor(gen, 0))
	w.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialHostRxProducedOffset, packGenCursor(gen, 0))
	w.active = true
	w.writeHostCtl()
	return nil
}

// Shutdown clears HostCtl and detaches the window buffer.
func (w *Window) Shutdown() {
	if w.buf != nil {
		w.active = false
		w.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialHostCtlOffset, 0)
	}
	*w = Window{}
}

// Active reports whether the window is initialized and enabled.
func (w *Window) Active() bool {
	return w.active && w.buf != nil
}

// SetModemLines updates CTS, DSR, RI, and DCD bits in HostCtl when changed.
func (w *Window) SetModemLines(cts, dsr, ri, dcd bool) {
	if !w.Active() {
		return
	}
	if cts == w.cts && dsr == w.dsr && ri == w.ri && dcd == w.dcd {
		return
	}
	w.cts = cts
	w.dsr = dsr
	w.ri = ri
	w.dcd = dcd
	w.writeHostCtl()
}

// PollTx reads available bytes from the core TX ring and updates DTR/RTS/overflow/genAcked.
func (w *Window) PollTx(out []byte) (n int, dtr, rts, overflow, genAcked bool) {
	if !w.Active() {
		return 0, false, false, false, false
	}
	txpWord := w.load64(cg.FesPc386SerialControlOffset + cg.FesPc386SerialCoreTxProducedOffset)
	coreGen := uint16((txpWord >> 32) & 0xffff)
	if coreGen != w.gen {
		return 0, w.lastDTR, w.lastRTS, w.lastOverflow, false
	}
	w.genAcked = true
	txProduced := uint32(txpWord & 0xffffffff)
	flags := uint32((txpWord >> 48) & 0xffff)
	w.lastDTR = flags&cg.FesPc386SerialCoreTxProducedDtrBit != 0
	w.lastRTS = flags&cg.FesPc386SerialCoreTxProducedRtsBit != 0
	w.lastOverflow = flags&cg.FesPc386SerialCoreTxProducedTxOverflowBit != 0

	available := txProduced - w.txConsumed
	if available > txRingSlots {
		available = txRingSlots
		w.txConsumed = txProduced - available
	}
	toRead := int(available)
	if len(out) < toRead {
		toRead = len(out)
	}
	if toRead == 0 {
		return 0, w.lastDTR, w.lastRTS, w.lastOverflow, true
	}

	mask := txRingSlots - 1
	for i := 0; i < toRead; i++ {
		slot := (w.txConsumed + uint32(i)) & mask
		word := w.load64(cg.FesPc386SerialTxRingOffset + slot*8)
		out[i] = byte(word & 0xff)
	}
	w.txConsumed += uint32(toRead)
	w.totalTxBytes += uint64(toRead)
	w.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialHostTxConsumedOffset,
		packGenCursor(w.gen, w.txConsumed))
	return toRead, w.lastDTR, w.lastRTS, w.lastOverflow, true
}

// RxSpace returns the number of free byte slots in the core RX ring.
func (w *Window) RxSpace() int {
	if !w.Active() {
		return 0
	}
	rxcWord := w.load64(cg.FesPc386SerialControlOffset + cg.FesPc386SerialCoreRxConsumedOffset)
	coreGen := uint16((rxcWord >> 32) & 0xffff)
	var rxConsumed uint32
	if coreGen == w.gen {
		rxConsumed = uint32(rxcWord & 0xffffffff)
	}
	used := w.rxProduced - rxConsumed
	if used >= rxRingSlots {
		return 0
	}
	return int(rxRingSlots - used)
}

// PushRx writes up to RxSpace() bytes into the core RX ring and advances HostRxProduced.
func (w *Window) PushRx(data []byte) int {
	if !w.Active() || len(data) == 0 {
		return 0
	}
	space := w.RxSpace()
	toWrite := len(data)
	if space < toWrite {
		toWrite = space
	}
	if toWrite == 0 {
		return 0
	}
	mask := rxRingSlots - 1
	for i := 0; i < toWrite; i++ {
		slot := (w.rxProduced + uint32(i)) & mask
		w.store64(cg.FesPc386SerialRxRingOffset+slot*8, uint64(data[i]))
	}
	w.rxProduced += uint32(toWrite)
	w.totalRxBytes += uint64(toWrite)
	w.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialHostRxProducedOffset,
		packGenCursor(w.gen, w.rxProduced))
	return toWrite
}

// Stats returns the current counters, modem line states, and generation ack state.
func (w *Window) Stats() Stats {
	return Stats{
		TxBytes:    w.totalTxBytes,
		RxBytes:    w.totalRxBytes,
		DTR:        w.lastDTR,
		RTS:        w.lastRTS,
		CTS:        w.cts,
		DSR:        w.dsr,
		RI:         w.ri,
		DCD:        w.dcd,
		TxOverflow: w.lastOverflow,
		GenAcked:   w.genAcked,
	}
}
