//go:build !linux || !arm64 || tamago || race

package gfx

func expandMaskBlocks([]byte, []byte, Color) int { return 0 }
