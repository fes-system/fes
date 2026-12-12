//go:build linux && !tamago && !race

package gfx

import "golang.org/x/sys/cpu"

// Opaque ink uses the mask byte directly as source alpha. Leave narrow
// rows, tails and translucent ink to the scalar loop.
func expandMaskBlocks(dst, mask []byte, c Color) int {
	n := len(mask) &^ 7
	if c.A != 255 || n == 0 || !cpu.ARM64.HasASIMD {
		return 0
	}
	expandMaskNEON(dst[:4*n], mask[:n], &c)
	return n
}

// expandMaskNEON requires nonempty blocks of eight mask bytes and four
// destination bytes per pixel. The ink alpha must be 255.
//
//go:noescape
func expandMaskNEON(dst, mask []byte, c *Color)
