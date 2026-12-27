//go:build linux

package sharemount

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestManagerRemembersMountsAndForgetsShares(t *testing.T) {
	if !Supported() || os.Geteuid() != 0 {
		t.Skip("needs /dev/fuse and root")
	}
	state, mounts := t.TempDir(), t.TempDir()
	remote := &memTree{files: map[string][]byte{"NES/a.nes": []byte("nes")}}
	refuse := false
	fake := func(ctx context.Context, share Share, dir string) (*Mount, error) {
		if refuse || share.Password != "pw" {
			return nil, ErrLogin
		}
		return mountTree(ctx, remote, "//"+share.Server+"/"+share.Name, dir)
	}
	open := func() *Manager {
		m, err := OpenManager(state, mounts)
		if err != nil {
			t.Fatal(err)
		}
		m.mount = fake
		return m
	}
	m := open()
	if _, err := m.Add(context.Background(), Share{Server: "nas", Name: "Games", Username: "deano", Password: "bad"}); !errors.Is(err, ErrLogin) {
		t.Fatalf("bad password = %v", err)
	}
	if list := m.List(); len(list) != 0 {
		t.Fatalf("refused share remembered: %+v", list)
	}
	st, err := m.Add(context.Background(), Share{Server: "nas", Name: `\Games\`, Username: "deano", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Mounted || st.Name != "Games" || st.Path != filepath.Join(mounts, ShareID("NAS", "games")) {
		t.Fatalf("status %+v", st)
	}
	if data, err := os.ReadFile(filepath.Join(st.Path, "NES/a.nes")); err != nil || string(data) != "nes" {
		t.Fatalf("read through mount: %q %v", data, err)
	}
	info, err := os.Stat(filepath.Join(state, "shares.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file %v %v", info, err)
	}
	m.Close()
	if _, err := os.Stat(st.Path); !os.IsNotExist(err) {
		t.Fatalf("folder left after close: %v", err)
	}

	// After a restart the share comes back by itself; while the server
	// refuses, it shows the error and no folder.
	refuse = true
	m = open()
	m.mountMissing(context.Background())
	if list := m.List(); len(list) != 1 || list[0].Mounted || list[0].Error == "" || list[0].Username != "deano" {
		t.Fatalf("refused restart %+v", list)
	}
	if _, err := os.Stat(st.Path); !os.IsNotExist(err) {
		t.Fatalf("folder while unmounted: %v", err)
	}
	// A mount left behind by a host that was killed is detached first.
	if err := os.Mkdir(st.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mount("tmpfs", st.Path, "tmpfs", 0, ""); err != nil {
		t.Fatal(err)
	}
	refuse = false
	m.mountMissing(context.Background())
	if list := m.List(); len(list) != 1 || !list[0].Mounted || list[0].Error != "" {
		t.Fatalf("after retry %+v", list)
	}
	data, _ := os.ReadFile(filepath.Join(state, "shares.json"))
	if !strings.Contains(string(data), `"password": "pw"`) {
		t.Fatalf("password not kept for restarts: %s", data)
	}
	if err := m.Remove("nope"); !errors.Is(err, ErrUnknownShare) {
		t.Fatalf("remove unknown = %v", err)
	}
	if err := m.Remove(st.ID); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(state, "shares.json"))
	if len(m.List()) != 0 || strings.Contains(string(data), "pw") {
		t.Fatalf("share not forgotten: %s", data)
	}
	if _, err := os.Stat(st.Path); !os.IsNotExist(err) {
		t.Fatalf("folder left after remove: %v", err)
	}
	m.Close()
}

func TestManagerSaysWhenTheKitCannotMount(t *testing.T) {
	m, err := OpenManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.supported = func() bool { return false }
	if _, err := m.Add(context.Background(), Share{Server: "nas", Name: "Games"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
}
