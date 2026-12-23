//go:build !linux

package main

import (
	"context"
	"io"
)

func restartKitSSH(context.Context, io.Writer) {}
