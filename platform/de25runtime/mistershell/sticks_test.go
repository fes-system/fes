// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

func TestPadWithSticksButtons(t *testing.T) {
	clock := newFakeClock()
	shell := newFakeShellIO("PSX;;J1,Square,Cross,Circle,Triangle,L2,R2,L3,R3,C;jn,Y,B,A,X,L2,R2,L3,R3,RS Up/RS Right/RS Down/RS Left;", false)
	d, err := Open(t.Context(), shell, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(g.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mask uint16
		x, y int8
		want uint32
	}{
		{"L2", PadL2, 0, 0, 1 << 8},
		{"R2", PadR2, 0, 0, 1 << 9},
		{"L3", PadL3, 0, 0, 1 << 10},
		{"R3", PadR3, 0, 0, 1 << 11},
		{"all four", PadL2 | PadR2 | PadL3 | PadR3, 0, 0, 0xf << 8},
		{"right stick short of half way", 0, 62, -62, 0},
		{"right stick up", 0, 0, -63, 1 << 12},
		{"right stick right", 0, 63, 0, 1 << 12},
		{"right stick down", 0, 0, 63, 1 << 12},
		{"right stick left", 0, -63, 0, 1 << 12},
	} {
		if err := d.SetPadForPort(context.Background(), 0, tc.mask, tc.x, tc.y); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := uint32(shell.joyWord); got != tc.want {
			t.Errorf("%s: joystick %#x, want %#x", tc.name, got, tc.want)
		}
	}
}

// The values of MisterN64Stick in sources/libmister-runtime.
func TestN64StickOctagon(t *testing.T) {
	for _, tc := range []struct{ x, y, wantX, wantY int8 }{
		{0, 0, 0, 0},
		{127, 0, 85, 0},
		{0, -127, 0, -85},
		{127, 127, 69, 69},
		{-90, 90, -69, 69},
	} {
		if x, y := n64Stick(tc.x, tc.y); x != tc.wantX || y != tc.wantY {
			t.Errorf("n64Stick(%d, %d) = %d, %d, want %d, %d", tc.x, tc.y, x, y, tc.wantX, tc.wantY)
		}
	}
}
