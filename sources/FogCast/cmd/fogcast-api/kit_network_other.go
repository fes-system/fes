//go:build !linux

package main

import (
	"context"
	"io"

	"github.com/fes-system/fes/sources/software/internal/kitnetwork"
)

// startKitNetwork: only Linux kits set their own address.
func startKitNetwork(context.Context, io.Writer) *kitnetwork.Manager { return nil }
