// SPDX-License-Identifier: GPL-3.0-or-later
package dreamcast

import "fmt"

// Offline G2 modem. BIOS tests the controller and DSP in sequence before
// boot, even when no network is present. Each test takes 50 ms at 200 MHz.
type modem struct {
	stage     byte
	registers [33]byte
	deadline  uint64
}

const (
	modemReset = 1 + iota
	controllerTest
	dspTest
	modemIdle
)

const modemDelay = 10_000_000

func (m *modem) access(cycle uint64, addr uint32, pio, write bool, mask, data uint32) (uint32, error) {
	if pio && addr >= 0x01000000 && addr < 0x02000000 {
		return 0, nil
	} // Empty expansion port.
	const base = 0x00600000
	if !pio || addr < base || addr >= base+0x400+4*uint32(len(m.registers)) {
		return 0, fmt.Errorf("unsupported G2 access at %#x", addr)
	}
	word := (addr - base) / 4
	if word < 0x100 {
		if word&1 != 0 {
			return 0x10, nil
		}
		return 1, nil
	}
	if m.stage == controllerTest && cycle >= m.deadline {
		m.stage, m.deadline = dspTest, m.deadline+modemDelay
		m.registers[0] = 0x41
		copy(m.registers[0x11:], []byte{0x20, 0x30, 0x37, 0x09, 0x0a, 0xfa, 0x00, 0xee, 0x46, 0x83, 0xf0})
	}
	if m.stage == dspTest && cycle >= m.deadline {
		m.stage = modemIdle
		clear(m.registers[:])
		m.registers[0x1e] = 8
	}
	reg := word - 0x100
	reply := uint32(m.registers[reg])
	if write && mask&1 != 0 {
		switch {
		case reg == 0x20 && byte(data) == 0:
			*m = modem{stage: modemReset}
		case reg == 0x20 && m.stage == modemReset:
			m.stage, m.deadline = controllerTest, cycle+modemDelay
			m.registers[0], m.registers[0x1e], m.registers[0x20] = 0x41, 8, byte(data)
			copy(m.registers[0x11:], []byte{0x42, 0x30, 0x37, 0x01, 0x08, 0x35, 0x38, 0x4c, 0x5f, 0x36, 0x55, 0x3c, 0xea})
		case m.stage == modemIdle:
			m.registers[reg] = byte(data)
		}
	}
	return reply, nil
}
