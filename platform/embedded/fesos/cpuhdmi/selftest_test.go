// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import "testing"

func TestSelfTestOnHardwareWithScalarPool(t *testing.T) {
	// nil pool returns explicit error
	if _, err := SelfTestOnHardware(nil); err == nil {
		t.Fatalf("expected error on nil pool")
	}
}
