// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import "testing"

func TestPairedStation(t *testing.T) {
	const id = "4eb59443-8075-4dde-abcd-90abcdef1234"
	got, err := pairedStation(id)
	if err != nil || got != "8e:17:a1:8e:5c:93" {
		t.Fatal(got, err)
	}
	if other, err := pairedStation("4eb59443-8075-4dde-abcd-90abcdef1235"); err != nil || got == other {
		t.Fatal(other, err)
	}
	for _, invalid := range []string{"", "00000000-0000-0000-0000-000000000000", "private.bearer"} {
		if _, err := pairedStation(invalid); err == nil {
			t.Fatal("accepted invalid station identity")
		}
	}
	if mac, err := PairedStationMAC(id); err != nil || mac != got {
		t.Fatalf("PairedStationMAC=%q err=%v", mac, err)
	}
}

func TestDefaultDHCPHostname(t *testing.T) {
	if got := DefaultDHCPHostname("02:1a:2b:cd:2a:a5"); got != "fes-de25-cd2aa5" {
		t.Fatalf("got %q", got)
	}
	if got := DefaultDHCPHostname("8E:17:A1:8E:5C:93"); got != "fes-de25-8e5c93" {
		t.Fatalf("got %q", got)
	}
	for _, bad := range []string{"", "00:00:00:00:00:00", "02:1a:2b:cd:2a", "zz:1a:2b:cd:2a:a5"} {
		if got := DefaultDHCPHostname(bad); got != "" {
			t.Fatalf("DefaultDHCPHostname(%q)=%q, want empty", bad, got)
		}
	}
}
