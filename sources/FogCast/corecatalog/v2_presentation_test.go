package corecatalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPresentationValidatesAndRoundTrips(t *testing.T) {
	p := PresentationV2{FamilyLabel: "ZX Spectrum", Order: 110, Mark: "48K", Model: "48K", Media: "Tape or snapshot", Hint: "Tape .tzx", Drive: "Drive A", Shelf: true, Maker: "Sinclair", Year: "1982", Facts: []FactV2{{Label: "Memory", Value: "48K"}}}
	if err := validatePresentationV2(p); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(CoreV2{Presentation: &p})
	if err != nil || !strings.Contains(string(data), `"presentation":{"family_label":"ZX Spectrum","order":110`) {
		t.Fatalf("marshal %s %v", data, err)
	}
	var back CoreV2
	if err := json.Unmarshal(data, &back); err != nil || back.Presentation == nil || back.Presentation.Facts[0] != p.Facts[0] || back.Presentation.Maker != "Sinclair" || back.Presentation.Year != "1982" {
		t.Fatalf("round trip %+v %v", back.Presentation, err)
	}
	if data, _ := json.Marshal(CoreV2{}); strings.Contains(string(data), "presentation") {
		t.Fatalf("absent presentation emitted: %s", data)
	}
	many := make([]FactV2, maxPresentationFacts+1)
	for i := range many {
		many[i] = FactV2{Label: "Fact", Value: "value"}
	}
	for name, bad := range map[string]PresentationV2{
		"order":      {Order: -1},
		"multiline":  {Hint: "two\nlines"},
		"empty fact": {Facts: []FactV2{{Label: "Memory"}}},
		"many facts": {Facts: many},
		"long mark":  {Mark: strings.Repeat("x", 129)},
		"short year": {Year: "82"},
		"word year":  {Year: "1980s"},
		"long maker": {Maker: strings.Repeat("x", 129)},
	} {
		if err := validatePresentationV2(bad); err == nil {
			t.Errorf("%s: accepted %+v", name, bad)
		}
	}
}

func TestPresentationRoomMustBeARoomID(t *testing.T) {
	max := "a" + strings.Repeat("b", 63)
	for _, good := range []string{"example.core", "community.my_room", max} {
		if err := validatePresentationV2(PresentationV2{Room: good}); err != nil {
			t.Errorf("room %q: %v", good, err)
		}
	}
	for _, bad := range []string{"Example Core", "../core", "example core", max + "c"} {
		if err := validatePresentationV2(PresentationV2{Room: bad}); err == nil {
			t.Errorf("room %q accepted", bad)
		}
	}
}
