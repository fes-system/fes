// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux && arm64

package main

import (
	"context"
	"errors"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/linux/de25/de25engine"
	"github.com/fes-system/fes/platform/linux/de25/scanout"
)

func startArcadeDisplay(ctx context.Context, shell de25engine.ShellSession) (de25engine.ArcadeDisplay, error) {
	driver, ok := shell.(*mistershell.Driver)
	if !ok {
		return nil, errors.New("arcade display requires a MiSTer shell driver")
	}
	return scanout.StartArcade(ctx, driver)
}
