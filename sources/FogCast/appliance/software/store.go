package software

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"time"
)

// MkdirTemp(incoming, "bundle-") appends a decimal suffix. Only those
// incomplete staging directories are reclaimed; anything else under incoming,
// and every published release, is left alone.
var stagingDirPattern = regexp.MustCompile(`^bundle-[0-9]+$`)

type Store struct {
	root          string
	compatibility Compatibility
	pinned        map[string]fs.FileInfo
	persistent    bool
}

// New opens a POSIX store for tools and tests. Production must use OpenPersistent.
func New(root string, c Compatibility) (*Store, error) {
	root, e := filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	if e = realDirectories(root, true); e != nil {
		return nil, e
	}
	rootInfo, e := os.Lstat(root)
	if e != nil {
		return nil, e
	}
	if e = requirePrivateDir(rootInfo); e != nil {
		return nil, e
	}
	s := &Store{root: root, compatibility: c, pinned: map[string]fs.FileInfo{root: rootInfo}}
	for _, p := range []string{filepath.Join(root, "releases"), filepath.Join(root, "incoming")} {
		if e = realDirectories(p, true); e != nil {
			return nil, e
		}
		s.pinned[p], e = os.Lstat(p)
		if e != nil {
			return nil, e
		}
		if e = requirePrivateDir(s.pinned[p]); e != nil {
			return nil, e
		}
	}
	p := filepath.Join(root, ".lock")
	f, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	info, e := f.Stat()
	f.Close()
	if e != nil {
		return nil, e
	}
	if e = requirePrivateLock(info); e != nil {
		return nil, e
	}
	s.pinned[p] = info
	if e = syncDir(filepath.Dir(root)); e != nil {
		return nil, e
	}
	if e = syncDir(root); e != nil {
		return nil, e
	}
	// Reclaim crash leftovers only after the store identity is pinned and the
	// process-shared lock is held, so a live install is never deleted.
	if e = s.locked(context.Background(), func() error {
		return reclaimIncoming(filepath.Join(root, "incoming"))
	}); e != nil {
		return nil, e
	}
	return s, nil
}
func (s *Store) Root() string { return s.root }
func (s *Store) check() error {
	if s.persistent {
		if e := checkPersistent(s.root); e != nil {
			return e
		}
	}
	for p, info := range s.pinned {
		now, e := os.Lstat(p)
		if e != nil {
			return e
		}
		if !os.SameFile(info, now) || now.Mode()&os.ModeSymlink != 0 {
			return errors.New("software store identity changed")
		}
		if filepath.Base(p) == ".lock" {
			if e = requirePrivateLock(now); e != nil {
				return e
			}
		} else if e = requirePrivateDir(now); e != nil {
			return e
		}
	}
	return nil
}
func (s *Store) locked(ctx context.Context, fn func() error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := s.check(); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(s.root, ".lock"), os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !os.SameFile(info, s.pinned[filepath.Join(s.root, ".lock")]) {
		return errors.New("store lock changed")
	}
	for {
		e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if e == nil {
			break
		}
		if e != syscall.EWOULDBLOCK && e != syscall.EAGAIN {
			return e
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	if e = s.check(); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return fn()
}

// Install validates completely before atomic publication. It never selects or
// restarts a release. Concurrent identical installs are idempotent.
func (s *Store) Install(ctx context.Context, r io.Reader) (release Release, created bool, err error) {
	err = s.locked(ctx, func() error {
		dir, e := os.MkdirTemp(filepath.Join(s.root, "incoming"), "bundle-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(dir)
		release, e = extract(ctx, r, dir)
		if e != nil {
			return e
		}
		if e = release.Manifest.Compatible(s.compatibility); e != nil {
			return e
		}
		dest := filepath.Join(s.root, "releases", release.ID)
		if _, e = os.Lstat(dest); e == nil {
			if _, e = s.read(ctx, release.ID); e != nil {
				return e
			}
			if e = s.stampNewest(dest); e != nil {
				return e
			}
			return syncDir(dest)
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		b, e := release.Manifest.Canonical()
		if e != nil {
			return e
		}
		f, e := os.OpenFile(filepath.Join(dir, "manifest.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
		if e != nil {
			return e
		}
		_, e = f.Write(b)
		if e == nil {
			e = f.Chmod(0444)
		}
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e == nil {
			e = ce
		}
		if e != nil {
			return e
		}
		if e = s.stampNewest(dir); e != nil {
			return e
		}
		e = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return syncDir(p)
			}
			return nil
		})
		if e != nil {
			return e
		}
		if e = os.Rename(dir, dest); e != nil {
			return e
		}
		if e = syncDir(filepath.Join(s.root, "releases")); e != nil {
			return e
		}
		if e = syncDir(filepath.Join(s.root, "incoming")); e != nil {
			return e
		}
		created = true
		return nil
	})
	return
}

// stampNewest gives a release directory a modification time later than every
// published release. Installed orders by it. A kit has no battery-backed clock,
// so the current time alone can be earlier than that of an older install.
func (s *Store) stampNewest(dir string) error {
	releases, e := s.published()
	if e != nil {
		return e
	}
	stamp := time.Now()
	if len(releases) > 0 && !stamp.After(releases[0].installed) {
		stamp = releases[0].installed.Add(time.Second)
	}
	return os.Chtimes(dir, stamp, stamp)
}

type publishedRelease struct {
	id        string
	installed time.Time
}

// published lists release directories, newest install first, without reading
// their manifests.
func (s *Store) published() ([]publishedRelease, error) {
	entries, e := os.ReadDir(filepath.Join(s.root, "releases"))
	if e != nil {
		return nil, e
	}
	out := make([]publishedRelease, 0, len(entries))
	for _, entry := range entries {
		if !ValidID(entry.Name()) || !entry.IsDir() {
			return nil, errors.New("invalid release ID")
		}
		info, e := entry.Info()
		if e != nil {
			return nil, e
		}
		out = append(out, publishedRelease{entry.Name(), info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].installed.Equal(out[j].installed) {
			return out[i].installed.After(out[j].installed)
		}
		return out[i].id < out[j].id
	})
	return out, nil
}

// Installed lists the published release IDs, most recently installed first.
// Installing a release again makes it the newest. It authenticates nothing.
func (s *Store) Installed(ctx context.Context) (ids []string, err error) {
	err = s.locked(ctx, func() error {
		releases, e := s.published()
		if e != nil {
			return e
		}
		for _, release := range releases {
			ids = append(ids, release.id)
		}
		return nil
	})
	return
}

// Remove deletes one published release. The caller decides that nothing needs
// it. The release leaves the inventory in one rename into a staging directory,
// so an interruption never leaves a partial release published, and the next New
// reclaims what was left.
func (s *Store) Remove(ctx context.Context, id string) error {
	if !ValidID(id) {
		return errors.New("invalid release ID")
	}
	return s.locked(ctx, func() error {
		releases, incoming := filepath.Join(s.root, "releases"), filepath.Join(s.root, "incoming")
		published := filepath.Join(releases, id)
		if e := realDirectories(published, false); e != nil {
			return e
		}
		// Renaming to an unused staging name allocates nothing, so this also
		// works on a full volume. The store lock excludes other writers.
		staged := filepath.Join(incoming, fmt.Sprintf("bundle-%d", time.Now().UnixNano()))
		if _, e := os.Lstat(staged); !errors.Is(e, os.ErrNotExist) {
			return errors.Join(errors.New("staging name already in use"), e)
		}
		if e := os.Rename(published, staged); e != nil {
			return e
		}
		if e := errors.Join(syncDir(incoming), syncDir(releases)); e != nil {
			return e
		}
		if e := os.RemoveAll(staged); e != nil {
			return e
		}
		return syncDir(incoming)
	})
}

// Read verifies every installed byte, mode and member; corruption is an error,
// never an implicit fallback to another release.
func (s *Store) Read(ctx context.Context, id string) (release Release, err error) {
	err = s.locked(ctx, func() error { var e error; release, e = s.read(ctx, id); return e })
	return
}
func (s *Store) Path(ctx context.Context, id string) (string, error) {
	r, e := s.Read(ctx, id)
	if e != nil {
		return "", e
	}
	if e = r.Manifest.Compatible(s.compatibility); e != nil {
		return "", e
	}
	return filepath.Join(s.root, "releases", id), nil
}

// List authenticates manifest identities for inventory, not payload readiness.
// Read and Path still verify all payload bytes before a release can be used.
func (s *Store) List(ctx context.Context) (out []Release, err error) {
	out = []Release{}
	err = s.locked(ctx, func() error {
		entries, e := os.ReadDir(filepath.Join(s.root, "releases"))
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if !ValidID(entry.Name()) {
				return errors.New("invalid release ID")
			}
			r, e := readDirectoryManifest(ctx, filepath.Join(s.root, "releases", entry.Name()))
			if e != nil {
				return e
			}
			if r.ID != entry.Name() {
				return errors.New("stored manifest identity mismatch")
			}
			out = append(out, r)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return nil
	})
	return
}
func (s *Store) read(ctx context.Context, id string) (Release, error) {
	if !ValidID(id) {
		return Release{}, errors.New("invalid release ID")
	}
	r, err := VerifyDirectory(ctx, filepath.Join(s.root, "releases", id))
	if err != nil {
		return Release{}, err
	}
	if r.ID != id {
		return Release{}, errors.New("stored manifest identity mismatch")
	}
	return r, nil
}

func readDirectoryManifest(ctx context.Context, dir string) (Release, error) {
	var out Release
	if err := ctx.Err(); err != nil {
		return out, err
	}
	dir, e := filepath.Abs(dir)
	if e != nil {
		return out, e
	}
	if e = realDirectories(dir, false); e != nil {
		return out, e
	}

	p := filepath.Join(dir, "manifest.json")
	info, e := os.Lstat(p)
	if e != nil {
		return out, e
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0444 || info.Size() <= 0 || info.Size() > MaxManifestSize {
		return out, errors.New("invalid stored manifest")
	}
	f, e := os.Open(p)
	if e != nil {
		return out, e
	}
	raw := make([]byte, int(info.Size()))
	_, e = io.ReadFull(f, raw)
	f.Close()
	if e != nil {
		return out, e
	}
	m, e := DecodeManifest(bytes.NewReader(raw))
	if e != nil {
		return out, e
	}
	// Installed directories accept only the canonical manifest bytes, matching
	// archive inspection.
	if e = sameCanonical(raw, m); e != nil {
		return out, e
	}
	id, e := m.ID()
	if e != nil {
		return out, e
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	return Release{id, m}, nil
}

// VerifyDirectory authenticates a complete unpacked release, including factory
// bundles in the read-only base image. Callers must separately check compatibility.
func VerifyDirectory(ctx context.Context, dir string) (Release, error) {
	var out Release
	dir, e := filepath.Abs(dir)
	if e != nil {
		return out, e
	}
	release, e := readDirectoryManifest(ctx, dir)
	if e != nil {
		return out, e
	}
	id, m := release.ID, release.Manifest

	expected := map[string]File{}
	dirs := map[string]bool{".": true}
	for _, file := range m.Files {
		expected[file.Path] = file
		for p := filepath.Dir(file.Path); p != "."; p = filepath.Dir(p) {
			dirs[p] = true
		}
	}
	seen := 0
	e = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		relative, e := filepath.Rel(dir, p)
		if e != nil {
			return e
		}
		if d.IsDir() {
			if !dirs[relative] {
				return errors.New("unlisted release directory")
			}
			return nil
		}
		if relative == "manifest.json" {
			return nil
		}
		file, ok := expected[filepath.ToSlash(relative)]
		if !ok {
			return errors.New("unlisted release file")
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != fs.FileMode(file.Mode) || info.Size() != file.Size {
			return fmt.Errorf("invalid stored file %s", relative)
		}
		f, e := os.Open(p)
		if e != nil {
			return e
		}
		h := sha256.New()
		n, e := io.Copy(h, io.LimitReader(contextReader{ctx, f}, file.Size+1))
		f.Close()
		if e != nil {
			return e
		}
		if n != file.Size || hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
			return fmt.Errorf("corrupt release file %s", relative)
		}
		seen++
		return nil
	})
	if e != nil {
		return out, e
	}
	if seen != len(expected) {
		return out, errors.New("missing installed file")
	}
	return Release{id, m}, nil
}
func realDirectories(p string, create bool) error {
	p = filepath.Clean(p)
	if p == "/" {
		return nil
	}
	if e := realDirectories(filepath.Dir(p), create); e != nil {
		return e
	}
	info, e := os.Lstat(p)
	if errors.Is(e, os.ErrNotExist) && create {
		if e = os.Mkdir(p, 0700); e != nil && !errors.Is(e, os.ErrExist) {
			return e
		}
		info, e = os.Lstat(p)
	}
	if e != nil {
		return e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("not a real directory: %s", p)
	}
	return nil
}
func requirePrivateDir(info fs.FileInfo) error {
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 {
		return errors.New("software store directory must be owner-only (0700)")
	}
	return nil
}
func requirePrivateLock(info fs.FileInfo) error {
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("software store lock must be owner-only (0600)")
	}
	return nil
}
func reclaimIncoming(dir string) error {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		name := entry.Name()
		if !stagingDirPattern.MatchString(name) {
			continue
		}
		p := filepath.Join(dir, name)
		info, e := os.Lstat(p)
		if e != nil {
			return e
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("invalid staging directory %s", name)
		}
		if e = os.RemoveAll(p); e != nil {
			return e
		}
	}
	return syncDir(dir)
}
func syncDir(p string) error {
	f, e := os.Open(p)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
