package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/catalogpublish"
)

func TestCLIKeygenPublishAndVerifyRoundTrip(t *testing.T) {
	work := t.TempDir()
	privPath := filepath.Join(work, "keys", "publisher.pem")
	pubPath := filepath.Join(work, "keys", "publisher.pub")

	var keyOut bytes.Buffer
	if err := run([]string{"keygen", "--private", privPath, "--public", pubPath}, &keyOut); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	var keyInfo catalogpublish.KeyInfo
	if err := json.Unmarshal(keyOut.Bytes(), &keyInfo); err != nil {
		t.Fatalf("decode keygen output: %v", err)
	}
	if len(keyInfo.PublicKeyHex) != 64 {
		t.Fatalf("unexpected public_key_hex: %q", keyInfo.PublicKeyHex)
	}

	if err := run([]string{"keygen", "--private", privPath}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected keygen to refuse overwriting existing key without --force")
	}
	if err := run([]string{"keygen", "--private", privPath, "--public", pubPath, "--force"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("keygen --force matched pair: %v", err)
	}

	themePath := filepath.Join(work, "amber.toml")
	if err := os.WriteFile(themePath, []byte("name = \"Amber\"\nbackground = \"#101010\"\naccent = \"#ffb830\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(work, "catalog.toml")
	specTOML := `publisher_id = "org.fes.test"
channel = "stable"

[[themes]]
id = "amber"
author = "FES"
version = "1.0.0"
description = "Amber CRT theme"
file = "amber.toml"
`
	if err := os.WriteFile(specPath, []byte(specTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	feedDir := filepath.Join(work, "feed")
	var pubOut bytes.Buffer
	if err := run([]string{
		"publish",
		"--spec", specPath,
		"--output", feedDir,
		"--key", privPath,
		"--published-at", "2026-12-01T00:00:00Z",
	}, &pubOut); err != nil {
		t.Fatalf("publish: %v", err)
	}
	var pubRes catalogpublish.PublishResult
	if err := json.Unmarshal(pubOut.Bytes(), &pubRes); err != nil {
		t.Fatalf("decode publish output: %v", err)
	}
	if len(pubRes.Index.Themes) != 1 || pubRes.BlobsWritten != 1 {
		t.Fatalf("unexpected publish result: %+v", pubRes)
	}

	var verifyOut bytes.Buffer
	if err := run([]string{"verify", "--dir", feedDir, "--pubkey", pubPath, "--channel", "stable", "--check-blobs"}, &verifyOut); err != nil {
		t.Fatalf("verify: %v", err)
	}
	var verifyRes catalogpublish.VerifyResult
	if err := json.Unmarshal(verifyOut.Bytes(), &verifyRes); err != nil {
		t.Fatalf("decode verify output: %v", err)
	}
	if verifyRes.BlobsChecked != 1 {
		t.Fatalf("BlobsChecked = %d, want 1", verifyRes.BlobsChecked)
	}

	blobPath := filepath.Join(feedDir, filepath.FromSlash(pubRes.Index.Themes[0].URL))
	if err := os.WriteFile(blobPath, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "--dir", feedDir, "--pubkey", pubPath, "--check-blobs"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected verify --check-blobs to fail on tampered blob")
	} else if !strings.Contains(err.Error(), "sha256") && !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("unexpected verify error: %v", err)
	}
}

func TestCLIChannelKeyDelegatedPublishAndVerify(t *testing.T) {
	work := t.TempDir()
	rootPriv, rootPub := filepath.Join(work, "root.pem"), filepath.Join(work, "root.pub")
	nightlyPriv, nightlyPub := filepath.Join(work, "nightly.pem"), filepath.Join(work, "nightly.pub")
	for _, pair := range [][2]string{{rootPriv, rootPub}, {nightlyPriv, nightlyPub}} {
		if err := run([]string{"keygen", "--private", pair[0], "--public", pair[1]}, &bytes.Buffer{}); err != nil {
			t.Fatalf("keygen: %v", err)
		}
	}
	themePath := filepath.Join(work, "amber.toml")
	if err := os.WriteFile(themePath, []byte("name = \"Amber\"\nbackground = \"#101010\"\naccent = \"#ffb830\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(work, "catalog.toml")
	if err := os.WriteFile(specPath, []byte("publisher_id = \"org.fes.test\"\nchannel = \"nightly\"\n\n[[themes]]\nid = \"amber\"\nauthor = \"FES\"\nversion = \"1.0.0\"\nfile = \"amber.toml\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	feedDir := filepath.Join(work, "feed")
	if err := run([]string{"publish", "--spec", specPath, "--output", feedDir, "--key", nightlyPriv}, &bytes.Buffer{}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	// Without a certificate the root cannot vouch for the nightly-signed index.
	if err := run([]string{"verify", "--dir", feedDir, "--pubkey", rootPub, "--delegated"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected delegated verify without channel-key.json to fail")
	}
	// A certificate for the wrong channel is refused.
	if err := run([]string{"channel-key", "--root-key", rootPriv, "--source-id", "org.fes.test", "--channel", "stable",
		"--public-key", nightlyPub, "--serial", "1", "--output", feedDir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("channel-key: %v", err)
	}
	if err := run([]string{"verify", "--dir", feedDir, "--pubkey", rootPub, "--delegated"}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a stable certificate to be refused for a nightly index")
	}
	if err := run([]string{"channel-key", "--root-key", rootPriv, "--source-id", "org.fes.test", "--channel", "nightly",
		"--public-key", nightlyPub, "--serial", "1", "--output", feedDir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("channel-key: %v", err)
	}
	var out bytes.Buffer
	if err := run([]string{"verify", "--dir", feedDir, "--pubkey", rootPub, "--delegated", "--channel", "nightly", "--check-blobs"}, &out); err != nil {
		t.Fatalf("delegated verify: %v", err)
	}
	var res catalogpublish.VerifyResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	nightlyHex, _ := os.ReadFile(nightlyPub)
	if res.ChannelKey == nil || res.ChannelKey.PublicKeyHex != strings.TrimSpace(string(nightlyHex)) || res.BlobsChecked != 1 {
		t.Fatalf("delegated verify result = %+v", res)
	}
	// The nightly-signed index does not verify directly under the root key.
	if err := run([]string{"verify", "--dir", feedDir, "--pubkey", rootPub}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected root-key verify of a nightly-signed index to fail")
	}
	if err := run([]string{"channel-key", "--root-key", rootPriv, "--source-id", "org.fes.test", "--channel", "nightly",
		"--public-key", nightlyPub, "--serial", "0", "--output", feedDir}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected serial 0 to be refused")
	}
}
