package rooms

import "testing"

func TestRoomKitName(t *testing.T) {
	script := `
		function load() store.set("name", room.kit_name()) end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	for want, opts := range map[string]Options{
		"":    {Width: 640, Height: 480},
		"CBL": {Width: 640, Height: 480, KitName: func() string { return "CBL" }},
	} {
		r := newRoom(t, memPack(t, "test.kit-name", script, nil), opts)
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		if got := r.store.values["name"]; got != want {
			t.Fatalf("room.kit_name() = %v, want %q", got, want)
		}
	}
}
