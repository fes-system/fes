//go:build !arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

func expandPacked(dst, src []uint32)                         { expandTail(dst, src) }
func fieldSAD(a, b []uint32, limit int) int                  { return sadTail(a, b, limit) }
func avgLine(dst, a, b []uint32)                             { avgTail(dst, a, b) }
func turnTiled(dst, src []uint32, w, h int, turn uint8) bool { return false }
