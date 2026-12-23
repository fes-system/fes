package kitdev

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T) (*Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	path, user := filepath.Join(dir, "dev-mode.json"), filepath.Join(dir, "dev-user")
	return New(path, user), path, user
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, s *Store, expected State) {
	t.Helper()
	if got, err := s.State(); err != nil || got != expected {
		t.Fatalf("state %+v, %v; want %+v", got, err, expected)
	}
}

func TestDeveloperModeIsOffWithoutItsFile(t *testing.T) {
	s, _, user := newStore(t)
	write(t, user, "someone\n")
	want(t, s, State{})
}

func TestHoldIsSavedAndEndsWithDeveloperMode(t *testing.T) {
	s, path, user := newStore(t)
	if _, err := s.Set(Settings{Hold: true}); !errors.Is(err, ErrOff) {
		t.Fatalf("hold without developer mode: %v", err)
	}
	if _, err := s.Set(Settings{Enabled: true, Hold: true}); err != nil {
		t.Fatal(err)
	}
	write(t, user, "claude-pr883\n")
	// A new store is a restart of the kit host.
	want(t, New(path, user), State{Settings: Settings{Enabled: true, Hold: true}, User: "claude-pr883"})
	if _, err := s.Set(Settings{}); err != nil {
		t.Fatal(err)
	}
	want(t, s, State{})
	if _, err := s.Set(Settings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	want(t, s, State{Settings: Settings{Enabled: true}, User: "claude-pr883"})
}

func TestBrokenFileLeavesDeveloperModeOff(t *testing.T) {
	s, path, _ := newStore(t)
	write(t, path, `{"enabled": tru`)
	if got, err := s.State(); err == nil || got != (State{}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := s.Set(Settings{Enabled: true}); err != nil {
		t.Fatalf("a broken file cannot be replaced: %v", err)
	}
	want(t, s, State{Settings: Settings{Enabled: true}})
}

func TestUserIsOnePrintableShortLine(t *testing.T) {
	s, path, user := newStore(t)
	write(t, path, `{"enabled":true}`)
	write(t, user, "lander\x1b[31m "+strings.Repeat("x", 100)+"\nsecond")
	got, err := s.State()
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(got.User, "\x1b\n") || len([]rune(got.User)) != maxUserRunes {
		t.Fatalf("user %q", got.User)
	}
}

func TestSwitchIsReportedOnlyWhenDeveloperModeChanges(t *testing.T) {
	s, _, _ := newStore(t)
	calls := 0
	s.OnSwitch = func() { calls++ }
	for _, step := range []struct {
		settings Settings
		calls    int
	}{
		{Settings{}, 0},
		{Settings{Enabled: true}, 1},
		{Settings{Enabled: true, Hold: true}, 1},
		{Settings{}, 2},
	} {
		if _, err := s.Set(step.settings); err != nil {
			t.Fatal(err)
		}
		if calls != step.calls {
			t.Fatalf("%+v: %d calls, want %d", step.settings, calls, step.calls)
		}
	}
}
