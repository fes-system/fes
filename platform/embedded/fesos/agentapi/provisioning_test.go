// SPDX-License-Identifier: GPL-3.0-or-later
package agentapi

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseProvisioning(t *testing.T) {
	const id = "12345678-2222-4333-8444-555555555555"
	const valid = `{"target_id":"` + id + `","port":8182,"token":"example.token+/="}`
	got, err := ParseProvisioning([]byte(valid))
	if err != nil || got.TargetID != id || got.Port != 8182 || got.Token != "example.token+/=" {
		t.Fatal("valid provisioning rejected")
	}
	for _, bad := range []string{
		"null", valid + "{}", strings.Replace(valid, id, "invalid", 1),
		strings.Replace(valid, "8182", "65536", 1), strings.Replace(valid, "8182", "0", 1),
		strings.Replace(valid, "example.token+/=", "bad token", 1),
		strings.Replace(valid, `"token":`, `"token":"first","token":`, 1),
		strings.Replace(valid, `"port":`, `"open":true,"port":`, 1),
		valid + strings.Repeat(" ", MaxProvisioningBytes),
	} {
		if cfg, err := ParseProvisioning([]byte(bad)); err != ErrInvalidConfig || cfg != (Provisioning{}) {
			t.Fatal("accepted invalid provisioning or returned private input")
		}
	}
}

func TestEncodeProvisioningRoundTrip(t *testing.T) {
	const id = "12345678-2222-4333-8444-555555555555"
	cfg := Provisioning{TargetID: id, Token: "abcdef0123456789", Port: DefaultAgentPort}
	raw, err := EncodeProvisioning(cfg)
	if err != nil {
		t.Fatalf("EncodeProvisioning: %v", err)
	}
	got, err := ParseProvisioning(raw)
	if err != nil || got != cfg {
		t.Fatalf("round-trip mismatch: got=%+v err=%v", got, err)
	}
	for _, bad := range []Provisioning{
		{TargetID: "bad", Token: "abcdef0123456789", Port: 8182},
		{TargetID: id, Token: "bad token", Port: 8182},
		{TargetID: id, Token: "abcdef0123456789", Port: 0},
	} {
		if _, err := EncodeProvisioning(bad); err != ErrInvalidConfig {
			t.Fatalf("expected ErrInvalidConfig for %+v, got %v", bad, err)
		}
	}
}

func TestParseLinuxProvisioning(t *testing.T) {
	const id1 = "11111111-2222-4333-8444-555555555555"
	const id2 = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	const tok = "0123456789abcdef0123456789abcdef"

	// Token from agent.toml, target_id from target-id file, with comments and other keys.
	toml := "# kit config\nlisten_address = \"0.0.0.0:8182\"\ntoken = \"" + tok + "\" # inline\n[extra]\nfoo = 'bar'\n"
	gotID, gotTok, err := ParseLinuxProvisioning([]byte(toml), []byte(id1+"\n"))
	if err != nil || gotID != id1 || gotTok != tok {
		t.Fatalf("adopt token+target-id: id=%q tok=%q err=%v", gotID, gotTok, err)
	}
	// target_id inside agent.toml takes precedence over target-id file.
	gotID, gotTok, err = ParseLinuxProvisioning([]byte(toml+"\ntarget_id = '"+id2+"'\n"), []byte(id1+"\n"))
	if err != nil || gotID != id2 || gotTok != tok {
		t.Fatalf("toml target_id precedence: id=%q tok=%q err=%v", gotID, gotTok, err)
	}
	// Empty files yield empty values without error.
	gotID, gotTok, err = ParseLinuxProvisioning(nil, nil)
	if err != nil || gotID != "" || gotTok != "" {
		t.Fatalf("empty: id=%q tok=%q err=%v", gotID, gotTok, err)
	}
	// Token-only without target-id file.
	gotID, gotTok, err = ParseLinuxProvisioning([]byte("token = \""+tok+"\"\n"), nil)
	if err != nil || gotID != "" || gotTok != tok {
		t.Fatalf("token only: id=%q tok=%q err=%v", gotID, gotTok, err)
	}
	// Invalid inputs fail with value-free ErrInvalidConfig.
	for _, tc := range []struct {
		toml string
		tid  string
	}{
		{toml: "token = \"bad token\"\n"},
		{toml: "token = \"" + tok + "\"\n", tid: "not-a-uuid"},
		{toml: "token = \"" + tok + "\"\ntoken = \"" + tok + "\"\n"},
		{toml: "token = unquoted\n"},
		{toml: strings.Repeat(" ", MaxLinuxConfigBytes+1)},
	} {
		if _, _, err := ParseLinuxProvisioning([]byte(tc.toml), []byte(tc.tid)); err != ErrInvalidConfig {
			t.Fatalf("expected ErrInvalidConfig for %+v, got %v", tc, err)
		}
	}
}

func TestGenerateProvisioning(t *testing.T) {
	const existingID = "12345678-2222-4333-8444-555555555555"
	const existingTok = "0123456789abcdef0123456789abcdef"

	// Adopting both needs no RNG.
	got, err := GenerateProvisioning(nil, existingID, existingTok)
	if err != nil || got.TargetID != existingID || got.Token != existingTok || got.Port != DefaultAgentPort {
		t.Fatalf("adopt both: %+v err=%v", got, err)
	}
	// Adopt token only, mint UUID.
	got, err = GenerateProvisioning(bytes.NewReader(bytes.Repeat([]byte{0x42}, 16)), "", existingTok)
	if err != nil || got.Token != existingTok || got.TargetID == "" || got.Port != DefaultAgentPort {
		t.Fatalf("adopt token: %+v err=%v", got, err)
	}
	// Mint both.
	got, err = GenerateProvisioning(bytes.NewReader(bytes.Repeat([]byte{0x33}, 48)), "", "")
	if err != nil || got.TargetID == "" || len(got.Token) != 64 || got.Port != DefaultAgentPort {
		t.Fatalf("mint both: %+v err=%v", got, err)
	}
	// Short RNG fails closed.
	if _, err := GenerateProvisioning(bytes.NewReader([]byte{1, 2}), "", ""); err == nil {
		t.Fatal("expected error from short reader")
	}
}
