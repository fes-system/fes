package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DeanoC/FogCast/internal/catalogpublish"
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
