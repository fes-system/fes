// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"math"
	"testing"
	"time"
)

func TestStandardFirmwareBudget(t *testing.T) {
	for _, tc := range []struct {
		size int
		step time.Duration
		want time.Duration
	}{
		{1024, time.Second, time.Second},
		{16 << 10, time.Second, time.Second},
		{36 << 10, time.Second, 3 * time.Second},
		{160 << 10, time.Second, 10 * time.Second},
		{0, time.Second, 0},
		{1025, time.Second, 0},
		{2 << 20, time.Second, 0},
		{36 << 10, 0, 0},
		{36 << 10, math.MaxInt64 / 3 + 1, 0},
	} {
		var wantErr error
		if tc.want == 0 {
			wantErr = ErrArgument
		}
		got, err := StandardFirmwareBudget(tc.size, tc.step)
		if got != tc.want || err != wantErr {
			t.Errorf("size=%d step=%s: got (%s, %v), want (%s, %v)", tc.size, tc.step, got, err, tc.want, wantErr)
		}
	}
}
