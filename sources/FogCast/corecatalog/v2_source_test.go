package corecatalog

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	forkRepo     = "https://github.com/fes-system/NES_MiSTer"
	upstreamRepo = "https://github.com/MiSTer-devel/NES_MiSTer"
)

var (
	forkCommit     = strings.Repeat("a", 40)
	upstreamCommit = strings.Repeat("b", 40)
)

// portIndex turns the sample's fcore entry into a mister-port and lets mutate
// edit it before decoding.
func portIndex(t *testing.T, mutate func(core map[string]any)) ([]byte, error) {
	t.Helper()
	raw, _ := sampleIndexV2JSON(t)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	core := doc["cores"].([]any)[1].(map[string]any)
	core["core_id"] = "mister.nes"
	core["origin"] = "mister-port"
	core["homepage"] = forkRepo
	core["source"] = map[string]any{
		"repo": forkRepo, "commit": forkCommit,
		"upstream_repo": upstreamRepo, "upstream_commit": upstreamCommit,
	}
	core["credits"] = []any{"Ludvig Strigeus", "Sorgelig"}
	if mutate != nil {
		mutate(core)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	_, err = DecodeIndexV2(data)
	return data, err
}

func TestDecodeIndexV2ReadsPortSourceAndCredits(t *testing.T) {
	data, err := portIndex(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	idx, _ := DecodeIndexV2(data)
	var port CoreV2
	for _, c := range idx.Cores {
		if c.CoreID == "mister.nes" {
			port = c
		}
	}
	want := SourceV2{Repo: forkRepo, Commit: forkCommit, UpstreamRepo: upstreamRepo, UpstreamCommit: upstreamCommit}
	if port.Origin != OriginMiSTerPort || port.Source == nil || *port.Source != want {
		t.Fatalf("port = %+v source %+v", port, port.Source)
	}
	if len(port.Credits) != 2 || port.Credits[1] != "Sorgelig" {
		t.Fatalf("credits = %q", port.Credits)
	}
	if out, _ := json.Marshal(CoreV2{}); strings.Contains(string(out), "source") || strings.Contains(string(out), "credits") {
		t.Fatalf("absent source or credits emitted: %s", out)
	}
}

func TestNativeCoreMayNameItsSourceWithoutUpstream(t *testing.T) {
	if _, err := portIndex(t, func(core map[string]any) {
		core["core_id"] = "fes.nes"
		core["origin"] = "fes-native"
		core["source"] = map[string]any{"repo": "https://github.com/fes-system/fes", "commit": forkCommit}
		delete(core, "credits")
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeIndexV2RejectsBadPortSource(t *testing.T) {
	long := strings.Repeat("x", maxCreditBytes+1)
	many := make([]any, maxCredits+1)
	for i := range many {
		many[i] = "Author"
	}
	for name, mutate := range map[string]func(map[string]any){
		"port without source":        func(c map[string]any) { delete(c, "source") },
		"port without upstream":      func(c map[string]any) { src(c)["upstream_repo"] = ""; src(c)["upstream_commit"] = "" },
		"upstream repo alone":        func(c map[string]any) { delete(src(c), "upstream_commit") },
		"short commit":               func(c map[string]any) { src(c)["commit"] = "abc123" },
		"branch name as commit":      func(c map[string]any) { src(c)["commit"] = "fes" },
		"bad upstream commit":        func(c map[string]any) { src(c)["upstream_commit"] = strings.Repeat("g", 40) },
		"http repo":                  func(c map[string]any) { src(c)["repo"] = "http://github.com/fes-system/NES_MiSTer" },
		"relative repo":              func(c map[string]any) { src(c)["repo"] = "fes-system/NES_MiSTer" },
		"unknown source field":       func(c map[string]any) { src(c)["branch"] = "fes" },
		"empty credit":               func(c map[string]any) { c["credits"] = []any{" "} },
		"multiline credit":           func(c map[string]any) { c["credits"] = []any{"two\nlines"} },
		"long credit":                func(c map[string]any) { c["credits"] = []any{long} },
		"too many credits":           func(c map[string]any) { c["credits"] = many },
		"unknown origin still fails": func(c map[string]any) { c["origin"] = "mister-fork" },
	} {
		if _, err := portIndex(t, mutate); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func src(core map[string]any) map[string]any { return core["source"].(map[string]any) }
