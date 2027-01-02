// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Command mister-runtime-de25 runs the Stage 2b pure-Go DE25 Linux Protocol-2
// runtime server over /run/mister-runtime.sock behind FES_DE25_GO_RUNTIME=1.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/adv7513"
	"github.com/fes-system/fes/platform/de25runtime/audiotap"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/linux/de25/backupstore"
	"github.com/fes-system/fes/platform/linux/de25/de25engine"
	"github.com/fes-system/fes/platform/linux/de25/fpgamgr"
	"github.com/fes-system/fes/platform/linux/de25/i2cdev"
	"github.com/fes-system/fes/platform/linux/de25/mmio"
	"github.com/fes-system/fes/sources/software/edid"
)

type edidDevice interface {
	Status(ctx context.Context) (adv7513.LinkStatus, error)
	ReadEDID(ctx context.Context) (*edid.EDID, []byte, error)
}

var _ edidDevice = (*adv7513.Device)(nil)

func readDisplayEDID(ctx context.Context, dev edidDevice) (de25engine.DisplayEDID, error) {
	st, err := dev.Status(ctx)
	if err != nil {
		return de25engine.DisplayEDID{}, err
	}
	if !st.HPD {
		return de25engine.DisplayEDID{Result: "none"}, nil
	}
	_, raw, err := dev.ReadEDID(ctx)
	if err != nil {
		if errors.Is(err, adv7513.ErrTimeout) {
			return de25engine.DisplayEDID{Result: "no_acknowledge"}, nil
		}
		return de25engine.DisplayEDID{}, err
	}
	if len(raw) == 0 {
		return de25engine.DisplayEDID{Result: "no_acknowledge"}, nil
	}
	return de25engine.DisplayEDID{
		Result:  "complete",
		EDIDHex: hex.EncodeToString(raw),
	}, nil
}

func openBackupStore(root string) (*backupstore.Store, error) {
	return backupstore.New(root)
}

func main() {
	socketPath := flag.String("socket", "/run/mister-runtime.sock", "Unix socket path for Protocol-2 control")
	backupRoot := flag.String("backup-root", "/var/lib/fes/de25-backups", "root directory for atomic core backup RAM persistence")
	skipBoard := flag.Bool("skip-board-check", false, "skip DE25 device-tree board model check")
	flag.Parse()

	if os.Getenv(de25engine.FeatureFlagEnv) != "1" {
		fmt.Fprintf(os.Stderr, "mister-runtime-de25: disabled (set %s=1 to enable Stage 2b Go runtime)\n", de25engine.FeatureFlagEnv)
		os.Exit(2)
	}

	backups, err := openBackupStore(*backupRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mister-runtime-de25: backup store init failed: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fpga := fpgamgr.New(fpgamgr.DefaultPaths())
	mapper := mmio.NewMapper()
	defer func() { _ = mapper.Close() }()

	shellIO := mmio.NewMisterShellIO(mapper)
	var advMu sync.Mutex
	txReader := func(txCtx context.Context) (*de25engine.Transmitter, error) {
		advMu.Lock()
		defer advMu.Unlock()
		bus, _, _, err := i2cdev.OpenFirst(txCtx, i2cdev.DefaultBuses(), adv7513.MainMapAddr7Bit, adv7513.RegChipRevision)
		if err != nil {
			return nil, err
		}
		defer func() { _ = bus.Close() }()
		dev, err := adv7513.New(bus, adv7513.Config{})
		if err != nil {
			return nil, err
		}
		st, err := dev.Status(txCtx)
		if err != nil {
			return nil, err
		}
		return &de25engine.Transmitter{
			HotPlug: st.HPD,
			RxSense: st.MonitorSense,
			PLLLock: st.PLLLocked,
			VIC:     uint64(st.DetectedVIC),
		}, nil
	}

	edidReader := func(edidCtx context.Context) (de25engine.DisplayEDID, error) {
		boundedCtx, cancel := context.WithTimeout(edidCtx, 2*time.Second)
		defer cancel()
		advMu.Lock()
		defer advMu.Unlock()
		bus, _, _, err := i2cdev.OpenFirst(boundedCtx, i2cdev.DefaultBuses(), adv7513.MainMapAddr7Bit, adv7513.RegChipRevision)
		if err != nil {
			return de25engine.DisplayEDID{}, err
		}
		defer func() { _ = bus.Close() }()
		dev, err := adv7513.New(bus, adv7513.Config{})
		if err != nil {
			return de25engine.DisplayEDID{}, err
		}
		return readDisplayEDID(boundedCtx, dev)
	}

	eng, err := de25engine.New(de25engine.Config{
		FPGA: fpga,
		BuildOverlay: func() ([]byte, error) {
			return fpgamgr.BuildOverlay(fpgamgr.ProfileFirmwareOnly)
		},
		OpenShell: func(openCtx context.Context) (de25engine.ShellSession, error) {
			limits := computer.Limits{
				Now:      time.Now,
				Yield:    func() { time.Sleep(100 * time.Microsecond) },
				Timeout:  5 * time.Second,
				MaxPolls: 1_000_000,
			}
			return mistershell.Open(openCtx, shellIO, limits, 12)
		},
		ReadTransmitter: txReader,
		ReadEDID:        edidReader,
		SaveBackup:      backups.SaveBackup,
		SkipBoardCheck:  *skipBoard,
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

	if err := de25engine.ServeUnix(ctx, *socketPath, eng); err != nil {
		fmt.Fprintf(os.Stderr, "mister-runtime-de25: serve failed: %v\n", err)
		os.Exit(1)
	}
}
