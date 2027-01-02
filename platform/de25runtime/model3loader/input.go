// SPDX-License-Identifier: GPL-3.0-or-later

// Package model3loader implements the DE25 Sega Model 3 (M3H1/M3L1) Bank B
// ROM/RAM loader, Step 1.0–2.1 input encoder, and Backup RAM / 93C46 EEPROM
// persistence protocol for bare-metal FesOS.
package model3loader

import cg "github.com/fes-system/fes/platform/de25runtime/generated"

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
// registers for all 13 Model 3 input modes (0..12), preserving DSW bits in SysP1[31:24].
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

	case cg.FesDe25Model3LoaderInputModeAnalogGun:
		// Positional analog gun mapping (e.g. The Lost World: Jurassic Park).
		//   in_sys_b0: b0=Coin1, b1=Coin2, b4=Start1, b5=Start2 (active-low)
		//   in_p1/p2:  b0=Shoot/Trigger (A or R), b1=Reload (B or L) (active-low)
		//   adc_lo:    ch0=P1 X, ch1=P1 Y, ch2=P2 X, ch3=P2 Y (0x00..0xFF, 0x80 center)
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01 // P1 Select -> Coin1
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10 // P1 Start -> Start1
		}
		if p2Buttons&0x40 != 0 {
			sysB0 &^= 0x02 // P2 Select -> Coin2
		}
		if p2Buttons&0x80 != 0 {
			sysB0 &^= 0x20 // P2 Start -> Start2
		}
		if p1Buttons&(0x10|InputR) != 0 {
			p1 &^= 0x01 // P1 Shoot
		}
		if p1Buttons&(0x20|InputL) != 0 {
			p1 &^= 0x02 // P1 Reload
		}
		if p2Buttons&(0x10|InputR) != 0 {
			p2 &^= 0x01 // P2 Shoot
		}
		if p2Buttons&(0x20|InputL) != 0 {
			p2 &^= 0x02 // P2 Reload
		}

		p1X := byte(baseAdcLo & 0xFF)
		switch {
		case stickX != 0:
			p1X = stickToAdc(stickX)
		case p1Buttons&0x04 != 0:
			p1X = 0x00 // Left
		case p1Buttons&0x08 != 0:
			p1X = 0xFF // Right
		}
		p1Y := byte((baseAdcLo >> 8) & 0xFF)
		switch {
		case stickY != 0:
			p1Y = stickToAdc(stickY)
		case p1Buttons&0x01 != 0:
			p1Y = 0x00 // Up
		case p1Buttons&0x02 != 0:
			p1Y = 0xFF // Down
		}
		p2X := byte((baseAdcLo >> 16) & 0xFF)
		switch {
		case p2Buttons&0x04 != 0:
			p2X = 0x00
		case p2Buttons&0x08 != 0:
			p2X = 0xFF
		}
		p2Y := byte((baseAdcLo >> 24) & 0xFF)
		switch {
		case p2Buttons&0x01 != 0:
			p2Y = 0x00
		case p2Buttons&0x02 != 0:
			p2Y = 0xFF
		}
		out.AdcLo = uint32(p1X) | (uint32(p1Y) << 8) | (uint32(p2X) << 16) | (uint32(p2Y) << 24)

	case cg.FesDe25Model3LoaderInputModeAnalogGunStd:
		// Standard Model 3 analog gun mapping (Ocean Hunter, L.A. Machineguns):
		//   in_sys_b0: b0=Coin1, b1=Coin2, b4=Start1, b5=Start2 (active-low)
		//   in_p1/p2:  b0=Left Trigger (A/R), b1=Right Trigger (B/L) (active-low)
		//   adc_lo:    ch0=P1 X, ch1=P2 X, ch2=P1 Y (up=0xFF, down=0x00), ch3=P2 Y (up=0xFF, down=0x00)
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
		if p1Buttons&(0x10|InputR) != 0 {
			p1 &^= 0x01
		}
		if p1Buttons&(0x20|InputL) != 0 {
			p1 &^= 0x02
		}
		if p2Buttons&(0x10|InputR) != 0 {
			p2 &^= 0x01
		}
		if p2Buttons&(0x20|InputL) != 0 {
			p2 &^= 0x02
		}

		p1X := byte(baseAdcLo & 0xFF)
		switch {
		case stickX != 0:
			p1X = stickToAdc(stickX)
		case p1Buttons&0x04 != 0:
			p1X = 0x00
		case p1Buttons&0x08 != 0:
			p1X = 0xFF
		}
		p2X := byte((baseAdcLo >> 8) & 0xFF)
		switch {
		case p2Buttons&0x04 != 0:
			p2X = 0x00
		case p2Buttons&0x08 != 0:
			p2X = 0xFF
		}
		p1Y := byte((baseAdcLo >> 16) & 0xFF)
		switch {
		case stickY != 0:
			p1Y = 255 - stickToAdc(stickY)
		case p1Buttons&0x01 != 0:
			p1Y = 0xFF
		case p1Buttons&0x02 != 0:
			p1Y = 0x00
		}
		p2Y := byte((baseAdcLo >> 24) & 0xFF)
		switch {
		case p2Buttons&0x01 != 0:
			p2Y = 0xFF
		case p2Buttons&0x02 != 0:
			p2Y = 0x00
		}
		out.AdcLo = uint32(p1X) | (uint32(p2X) << 8) | (uint32(p1Y) << 16) | (uint32(p2Y) << 24)

	case cg.FesDe25Model3LoaderInputModeHarley:
		// Harley-Davidson and L.A. Riders (Supermodel Model3.cpp INPUT_HARLEY):
		//   in_p1: b0=Music Select (Y), b1=View Change (X), b4=Shift Down (L/Down), b5=Shift Up (R/Up)
		//   adc_lo: ch0=Steer, ch1=Accel, ch2=Front Brake, ch3=Rear Brake
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10
		}
		if p1Buttons&InputY != 0 {
			p1 &^= 0x01
		}
		if p1Buttons&InputX != 0 {
			p1 &^= 0x02
		}
		p1 |= 0x30
		if p1Buttons&(InputR|0x01) != 0 {
			p1 &^= 0x20 // Shift Up
		} else if p1Buttons&(InputL|0x02) != 0 {
			p1 &^= 0x10 // Shift Down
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
		rearBrake := byte((baseAdcLo >> 24) & 0xFF)
		if (p2Buttons&0x20 != 0) || (p1Buttons&0x20 != 0 && p1Buttons&InputL != 0) {
			rearBrake = 0xFF
		}
		out.AdcLo = uint32(steer) | (uint32(accel) << 8) | (uint32(brake) << 16) | (uint32(rearBrake) << 24)

	case cg.FesDe25Model3LoaderInputModeTwinStick:
		// Virtual-On Oratorio Tangram twin joysticks (Supermodel Model3.cpp INPUT_TWIN_JOYSTICKS):
		//   in_p1 (left stick):  b0=Shot(L), b1=Turbo(P2 L), b4=D, b5=U, b6=R, b7=L
		//   in_p2 (right stick): b0=Shot(R), b1=Turbo(P2 R), b4=D(B/P2 D), b5=U(X/P2 U), b6=R(A/P2 R), b7=L(Y/P2 L)
		//   Macros: P2 A -> Jump (1L + 2R), P2 B -> Twin Turbo (1T + 2T)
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

		if p1Buttons&InputL != 0 {
			p1 &^= 0x01
		}
		if p2Buttons&InputL != 0 {
			p1 &^= 0x02
		}
		if p1Buttons&0x04 != 0 || stickX < -48 {
			p1 &^= 0x80
		}
		if p1Buttons&0x08 != 0 || stickX > 48 {
			p1 &^= 0x40
		}
		if p1Buttons&0x01 != 0 || stickY < -48 {
			p1 &^= 0x20
		}
		if p1Buttons&0x02 != 0 || stickY > 48 {
			p1 &^= 0x10
		}

		if p1Buttons&InputR != 0 {
			p2 &^= 0x01
		}
		if p2Buttons&InputR != 0 {
			p2 &^= 0x02
		}
		if p1Buttons&InputY != 0 || p2Buttons&0x04 != 0 {
			p2 &^= 0x80
		}
		if p1Buttons&0x10 != 0 || p2Buttons&0x08 != 0 {
			p2 &^= 0x40
		}
		if p1Buttons&InputX != 0 || p2Buttons&0x01 != 0 {
			p2 &^= 0x20
		}
		if p1Buttons&0x20 != 0 || p2Buttons&0x02 != 0 {
			p2 &^= 0x10
		}

		if p2Buttons&0x10 != 0 {
			p1 &^= 0x80
			p2 &^= 0x40
		}
		if p2Buttons&0x20 != 0 {
			p1 &^= 0x02
			p2 &^= 0x02
		}

	case cg.FesDe25Model3LoaderInputModeSki:
		// Ski Champ (Supermodel Model3.cpp INPUT_SKI):
		//   in_sys_b0: b0=Coin1, b4=Start1/Select3, b5=Pole Left (L/B), b6=Select1 (X), b7=Select2 (Y)
		//   in_p1:     b0=Pole Right (R/A)
		//   adc_lo:    ch0=skiY (up=0x00, down=0xFF), ch1=skiX (left=0xFF, right=0x00)
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10
		}
		if p1Buttons&(InputL|0x20) != 0 {
			sysB0 &^= 0x20
		}
		if p1Buttons&InputX != 0 {
			sysB0 &^= 0x40
		}
		if p1Buttons&InputY != 0 {
			sysB0 &^= 0x80
		}
		if p1Buttons&(InputR|0x10) != 0 {
			p1 &^= 0x01
		}

		skiY := byte(baseAdcLo & 0xFF)
		switch {
		case stickY != 0:
			skiY = stickToAdc(stickY)
		case p1Buttons&0x01 != 0:
			skiY = 0x00
		case p1Buttons&0x02 != 0:
			skiY = 0xFF
		}
		skiX := byte((baseAdcLo >> 8) & 0xFF)
		switch {
		case stickX != 0:
			skiX = 255 - stickToAdc(stickX)
		case p1Buttons&0x04 != 0:
			skiX = 0xFF
		case p1Buttons&0x08 != 0:
			skiX = 0x00
		}
		out.AdcLo = uint32(skiY) | (uint32(skiX) << 8) | (baseAdcLo & 0xFFFF0000)

	case cg.FesDe25Model3LoaderInputModeMagTruck:
		// Magical Truck Adventure (Supermodel Model3.cpp INPUT_MAGTRUCK):
		//   in_p1:  b0=Pedal 1 (A/B/R)
		//   in_p2:  b0=Pedal 2 (P2 A/B/R)
		//   adc_lo: ch0=Lever 1 (up=0xFF, down=0x00), ch1=Lever 2 (P2 up=0xFF, down=0x00)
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
		if p1Buttons&(0x10|0x20|InputR) != 0 {
			p1 &^= 0x01
		}
		if p2Buttons&(0x10|0x20|InputR) != 0 {
			p2 &^= 0x01
		}

		lev1 := byte(baseAdcLo & 0xFF)
		switch {
		case stickY != 0:
			lev1 = 255 - stickToAdc(stickY)
		case p1Buttons&0x01 != 0:
			lev1 = 0xFF
		case p1Buttons&0x02 != 0:
			lev1 = 0x00
		}
		lev2 := byte((baseAdcLo >> 8) & 0xFF)
		switch {
		case p2Buttons&0x01 != 0:
			lev2 = 0xFF
		case p2Buttons&0x02 != 0:
			lev2 = 0x00
		}
		out.AdcLo = uint32(lev1) | (uint32(lev2) << 8) | (baseAdcLo & 0xFFFF0000)

	case cg.FesDe25Model3LoaderInputModeAnalogJoystick:
		// Star Wars Trilogy Arcade (Supermodel Model3.cpp INPUT_ANALOG_JOYSTICK):
		//   in_p1:  b0=Event1 (X), b1=Event2 (Y), b4=Trigger2 (B/R), b5=Trigger1 (A)
		//   adc_lo: ch0=analogJoyY (up=0x00, down=0xFF), ch1=analogJoyX (left=0x00, right=0xFF)
		if p1Buttons&0x40 != 0 {
			sysB0 &^= 0x01 // Select -> Coin1
		}
		if p1Buttons&0x80 != 0 {
			sysB0 &^= 0x10 // Start -> Start1
		}
		if p1Buttons&InputX != 0 {
			p1 &^= 0x01
		}
		if p1Buttons&InputY != 0 {
			p1 &^= 0x02
		}
		if p1Buttons&(0x20|InputR) != 0 {
			p1 &^= 0x10
		}
		if p1Buttons&0x10 != 0 {
			p1 &^= 0x20
		}

		joyY := byte(baseAdcLo & 0xFF)
		switch {
		case stickY != 0:
			joyY = stickToAdc(stickY)
		case p1Buttons&0x01 != 0:
			joyY = 0x00 // Up
		case p1Buttons&0x02 != 0:
			joyY = 0xFF // Down
		}
		joyX := byte((baseAdcLo >> 8) & 0xFF)
		switch {
		case stickX != 0:
			joyX = stickToAdc(stickX)
		case p1Buttons&0x04 != 0:
			joyX = 0x00 // Left
		case p1Buttons&0x08 != 0:
			joyX = 0xFF // Right
		}
		out.AdcLo = uint32(joyY) | (uint32(joyX) << 8) | (baseAdcLo & 0xFFFF0000)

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
