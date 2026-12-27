package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDE25NDSLoaderContract(t *testing.T) {
	root := repoRoot(t)
	loader, err := LoadFabric(filepath.Join(root, "packages/fabric/fes_fabric_de25_nds_loader.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) uint32 {
		t.Helper()
		value, ok := loader.Constant("FesDe25NdsLoader" + name)
		if !ok {
			t.Fatalf("missing DS loader constant %s", name)
		}
		return value
	}
	if loader.ID != "fes.fabric.de25-nds-loader" ||
		get("Version") != uint32(loader.Major)<<16|uint32(loader.Minor) {
		t.Fatal("DS loader probe must return NDS1 and the fabric version")
	}
	// Reads at the command address are the version probe. All other
	// words have distinct offsets in the 64-byte Avalon-MM slave.
	if get("VersionOffset") != get("CmdOffset") {
		t.Fatal("wrong DS loader control resource")
	}
	for i, name := range []string{"Id", "Status", "Cmd", "CardBytes", "Media", "Progress", "Cursor", "Data",
		"Keys", "Touch", "Mic", "SessionStatus", "RtcLow", "RtcHigh", "Arm9Pc", "Arm7Pc"} {
		if get(name+"Offset") != uint32(4*i) {
			t.Errorf("wrong %s register offset", name)
		}
	}
	if get("RamBase") != 0x40000000 || get("Bios7Base")+get("Bios7Bytes") != get("Bios9Base") ||
		get("SaveBase")+1048576 != get("FirmwareBase") || get("CardBase")+get("CardMaxBytes") != 0x80000000 {
		t.Fatal("DS loader cursor ranges disagree with the Bank B layout")
	}

	// Pin the reviewed runtime header independently of regeneration.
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
	data, err := os.ReadFile(filepath.Join(root, "testdata/oracles/de25-nds-loader.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &oracle); err != nil {
		t.Fatal(err)
	}
	if oracle.Source.Repository != "fes-system/fes" || len(oracle.Source.RuntimeBaseCommit) != 40 ||
		loader.Major != oracle.Major || loader.Minor != oracle.Minor || len(oracle.Constants) == 0 {
		t.Fatal("DS loader oracle identity differs")
	}
	for name, want := range oracle.Constants {
		if got, ok := loader.Constant(name); !ok || got != want {
			t.Errorf("%s=%x present=%t want=%x", name, got, ok, want)
		}
	}
	header, err := os.ReadFile(filepath.Join(root, "../libmister-runtime/src/native/generated/fes_de25_nds_loader.hpp"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(header)
	if hex.EncodeToString(digest[:]) != oracle.Source.HeaderSHA256 {
		t.Fatal("DS loader runtime header differs from the oracle")
	}
}
