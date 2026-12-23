package protocol

import (
	"encoding/json"
	"testing"
)

func TestCoreOptionScopes(t *testing.T) {
	change := &CoreOptionChange{ID: 70}
	for _, req := range []CoreOptionsRequest{
		{}, {GameID: "game-1"}, {Set: change}, {GameID: "game-1", Set: change},
		{Set: change, Reset: true}, {GameID: "game-1", Set: change, Reset: true},
	} {
		if !req.Valid() {
			t.Fatalf("rejected %+v", req)
		}
	}
	for _, req := range []CoreOptionsRequest{
		{GameID: "../outside"}, {Reset: true}, {Set: &CoreOptionChange{ID: 70, Value: 1}, Reset: true},
		{GameID: "game", Set: &CoreOptionChange{ID: 128}}, {Set: &CoreOptionChange{ID: 70, Value: 256}},
	} {
		if req.Valid() {
			t.Fatalf("accepted %+v", req)
		}
	}
	zero, one, two := uint(0), uint(1), uint(2)
	menu := CoreOptions{GameID: "game-1", Options: []CoreOption{{ID: 70, Label: "Region",
		Values: []string{"NTSC", "PAL"}, CoreValue: &one, GameValue: &zero}}}
	data, err := json.Marshal(menu)
	if err != nil {
		t.Fatal(err)
	}
	var result CoreOptions
	if json.Unmarshal(data, &result) != nil || !result.Valid() || result.Options[0].GameValue == nil ||
		*result.Options[0].GameValue != 0 || result.Options[0].CoreValue == nil || *result.Options[0].CoreValue != 1 {
		t.Fatalf("lost an explicit zero or its parent in %s", data)
	}
	for _, tc := range []struct {
		id         string
		core, game *uint
	}{{"../game", nil, nil}, {"", nil, &zero}, {"game", &two, nil}, {"game", nil, &two}} {
		menu.GameID, menu.Options[0].CoreValue, menu.Options[0].GameValue = tc.id, tc.core, tc.game
		if menu.Valid() {
			t.Fatalf("accepted %+v", menu)
		}
	}
}
