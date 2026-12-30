// SPDX-License-Identifier: GPL-3.0-or-later

// Package model3loader implements the DE25 Sega Model 3 (M3H1/M3L1) Bank B
// ROM/RAM loader, Step 1.0/1.5 input encoder, and Backup RAM / 93C46 EEPROM
// persistence protocol for bare-metal FesOS.
package model3loader

import cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"

const (
	// InputX, InputY, InputL, and InputR match libmister-runtime kModel3Input*.
	InputX uint16 = 0x0100
	InputY uint16 = 0x0200
	InputL uint16 = 0x0400
	InputR uint16 = 0x0800
)

// InputWords holds the encoded M3L1 input register values.
type InputWords struct {
	SysP1 uint32
	AdcLo uint32
	AdcHi uint32
}

func stickToAdc(v int8) byte {
	val := 128 + int(v)
	if val < 0 {
		return 0
	}
	if val > 255 {
		return 255
	}
	return byte(val)
}

// EncodeInput maps P1/P2 buttons, analog stick, and shifter gear to M3L1
// registers for all 6 Model 3 input modes, preserving DSW bits in SysP1[31:24].
func EncodeInput(
	inputMode uint32,
	baseSysP1 uint32,
	baseAdcLo uint32,
	baseAdcHi uint32,
	p1Buttons uint16,
	p2Buttons uint16,
	stickX int8,
	stickY int8,
	gear uint8,
) InputWords {
	out := InputWords{
		SysP1: baseSysP1,
		AdcLo: baseAdcLo,
		AdcHi: baseAdcHi,
	}
	sysB0 := byte(baseSysP1 & 0xFF)
	p1 := byte((baseSysP1 >> 8) & 0xFF)
	p2 := byte((baseSysP1 >> 16) & 0xFF)
	dsw := byte((baseSysP1 >> 24) & 0xFF)

	switch inputMode {
	case cg.FesDe25Model3LoaderInputModeBass, cg.FesDe25Model3LoaderInputModeBassUpright:
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01 // Select -> Coin1
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10 // Start -> Start1
		}
		if inputMode == cg.FesDe25Model3LoaderInputModeBassUpright {
			if p1Buttons&0x10 != 0 {
				p1 &^= 0x01 // A -> Cast (active-low)
			}
			if p1Buttons&0x20 != 0 {
				p1 &^= 0x02 // B -> Select (active-low)
			}
		} else {
			if p1Buttons&0x10 != 0 {
				p1 |= 0x10 // A -> Cast (active-high)
			}
			if p1Buttons&0x20 != 0 {
				p1 |= 0x20 // B -> Select (active-high)
			}
		}
		axisX := byte(0x80)
		switch {
		case stickX != 0:
			axisX = stickToAdc(stickX)
		case p1Buttons&0x04 != 0:
			axisX = 0x00 // Left
		case p1Buttons&0x08 != 0:
			axisX = 0xFF // Right
		}
		axisY := byte(0x80)
		switch {
		case stickY != 0:
			axisY = stickToAdc(stickY)
		case p1Buttons&0x01 != 0:
			axisY = 0x00 // Up
		case p1Buttons&0x02 != 0:
			axisY = 0xFF // Down
		}
		ch2 := byte((baseAdcLo >> 16) & 0xFF)
		if p1Buttons&(InputL|InputY) != 0 {
			ch2 = 0xFF
		}
		ch3 := byte((baseAdcLo >> 24) & 0xFF)
		if p1Buttons&InputR != 0 {
			ch3 = 0xFF
		} else if p1Buttons&InputX != 0 {
			ch3 = 0x80
		}
		out.AdcLo = uint32(axisY) | (uint32(axisX) << 8) | (uint32(ch2) << 16) | (uint32(ch3) << 24)
		ch6 := byte((baseAdcHi >> 16) & 0xFF)
		ch7 := byte((baseAdcHi >> 24) & 0xFF)
		out.AdcHi = uint32(axisY) | (uint32(axisX) << 8) | (uint32(ch6) << 16) | (uint32(ch7) << 24)

	case cg.FesDe25Model3LoaderInputModeSoccer:
		mapSoccer := func(btns uint16, base byte) byte {
			v := base
			if btns&InputX != 0 {
				v &^= 0x01 // X -> Long Pass
			}
			if btns&0x20 != 0 {
				v &^= 0x02 // B -> Shoot
			}
			if btns&0x10 != 0 {
				v &^= 0x04 // A -> Short Pass
			}
			if btns&0x02 != 0 {
				v &^= 0x10 // Down
			}
			if btns&0x01 != 0 {
				v &^= 0x20 // Up
			}
			if btns&0x08 != 0 {
				v &^= 0x40 // Right
			}
			if btns&0x04 != 0 {
				v &^= 0x80 // Left
			}
			return v
		}
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10
		}
		if p2Buttons&0x40 != 0 {
			sysB0 &^= 0x02
		}
		if p2Buttons&0x80 != 0 {
			sysB0 &^= 0x20
		}
		p1 = mapSoccer(p1Buttons, p1)
		p2 = mapSoccer(p2Buttons, p2)

	case cg.FesDe25Model3LoaderInputModeVehicleShift4, cg.FesDe25Model3LoaderInputModeVehicleShiftUpDown:
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01 // Select -> Coin1
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10 // Start -> Start1
		}
		if p1Buttons&InputX != 0 {
			p1 &^= 0x01 // X -> VR1
		}
		if p1Buttons&InputY != 0 {
			p1 &^= 0x02 // Y -> VR2
		}
		if p2Buttons&0x10 != 0 {
			p1 &^= 0x04 // P2 A -> VR3
		}
		if p2Buttons&0x20 != 0 {
			p1 &^= 0x08 // P2 B -> VR4
		}
		// Reset active-low shifter bits b6..b4 before encoding gear.
		p1 |= 0x70
		if inputMode == cg.FesDe25Model3LoaderInputModeVehicleShift4 {
			switch gear {
			case 1:
				p1 &^= 0x50
			case 2:
				p1 &^= 0x60
			case 3:
				p1 &^= 0x10
			case 4:
				p1 &^= 0x20
			}
		} else {
			if p1Buttons&(InputR|0x01) != 0 {
				p1 &^= 0x50 // Shift Up
			} else if p1Buttons&(InputL|0x02) != 0 {
				p1 &^= 0x60 // Shift Down
			}
		}
		steer := byte(baseAdcLo & 0xFF)
		switch {
		case stickX != 0:
			steer = stickToAdc(stickX)
		case p1Buttons&0x04 != 0:
			steer = 0x00
		case p1Buttons&0x08 != 0:
			steer = 0xFF
		}
		accel := byte((baseAdcLo >> 8) & 0xFF)
		if p1Buttons&0x10 != 0 {
			accel = 0xFF
		} else if stickY < 0 {
			v := -int(stickY) * 2
			if v > 255 {
				v = 255
			}
			accel = byte(v)
		}
		brake := byte((baseAdcLo >> 16) & 0xFF)
		if p1Buttons&0x20 != 0 {
			brake = 0xFF
		} else if stickY > 0 {
			v := int(stickY) * 2
			if v > 255 {
				v = 255
			}
			brake = byte(v)
		}
		ch3 := byte((baseAdcLo >> 24) & 0xFF)
		out.AdcLo = uint32(steer) | (uint32(accel) << 8) | (uint32(brake) << 16) | (uint32(ch3) << 24)

	default:
		// VF3 active-low 315-5649 mapping.
		mapFighter := func(btns uint16, base byte) byte {
			v := base
			if btns&0x10 != 0 {
				v &^= 0x01 // A -> P
			}
			if btns&0x20 != 0 {
				v &^= 0x02 // B -> K
			}
			if btns&InputX != 0 {
				v &^= 0x04 // X -> G
			}
			if btns&InputY != 0 {
				v &^= 0x08 // Y -> E
			}
			if btns&0x02 != 0 {
				v &^= 0x10 // Down
			}
			if btns&0x01 != 0 {
				v &^= 0x20 // Up
			}
			if btns&0x08 != 0 {
				v &^= 0x40 // Right
			}
			if btns&0x04 != 0 {
				v &^= 0x80 // Left
			}
			return v
		}
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10
		}
		if p2Buttons&0x40 != 0 {
			sysB0 &^= 0x02
		}
		if p2Buttons&0x80 != 0 {
			sysB0 &^= 0x20
		}
		p1 = mapFighter(p1Buttons, p1)
		p2 = mapFighter(p2Buttons, p2)
	}

	out.SysP1 = uint32(sysB0) | (uint32(p1) << 8) | (uint32(p2) << 16) | (uint32(dsw) << 24)
	return out
}
