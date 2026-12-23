// SPDX-License-Identifier: GPL-3.0-or-later

package coreoptions

import (
	"encoding/json"
	"strings"
	"testing"
)

func sampleTarget() Target {
	return Target{CoreID: "test.pc", GameID: "first", DiskID: "disk1", Schema: Schema{
		Layout: "machine", Options: []Option{
			{Key: "port", Label: "Sound port", Word: 4, Default: "a", Choices: []Choice{
				{ID: "a", Label: "220h", Value: 0x220},
				{ID: "b", Label: "240h", Value: 0x240},
				{ID: "c", Label: "260h", Value: 0x260},
			}},
		},
	}}
}

func TestProfiles(t *testing.T) {
	target := sampleTarget()
	o := target.Schema.Options[0]
	var p Profiles
	check := func(target Target, scope Scope, want string, origin Scope) {
		t.Helper()
		value, from := p.Resolve(target, scope, o)
		if value.ID != want || from != origin {
			t.Fatalf("got %q from %s, want %q from %s", value.ID, from, want, origin)
		}
	}
	set := func(scope Scope, id string) {
		t.Helper()
		if err := p.Set(target, scope, o, id); err != nil {
			t.Fatal(err)
		}
	}
	check(target, Game, "a", Factory)
	set(Core, "b")
	set(Disk, "c")
	set(Game, "a") // explicit stock choice still overrides both parents
	check(target, Core, "b", Core)
	check(target, Disk, "c", Disk)
	check(target, Game, "a", Game)
	other := target
	other.GameID = "second"
	check(other, Game, "c", Disk)
	other.DiskID = ""
	check(other, Game, "b", Core)
	if p.Set(other, Disk, o, "a") == nil || p.Set(other, Factory, o, "a") == nil ||
		p.Set(other, Game, o, "bogus") == nil || p.Set(other, Game, Option{Key: "bogus"}, "a") == nil {
		t.Fatal("invalid update accepted")
	}
	other = target
	other.CoreID = "other.pc"
	check(other, Game, "a", Factory)
	other = target
	other.Schema.Layout = "different"
	check(other, Game, "a", Factory)

	data, err := json.Marshal(p)
	if err != nil || strings.Contains(string(data), "220h") {
		t.Fatalf("unexpected stored data: %s (%v)", data, err)
	}
	p = nil
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	check(target, Game, "a", Game)
	saved := p.Clone()
	p[target.key(Game)][o.Key] = "removed"
	check(target, Game, "c", Disk)
	p = saved
	check(target, Game, "a", Game)
	set(Game, "")
	set(Disk, "")
	check(target, Game, "b", Core)
	set(Core, "")
	if len(p) != 0 {
		t.Fatalf("empty profiles were retained: %+v", p)
	}
}

func TestSchemaValidation(t *testing.T) {
	if err := sampleTarget().Schema.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, corrupt := range map[string]func(*Schema){
		"layout":             func(s *Schema) { s.Layout = "../id" },
		"empty":              func(s *Schema) { s.Options = nil },
		"duplicate key":      func(s *Schema) { s.Options = append(s.Options, s.Options[0]) },
		"invalid key":        func(s *Schema) { s.Options[0].Key = "a/b" },
		"invalid label":      func(s *Schema) { s.Options[0].Label = "line\nbreak" },
		"negative index":     func(s *Schema) { s.Options[0].Word = -1 },
		"long help":          func(s *Schema) { s.Options[0].Help = strings.Repeat("x", 241) },
		"missing default":    func(s *Schema) { s.Options[0].Default = "missing" },
		"duplicate encoding": func(s *Schema) { s.Options[0].Choices[1].Value = 0x220 },
		"duplicate choice":   func(s *Schema) { s.Options[0].Choices[1].ID = "a" },
		"no alternative":     func(s *Schema) { s.Options[0].Choices = s.Options[0].Choices[:1] },
	} {
		s := sampleTarget().Schema
		corrupt(&s)
		if s.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
