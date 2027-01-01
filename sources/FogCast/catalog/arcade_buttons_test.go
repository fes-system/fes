package catalog

import (
	"regexp"
	"testing"
)

func TestJTPadDefaults(t *testing.T) {
	const rest = ",Start,Select,L2,R2,L3"
	for _, tc := range []struct{ name, names, defaults, want string }{
		{"one button", "Shot", "A", "A"},
		{"two buttons", "Attack,Jump", "A,B", "A,B"},
		{"OutRun", "Accelerate,Brake,Gear (Low / High)", "A,B,X", "A,B,X"},
		{"Street Fighter II", "LP,MP,SP,LK,MK,HK", "A,B,X,Y,L,R", "X,Y,L,A,B,R"},
		{"Alpha", "Light Punch,Middle Punch,Heavy Punch,Light Kick,Middle Kick,Heavy Kick", "A,B,X,Y,L,R", "X,Y,L,A,B,R"},
		{"six buttons, no fighter", "Attack,Jump,Mega,Y,L,R", "A,B,X,Y,L,R", "A,B,X,Y,L,R"},
		{"Dynasty Wars", "Attack left,Attack right,Special", "Y,A,B", "X,B,A"},
		{"Forgotten Worlds", "Shoot,Rotate left,Rotate right", "Y,L,R", "X,L,R"},
		{"Bullet", "Shot (Up),Shot (Right),Shot (Behind),Shot (Left)", "X,A,B,Y", "Y,B,A,X"},
		{"turn with the shoulders", "Rotate left,Rotate right", "L,R", "L,R"},
	} {
		if got := jtPadDefaults(tc.names+",Start,Coin,Core credits,Test,Service", tc.defaults+rest); got != tc.want+rest {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want+rest)
		}
	}
	if got := jtPadDefaults("Shot", ""); got != "" {
		t.Errorf("an MRA without defaults got %q", got)
	}
}

// Every built-in game keeps its buttons: a layout only moves them on the pad.
func TestBuiltinArcadePadLayouts(t *testing.T) {
	buttons := regexp.MustCompile(`<buttons names="([^"]*)" default="([^"]*)"`)
	entries, err := arcadeMRAFiles.ReadDir("arcademra")
	if err != nil {
		t.Fatal(err)
	}
	moved := 0
	for _, entry := range entries {
		data, err := arcadeMRAFiles.ReadFile("arcademra/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if match := buttons.FindSubmatch(data); match != nil {
			if got := jtPadDefaults(string(match[1]), string(match[2])); got != string(match[2]) {
				t.Logf("%s: %s to %s", entry.Name(), match[2], got)
				moved++
			}
		}
	}
	if moved != 27 {
		t.Errorf("%d built-in games have a layout of their own, want 24 fighting games, Dynasty Wars, Forgotten Worlds and Bullet", moved)
	}
}
