//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"fmt"
	"image"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/board"
	"github.com/fes-system/fes/platform/embedded/tamago/serial"
)

var (
	expectedHDMIBus     string
	expectedHDMIClockHz string
	expectedHDMIAddr    string
	expectedHDMIAudio   string
)

func pattern(frame *image.RGBA, second bool) {
	colors := [][3]byte{{255, 0, 0}, {0, 255, 0}, {0, 0, 255}, {255, 255, 255}}
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			rgb := colors[x/320]
			if second {
				rgb = [3]byte{255 - rgb[0], 255 - rgb[1], 255 - rgb[2]}
			}
			i := y*frame.Stride + x*4
			frame.Pix[i] = rgb[0]
			frame.Pix[i+1] = rgb[1]
			frame.Pix[i+2] = rgb[2]
			frame.Pix[i+3] = 255
		}
	}
}
func main() {
	memory, err := board.InitDevices()
	if err != nil {
		panic(err)
	}
	screen, err := board.OpenDisplay(1280, 720, memory)
	if err != nil {
		panic(err)
	}
	if spec, enabled, err := adv7513.ParseHDMISpec(expectedHDMIBus, expectedHDMIClockHz, expectedHDMIAddr, expectedHDMIAudio); err != nil {
		panic(err)
	} else if enabled {
		dev, err := board.OpenHDMI(spec.Bus, spec.ClockHz, adv7513.Config{MainAddr: spec.MainAddr})
		if err != nil {
			panic(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		summary, err := dev.BringUpMenu720p60(ctx, adv7513.BringUpConfig{EnableAudio48k: spec.EnableAudio48k})
		cancel()
		if err != nil {
			panic(err)
		}
		fmt.Printf("FES_DISPLAY_HDMI_READY bus=%d chip_rev=0x%02x hpd=%t sense=%t pll=%t vic=%d edid=%t monitor=%q preferred=%q audio=%t\n",
			spec.Bus, summary.ChipRevision, summary.Status.HPD, summary.Status.MonitorSense,
			summary.Status.PLLLocked, summary.VIC, summary.EDIDValid, summary.MonitorName, summary.PreferredMode, summary.AudioEnabled)
		defer func() {
			qCtx, qCancel := context.WithTimeout(context.Background(), time.Second)
			defer qCancel()
			_ = dev.Quiesce(qCtx)
		}()
	}
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	pattern(frame, false)
	if err = screen.Present(frame); err != nil {
		panic(err)
	}
	fmt.Printf("FES_DISPLAY_PROBE_READY frame=1 board=%s lifetime=boot drain=unproven\n", board.Name)
	// Keep frame 1 stable for a screenshot or physical inspection; 'n' requests
	// frame 2. No storage, network, USB or FPGA programming is needed.
	for {
		value, ready := serial.Read()
		if ready && value == 'n' {
			break
		}
		time.Sleep(time.Millisecond)
	}
	pattern(frame, true)
	if err = screen.Present(frame); err != nil {
		panic(err)
	}
	fmt.Println("FES_DISPLAY_PROBE PASS frame=2 lifetime=boot drain=unproven")
}
