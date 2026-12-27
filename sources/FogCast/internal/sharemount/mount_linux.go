package sharemount

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"

	gofs "github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// Mount is one share served at a local folder.
type Mount struct {
	Dir    string
	server *fuse.Server
	remote tree
}

// MountShare logs in to share and serves it read-only at dir, an existing empty
// folder. It returns ErrLogin when the server refuses the account.
func MountShare(ctx context.Context, share Share, dir string) (*Mount, error) {
	if !Supported() {
		return nil, ErrUnsupported
	}
	if share.Server == "" || share.Name == "" || strings.ContainsAny(share.Server+share.Name, "/\\\x00") {
		return nil, ErrBadShare
	}
	return mountTree(ctx, newSMBTree(share), "//"+share.Server+"/"+share.Name, dir)
}

func mountTree(ctx context.Context, remote tree, source, dir string) (*Mount, error) {
	info, err := remote.Stat(ctx, "")
	if err != nil {
		remote.Close()
		if errors.Is(err, ErrLogin) {
			return nil, err
		}
		return nil, fmt.Errorf("the server is not answering: %w", err)
	}
	if !info.IsDir() {
		remote.Close()
		return nil, errors.New("the share is not a folder")
	}
	root := &node{remote: remote}
	timeout := attrTimeout
	server, err := gofs.Mount(dir, root, &gofs.Options{
		MountOptions: fuse.MountOptions{
			FsName: source,
			Name:   "fes-smb",
			// mount(2) takes these as flags; as option strings it refuses them.
			DirectMountFlags:  syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC | syscall.MS_NOATIME,
			DirectMountStrict: true,
			MaxReadAhead:      128 << 10,
		},
		EntryTimeout:    &timeout,
		AttrTimeout:     &timeout,
		NegativeTimeout: &timeout,
	})
	if err != nil {
		remote.Close()
		return nil, fmt.Errorf("mount %s: %w", dir, err)
	}
	return &Mount{Dir: dir, server: server, remote: remote}, nil
}

// Close unmounts the folder and logs off. A busy folder is detached lazily
// so a stuck reader can't keep the kit from forgetting a share.
func (m *Mount) Close() error {
	err := m.server.Unmount()
	if err != nil {
		if lazy := syscall.Unmount(m.Dir, syscall.MNT_DETACH); lazy == nil {
			err = nil
		}
	}
	done := make(chan struct{})
	go func() { m.server.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	m.remote.Close()
	return err
}
