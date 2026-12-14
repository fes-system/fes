//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
)

// Opt-in build-time linker flags (-X main.expectedHDMIBus=<0..4>,
// -X main.expectedHDMIClockHz=<hz>, -X main.expectedHDMIAddr=<0x39|0x3d>,
// -X main.expectedHDMIAudio=<0|1>). When all are empty (the default), I2C/HDMI
// hardware is never probed.
var (
	expectedHDMIBus     string
	expectedHDMIClockHz string
	expectedHDMIAddr    string
	expectedHDMIAudio   string
)

func startProgramHDMI(ctx context.Context) (*adv7513.HDMIController, func(), error) {
	spec, enabled, err := adv7513.ParseHDMISpec(expectedHDMIBus, expectedHDMIClockHz, expectedHDMIAddr, expectedHDMIAudio)
	if err != nil {
		return nil, func() {}, err
	}
	if !enabled {
		return nil, func() {}, nil
	}
	dev, err := de25nano.OpenHDMI(spec.Bus, spec.ClockHz, adv7513.Config{MainAddr: spec.MainAddr})
	if err != nil {
		return nil, func() {}, err
	}
	ctrl, err := adv7513.NewHDMIController(dev, adv7513.BringUpConfig{EnableAudio48k: spec.EnableAudio48k})
	if err != nil {
		return nil, func() {}, err
	}
	hdmiCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	summary, err := ctrl.BringUp(hdmiCtx)
	cancel()
	if err != nil {
		return nil, func() {}, err
	}
	fmt.Printf("FES_NATIVE_HDMI_READY bus=%d chip_rev=0x%02x hpd=%t sense=%t pll=%t vic=%d edid=%t monitor=%q preferred=%q audio=%t\n",
		spec.Bus, summary.ChipRevision, summary.Status.HPD, summary.Status.MonitorSense,
		summary.Status.PLLLocked, summary.VIC, summary.EDIDValid, summary.MonitorName, summary.PreferredMode, summary.AudioEnabled)
	pollCtx, pollCancel := context.WithCancel(context.Background())
	stopPoll := ctrl.StartPolling(pollCtx, 500*time.Millisecond, func(s adv7513.DisplaySummary, pollErr error) {
		if pollErr != nil {
			fmt.Printf("FES_NATIVE_HDMI_ERROR err=%q\n", pollErr)
			return
		}
		fmt.Printf("FES_NATIVE_HDMI_HOTPLUG hpd=%t sense=%t pll=%t edid=%t monitor=%q preferred=%q audio=%t\n",
			s.Status.HPD, s.Status.MonitorSense, s.Status.PLLLocked, s.EDIDValid, s.MonitorName, s.PreferredMode, s.AudioEnabled)
	})
	return ctrl, func() {
		pollCancel()
		stopPoll()
		qCtx, qCancel := context.WithTimeout(context.Background(), time.Second)
		defer qCancel()
		_ = ctrl.Quiesce(qCtx)
	}, nil
}
