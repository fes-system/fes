package catalog_test

import (
	"context"
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A library query looks in titles: a game's ID (system, slug and hash) and its
// system never match by themselves.
func TestQueryTextLooksInTitlesOnly(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	session, err := store.BeginRootScan(ctx, catalog.Root{ID: "snes", System: protocol.SystemSNES, Path: "/games/SNES"})
	if err != nil {
		t.Fatal(err)
	}
	for id, title := range map[string]string{
		"snes-super-tennis-1943acebad00":  "Super Tennis",
		"snes-1943-kai-00aa11bb22cc":      "1943 Kai",
		"snes-pok-mon-stadium-0123456789": "Pokémon Stadium",
		"snes-d-j-vu-de1234567890":        "Déjà Vu",
		"snes-snes-test-0a0a0a0a0a0a":     "SNES Test",
	} {
		mustObserve(t, session, candidate(id, title, title+".sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	}
	mustComplete(t, session)
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"1943", []string{"1943 Kai"}},
		{"ace", nil},
		{"ceba", nil},
		{"snes", []string{"SNES Test"}},
		{"super 1943", nil},
		{"tennis super", []string{"Super Tennis"}},
		{"pokemon", []string{"Pokémon Stadium"}},
		{"POKÉ", []string{"Pokémon Stadium"}},
		{"de", []string{"Déjà Vu"}},
		{"vu deja", []string{"Déjà Vu"}},
		{"déjà", []string{"Déjà Vu"}},
		{"de1234", nil},
		{"vu de1234", nil},
		{"enni", []string{"Super Tennis"}},
		{"%", nil},
	} {
		for _, grouped := range []bool{true, false} {
			page, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: catalog.Query{Text: tc.text, Grouped: grouped}})
			if err != nil {
				t.Fatalf("%q: %v", tc.text, err)
			}
			var got []string
			for _, game := range page.Games {
				got = append(got, game.Title)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%q (grouped %v) found %q, want %q", tc.text, grouped, got, tc.want)
			}
		}
	}
}
