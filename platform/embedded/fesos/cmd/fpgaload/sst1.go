//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
)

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
			var n uint64
			err = deps.service.WithSST1Session(ctx, gen, func(batch sst1.Batch, stage sst1.Stage) error {
				var receiveErr error
				enabled := func() bool {
					mode, e := deps.devMode.Get(ctx)
					return e == nil && mode.Enabled
				}
				n, receiveErr = sst1.Receive(ctx, in, out, func(records []byte) error {
					if !enabled() {
						return sst1.ErrSession
					}
					return stage(records)
				}, func(use func(sst1.IO) error) error {
					if !enabled() {
						return sst1.ErrSession
					}
					return batch(use)
				})
				return receiveErr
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
