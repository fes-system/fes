//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package de25nano

import (
	"fmt"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/i2c"
)

// OpenI2C releases reset for Agilex 5 DesignWare APB I2C controller index (0..4)
// and initializes it at the requested clock/speed, returning the Controller and
// its GIC-600 SPI INTID. Callers must ensure firmware pinmux configures the pins.
func OpenI2C(index int, cfg i2c.Config) (*i2c.Controller, uint32, error) {
	base, irq, _, ok := i2cControllerSpec(index)
	if !ok {
		return nil, 0, fmt.Errorf("%w: invalid Agilex 5 I2C index %d (want 0..4)", i2c.ErrInvalidConfig, index)
	}
	if err := InitDevices(); err != nil {
		return nil, 0, err
	}
	if !releaseI2CReset(index, load32, store32) {
		return nil, 0, fmt.Errorf("%w: failed to release reset for I2C index %d", i2c.ErrInvalidConfig, index)
	}
	if cfg.Speed == 0 {
		cfg.Speed = i2c.SpeedStandard
	}
	ctrl, err := i2c.OpenMMIO(base, cfg)
	if err != nil {
		return nil, 0, err
	}
	return ctrl, irq, nil
}

// OpenHDMI enforces the compiled firmware profile's hdmi_i2c routing
// (owner == "hps-i2c", matching bus, fpga_i2c_excluded == true) before releasing
// reset or touching controller registers, protecting both runtime FES/BOOT.JSON
// and linker-configured callers, then opens the ADV7513 TX handle at 100 kHz.
func OpenHDMI(index int, clockHz uint64, cfg adv7513.Config) (*adv7513.Device, error) {
	if err := authorizeHDMII2C(profileHDMII2CEnabled, profileHDMII2COwner, profileHDMII2CBus, profileHDMII2CFPGAExcluded, index); err != nil {
		return nil, err
	}
	bus, _, err := OpenI2C(index, i2c.Config{
		InputClockHz: clockHz,
		Speed:        i2c.SpeedStandard,
	})
	if err != nil {
		return nil, err
	}
	return adv7513.New(bus, cfg)
}
