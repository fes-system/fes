package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDE25Model3LoaderContract(t *testing.T) {
	root := repoRoot(t)
	loader, err := LoadFabric(filepath.Join(root, "packages/fabric/fes_fabric_de25_model3_loader.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if loader.ID != "fes.fabric.de25-model3-loader" {
		t.Fatalf("loader ID = %q, want fes.fabric.de25-model3-loader", loader.ID)
	}

	// Pin the reviewed runtime header and all constants independently of regeneration.
	var oracle struct {
		Source struct {
			Repository        string
			RuntimeBaseCommit string `json:"runtime_base_commit"`
			HeaderSHA256      string `json:"header_sha256"`
		}
		Major     uint16 `json:"fabric_major"`
		Minor     uint16 `json:"fabric_minor"`
		Constants map[string]uint32
	}
	data, err := os.ReadFile(filepath.Join(root, "testdata/oracles/de25-model3-loader.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &oracle); err != nil {
		t.Fatal(err)
	}
	if oracle.Source.Repository != "fes-system/fes" || len(oracle.Source.RuntimeBaseCommit) != 40 ||
		loader.Major != oracle.Major || loader.Minor != oracle.Minor || len(oracle.Constants) == 0 {
		t.Fatal("Model 3 loader oracle identity differs")
	}
	if len(loader.Constants) != len(oracle.Constants) {
		t.Fatalf("constant count = %d, oracle = %d", len(loader.Constants), len(oracle.Constants))
	}
	for name, want := range oracle.Constants {
		if got, ok := loader.Constant(name); !ok || got != want {
			t.Errorf("%s=%x present=%t want=%x", name, got, ok, want)
		}
	}
	for _, c := range loader.Constants {
		if want, ok := oracle.Constants[c.Name]; !ok || uint32(c.Value) != want {
			t.Errorf("unexpected/mismatched YAML constant %s=%x oracle_present=%t oracle=%x", c.Name, c.Value, ok, want)
		}
	}
	header, err := os.ReadFile(filepath.Join(root, "../libmister-runtime/src/native/generated/fes_de25_model3_loader.hpp"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(header)
	if hex.EncodeToString(digest[:]) != oracle.Source.HeaderSHA256 {
		t.Fatal("Model 3 loader runtime header differs from the oracle")
	}
}
