package flashsetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCardBackup(t *testing.T) {
	factory, _, _ := fixture(t)
	card := Card{filepath.Join(t.TempDir(), "fes")}
	path := filepath.Join(card.Directory, factoryName)
	if _, err := card.Load(factoryName, digest(factory)); err == nil {
		t.Fatal("loaded a missing copy")
	}
	if err := card.Save(factoryName, factory, digest(factory)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if err := card.Save(factoryName, factory, digest(factory)); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(path); !os.SameFile(before, after) {
		t.Fatal("an intact copy was written again")
	}
	damaged := append([]byte{factory[0] ^ 1}, factory[1:]...)
	if err := os.WriteFile(path, damaged, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := card.Load(factoryName, digest(factory)); err == nil {
		t.Fatal("loaded a damaged copy")
	}
	if err := card.Save(factoryName, factory, digest(factory)); err != nil {
		t.Fatal(err)
	}
	if _, err := card.Load(factoryName, digest(factory)); err != nil {
		t.Fatal(err)
	}
	if err := card.Save(factoryName, damaged, digest(factory)); err == nil {
		// The intact copy from before satisfies the caller, which is right.
		if _, err := card.Load(factoryName, digest(factory)); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Card{"/dev/null/x"}).Save(factoryName, factory, digest(factory)); err == nil {
		t.Fatal("saved to nowhere")
	}
	// A second kind of contents gets its own file and leaves the factory's alone.
	if found := card.Unknown(); len(found) != 0 {
		t.Fatal(found)
	}
	sha := digest(damaged)
	if err := card.Save(unknownName(sha), damaged, sha); err != nil {
		t.Fatal(err)
	}
	if found := card.Unknown(); len(found) != 1 || found[0] != sha {
		t.Fatal(found)
	}
	if _, err := card.Load(factoryName, digest(factory)); err != nil {
		t.Fatal(err)
	}
}

func TestTakeRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "FLASH-SETUP.TXT")
	take := func(install bool, replace ...bool) {
		want := Request{Install: install, Replace: len(replace) > 0}
		t.Helper()
		if got, err := TakeRequest(path); got != want || err != nil {
			t.Fatal(got, err)
		}
	}
	if got, err := ReadRequest(path); got != (Request{}) || err != nil {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("reading the answers made the file")
	}
	take(false) // makes the file
	take(false) // and its example is not an answer
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	yes := strings.Replace(string(text), "INSTALL = no", "install=YES ", 1)
	if err := os.WriteFile(path, []byte(yes), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadRequest(path); !got.Install || got.Replace || err != nil {
		t.Fatal(got, err)
	}
	take(true)
	take(false) // one yes starts one change
	if !Pending(path) {
		t.Fatal("a started change is not pending")
	}
	for result, want := range map[string]bool{"broken (x)": true, "no-reply (x)": true, "installed": false, "restored (x)": false, "nothing done yet": false} {
		if err := WriteResult(path, result); err != nil || Pending(path) != want {
			t.Fatal(result, err)
		}
	}
	if err := Begin(path); err != nil || !Pending(path) || Pending(path+"x") {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("INSTALL = yes please\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	take(false)

	// An older file gets the second question, unless it says something that counts.
	text, _ = os.ReadFile(path)
	if !strings.Contains(string(text), "REPLACE = no") {
		t.Fatalf("%s", text)
	}
	yes = strings.Replace(string(text), "REPLACE = no", "REPLACE = yes", 1)
	if err := os.WriteFile(path, []byte(yes), 0o644); err != nil {
		t.Fatal(err)
	}
	take(false, true)
	take(false)
	old := "INSTALL = no\r\nLast result: " + started + "\r\n"
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	take(false)
	if !Pending(path) {
		t.Fatal("an unfinished change was forgotten")
	}
}

func TestBlink(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"trigger", "brightness"} {
		if err := os.WriteFile(filepath.Join(directory, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	page := NewPage("x")
	page.Show(View{State: Factory, Working: true})
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { Blink(directory, page, stop); close(done) }()
	seen := map[string]bool{}
	for end := time.Now().Add(5 * time.Second); len(seen) < 2 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if value, err := os.ReadFile(filepath.Join(directory, "brightness")); err == nil && len(value) == 1 {
			seen[string(value)] = true
		}
	}
	close(stop)
	<-done
	if !seen["0"] || !seen["1"] {
		t.Fatal(seen)
	}
}

func TestStartedFPGAFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status")
	if StartedFPGAFirst(path) {
		t.Error("without a status")
	}
	for status, want := range map[string]bool{"disabled\x00": true, "okay\x00": false, "": false} {
		if err := os.WriteFile(path, []byte(status), 0o644); err != nil {
			t.Fatal(err)
		}
		if StartedFPGAFirst(path) != want {
			t.Errorf("%q: want %v", status, want)
		}
	}
}
