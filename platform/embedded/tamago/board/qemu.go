//go:build tamago && arm64 && !de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package board

import (
	"context"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/board/qemuvirt"
	"github.com/fes-system/fes/platform/embedded/tamago/display"
	"github.com/fes-system/fes/platform/embedded/tamago/gic"
	"github.com/fes-system/fes/platform/embedded/tamago/i2c"
	"github.com/fes-system/fes/platform/embedded/tamago/input"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/psci"
	"github.com/fes-system/fes/platform/embedded/tamago/rtc"
	"github.com/fes-system/fes/platform/embedded/tamago/smp"
	"github.com/fes-system/fes/platform/embedded/tamago/usb"
	"github.com/usbarmory/tamago/dma"
)

const Name = "qemu"

func ExceptionLevel() uint64            { return qemuvirt.ExceptionLevel() }
func CounterFrequency() uint64          { return qemuvirt.CounterFrequency() }
func GIC() *gic.Controller              { return qemuvirt.GIC() }
func PSCI() *psci.Client                { return qemuvirt.PSCI() }
func PowerOff() error                   { return qemuvirt.PowerOff() }
func Reset() error                         { return qemuvirt.Reset() }
func OpenWorkerPool(maxCPUs int) (*smp.Pool, error) { return qemuvirt.OpenWorkerPool(maxCPUs) }
func EntropySource() psci.EntropySource    { return qemuvirt.EntropySource() }
func RTC() (*rtc.PL031, error)          { return qemuvirt.RTC() }
func WallClock() *rtc.Clock             { return qemuvirt.WallClock() }
func WallTime() (time.Time, bool)       { return qemuvirt.WallTime() }
func SyncWallTime(wall time.Time)       { qemuvirt.SyncWallTime(wall) }
func InitDevices() (*dma.Region, error) { return qemuvirt.InitDevices() }
func OpenStorage() (block.Device, error) {
	pool, err := qemuvirt.DMAPool()
	if err != nil {
		return nil, err
	}
	return block.ScanVirtIOWithPool(pool)
}
func OpenDisplay(w, h int, memory *dma.Region) (Display, error) { return display.Open(w, h, memory) }
func OpenHDMI(int, uint64, adv7513.Config) (*adv7513.Device, error) {
	return nil, i2c.ErrNotFound
}
func OpenKeyboard() (*input.USBKeyboard, error) {
	base, err := qemuvirt.OpenUSBPCI()
	if err != nil {
		return nil, err
	}
	pool, err := qemuvirt.DMAPool()
	if err != nil {
		return nil, err
	}
	host, err := usb.OpenXHCIWithPool(base, pool)
	if err != nil {
		return nil, err
	}
	fmt.Printf("FES_USB_READY device=%+v configuration=%+v\n", host.DeviceInfo(), host.Configuration())
	return input.NewUSBKeyboard(host)
}

type qemuNetwork struct{ *network.Interface }

func (n qemuNetwork) Stats() string { return fmt.Sprintf("%+v", n.Statistics()) }
func OpenNetwork(ctx context.Context) (Network, error) {
	return openNetworkWithConfig(ctx, network.Config{})
}

func OpenNetworkDHCP(ctx context.Context) (Network, error) {
	return openNetworkWithConfig(ctx, network.Config{DHCP: true})
}

func openNetworkWithConfig(ctx context.Context, cfg network.Config) (Network, error) {
	pool, err := qemuvirt.DMAPool()
	if err != nil {
		return nil, err
	}
	n, err := network.OpenWithPool(ctx, cfg, pool)
	if err != nil {
		return nil, err
	}
	return qemuNetwork{n}, nil
}
