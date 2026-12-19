//go:build linux

package main

import (
	"context"
	"fmt"
	"io"

	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

// startKitNetwork applies the kit's saved wired choice (a kept static
// address, or DHCP after an unkept trial) and returns its manager.
func startKitNetwork(ctx context.Context, stderr io.Writer) *kitnetwork.Manager {
	m := kitnetwork.New(kitnetwork.DefaultPath, kitnetwork.KitPort)
	m.Logf = func(format string, args ...any) { fmt.Fprintf(stderr, format+"\n", args...) }
	if err := m.Start(ctx); err != nil {
		fmt.Fprintf(stderr, "fogcast-api: wired network: %v\n", err)
	}
	return m
}
