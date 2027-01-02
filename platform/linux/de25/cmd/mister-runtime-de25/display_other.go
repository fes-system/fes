// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux && !arm64

package main

import (
	"context"
	"errors"
	"github.com/fes-system/fes/platform/linux/de25/de25engine"
)

func startArcadeDisplay(context.Context, de25engine.ShellSession) (de25engine.ArcadeDisplay, error) {
	return nil, errors.New("DE25 arcade scanout requires ARM64")
}
