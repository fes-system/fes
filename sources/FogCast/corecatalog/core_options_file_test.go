package corecatalog

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/coreoptions"
)

func TestFetchIndexAppliesCoreOptions(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sample, _ := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(sample)
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(idx.Cores, func(c CoreV2) bool { return c.Artifact.Kind == ArtifactFCore })
	if at < 0 {
		t.Fatal("the sample index has no fcore")
	}
	core := &idx.Cores[at]
	core.Compatibility.RequiredInterfaces = append(core.Compatibility.RequiredInterfaces, InterfaceContract{ID: "fes.machine.model", Major: 1})
	core.Options = &coreoptions.Schema{Layout: "fes.machine.model", Options: []coreoptions.Option{{
		Key: "model", Label: "Model", Default: "a",
		Choices: []coreoptions.Choice{{ID: "a", Label: "A", Value: 0}, {ID: "b", Label: "B", Value: 1}},
	}}}
	doc := SplitCoreOptions(&idx)
	if core.Options != nil || len(doc.Packages) != 1 {
		t.Fatalf("split left the options in the index: %+v", doc)
	}
	index, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	indexSig, err := SignIndexV2(index, priv)
	if err != nil {
		t.Fatal(err)
	}

	feed := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(feed, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(doc CoreOptionsV1) []byte {
		t.Helper()
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := SignCoreOptions(raw, priv)
		if err != nil {
			t.Fatal(err)
		}
		write(CoreOptionsFile, raw)
		write(CoreOptionsSigFile, []byte(sig))
		return raw
	}
	src := Source{ID: "official", BaseURL: feed, Channel: idx.Channel, PublicKey: pub}
	fetch := func(client *RemoteClient, wantOptions, wantCached bool) {
		t.Helper()
		got, cached, err := client.FetchIndex(context.Background(), src)
		if err != nil || cached != wantCached || len(got.Cores) != len(idx.Cores) {
			t.Fatalf("FetchIndex = %d cores, cached=%v, %v", len(got.Cores), cached, err)
		}
		if has := got.Cores[at].Options != nil; has != wantOptions {
			t.Fatalf("options present = %v, want %v", has, wantOptions)
		}
	}
	write("index.json", index)
	write("index.json.sig", []byte(indexSig))

	fetch(&RemoteClient{}, false, false) // a feed without the file
	raw := publish(doc)
	client := &RemoteClient{CacheDir: t.TempDir()}
	fetch(client, true, false)

	// A bad file never costs the kit the index, and the cached one still serves.
	write(CoreOptionsFile, []byte(strings.Replace(string(raw), `"B"`, `"C"`, 1)))
	fetch(&RemoteClient{}, false, false)
	fetch(client, true, false)
	if err := os.Remove(filepath.Join(feed, "index.json")); err != nil {
		t.Fatal(err)
	}
	fetch(client, true, true)
	write("index.json", index)

	// Settings of another version of the package are left out.
	other := doc
	other.Packages = slices.Clone(doc.Packages)
	other.Packages[0].PackageID = strings.Repeat("0", 64)
	publish(other)
	fetch(&RemoteClient{}, false, false)

	// A later version of the file may add fields.
	extended := strings.Replace(string(raw), "{", `{"added_later":1,`, 1)
	sig, err := SignCoreOptions([]byte(extended), priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyCoreOptions(&idx, []byte(extended), sig, pub); err != nil || idx.Cores[at].Options == nil {
		t.Fatalf("ApplyCoreOptions(extended) = %v", err)
	}
	other = doc
	other.Channel = "experimental"
	raw = publish(other)
	sig, _ = SignCoreOptions(raw, priv)
	if err := ApplyCoreOptions(&idx, raw, sig, pub); err == nil || errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("ApplyCoreOptions(other channel) = %v", err)
	}
}
