package testsock

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathFitsUnderALongTMPDIR(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp/"+strings.Repeat("long-temporary-directory-", 4))
	path := Path(t, "a-socket-name-that-is-also-long.sock")
	if len(path) > maxPath {
		t.Fatalf("path %d bytes", len(path))
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
}

func TestDirReservesNestedSocketUnderLongTMPDIR(t *testing.T) {
	const nested = ".display-0123456789/s"
	for _, tmp := range []string{
		"/tmp/" + strings.Repeat("x", 70),
		"/tmp/" + strings.Repeat("long-temporary-directory-", 4),
	} {
		t.Setenv("TMPDIR", tmp)
		dir := Dir(t, nested)
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode = %04o, want 0700", info.Mode().Perm())
		}
		reserved := filepath.Join(dir, nested)
		if len(reserved) > maxPath {
			t.Fatalf("reserved path %d bytes for TMPDIR=%q: %s", len(reserved), tmp, reserved)
		}
	}
}
