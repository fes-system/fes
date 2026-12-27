// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"image"
	"testing"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSPenCoordinates(t *testing.T) {
	for y := 0; y < 192; y++ {
		for x := 0; x < 256; x++ {
			e := ndsPen(image.Pt(x, y), true)
			if !remoteinput.ValidNDSTouch(e) || e.Code != 1 || (int(e.Value&65535)-400)*256/480 != x || (int(e.Value>>16)-360)*192/360 != y {
				t.Fatalf("%d,%d: %+v", x, y, e)
			}
		}
	}
}
