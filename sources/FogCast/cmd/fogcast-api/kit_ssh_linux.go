package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitinit"
)

// restartKitSSH has the image's SSH script follow developer mode now rather
// than at the next boot. The script reads the choice itself.
func restartKitSSH(ctx context.Context, stderr io.Writer) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := kitinit.Run(ctx, "/etc/init.d/S50dropbear", "restart"); err != nil {
		fmt.Fprintf(stderr, "fogcast-api: switch SSH: %v\n", err)
	}
}
