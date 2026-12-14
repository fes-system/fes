//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/wdt"
)

// Opt-in build-time linker flags (-X main.expectedWatchdogTimeout=<seconds>
// -X main.expectedWatchdogClockHz=<hz>). When both are empty (the default),
// watchdog hardware is never probed or armed.
var (
	expectedWatchdogTimeout string
	expectedWatchdogClockHz string
)

func startProgramWatchdog(ctx context.Context, lease *sdcontrol.Session) (*wdt.Supervisor, func(), error) {
	spec, enabled, err := wdt.ParseKeepaliveSpec(expectedWatchdogTimeout, expectedWatchdogClockHz)
	if err != nil {
		return nil, func() {}, err
	}
	if !enabled {
		return nil, func() {}, nil
	}
	dev, _, err := de25nano.OpenWatchdog(0, spec.ClockHz)
	if err != nil {
		return nil, func() {}, err
	}
	check := wdt.CompositeCheck(
		wdt.HealthProbe{
			Name: "program-service",
			Check: func() error {
				if programService != nil && programService.Status().State == nativefabric.ProgramRebootRequired {
					return errors.New("program service entered reboot-required containment")
				}
				return nil
			},
		},
		wdt.HealthProbe{
			Name: "sd-storage",
			Check: func() error {
				if lease != nil && lease.Retired() {
					return errors.New("owned SD storage session retired")
				}
				return nil
			},
		},
	)
	sup, err := wdt.NewSupervisor(dev, wdt.SupervisorConfig{
		Timeout: spec.Timeout,
		Mode:    wdt.ModeReset,
		Check:   check,
		OnError: func(err error) {
			fmt.Printf("FES_NATIVE_WATCHDOG_ERROR err=%v\n", err)
		},
	})
	if err != nil {
		return nil, func() {}, err
	}
	actual, err := sup.Start(ctx)
	if err != nil {
		return nil, func() {}, err
	}
	fmt.Printf("FES_NATIVE_WATCHDOG_ARMED timeout=%s interval=%s clock_hz=%d\n", actual, sup.Interval(), spec.ClockHz)
	return sup, sup.Stop, nil
}
