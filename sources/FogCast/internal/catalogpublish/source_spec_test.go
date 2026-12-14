package catalogpublish

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

func TestSpecCarriesSourceAndCredits(t *testing.T) {
	commit, upstream := strings.Repeat("a", 40), strings.Repeat("b", 40)
	path := filepath.Join(t.TempDir(), "spec.toml")
	if err := os.WriteFile(path, []byte(`publisher_id = "org.fes.official"
channel = "nightly"

[[cores]]
core_id = "mister.nes"
origin = "mister-port"
core_class = "console"
standing = "experimental"
license = "GPL-3.0-or-later"
archive = "nes.fcore"
credits = ["Ludvig Strigeus", "Sorgelig"]

  [cores.source]
  repo = "https://github.com/fes-system/NES_MiSTer"
  commit = "`+commit+`"
  upstream_repo = "https://github.com/MiSTer-devel/NES_MiSTer"
  upstream_commit = "`+upstream+`"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec, err := LoadSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	want := corecatalog.SourceV2{Repo: "https://github.com/fes-system/NES_MiSTer", Commit: commit,
		UpstreamRepo: "https://github.com/MiSTer-devel/NES_MiSTer", UpstreamCommit: upstream}
	c := spec.Cores[0]
	if c.Source == nil || *c.Source != want || len(c.Credits) != 2 || c.Credits[0] != "Ludvig Strigeus" {
		t.Fatalf("core spec = %+v source %+v", c, c.Source)
	}
	bad := strings.Replace(string(mustRead(t, path)), "upstream_commit", "upstream_branch", 1)
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSpec(path); err == nil {
		t.Fatal("unknown source field accepted")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
