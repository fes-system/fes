//go:build linux

// Package kitinit runs the image's init scripts from the kit software for
// services that must outlive it.
package kitinit

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Run runs an init script to its end. A service the script leaves behind is
// not part of the kit software: it gets its own session, and none of the
// FES_SOFTWARE_ variables by which the supervisor finds and stops the
// processes it manages.
func Run(ctx context.Context, script string, args ...string) error {
	cmd := exec.CommandContext(ctx, script, args...)
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "FES_SOFTWARE_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	// Its output goes nowhere: a pipe would stay open in the service and
	// keep this call waiting.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	return cmd.Run()
}
