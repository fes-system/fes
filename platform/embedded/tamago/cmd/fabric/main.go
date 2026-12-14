//go:build tamago

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"fmt"
	"github.com/fes-system/fes/platform/embedded/tamago/board"
	"github.com/fes-system/fes/platform/embedded/tamago/configcheck"
	"github.com/fes-system/fes/platform/embedded/tamago/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabriccheck"
)

func main() {
	fmt.Printf("FES fabric lifecycle model EL=%d hardware=none\n", board.ExceptionLevel())
	if failures := fabricmodel.RunChecks(func(name string, err error) {
		if err != nil {
			fmt.Printf("FES_FABRIC_CHECK %s FAIL %v\n", name, err)
		} else {
			fmt.Printf("FES_FABRIC_CHECK %s PASS\n", name)
		}
	}); failures != 0 {
		panic("fabric model checks failed")
	}
	if failures := configcheck.Run(func(name string, err error) {
		if err != nil {
			fmt.Printf("FES_CONFIG_CHECK %s FAIL %v\n", name, err)
		} else {
			fmt.Printf("FES_CONFIG_CHECK %s PASS\n", name)
		}
	}); failures != 0 {
		panic("contained configuration model checks failed")
	}
	if failures := nativefabriccheck.Run(func(name string, err error) {
		if err != nil {
			fmt.Printf("FES_NATIVE_FABRIC_CHECK %s FAIL %v\n", name, err)
		} else {
			fmt.Printf("FES_NATIVE_FABRIC_CHECK %s PASS\n", name)
		}
	}); failures != 0 {
		panic("native injected fabric checks failed")
	}
	fmt.Println("FES_FABRIC_MODEL PASS hardware=none")
}
