// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Command mister-runtime-de25 runs the Stage 2b pure-Go DE25 Linux Protocol-2
// runtime server over /run/mister-runtime.sock behind FES_DE25_GO_RUNTIME=1.
package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/linux/de25/scanout"
	"github.com/fes-system/fes/sources/software/corepackage"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/audiotap"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/linux/de25/de25engine"
	"github.com/fes-system/fes/platform/linux/de25/fpgamgr"
	"github.com/fes-system/fes/platform/linux/de25/mmio"
)

// Managed qualification bundles opt in explicitly at build time.
var managedGoRuntime string

func main() {
	menuPath := flag.String("menu-package", "", "factory MENU directory followed by its package ID")
	socketPath := flag.String("socket", "/run/mister-runtime.sock", "Unix socket path for Protocol-2 control")
	skipBoard := flag.Bool("skip-board-check", false, "skip DE25 device-tree board model check")
	flag.Parse()

	if os.Getenv(de25engine.FeatureFlagEnv) != "1" && managedGoRuntime != "1" {
		fmt.Fprintf(os.Stderr, "mister-runtime-de25: disabled (set %s=1 to enable Stage 2b Go runtime)\n", de25engine.FeatureFlagEnv)
		os.Exit(2)
	}

	var menuID string
	if *menuPath != "" && flag.NArg() == 1 {
		menuID = flag.Arg(0)
	} else if *menuPath != "" || flag.NArg() != 0 || managedGoRuntime == "1" {
		fmt.Fprintln(os.Stderr, "expected --menu-package DIR ID")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fpga := fpgamgr.New(fpgamgr.DefaultPaths())
	mapper := mmio.NewMapper()
	defer func() { _ = mapper.Close() }()

	shellIO := mmio.NewMisterShellIO(mapper)
	eng, err := de25engine.New(de25engine.Config{
		FPGA:     fpga,
		MenuPath: *menuPath, MenuID: menuID,
		StartMenu: func(ctx context.Context) (de25engine.IdleDisplay, error) {
			// DE25 owns the HDMI transmitter in the FPGA. OpenMenu waits
			// for a published frame to reach scanout before admitting MENU.
			return scanout.OpenMenu(ctx)
		},
		BuildShellOverlay: func(d corepackage.Descriptor) ([]byte, error) {
			if runtimeadmission.DeclaresDE25HPSWindow(d) {
				return fpgamgr.BuildOverlay(fpgamgr.ProfileAllocatedScanoutWindow)
			}
			return fpgamgr.BuildOverlay(fpgamgr.ProfileAllocatedScanout)
		},
		BuildOverlay: func() ([]byte, error) {
			return fpgamgr.BuildOverlay(fpgamgr.ProfileFirmwareOnly)
		},
		StartArcadeDisplay: startArcadeDisplay,
		OpenShell: func(openCtx context.Context) (de25engine.ShellSession, error) {
			limits := computer.Limits{
				Now: time.Now,
				// Each of the 4097 configuration words has two acknowledgement edges.
				// Sleeping for a scheduler tick per edge can exhaust the open deadline.
				Yield:    runtime.Gosched,
				Timeout:  5 * time.Second,
				MaxPolls: 1_000_000,
			}
			driver, err := mistershell.Open(openCtx, shellIO, limits, 12)
			if err != nil {
				// The launcher deliberately summarizes admission failures. Keep
				// the failed hardware check in the local supervisor log.
				fmt.Fprintf(os.Stderr, "MiSTer shell admission failed: %v\n", err)
				return nil, err
			}
			return driver, nil
		},
		SkipBoardCheck: *skipBoard,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mister-runtime-de25: init failed: %v\n", err)
		os.Exit(1)
	}
	tap := audiotap.New(audiotap.Config{
		FIFOReader:   eng.ReadAudioCapturePCM,
		CoreMetaFunc: eng.ActiveCoreMeta,
	})
	eng.SetAudioTap(tap)
	defer tap.Stop()
	defer func() { _ = eng.Close() }()

	if *menuPath != "" {
		if resp := eng.BootMenu(ctx); !resp.OK {
			fmt.Fprintf(os.Stderr, "initial MENU failed: %v\n", resp.Error)
			os.Exit(1)
		}
	}
	if err := de25engine.ServeUnix(ctx, *socketPath, eng); err != nil {
		fmt.Fprintf(os.Stderr, "mister-runtime-de25: serve failed: %v\n", err)
		os.Exit(1)
	}
}
