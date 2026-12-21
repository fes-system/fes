// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"testing"
)

func TestSNTPHostQueryResolvesEachQuery(t *testing.T) {
	answers := [][]netip.Addr{
		{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("::1"), netip.MustParseAddr("192.0.2.2")},
		{netip.MustParseAddr("192.0.2.3")},
	}
	var lookups int
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != DefaultSNTPHost {
			t.Fatalf("resolved %q", host)
		}
		a := answers[lookups]
		lookups++
		return a, nil
	}
	var asked [][]string
	query := func(_ context.Context, cfg SNTPConfig) (SNTPResult, error) {
		asked = append(asked, cfg.Servers)
		return SNTPResult{Server: cfg.Servers[0]}, nil
	}
	q := SNTPHostQuery(DefaultSNTPHost, resolve, query)
	base := SNTPConfig{LocalMAC: "02:00:00:00:00:01"}
	for i := 0; i < 2; i++ {
		if _, err := q(context.Background(), base); err != nil {
			t.Fatal(err)
		}
	}
	want := [][]string{{"192.0.2.1", "192.0.2.2"}, {"192.0.2.3"}}
	if !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	if base.Servers != nil {
		t.Fatal("caller's config was changed")
	}
}

func TestSNTPHostQueryFailsWithoutIPv4(t *testing.T) {
	query := func(context.Context, SNTPConfig) (SNTPResult, error) {
		t.Fatal("queried without a server")
		return SNTPResult{}, nil
	}
	none := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("::1")}, nil
	}
	if _, err := SNTPHostQuery("time.test", none, query)(context.Background(), SNTPConfig{}); !errors.Is(err, ErrSNTPInvalidConfig) {
		t.Fatalf("err = %v", err)
	}
	failed := func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no answer") }
	if _, err := SNTPHostQuery("time.test", failed, query)(context.Background(), SNTPConfig{}); err == nil {
		t.Fatal("lookup failure was not reported")
	}
}
