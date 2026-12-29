// SPDX-License-Identifier: GPL-3.0-or-later

// Package pc386net implements the DE25 PC386 paravirtualized Ethernet frame
// ring (fes.fabric.pc386-net v1.0), DOSBox-compatible IPX-over-UDP codec and
// hub, user-mode NAT stack, and background service over bare-metal FesOS.
package pc386net

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"unsafe"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const (
	// RequiredRegionBytes is the size of the pc386-net HPS DDR window at
	// FesPc386NetWindowOffset (0x025A0000..0x025BFFFF).
	RequiredRegionBytes = uint32(cg.FesPc386NetWindowBytes)

	ethHdrBytes = 14
	minEthFrame = 60
	maxEthFrame = int(cg.FesPc386NetMaxFrameBytes)
	minFrameLen = int(cg.FesPc386NetMinFrameBytes)
	ringSlots   = uint32(cg.FesPc386NetTxRingSlots)
	slotBytes   = uint32(cg.FesPc386NetTxRingSlotBytes)
)

var (
	// ErrInvalidRegion reports a nil, undersized, or unaligned HPS window slice.
	ErrInvalidRegion = errors.New("pc386net: invalid HPS window region")
	// ErrInvalidGen reports a zero generation counter.
	ErrInvalidGen = errors.New("pc386net: generation must be non-zero")
)

// MacAddr is a 6-byte IEEE 802 MAC address or IPX node identifier.
type MacAddr [6]byte

// IPv4Addr is a 4-byte IPv4 address in network byte order.
type IPv4Addr [4]byte

// Stats captures transport counters and core status flags for the current generation.
type Stats struct {
	TxFrames   uint64
	RxFrames   uint64
	TxBytes    uint64
	RxBytes    uint64
	TxOverflow bool
	RxOverflow bool
	LinkUp     bool
	GenAcked   bool
	State      string
}

type regionMem struct {
	buf     []byte
	barrier func()
}

func newRegionMem(buf []byte, barrier func()) (regionMem, error) {
	if len(buf) < int(RequiredRegionBytes) {
		return regionMem{}, fmt.Errorf("%w: got %d bytes, need %d", ErrInvalidRegion, len(buf), RequiredRegionBytes)
	}
	if uintptr(unsafe.Pointer(&buf[0]))%8 != 0 {
		return regionMem{}, fmt.Errorf("%w: region base not 8-byte aligned", ErrInvalidRegion)
	}
	return regionMem{buf: buf, barrier: barrier}, nil
}

func (r regionMem) load64(off uint32) uint64 {
	ptr := (*uint64)(unsafe.Pointer(&r.buf[off]))
	return atomic.LoadUint64(ptr)
}

func (r regionMem) store64(off uint32, v uint64) {
	ptr := (*uint64)(unsafe.Pointer(&r.buf[off]))
	atomic.StoreUint64(ptr, v)
}

func (r regionMem) fence() {
	if r.barrier != nil {
		r.barrier()
	}
}

// ParseHostPort parses host:port or [ipv6]:port matching pc386_net.cpp.
func ParseHostPort(input string, defaultPort uint16) (host string, port uint16, ok bool) {
	if input == "" {
		return "", 0, false
	}
	for i := 0; i < len(input); i++ {
		if input[i] <= 0x20 || input[i] >= 0x7f {
			return "", 0, false
		}
	}
	var pstr string
	if input[0] == '[' {
		closeIdx := strings.IndexByte(input, ']')
		if closeIdx <= 1 {
			return "", 0, false
		}
		host = input[1:closeIdx]
		if strings.ContainsAny(host, "[]") {
			return "", 0, false
		}
		if closeIdx+1 < len(input) {
			if input[closeIdx+1] != ':' || closeIdx+2 >= len(input) {
				return "", 0, false
			}
			pstr = input[closeIdx+2:]
		}
	} else {
		colon := strings.LastIndexByte(input, ':')
		if colon < 0 {
			host = input
		} else {
			if strings.IndexByte(input, ':') != colon || colon == 0 || colon+1 >= len(input) {
				return "", 0, false
			}
			host = input[:colon]
			pstr = input[colon+1:]
		}
	}
	if host == "" {
		return "", 0, false
	}
	parsedPort := uint32(defaultPort)
	if pstr != "" {
		if len(pstr) > 5 || (len(pstr) > 1 && pstr[0] == '0') {
			return "", 0, false
		}
		v, err := strconv.ParseUint(pstr, 10, 32)
		if err != nil || v < 1 || v > 65535 {
			return "", 0, false
		}
		parsedPort = uint32(v)
	}
	if parsedPort < 1 || parsedPort > 65535 {
		return "", 0, false
	}
	return host, uint16(parsedPort), true
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return 10 + int(c-'a')
	case c >= 'A' && c <= 'F':
		return 10 + int(c-'A')
	default:
		return -1
	}
}

// ParseMacAddress parses a unicast non-zero xx:xx:xx:xx:xx:xx MAC address.
func ParseMacAddress(input string) (MacAddr, bool) {
	if len(input) != 17 {
		return MacAddr{}, false
	}
	var mac MacAddr
	for i := 0; i < 6; i++ {
		hi := hexDigit(input[i*3])
		lo := hexDigit(input[i*3+1])
		if hi < 0 || lo < 0 {
			return MacAddr{}, false
		}
		if i < 5 && input[i*3+2] != ':' {
			return MacAddr{}, false
		}
		mac[i] = byte((hi << 4) | lo)
	}
	if mac[0]&1 != 0 || mac == (MacAddr{}) {
		return MacAddr{}, false
	}
	return mac, true
}

// FormatMacAddress formats mac as lowercase colon-separated hex.
func FormatMacAddress(mac MacAddr) string {
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		mac[0], mac[1], mac[2], mac[3], mac[4], mac[5])
}

// DefaultMac returns a deterministic locally administered unicast MAC for seed.
func DefaultMac(seed string) MacAddr {
	var h uint32 = 0x811C9DC5
	for i := 0; i < len(seed); i++ {
		h ^= uint32(seed[i])
		h *= 0x01000193
	}
	last := byte(h & 0xFF)
	if last == 0 {
		last = 0x15
	}
	return MacAddr{0x02, 0xFE, 0x53, byte((h >> 16) & 0xFF), byte((h >> 8) & 0xFF), last}
}

// Window implements the lock-free fes.fabric.pc386-net DDR frame ring protocol.
type Window struct {
	mem           regionMem
	gen           uint16
	mac           MacAddr
	active        bool
	linkUp        bool
	genAcked      bool
	lastTxOvf     bool
	lastRxOvf     bool
	txConsumed    uint32
	rxProduced    uint32
	totalTxFrames uint64
	totalRxFrames uint64
	totalTxBytes  uint64
	totalRxBytes  uint64
}

func (w *Window) writeHostCtl() {
	ctl := uint64(cg.FesPc386NetMagic) | (uint64(w.gen) << 32)
	if w.active {
		ctl |= uint64(cg.FesPc386NetHostCtlEnableBit) << 48
	}
	if w.linkUp {
		ctl |= uint64(cg.FesPc386NetHostCtlLinkUpBit) << 48
	}
	w.mem.store64(cg.FesPc386NetHostCtlOffset, ctl)
}

// Init publishes MAC, zeroed ring cursors, generation, and HostCtl.
func (w *Window) Init(mem regionMem, gen uint16, mac MacAddr, linkUp bool) error {
	if len(mem.buf) < int(RequiredRegionBytes) {
		return ErrInvalidRegion
	}
	if gen == 0 {
		return ErrInvalidGen
	}
	*w = Window{
		mem:    mem,
		gen:    gen,
		mac:    mac,
		active: true,
		linkUp: linkUp,
	}
	macWord := uint64(gen) << 48
	for i := 0; i < 6; i++ {
		macWord |= uint64(mac[i]) << (8 * i)
	}
	w.mem.store64(cg.FesPc386NetHostMacOffset, macWord)
	w.mem.store64(cg.FesPc386NetHostTxConsumedOffset, uint64(gen)<<32)
	w.mem.store64(cg.FesPc386NetHostRxProducedOffset, uint64(gen)<<32)
	w.mem.fence()
	w.writeHostCtl()
	return nil
}

// Shutdown clears HostCtl to detach the guest NIC cleanly.
func (w *Window) Shutdown() {
	if w.active && len(w.mem.buf) >= int(RequiredRegionBytes) {
		w.active = false
		w.linkUp = false
		w.mem.fence()
		w.mem.store64(cg.FesPc386NetHostCtlOffset, 0)
	}
	w.mem = regionMem{}
	w.active = false
}

// Active reports whether the window is initialized and live.
func (w *Window) Active() bool { return w.active && len(w.mem.buf) >= int(RequiredRegionBytes) }

// SetLinkUp updates the link_up bit in HostCtl.
func (w *Window) SetLinkUp(linkUp bool) {
	w.linkUp = linkUp
	if w.Active() {
		w.mem.fence()
		w.writeHostCtl()
	}
}

// PollTxFrame pops one complete Ethernet frame from TxRing if available.
func (w *Window) PollTxFrame(out []byte) (frame []byte, txOvf, rxOvf, genAcked, ok bool) {
	if !w.Active() {
		return nil, false, false, false, false
	}
	word := w.mem.load64(cg.FesPc386NetCoreTxProducedOffset)
	w.mem.fence()
	seenGen := uint16((word >> 32) & 0xFFFF)
	if seenGen != w.gen {
		return nil, false, false, false, false
	}
	w.genAcked = true
	txProduced := uint32(word & 0xFFFFFFFF)
	w.lastTxOvf = ((word >> 48) & uint64(cg.FesPc386NetCoreTxProducedTxOverflowBit)) != 0
	w.lastRxOvf = ((word >> 48) & uint64(cg.FesPc386NetCoreTxProducedRxOverflowBit)) != 0
	if w.txConsumed == txProduced {
		return nil, w.lastTxOvf, w.lastRxOvf, true, false
	}
	slot := w.txConsumed % ringSlots
	slotOff := cg.FesPc386NetTxRingOffset + slot*slotBytes
	hdr := w.mem.load64(slotOff)
	frameLen := int(hdr & 0xFFFF)
	seq := uint32(hdr >> 32)
	if seq != w.txConsumed || frameLen < minFrameLen || frameLen > maxEthFrame {
		return nil, w.lastTxOvf, w.lastRxOvf, true, false
	}
	if cap(out) < frameLen {
		frame = make([]byte, frameLen)
	} else {
		frame = out[:frameLen]
	}
	beats := (frameLen + 7) / 8
	for b := 0; b < beats; b++ {
		beat := w.mem.load64(slotOff + 8 + uint32(b)*8)
		for j := 0; j < 8 && b*8+j < frameLen; j++ {
			frame[b*8+j] = byte((beat >> (8 * j)) & 0xFF)
		}
	}
	w.txConsumed++
	w.totalTxFrames++
	w.totalTxBytes += uint64(frameLen)
	w.mem.fence()
	w.mem.store64(cg.FesPc386NetHostTxConsumedOffset, uint64(w.txConsumed)|(uint64(w.gen)<<32))
	return frame, w.lastTxOvf, w.lastRxOvf, true, true
}

// RxSpace returns the number of free slots remaining in RxRing.
func (w *Window) RxSpace() int {
	if !w.Active() {
		return 0
	}
	word := w.mem.load64(cg.FesPc386NetCoreRxConsumedOffset)
	w.mem.fence()
	seenGen := uint16((word >> 32) & 0xFFFF)
	var consumed uint32
	if seenGen == w.gen {
		consumed = uint32(word & 0xFFFFFFFF)
	}
	used := w.rxProduced - consumed
	if used >= ringSlots {
		return 0
	}
	return int(ringSlots - used)
}

// PushRxFrame writes one complete Ethernet frame (14..1518 bytes) into RxRing.
func (w *Window) PushRxFrame(data []byte) bool {
	if !w.Active() || len(data) < minFrameLen || len(data) > maxEthFrame {
		return false
	}
	if w.RxSpace() == 0 {
		return false
	}
	slot := w.rxProduced % ringSlots
	slotOff := cg.FesPc386NetRxRingOffset + slot*slotBytes
	beats := (len(data) + 7) / 8
	for b := 0; b < beats; b++ {
		var beat uint64
		for j := 0; j < 8 && b*8+j < len(data); j++ {
			beat |= uint64(data[b*8+j]) << (8 * j)
		}
		w.mem.store64(slotOff+8+uint32(b)*8, beat)
	}
	w.mem.store64(slotOff, uint64(len(data))|(uint64(w.rxProduced)<<32))
	w.rxProduced++
	w.totalRxFrames++
	w.totalRxBytes += uint64(len(data))
	w.mem.fence()
	w.mem.store64(cg.FesPc386NetHostRxProducedOffset, uint64(w.rxProduced)|(uint64(w.gen)<<32))
	return true
}

// Stats returns a snapshot of window counters and state.
func (w *Window) Stats() Stats {
	state := "off"
	if w.active {
		if w.linkUp {
			state = "up"
		} else {
			state = "down"
		}
	}
	return Stats{
		TxFrames:   w.totalTxFrames,
		RxFrames:   w.totalRxFrames,
		TxBytes:    w.totalTxBytes,
		RxBytes:    w.totalRxBytes,
		TxOverflow: w.lastTxOvf,
		RxOverflow: w.lastRxOvf,
		LinkUp:     w.linkUp,
		GenAcked:   w.genAcked,
		State:      state,
	}
}
