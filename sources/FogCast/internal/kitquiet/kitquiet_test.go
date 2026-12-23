package kitquiet

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestAnnounceNamesThisProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fogcast", "quiet-ready")
	for range 2 {
		if err := announce(path); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if want := strconv.Itoa(os.Getpid()) + "\n"; err != nil || string(got) != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestJob(t *testing.T) {
	dir := t.TempDir()
	quiet, uptime := filepath.Join(dir, "quiet"), filepath.Join(dir, "uptime")
	if err := os.WriteFile(uptime, []byte("1000.50 1900.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := job(quiet, uptime); got != "" {
		t.Fatalf("no file: %q", got)
	}
	for _, test := range []struct{ file, want string }{
		{"1060 psx-frames\n", "psx-frames"},
		{"1060\n", "a test job"},
		{"1060 a\x1b[31mb\n", "a[31mb"},
		{"1060 0123456789012345678901234567890123456789\n", "01234567890123456789012345678901"},
		{"1000 ended\n", ""},
		{"1121 too far ahead\n", ""},
		{"NaN x\n", ""},
		{"+Inf x\n", ""},
		{"soon x\n", ""},
		{"", ""},
	} {
		if err := os.WriteFile(quiet, []byte(test.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := job(quiet, uptime); got != test.want {
			t.Errorf("%q: got %q, want %q", test.file, got, test.want)
		}
	}
	if err := os.Remove(uptime); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(quiet, []byte("1060 x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := job(quiet, uptime); got != "" {
		t.Fatalf("unknown uptime: %q", got)
	}
}
