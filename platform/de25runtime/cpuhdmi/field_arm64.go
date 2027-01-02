// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

// The row kernels operate on complete vectors. Small and partial rows
// use the same scalar operations as the host reference.
func expandPacked(dst, src []uint32) {
	n := len(dst) &^ 7
	if n > 0 {
		expandRow565(&dst[0], &src[0], n)
	}
	expandTail(dst[n:], src[n/2:])
}

func fieldSAD(a, b []uint32, limit int) int {
	n := len(a) &^ 3
	sum := 0
	if n > 0 {
		sum = lineSAD(&a[0], &b[0], n)
	}
	return sum + sadTail(a[n:], b[n:], limit-sum)
}

func avgLine(dst, a, b []uint32) {
	n := len(dst) &^ 3
	if n > 0 {
		averageRow(&dst[0], &a[0], &b[0], n)
	}
	avgTail(dst[n:], a[n:], b[n:])
}

// Transpose groups of four source rows. Reverse the input row order
// for clockwise, or the destination row order for counterclockwise.
func turnTiled(dst, src []uint32, w, h int, turn uint8) bool {
	if turn == 4 || w%4 != 0 || h%4 != 0 {
		return false
	}
	for y := 0; y < h; y += 4 {
		if turn == 3 {
			transposeRows(&dst[(w-1)*h+y], &src[y*w], w*4, -h*4, w)
		} else {
			transposeRows(&dst[y], &src[(h-1-y)*w], -w*4, h*4, w)
		}
	}
	return true
}

//go:noescape
func transposeRows(dst, src *uint32, srcStep, dstStep, width int)

//go:noescape
func expandRow565(dst, src *uint32, pixels int)

//go:noescape
func lineSAD(a, b *uint32, pixels int) int

//go:noescape
func averageRow(dst, a, b *uint32, pixels int)
