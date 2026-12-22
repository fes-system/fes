package main

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// restartKitSSH has the image's SSH script follow developer mode now rather
// than at the next boot. The script reads the choice itself.
func restartKitSSH(ctx context.Context, stderr io.Writer) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/etc/init.d/S50dropbear", "restart")
	// The server outlives the kit software that starts it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "fogcast-api: switch SSH: %v\n", err)
	}
}
