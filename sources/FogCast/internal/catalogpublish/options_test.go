package catalogpublish

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

func TestPublishCoreOptions(t *testing.T) {
	work := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(work, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const fixtures = "../../corepackage/testdata/core-bundle-v2/"
	manifest := string(mustRead(t, fixtures+"manifests/valid-basic.toml")) + `
[[interfaces]]
id = "fes.example.machine"
major = 1
minor = 0
required = true
`
	write("machine.fcore", buildTarBytes(t, map[string][]byte{
		"manifest.toml": []byte(manifest), "core.rbf": mustRead(t, fixtures+"payloads/fes-fixture.rbf"),
	}))
	specPath := write("spec.toml", []byte(`publisher_id = "org.fes.official"
channel = "nightly"

[[cores]]
system = "example"
core_class = "computer"
standing = "experimental"
license = "GPL-3.0-only"
archive = "machine.fcore"
options_file = "options.json"
`))
	const schema = `{"layout":"fes.example.machine","options":[
		{"key":"speed","word":1,"label":"Speed","default":"normal","choices":[
			{"id":"normal","label":"Normal","value":0},{"id":"fast","label":"Fast","value":2}
		]}
	]}`
	write("options.json", []byte(schema))
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	params := PublishOptions{SpecPath: specPath, PrivateKey: key, OutputDir: filepath.Join(work, "catalog")}
	if _, err := Publish(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	result, err := Verify(t.Context(), VerifyOptions{Dir: params.OutputDir, PublicKey: pub, CheckBlobs: true})
	if err != nil {
		t.Fatal(err)
	}
	entry := result.Index.Cores[0]
	if entry.Options == nil || entry.Options.Options[0].Choices[1].Value != 2 {
		t.Fatalf("options missing from verified catalog: %+v", entry.Options)
	}
	// Older kits refuse an index with a field they do not know.
	if index := mustRead(t, filepath.Join(params.OutputDir, "index.json")); strings.Contains(string(index), `"options"`) {
		t.Fatal("index.json carries the core options")
	}
	optionsPath := filepath.Join(params.OutputDir, corecatalog.CoreOptionsFile)
	published := mustRead(t, optionsPath)
	if err := os.WriteFile(optionsPath, []byte(strings.Replace(string(published), "Fast", "Slow", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(t.Context(), VerifyOptions{Dir: params.OutputDir, PublicKey: pub}); !errors.Is(err, corecatalog.ErrSignatureInvalid) {
		t.Fatalf("Verify(tampered options) = %v", err)
	}
	if err := os.WriteFile(optionsPath, published, 0o600); err != nil {
		t.Fatal(err)
	}
	records, err := corecatalog.EncodeCoreRecords([]corecatalog.CoreRecord{{PackageID: entry.Artifact.PackageID, Core: entry}})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := corecatalog.DecodeCoreRecords(records)
	if err != nil || len(entries) != 1 || entries[0].Core.Options == nil || entries[0].Core.Options.Options[0].Key != "speed" {
		t.Fatalf("offline options: %+v %v", entries, err)
	}
	for _, badRecord := range []string{
		strings.Replace(string(records), `"default":"normal"`, `"default":"missing"`, 1),
		strings.Replace(string(records), `"id":"fes.example.machine","major":1`, `"id":"fes.example.machine","major":2`, 1),
	} {
		if _, err := corecatalog.DecodeCoreRecords([]byte(badRecord)); err == nil {
			t.Fatal("accepted invalid offline options")
		}
	}
	other := entry.Options.Options[0]
	other.Key = "duplicate_word"
	entry.Options.Options = append(entry.Options.Options, other)
	if _, err := corecatalog.EncodeCoreRecords([]corecatalog.CoreRecord{{Core: entry}}); err == nil {
		t.Fatal("encoded duplicate settings words")
	}
	for name, data := range map[string]string{
		"undeclared layout": strings.Replace(schema, "fes.example.machine", "other", 1),
		"unknown default":   strings.Replace(schema, `"default":"normal"`, `"default":"missing"`, 1),
		"typo":              strings.Replace(schema, "word", "wrod", 1),
		"trailing":          schema + "{}",
		"too large":         schema + strings.Repeat(" ", corecatalog.MaxCoreRecordsBytes),
	} {
		write("options.json", []byte(data))
		if _, err := Publish(t.Context(), params); err == nil || !strings.Contains(err.Error(), "options") {
			t.Errorf("%s: expected options error, got %v", name, err)
		}
	}
}
