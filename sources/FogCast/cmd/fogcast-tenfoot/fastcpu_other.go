//go:build !linux

package main

import "io"

func useFastCPUs(io.Writer) {}
