//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"sync/atomic"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
)

var sst1Busy atomic.Bool

func sst1Commands(deps programShellDeps) []shell.Command {
	if deps.service == nil || deps.devMode == nil {
		return nil
	}
	return []shell.Command{{Name: "sst1-receive", Usage: "sst1-receive GENERATION", Help: "Stream SST-1 writes to the running development package.",
		Run: func(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
			if len(args) != 1 {
				return 2
			}
			gen, err := strconv.ParseUint(args[0], 10, 64)
			if err != nil || gen == 0 {
				return 2
			}
			if !sst1Busy.CompareAndSwap(false, true) {
				fmt.Fprintln(errOut, "SST-1 busy")
				return 1
			}
			defer sst1Busy.Store(false)
			n, err := sst1.Receive(ctx, in, out, func(use func(sst1.IO) error) error {
				mode, err := deps.devMode.Get(ctx)
				if err != nil || !mode.Enabled {
					return sst1.ErrSession
				}
				return deps.service.WithSST1Batch(ctx, gen, use)
			})
			if err != nil {
				fmt.Fprintln(errOut, err)
				return 1
			}
			if _, err = fmt.Fprintln(out, n); err != nil {
				return 1
			}
			return 0
		}}}
}
