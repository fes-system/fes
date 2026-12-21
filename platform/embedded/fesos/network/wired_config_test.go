// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

func TestValidateAndEncodeWiredConfig(t *testing.T) {
	cfg, err := ValidateWiredConfig(WiredConfig{Mode: "dhcp"})
	if err != nil || cfg.Mode != "dhcp" {
		t.Fatalf("dhcp validate failed: %+v %v", cfg, err)
	}
	cfg, err = ValidateWiredConfig(WiredConfig{
		Mode:    "static",
		Address: "192.168.10.50",
		Gateway: "192.168.10.1",
		DNS:     []string{"1.1.1.1", " 8.8.8.8 "},
	})
	if err != nil {
		t.Fatalf("static validate failed: %v", err)
	}
	if cfg.Address != "192.168.10.50/24" || cfg.Gateway != "192.168.10.1" || len(cfg.DNS) != 2 || cfg.DNS[1] != "8.8.8.8" {
		t.Fatalf("unexpected normalized static config: %+v", cfg)
	}
	raw, err := EncodeWiredConfig(cfg)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	roundTrip, err := ParseWiredConfig(raw)
	if err != nil || roundTrip.Address != cfg.Address || roundTrip.Gateway != cfg.Gateway || len(roundTrip.DNS) != 2 {
		t.Fatalf("round-trip failed: %+v %v", roundTrip, err)
	}

	bad := []WiredConfig{
		{Mode: "auto"},
		{Mode: "dhcp", Address: "192.168.1.2/24"},
		{Mode: "static", Address: "192.168.1.0/24", Gateway: "192.168.1.1"},
		{Mode: "static", Address: "192.168.1.255/24", Gateway: "192.168.1.1"},
		{Mode: "static", Address: "127.0.0.1/24", Gateway: "127.0.0.2"},
		{Mode: "static", Address: "169.254.1.2/16", Gateway: "169.254.1.1"},
		{Mode: "static", Address: "192.168.1.10/31", Gateway: "192.168.1.11"},
		{Mode: "static", Address: "192.168.1.10/24", Gateway: "192.168.2.1"},
		{Mode: "static", Address: "192.168.1.10/24", Gateway: "192.168.1.10"},
		{Mode: "static", Address: "192.168.1.10/24", Gateway: "192.168.1.1", DNS: []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "4.2.2.2"}},
		{Mode: "static", Address: "192.168.1.10/24", Gateway: "192.168.1.1", DNS: []string{"224.0.0.1"}},
	}
	for _, tc := range bad {
		if _, err := ValidateWiredConfig(tc); !errors.Is(err, ErrInvalidWiredConfig) {
			t.Errorf("expected ErrInvalidWiredConfig for %+v, got %v", tc, err)
		}
	}
}

func TestParseAndLoadWiredConfig(t *testing.T) {
	if _, err := ParseWiredConfig([]byte(`{"mode":"dhcp","extra":1}`)); !errors.Is(err, ErrInvalidWiredConfig) {
		t.Fatalf("expected unknown field error, got %v", err)
	}
	if _, err := ParseWiredConfig([]byte(`{"mode":"dhcp"}{}`)); !errors.Is(err, ErrInvalidWiredConfig) {
		t.Fatalf("expected trailing JSON error, got %v", err)
	}
	if _, err := ParseWiredConfig([]byte(strings.Repeat(" ", MaxWiredConfigBytes+1))); !errors.Is(err, ErrInvalidWiredConfig) {
		t.Fatalf("expected oversized error, got %v", err)
	}

	cfg, src, err := LoadWiredConfig(fstest.MapFS{})
	if err != nil || src != "default" || cfg.Mode != "dhcp" {
		t.Fatalf("missing config got cfg=%+v src=%q err=%v", cfg, src, err)
	}

	fsFallback := fstest.MapFS{
		"fesdata3/network/wired.json": &fstest.MapFile{
			Data: []byte(`{"mode":"static","address":"10.0.0.20/24","gateway":"10.0.0.1"}`),
		},
	}
	cfg, src, err = LoadWiredConfig(fsFallback)
	if err != nil || src != "fesdata3/network/wired.json" || cfg.Address != "10.0.0.20/24" {
		t.Fatalf("fallback config got cfg=%+v src=%q err=%v", cfg, src, err)
	}

	fsPrimary := fstest.MapFS{
		WiredConfigPath: &fstest.MapFile{
			Data: []byte(`{"mode":"static","address":"192.168.5.5/24","gateway":"192.168.5.1"}`),
		},
		"fesdata3/network/wired.json": &fstest.MapFile{
			Data: []byte(`{"mode":"static","address":"10.0.0.20/24","gateway":"10.0.0.1"}`),
		},
	}
	cfg, src, err = LoadWiredConfig(fsPrimary)
	if err != nil || src != WiredConfigPath || cfg.Address != "192.168.5.5/24" {
		t.Fatalf("primary config got cfg=%+v src=%q err=%v", cfg, src, err)
	}
}

func TestInterfaceStaticDNS(t *testing.T) {
	var nilIface *Interface
	nilIface.SetStaticDNS([]string{"1.1.1.1"})
	if got := nilIface.getStaticDNS(); len(got) != 0 {
		t.Fatalf("nil iface staticDNS=%v", got)
	}

	iface := &Interface{}
	in := []string{"1.1.1.1", "", "8.8.8.8"}
	iface.SetStaticDNS(in)
	in[0] = "9.9.9.9"
	got := iface.getStaticDNS()
	if len(got) != 2 || got[0] != "1.1.1.1" || got[1] != "8.8.8.8" {
		t.Fatalf("unexpected staticDNS=%v", got)
	}
	got[0] = "4.2.2.2"
	got2 := iface.getStaticDNS()
	if got2[0] != "1.1.1.1" {
		t.Fatalf("staticDNS not cloned on read: %v", got2)
	}
}
