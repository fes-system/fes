package corecatalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func starterGameEntry(id string) map[string]any {
	return map[string]any{
		"id": id, "name": "Thwaite", "version": "0.04", "system": "nes", "author": "Damian Yerrick",
		"licence": "GPL-3.0-or-later", "licence_name": "GNU General Public License v3 or later",
		"url": "blobs/sha256/" + strings.Repeat("b", 64) + ".tar", "sha256": strings.Repeat("b", 64), "size": 60000,
	}
}

func indexWithStarterGames(t *testing.T, entries ...map[string]any) (IndexV2, error) {
	t.Helper()
	raw, _ := sampleIndexV2JSON(t)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	list := make([]any, len(entries))
	for i, e := range entries {
		list[i] = e
	}
	m["starter_games"] = list
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return DecodeIndexV2(data)
}

func TestDecodeIndexV2ReadsStarterGames(t *testing.T) {
	idx, err := indexWithStarterGames(t, starterGameEntry("thwaite"), starterGameEntry("concentration-room"))
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.StarterGames) != 2 || idx.StarterGames[0].System != "nes" || idx.StarterGames[1].ID != "concentration-room" {
		t.Fatalf("starter games = %+v", idx.StarterGames)
	}
}

func TestDecodeIndexV2RefusesBadStarterGames(t *testing.T) {
	bad := func(edit func(map[string]any)) map[string]any {
		e := starterGameEntry("thwaite")
		edit(e)
		return e
	}
	cases := map[string][]map[string]any{
		"id":            {bad(func(e map[string]any) { e["id"] = "Thwaite" })},
		"system":        {bad(func(e map[string]any) { e["system"] = "NES!" })},
		"no author":     {bad(func(e map[string]any) { e["author"] = "" })},
		"no licence":    {bad(func(e map[string]any) { e["licence"] = "" })},
		"too big":       {bad(func(e map[string]any) { e["size"] = MaxStarterGameArchive + 1 })},
		"bad digest":    {bad(func(e map[string]any) { e["sha256"] = "x" })},
		"unknown field": {bad(func(e map[string]any) { e["core_id"] = "fes.nes" })},
		"duplicate id":  {starterGameEntry("thwaite"), starterGameEntry("thwaite")},
	}
	for name, entries := range cases {
		if _, err := indexWithStarterGames(t, entries...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestIndexV2WithoutStarterGamesOmitsTheField(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"starter_games"`) {
		t.Fatalf("index writes starter_games: %s", out)
	}
}
