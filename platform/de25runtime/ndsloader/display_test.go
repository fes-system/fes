// SPDX-License-Identifier: GPL-3.0-or-later

package ndsloader

import (
	"image"
	"testing"
)

func TestTouchPixelInBottomRect(t *testing.T) {
	// Custom Top-Focus layout bottom LCD: {864, 216, 384, 288}
	rect := image.Rect(864, 216, 864+384, 216+288)
	if _, _, ok := TouchPixelInBottomRect(rect, 863, 216); ok {
		t.Fatal("expected left-outside tap rejected")
	}
	if _, _, ok := TouchPixelInBottomRect(rect, 864+384, 216); ok {
		t.Fatal("expected right-outside tap rejected")
	}
	px, py, ok := TouchPixelInBottomRect(rect, 864, 216)
	if !ok || px != 0 || py != 0 {
		t.Fatalf("top-left tap got (%d,%d,%v), want (0,0,true)", px, py, ok)
	}
	px, py, ok = TouchPixelInBottomRect(rect, 864+192, 216+144)
	if !ok || px != 128 || py != 96 {
		t.Fatalf("center tap got (%d,%d,%v), want (128,96,true)", px, py, ok)
	}
	if _, _, ok := TouchPixelInBottomRect(image.Rectangle{}, 10, 10); ok {
		t.Fatal("expected empty rect rejected")
	}
}
