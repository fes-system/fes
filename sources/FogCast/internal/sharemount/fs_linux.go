package sharemount

import (
	"context"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"path"
	"strings"
	"syscall"
	"time"

	gofs "github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// attrTimeout is how long the kernel keeps names and attributes. A game
// copied to the share shows up within this time.
const attrTimeout = 10 * time.Second

// node is one file or folder of the share. Nothing can be written.
type node struct {
	gofs.Inode
	remote tree
	path   string
}

var (
	_ gofs.NodeLookuper  = (*node)(nil)
	_ gofs.NodeReaddirer = (*node)(nil)
	_ gofs.NodeGetattrer = (*node)(nil)
	_ gofs.NodeOpener    = (*node)(nil)
	_ gofs.NodeReader    = (*node)(nil)
	_ gofs.NodeStatfser  = (*node)(nil)
)

// errno turns a remote failure into what a reader of the folder sees.
func errno(err error) syscall.Errno {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, fs.ErrNotExist):
		return syscall.ENOENT
	case errors.Is(err, fs.ErrPermission), errors.Is(err, ErrLogin):
		return syscall.EACCES
	default:
		return syscall.EIO
	}
}

// listed reports whether the folder shows an entry: hidden names, links and
// anything that is neither a file nor a folder are left out.
func listed(info fs.FileInfo) bool {
	name := info.Name()
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\x00") {
		return false
	}
	return info.IsDir() || info.Mode().IsRegular()
}

func ino(p string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(p))
	return h.Sum64() | 1
}

func fill(info fs.FileInfo, out *fuse.Attr) {
	if info.IsDir() {
		out.Mode = syscall.S_IFDIR | 0o555
		out.Nlink = 2
	} else {
		out.Mode = syscall.S_IFREG | 0o444
		out.Nlink = 1
		out.Size = uint64(info.Size())
		out.Blocks = (out.Size + 511) / 512
	}
	out.SetTimes(nil, timePtr(info.ModTime()), nil)
	out.Blksize = 64 << 10
}

func timePtr(t time.Time) *time.Time { return &t }

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*gofs.Inode, syscall.Errno) {
	child := path.Join(n.path, name)
	info, err := n.remote.Stat(ctx, child)
	if err != nil {
		return nil, errno(err)
	}
	if !listed(info) {
		return nil, syscall.ENOENT
	}
	fill(info, &out.Attr)
	out.SetEntryTimeout(attrTimeout)
	out.SetAttrTimeout(attrTimeout)
	mode := uint32(syscall.S_IFREG)
	if info.IsDir() {
		mode = syscall.S_IFDIR
	}
	c := &node{remote: n.remote, path: child}
	return n.NewInode(ctx, c, gofs.StableAttr{Mode: mode, Ino: ino(child)}), 0
}

func (n *node) Readdir(ctx context.Context) (gofs.DirStream, syscall.Errno) {
	infos, err := n.remote.ReadDir(ctx, n.path)
	if err != nil {
		return nil, errno(err)
	}
	entries := make([]fuse.DirEntry, 0, len(infos))
	for _, info := range infos {
		if !listed(info) {
			continue
		}
		mode := uint32(syscall.S_IFREG)
		if info.IsDir() {
			mode = syscall.S_IFDIR
		}
		entries = append(entries, fuse.DirEntry{Name: info.Name(), Mode: mode, Ino: ino(path.Join(n.path, info.Name()))})
	}
	return gofs.NewListDirStream(entries), 0
}

func (n *node) Getattr(ctx context.Context, _ gofs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	info, err := n.remote.Stat(ctx, n.path)
	if err != nil {
		return errno(err)
	}
	if n.path != "" && !listed(info) {
		return syscall.ENOENT
	}
	fill(info, &out.Attr)
	out.SetTimeout(attrTimeout)
	return 0
}

func (n *node) Statfs(context.Context, *fuse.StatfsOut) syscall.Errno { return 0 }

type handle struct{ file remoteFile }

var _ gofs.FileReleaser = (*handle)(nil)

func (h *handle) Release(context.Context) syscall.Errno {
	_ = h.file.Close()
	return 0
}

func (n *node) Open(ctx context.Context, flags uint32) (gofs.FileHandle, uint32, syscall.Errno) {
	if flags&(syscall.O_WRONLY|syscall.O_RDWR|syscall.O_TRUNC|syscall.O_APPEND|syscall.O_CREAT) != 0 {
		return nil, 0, syscall.EROFS
	}
	if n.IsDir() {
		return nil, 0, syscall.EISDIR
	}
	file, err := n.remote.Open(ctx, n.path)
	if err != nil {
		return nil, 0, errno(err)
	}
	return &handle{file: file}, fuse.FOPEN_KEEP_CACHE, 0
}

func (n *node) Read(_ context.Context, fh gofs.FileHandle, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h, ok := fh.(*handle)
	if !ok {
		return nil, syscall.EBADF
	}
	got, err := h.file.ReadAt(dest, off)
	if err != nil && err != io.EOF {
		return nil, errno(err)
	}
	return fuse.ReadResultData(dest[:got]), 0
}
