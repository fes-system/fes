package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestFastCPUs(t *testing.T) {
	cpuinfo := func(parts ...string) string {
		var b strings.Builder
		for i, part := range parts {
			fmt.Fprintf(&b, "processor\t: %d\nBogoMIPS\t: 800.00\nCPU implementer\t: 0x41\nCPU part\t: %s\nCPU revision\t: 0\n\n", i, part)
		}
		return b.String()
	}
	for _, tc := range []struct {
		name string
		info string
		want []int
	}{
		{"DE25", cpuinfo("0xd05", "0xd05", "0xd0b", "0xd0b"), []int{2, 3}},
		{"DE10", cpuinfo("0xc09", "0xc09"), nil},
		{"only slow cores", cpuinfo("0xd05", "0xd05"), nil},
		{"PC", "processor\t: 0\nvendor_id\t: GenuineIntel\n\n", nil},
		{"empty", "", nil},
	} {
		if got := fastCPUs(tc.info); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
