// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi_test

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
)

func TestParseStartupFlags(t *testing.T) {
	spec, enabled, err := agentapi.ParseStartupFlags(agentapi.StartupFlags{})
	if err != nil || enabled || spec != (agentapi.StartupSpec{}) {
		t.Fatalf("empty flags = (%+v, %v, %v), want disabled", spec, enabled, err)
	}

	const validUUID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	spec, enabled, err = agentapi.ParseStartupFlags(agentapi.StartupFlags{
		Port:                 "8080",
		TargetID:             validUUID,
		AllowUnauthenticated: "0",
		MDNS:                 "1",
		MDNSInstance:         "FES-Nano",
		MDNSHost:             "fes-nano.local",
		OTA:                  "1",
		Packages:             "1",
	})
	if err != nil || !enabled || spec.Port != 8080 || spec.TargetID != validUUID ||
		spec.AllowUnauthenticated || !spec.MDNS || spec.MDNSInstance != "FES-Nano" ||
		spec.MDNSHost != "fes-nano.local" || !spec.OTA || !spec.Packages {
		t.Fatalf("valid flags = (%+v, %v, %v)", spec, enabled, err)
	}

	bad := []agentapi.StartupFlags{
		{TargetID: validUUID},
		{Port: "0"},
		{Port: "65536"},
		{Port: "abc"},
		{Port: "8080", AllowUnauthenticated: "true"},
		{Port: "8080", MDNS: "yes"},
		{Port: "8080", OTA: "2"},
		{Port: "8080", Packages: "2"},
		{Packages: "1"},
		{Port: "8080", TargetID: "not-a-uuid"},
		{Port: "8080", TargetID: strings.ToUpper(validUUID)},
		{Port: "8080", MDNS: "1"},
		{Port: "8080", MDNSInstance: "FES-Nano"},
		{Port: "8080", MDNSHost: "fes-nano.local"},
		{Port: "8080", TargetID: validUUID, MDNS: "1", MDNSInstance: "bad name"},
		{Port: "8080", TargetID: validUUID, MDNS: "1", MDNSInstance: `bad"quote`},
		{Port: "8080", TargetID: validUUID, MDNS: "1", MDNSHost: "bad host.local"},
		{Port: "8080", TargetID: validUUID, MDNS: "1", MDNSHost: strings.Repeat("a", 254)},
	}
	for _, tc := range bad {
		if _, _, err := agentapi.ParseStartupFlags(tc); !errors.Is(err, agentapi.ErrInvalidConfig) {
			t.Fatalf("ParseStartupFlags(%+v) err=%v, want %v", tc, err, agentapi.ErrInvalidConfig)
		}
	}
}

func TestReadBearerToken(t *testing.T) {
	validToken := "0123456789abcdef0123456789abcdef"
	fsys := fstest.MapFS{
		"FES/AGENT.TOK":  {Data: []byte(validToken + "\r\n")},
		"FES/SHORT.TOK":  {Data: []byte("short")},
		"FES/LONG.TOK":   {Data: []byte(strings.Repeat("a", 257) + "\n")},
		"FES/SPACE.TOK":  {Data: []byte("0123456789abcdef 0123456")},
		"FES/BINARY.TOK": {Data: []byte("0123456789abcdef\x00123")},
	}

	got, err := agentapi.ReadBearerToken(fsys, agentapi.DefaultTokenPath)
	if err != nil || got != validToken {
		t.Fatalf("ReadBearerToken valid = (%q, %v), want %q", got, err, validToken)
	}

	if _, err := agentapi.ReadBearerToken(nil, agentapi.DefaultTokenPath); !errors.Is(err, agentapi.ErrInvalidConfig) {
		t.Fatalf("nil fs err=%v", err)
	}
	for _, badPath := range []string{"../escape", "/abs", "FES/MISSING.TOK", "FES", "FES/SHORT.TOK", "FES/LONG.TOK", "FES/SPACE.TOK", "FES/BINARY.TOK"} {
		_, err := agentapi.ReadBearerToken(fsys, badPath)
		if !errors.Is(err, agentapi.ErrInvalidConfig) {
			t.Fatalf("ReadBearerToken(%q) err=%v, want %v", badPath, err, agentapi.ErrInvalidConfig)
		}
		if strings.Contains(err.Error(), "0123456789abcdef") {
			t.Fatalf("ReadBearerToken(%q) leaked token contents in error: %v", badPath, err)
		}
	}
}
