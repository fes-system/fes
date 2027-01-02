//go:build linux

package sharemount

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMountAgainstARealServer runs only when FES_SMB_TEST_SHARE names a
// Samba share (server:port/share) whose folder FES_SMB_TEST_DIR holds, with
// FES_SMB_TEST_RESTART a command that restarts the server. It reads every
// file through the mount, restarts the server, and reads again.
func TestMountAgainstARealServer(t *testing.T) {
	target, local := os.Getenv("FES_SMB_TEST_SHARE"), os.Getenv("FES_SMB_TEST_DIR")
	if target == "" || local == "" {
		t.Skip("set FES_SMB_TEST_SHARE and FES_SMB_TEST_DIR")
	}
	server, name, _ := strings.Cut(target, "/")
	share := Share{Server: server, Name: name, Username: os.Getenv("FES_SMB_TEST_USER"), Password: os.Getenv("FES_SMB_TEST_PASSWORD")}
	bad := share
	bad.Username, bad.Password = "nobody-here", "wrong"
	if _, err := MountShare(context.Background(), Share{Server: server, Name: "NoSuchShare"}, t.TempDir()); err != ErrLogin {
		t.Fatalf("missing share: %v", err)
	}
	dir := t.TempDir()
	m, err := MountShare(context.Background(), share, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	same := func() {
		t.Helper()
		err := filepath.WalkDir(local, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(local, p)
			want, _ := os.ReadFile(p)
			got, err := os.ReadFile(filepath.Join(dir, rel))
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s: %d bytes, %v", rel, len(got), err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	same()
	manyListings(t, share)
	if restart := os.Getenv("FES_SMB_TEST_RESTART"); restart != "" {
		f, err := os.Open(filepath.Join(dir, "NES/big.nes"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if out, err := exec.Command("sh", "-c", restart).CombinedOutput(); err != nil {
			t.Fatalf("restart: %v %s", err, out)
		}
		time.Sleep(2 * time.Second)
		buf := make([]byte, 4096)
		if _, err := f.ReadAt(buf, 200_000); err != nil {
			t.Fatalf("read on an open file after restart: %v", err)
		}
		time.Sleep(attrTimeout)
		same()
	}
}

// manyListings lists folders at the same time, more than the session has
// credits for.
func manyListings(t *testing.T, share Share) {
	t.Helper()
	remote := newSMBTree(share)
	defer remote.Close()
	var listers sync.WaitGroup
	for range 64 {
		listers.Go(func() {
			for range 20 {
				if _, err := remote.ReadDir(context.Background(), ""); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	listers.Wait()
}
