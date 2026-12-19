//go:build linux

package kitnetwork

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteResolvReplacesOnlyThisPortsLines(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(tmp, "resolv.conf")
	if err := os.WriteFile(target, []byte("search lan # eth0\nnameserver 192.168.10.1 # eth0\nnameserver 9.9.9.9 # usb0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "resolv.conf")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p := Port{Interface: "eth0", ResolvConf: link}
	// The test tree is not under /tmp or /run on every runner; only the
	// line handling is checked here.
	if err := p.writeResolv("nameserver 1.1.1.1 # eth0\n"); err != nil {
		if real, _ := filepath.EvalSymlinks(target); len(real) > 5 && real[:5] != "/tmp/" {
			t.Skipf("temp dir %s is not on /tmp", real)
		}
		t.Fatal(err)
	}
	got, _ := os.ReadFile(target)
	if want := "nameserver 9.9.9.9 # usb0\nnameserver 1.1.1.1 # eth0\n"; string(got) != want {
		t.Fatalf("resolv.conf = %q, want %q", got, want)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("the link was replaced")
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link became a file")
	}
	refuse := Port{Interface: "eth0", ResolvConf: "/etc/hostname"}
	if err := refuse.writeResolv(""); err == nil {
		t.Fatal("wrote a file outside tmpfs")
	}
}
