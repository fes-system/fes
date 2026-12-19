//go:build tamago && arm64 && de25nano && !de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
)

const tenfootSerialLinked = false

func serveProgramTenfoot(*nativefabric.ProgramLoader, *packagestore.Store, *sdcontrol.Session) {
	panic("serial Tenfoot was not selected at build time")
}

func runProgramRescueShell(string, bool, *sdcontrol.Session) bool {
	return false
}
