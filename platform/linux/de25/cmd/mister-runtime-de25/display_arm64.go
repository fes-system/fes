// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/linux/de25/de25engine"
	"github.com/fes-system/fes/platform/linux/de25/scanout"
	"os"
)

func startArcadeDisplay(ctx context.Context, shell de25engine.ShellSession) (de25engine.ArcadeDisplay, error) {
	driver, ok := shell.(*mistershell.Driver)
	if !ok {
		return nil, errors.New("arcade display requires a MiSTer shell driver")
	}
	session, err := scanout.StartArcade(ctx, driver)
	if err != nil {
		fmt.Fprintf(os.Stderr, "DE25 arcade presenter failed: %v\n", err)
		return nil, err
	}
	return session, nil
}
