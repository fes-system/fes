// SPDX-License-Identifier: GPL-3.0-or-later

// Package coreoptions describes finite core settings. Only a runtime that
// implements the declared layout may translate a choice into a hardware write.
package coreoptions

import (
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Schema is ordered, immutable after publication, and scoped to one layout.
type Schema struct {
	Layout  string   `json:"layout"`
	Options []Option `json:"options"`
}

type Option struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Group   string   `json:"group,omitempty"`
	Help    string   `json:"help,omitempty"`
	Default string   `json:"default"`
	Word    int      `json:"word"` // index in a settings layout, unused for MiSTer
	Choices []Choice `json:"choices"`
}

type Choice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value uint16 `json:"value"`
}

// Target is a launchable entry with its current schema. A disk identity is
// the digest of the immutable base image, independent of title or save state.
type Target struct {
	CoreID, CoreName string
	GameID, Title    string
	DiskID, DiskName string
	Schema           Schema
}

func identifier(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func displayText(s string, maxBytes int) bool {
	return len(s) <= maxBytes && strings.TrimSpace(s) == s && utf8.ValidString(s) &&
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (o Option) choice(id string) (Choice, bool) {
	for _, c := range o.Choices {
		if c.ID == id {
			return c, true
		}
	}
	return Choice{}, false
}

// Validate checks the portable data contract. The layout owner must also
// check writable fields, allowed encodings and the actual package interface.
func (s Schema) Validate() error {
	if !identifier(s.Layout) || len(s.Options) == 0 || len(s.Options) > 96 {
		return fmt.Errorf("invalid options layout or count")
	}
	keys := make(map[string]bool)
	for _, o := range s.Options {
		if !identifier(o.Key) || keys[o.Key] || o.Label == "" || !displayText(o.Label, 64) ||
			!displayText(o.Group, 64) || !displayText(o.Help, 240) || o.Word < 0 || o.Word > 65535 ||
			len(o.Choices) < 2 || len(o.Choices) > 64 {
			return fmt.Errorf("invalid or duplicate option %q", o.Key)
		}
		keys[o.Key] = true
		ids, values := make(map[string]bool), make(map[uint16]bool)
		for _, c := range o.Choices {
			if !identifier(c.ID) || ids[c.ID] || values[c.Value] || c.Label == "" || !displayText(c.Label, 64) {
				return fmt.Errorf("invalid or duplicate choice %q for %q", c.ID, o.Key)
			}
			ids[c.ID], values[c.Value] = true, true
		}
		if !ids[o.Default] {
			return fmt.Errorf("unknown default %q for %q", o.Default, o.Key)
		}
	}
	return nil
}

// Scope identifies both the tier being edited and the source of a value.
type Scope string

const (
	Factory Scope = "factory"
	Core    Scope = "core"
	Disk    Scope = "disk"
	Game    Scope = "game"
)

// Profiles stores sparse selections by stable option and choice IDs. Neither
// labels, package versions nor raw hardware encodings are persistence keys.
type Profiles map[string]map[string]string

func (p Profiles) Clone() Profiles {
	out := maps.Clone(p)
	for k, v := range out {
		out[k] = maps.Clone(v)
	}
	return out
}

func (t Target) key(scope Scope) string {
	if t.CoreID == "" || strings.Contains(t.CoreID, "/") || !identifier(t.Schema.Layout) {
		return ""
	}
	base := t.CoreID + "/" + t.Schema.Layout
	switch scope {
	case Core:
		return base
	case Game:
		if t.GameID != "" {
			return base + "/game/" + t.GameID
		}
	case Disk:
		if t.DiskID != "" {
			return base + "/disk/" + t.DiskID
		}
	}
	return ""
}

// Resolve looks only as far as the selected tier, so a game override cannot
// disguise what the user is editing at core level. A removed choice is
// dormant, never reinterpreted as a different choice at the same ordinal.
func (p Profiles) Resolve(t Target, scope Scope, o Option) (Choice, Scope) {
	for scope != Factory {
		if k := t.key(scope); k != "" {
			if c, ok := o.choice(p[k][o.Key]); ok {
				return c, scope
			}
		}
		switch scope {
		case Game:
			scope = Disk
		case Disk:
			scope = Core
		default:
			scope = Factory
		}
	}
	c, _ := o.choice(o.Default)
	return c, Factory
}

// Set pins an explicit choice even when it matches the parent. Passing an
// empty ID restores inheritance without disturbing any sibling settings.
func (p *Profiles) Set(t Target, scope Scope, o Option, id string) error {
	k := t.key(scope)
	if k == "" {
		return fmt.Errorf("no target for scope %q", scope)
	}
	for _, declared := range t.Schema.Options {
		if declared.Key != o.Key {
			continue
		}
		if id == "" {
			delete((*p)[k], o.Key)
			if len((*p)[k]) == 0 {
				delete(*p, k)
			}
			return nil
		}
		if _, ok := declared.choice(id); !ok {
			return fmt.Errorf("unknown choice %q for %q", id, o.Key)
		}
		if *p == nil {
			*p = make(Profiles)
		}
		if (*p)[k] == nil {
			(*p)[k] = make(map[string]string)
		}
		(*p)[k][o.Key] = id
		return nil
	}
	return fmt.Errorf("unknown option %q", o.Key)
}
