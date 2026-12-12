//go:build !(tamago && arm64)

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

func copyWordsEntry() uintptr      { return 0 }
func fill32Entry() uintptr         { return 0 }
func rgbaToXRGBEntry() uintptr     { return 0 }
func rgbaToXRGBDualEntry() uintptr { return 0 }
