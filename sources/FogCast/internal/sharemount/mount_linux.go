package sharemount

import (
	"context"
	"errors"
	"fmt"
	"os"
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

// MountShare logs in to share and serves it read-only at dir, which it makes
// once the server has answered. It returns ErrLogin when the server refuses the account.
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
	// The folder appears only now that the server answered: a scan meanwhile
	// finds the root missing (offline), not an empty folder that would mark
	// its games gone.
	detachStale(dir)
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		remote.Close()
		return nil, err
	}
	root := &node{remote: newListedTree(remote)}
	timeout := attrTimeout
	server, err := gofs.Mount(dir, root, &gofs.Options{
		MountOptions: fuse.MountOptions{
			FsName: source,
			Name:   "fes-smb",
			// mount(2) takes these as flags; as option strings it refuses them.
			DirectMountFlags:  syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC | syscall.MS_NOATIME,
			DirectMountStrict: true,
			MaxReadAhead:      128 << 10,
			// With READDIRPLUS the kernel looks up every file a listing
			// names, one SMB call each: on a share of thousands of games a
			// listing then takes minutes. Plain listings carry the type,
			// which is all a walk needs, and listedTree answers for the
			// files a scan looks at.
			DisableReadDirPlus: true,
		},
		EntryTimeout:    &timeout,
		AttrTimeout:     &timeout,
		NegativeTimeout: &timeout,
	})
	if err != nil {
		remote.Close()
		_ = os.Remove(dir)
		return nil, fmt.Errorf("mount %s: %w", dir, err)
	}
	return &Mount{Dir: dir, server: server, remote: remote}, nil
}

// closeWait is how long Close waits for the server to answer the log-off. The
// kit software's stop has 5 s in all before it is killed.
const closeWait = 2 * time.Second

// Close unmounts the folder and logs off, whoever still reads from it. This
// process serves the folder and reads from it too: a thread left waiting for
// an answer when the process ends waits for ever, not even SIGKILL ends it,
// and the kit software can't restart. So the reads under way fail first.
func (m *Mount) Close() error {
	err := detach(m.Dir)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.remote.Close()
		m.server.Wait()
	}()
	select {
	case <-done:
	case <-time.After(closeWait): // a dead server; nothing waits for it any more
	}
	return err
}

// detachStale unmounts whatever is mounted at dir: a host that was killed
// leaves its FUSE mount behind with no server, and nothing can be mounted
// over it. Unmounting a folder that is not a mount does nothing.
func detachStale(dir string) {
	_ = detach(dir)
}

// detach fails the requests under way (MNT_FORCE) and takes the mount off
// dir, also while files in it are open.
func detach(dir string) error {
	return syscall.Unmount(dir, syscall.MNT_FORCE|syscall.MNT_DETACH)
}
