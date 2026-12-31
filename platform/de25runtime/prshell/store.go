// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// DefaultStoreRoot is the durable FAT32 directory for .fhshell archives on FESDATA3.
	DefaultStoreRoot  = "FES/PRSHELLS"
	shellExtension    = ".fhshell"
	selectionFile     = "SELECTION.JSON"
	maxSelectionBytes = 4096
	defaultMaxShells  = 16
	minFreeHeadroom   = int64(64 << 10)
)

var storePackageIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// PackageFS is the minimal durable FAT32 interface needed by Store.
type PackageFS interface {
	Open(name string) (fs.File, error)
	CreateFile(ctx context.Context, name string, data []byte) error
	ReplaceFile(ctx context.Context, name string, data []byte) error
	RemoveFile(ctx context.Context, name string) error
	MkdirAll(ctx context.Context, name string) error
	ReadDir(name string) ([]fs.DirEntry, error)
}

// FreeSpaceProvider optionally reports free bytes so Install can fail before mutating storage.
type FreeSpaceProvider interface {
	FreeSpaceBytes(ctx context.Context) (uint64, error)
}

// Flusher optionally flushes durable state writes to the backing media.
type Flusher interface {
	Flush() error
}

type selectionDoc struct {
	Version   int    `json:"version"`
	PackageID string `json:"package_id"`
}

// StoreConfig configures durable storage for verified .fhshell bundles.
type StoreConfig struct {
	Root        string
	FactoryRoot string
	MaxBundles  int
	Verify      VerifyOptions
}

type cachedBundleInfo struct {
	size    int64
	modTime int64
	source  string
	info    protocol.HdmiPrShellBundleInfo
}

// Store persists verified .fhshell archives on a FAT32 PackageFS volume and
// manages active selection matching FogCast's hdmiprshell.Store API.
type Store struct {
	mu          sync.Mutex
	fsys        PackageFS
	root        string
	factoryRoot string
	maxBundles  int
	opts        VerifyOptions
	infoCache   map[string]cachedBundleInfo
}

// OpenStore opens a durable PR shell store on fsys without mutating storage.
func OpenStore(fsys PackageFS, cfg StoreConfig) (*Store, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: filesystem is required", ErrInvalidRequest)
	}
	if cfg.Verify.RequireSignature && len(cfg.Verify.TrustedKeys) == 0 {
		return nil, fmt.Errorf("%w: require_signature needs trusted public keys", ErrInvalidRequest)
	}
	root := cfg.Root
	if root == "" {
		root = DefaultStoreRoot
	}
	if !fs.ValidPath(root) || root == "." || strings.TrimSpace(root) != root {
		return nil, fmt.Errorf("%w: invalid store root %q", ErrInvalidRequest, cfg.Root)
	}
	maxBundles := cfg.MaxBundles
	if maxBundles <= 0 {
		maxBundles = defaultMaxShells
	}
	return &Store{
		fsys:        fsys,
		root:        root,
		factoryRoot: strings.TrimSuffix(cfg.FactoryRoot, "/"),
		maxBundles:  maxBundles,
		opts:        cfg.Verify,
		infoCache:   map[string]cachedBundleInfo{},
	}, nil
}

// ReadFirmware snapshots a switch request's absolute path on the shell volume.
func (s *Store) ReadFirmware(ctx context.Context, name string) ([]byte, error) {
	if s == nil || !strings.HasPrefix(name, "/") || path.Clean(name) != name || !fs.ValidPath(strings.TrimPrefix(name, "/")) {
		return nil, fmt.Errorf("%w: invalid firmware path %q", ErrInvalidRequest, name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := s.fsys.Open(strings.TrimPrefix(name, "/"))
	if err != nil {
		return nil, fmt.Errorf("firmware %q: %w", name, err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("firmware %q: %w", name, err)
	}
	if len(b) == 0 || len(b) > 1<<20 {
		return nil, fmt.Errorf("%w: firmware %q size out of bounds", ErrInvalidRequest, name)
	}
	return b, nil
}

// PolicyRequired reports whether Ed25519 signature verification is active.
func (s *Store) PolicyRequired() bool {
	if s == nil {
		return false
	}
	return s.opts.RequireSignature || len(s.opts.TrustedKeys) > 0
}

type chunkReplacer interface {
	ReplaceFileChunks(ctx context.Context, name string, chunks [][]byte, total int) error
}

type chunksReader struct {
	chunks [][]byte
	idx    int
	off    int
}

func (r *chunksReader) Read(p []byte) (int, error) {
	for r.idx < len(r.chunks) {
		c := r.chunks[r.idx]
		if r.off >= len(c) {
			r.idx++
			r.off = 0
			continue
		}
		n := copy(p, c[r.off:])
		r.off += n
		if r.off >= len(c) {
			r.idx++
			r.off = 0
		}
		return n, nil
	}
	return 0, io.EOF
}

// Install verifies an incoming .fhshell tar archive in <=64 KiB chunks and writes it durably under `<root>/<package_id>.fhshell`.
func (s *Store) Install(ctx context.Context, length int64, reader io.Reader) (protocol.HdmiPrShellBundleInfo, bool, error) {
	if s == nil {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	if ctx == nil || reader == nil {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: missing archive input", ErrInvalidBundle)
	}
	if length < 1 || length > MaxArchiveSize {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: archive length out of bounds", ErrInvalidBundle)
	}
	const chunkBytes = 64 << 10
	var (
		chunks  [][]byte
		total   int64
		stalled int
	)
	for total <= length {
		runtime.Gosched()
		if err := ctx.Err(); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
		rem := length + 1 - total
		want := int(min(rem, int64(chunkBytes)))
		buf := make([]byte, want)
		n, err := reader.Read(buf)
		if n < 0 || n > want {
			return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: invalid reader count", ErrInvalidBundle)
		}
		if n > 0 {
			chunks = append(chunks, buf[:n])
			total += int64(n)
			stalled = 0
		}
		if total > length {
			return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: uploaded length differs from declared length", ErrInvalidBundle)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return protocol.HdmiPrShellBundleInfo{}, false, io.ErrNoProgress
			}
		}
	}
	if total != length {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: uploaded length differs from declared length", ErrInvalidBundle)
	}
	return s.InstallChunks(ctx, chunks, total)
}

// InstallChunks verifies a pre-chunked .fhshell tar archive and writes it durably without multi-MiB contiguous staging allocations.
func (s *Store) InstallChunks(ctx context.Context, chunks [][]byte, total int64) (protocol.HdmiPrShellBundleInfo, bool, error) {
	if s == nil {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	if ctx == nil {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: missing context", ErrInvalidRequest)
	}
	if total < 1 || total > MaxArchiveSize {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: archive length out of bounds", ErrInvalidBundle)
	}
	var sum int64
	for _, c := range chunks {
		sum += int64(len(c))
	}
	if sum != total {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: chunked archive size %d differs from declared %d", ErrInvalidBundle, sum, total)
	}
	verified, err := VerifyArchiveMetadata(ctx, total, &chunksReader{chunks: chunks}, s.opts, "installed")
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	pkgID := verified.PackageID

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	dest := s.root + "/" + pkgID + shellExtension
	if existing, openErr := s.cachedArchiveInfoLocked(ctx, dest, "installed"); openErr == nil && existing.PackageID == pkgID {
		return existing, false, nil
	}

	bundles, err := s.scanInstalledLocked(ctx)
	if err == nil && len(bundles) >= s.maxBundles {
		return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: PR shell store limit reached (%d)", ErrInvalidRequest, s.maxBundles)
	}

	if sp, ok := s.fsys.(FreeSpaceProvider); ok {
		freeBytes, err := sp.FreeSpaceBytes(ctx)
		if err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
		if freeBytes < uint64(total)+uint64(minFreeHeadroom) {
			return protocol.HdmiPrShellBundleInfo{}, false, fmt.Errorf("%w: insufficient storage space", ErrInvalidRequest)
		}
	}

	if err := s.fsys.MkdirAll(ctx, s.root); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	if cr, ok := s.fsys.(chunkReplacer); ok {
		if err := cr.ReplaceFileChunks(ctx, dest, chunks, int(total)); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
	} else {
		flat := make([]byte, total)
		off := 0
		for _, c := range chunks {
			for pos := 0; pos < len(c); pos += 64 << 10 {
				end := min(pos+(64<<10), len(c))
				off += copy(flat[off:], c[pos:end])
				runtime.Gosched()
			}
		}
		if err := s.fsys.ReplaceFile(ctx, dest, flat); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
	}
	if fl, ok := s.fsys.(Flusher); ok {
		if err := fl.Flush(); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
	}
	if f, err := s.fsys.Open(dest); err == nil {
		if st, err := f.Stat(); err == nil && !st.IsDir() {
			s.infoCache[dest] = cachedBundleInfo{
				size:    st.Size(),
				modTime: st.ModTime().UnixNano(),
				source:  "installed",
				info:    verified.Info,
			}
		}
		_ = f.Close()
	}
	return verified.Info, true, nil
}

func (s *Store) openArchiveFileLocked(ctx context.Context, filePath, sourceLabel string) (*Bundle, error) {
	f, err := s.fsys.Open(filePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrBundleNotFound
		}
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() || st.Size() < 1 || st.Size() > MaxArchiveSize {
		return nil, fmt.Errorf("%w: invalid stored archive %q", ErrInvalidBundle, filePath)
	}
	return VerifyArchive(ctx, st.Size(), f, s.opts, sourceLabel)
}

func (s *Store) cachedArchiveInfoLocked(ctx context.Context, filePath, sourceLabel string) (protocol.HdmiPrShellBundleInfo, error) {
	f, err := s.fsys.Open(filePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			delete(s.infoCache, filePath)
			return protocol.HdmiPrShellBundleInfo{}, ErrBundleNotFound
		}
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if st.IsDir() || st.Size() < 1 || st.Size() > MaxArchiveSize {
		delete(s.infoCache, filePath)
		return protocol.HdmiPrShellBundleInfo{}, fmt.Errorf("%w: invalid stored archive %q", ErrInvalidBundle, filePath)
	}
	mtime := st.ModTime().UnixNano()
	if cached, ok := s.infoCache[filePath]; ok && cached.size == st.Size() && cached.modTime == mtime && cached.source == sourceLabel {
		return cached.info, nil
	}
	b, err := VerifyArchiveMetadata(ctx, st.Size(), f, s.opts, sourceLabel)
	if err != nil {
		delete(s.infoCache, filePath)
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	s.infoCache[filePath] = cachedBundleInfo{
		size:    st.Size(),
		modTime: mtime,
		source:  sourceLabel,
		info:    b.Info,
	}
	return b.Info, nil
}

func (s *Store) resolveInfoLocked(ctx context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	if !storePackageIDRE.MatchString(packageID) {
		return protocol.HdmiPrShellBundleInfo{}, ErrInvalidBundle
	}
	if s.factoryRoot != "" {
		dirCand := s.factoryRoot + "/" + packageID
		if b, err := VerifyDir(s.fsys, dirCand, s.opts, "factory"); err == nil && b.PackageID == packageID {
			return b.Info, nil
		}
		arcCand := dirCand + shellExtension
		if info, err := s.cachedArchiveInfoLocked(ctx, arcCand, "factory"); err == nil && info.PackageID == packageID {
			return info, nil
		}
	}
	arcCand := s.root + "/" + packageID + shellExtension
	info, err := s.cachedArchiveInfoLocked(ctx, arcCand, "installed")
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if info.PackageID != packageID {
		return protocol.HdmiPrShellBundleInfo{}, ErrInvalidBundle
	}
	return info, nil
}

func (s *Store) readSelectionLocked() (string, error) {
	f, err := s.fsys.Open(s.root + "/" + selectionFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSelectionBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxSelectionBytes {
		return "", ErrInvalidBundle
	}
	var doc selectionDoc
	if json.Unmarshal(raw, &doc) != nil || doc.Version != 1 || !storePackageIDRE.MatchString(doc.PackageID) {
		return "", ErrInvalidBundle
	}
	return doc.PackageID, nil
}

func (s *Store) resolveBundleLocked(ctx context.Context, packageID string) (*Bundle, error) {
	if !storePackageIDRE.MatchString(packageID) {
		return nil, ErrInvalidBundle
	}
	if s.factoryRoot != "" {
		dirCand := s.factoryRoot + "/" + packageID
		if b, err := VerifyDir(s.fsys, dirCand, s.opts, "factory"); err == nil && b.PackageID == packageID {
			return b, nil
		}
		arcCand := dirCand + shellExtension
		if b, err := s.openArchiveFileLocked(ctx, arcCand, "factory"); err == nil && b.PackageID == packageID {
			return b, nil
		}
	}
	arcCand := s.root + "/" + packageID + shellExtension
	if b, err := s.openArchiveFileLocked(ctx, arcCand, "installed"); err == nil {
		if b.PackageID != packageID {
			return nil, ErrInvalidBundle
		}
		return b, nil
	} else if !errors.Is(err, ErrBundleNotFound) {
		return nil, err
	}
	dirCand := s.root + "/" + packageID
	b, err := VerifyDir(s.fsys, dirCand, s.opts, "installed")
	if err != nil {
		return nil, err
	}
	if b.PackageID != packageID {
		return nil, ErrInvalidBundle
	}
	return b, nil
}

func (s *Store) scanRootLocked(ctx context.Context, root, sourceLabel string, seen map[string]protocol.HdmiPrShellBundleInfo) {
	if root == "" {
		return
	}
	entries, err := s.fsys.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() && storePackageIDRE.MatchString(name) {
			if _, ok := seen[name]; ok {
				continue
			}
			b, err := VerifyDir(s.fsys, root+"/"+name, s.opts, sourceLabel)
			if err == nil && b.PackageID == name {
				seen[name] = b.Info
			}
			continue
		}
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(name), shellExtension) {
			pkgID := strings.TrimSuffix(strings.ToLower(name), shellExtension)
			if !storePackageIDRE.MatchString(pkgID) {
				continue
			}
			if _, ok := seen[pkgID]; ok {
				continue
			}
			info, err := s.cachedArchiveInfoLocked(ctx, root+"/"+name, sourceLabel)
			if err == nil && info.PackageID == pkgID {
				seen[pkgID] = info
			}
		}
	}
}

func (s *Store) scanInstalledLocked(ctx context.Context) (map[string]protocol.HdmiPrShellBundleInfo, error) {
	seen := map[string]protocol.HdmiPrShellBundleInfo{}
	s.scanRootLocked(ctx, s.root, "installed", seen)
	return seen, nil
}

// Resolve verifies and returns the bundle identified by packageID.
func (s *Store) Resolve(ctx context.Context, packageID string) (*Bundle, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.resolveBundleLocked(ctx, packageID)
}

// ResolvePath verifies a bundle stored at relPath (archive file or directory) on fsys.
func (s *Store) ResolvePath(ctx context.Context, rawPath string) (*Bundle, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	cleaned := path.Clean(strings.TrimLeft(rawPath, "/"))
	if !fs.ValidPath(cleaned) || cleaned == "." {
		return nil, fmt.Errorf("%w: invalid bundle path %q", ErrInvalidRequest, rawPath)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if info, err := fs.Stat(s.fsys, cleaned); err == nil {
		if info.IsDir() {
			return VerifyDir(s.fsys, cleaned, s.opts, "installed")
		}
		return s.openArchiveFileLocked(ctx, cleaned, "installed")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if b, err := VerifyDir(s.fsys, cleaned, s.opts, "installed"); err == nil {
		return b, nil
	} else if !errors.Is(err, ErrBundleNotFound) {
		return nil, err
	}
	return s.openArchiveFileLocked(ctx, cleaned, "installed")
}

// Precheck validates target bundle availability and metadata without loading large .rbf payloads.
func (s *Store) Precheck(ctx context.Context, packageID, bundlePath string) (protocol.HdmiPrShellBundleInfo, error) {
	if s == nil {
		return protocol.HdmiPrShellBundleInfo{}, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if bundlePath != "" {
		cleaned := path.Clean(strings.TrimLeft(bundlePath, "/"))
		if !fs.ValidPath(cleaned) || cleaned == "." {
			return protocol.HdmiPrShellBundleInfo{}, fmt.Errorf("%w: invalid bundle path %q", ErrInvalidRequest, bundlePath)
		}
		if info, err := fs.Stat(s.fsys, cleaned); err == nil {
			if info.IsDir() {
				entries, readErr := s.fsys.ReadDir(cleaned)
				if readErr != nil {
					if errors.Is(readErr, fs.ErrNotExist) {
						return protocol.HdmiPrShellBundleInfo{}, ErrBundleNotFound
					}
					return protocol.HdmiPrShellBundleInfo{}, readErr
				}
				if len(entries) == 0 {
					return protocol.HdmiPrShellBundleInfo{}, ErrBundleNotFound
				}
				return protocol.HdmiPrShellBundleInfo{Source: "installed"}, nil
			}
			return s.cachedArchiveInfoLocked(ctx, cleaned, "installed")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return protocol.HdmiPrShellBundleInfo{}, err
		}
		if entries, err := s.fsys.ReadDir(cleaned); err == nil {
			if len(entries) == 0 {
				return protocol.HdmiPrShellBundleInfo{}, ErrBundleNotFound
			}
			return protocol.HdmiPrShellBundleInfo{Source: "installed"}, nil
		} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrInvalid) {
			return protocol.HdmiPrShellBundleInfo{}, err
		}
		return s.cachedArchiveInfoLocked(ctx, cleaned, "installed")
	}
	targetID := packageID
	if targetID == "" {
		sel, err := s.readSelectionLocked()
		if err != nil {
			return protocol.HdmiPrShellBundleInfo{}, err
		}
		if sel == "" {
			return protocol.HdmiPrShellBundleInfo{}, ErrNoSelection
		}
		targetID = sel
	}
	return s.resolveInfoLocked(ctx, targetID)
}

// Select marks packageID as the active persistent shell selection.
func (s *Store) Select(ctx context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	if s == nil {
		return protocol.HdmiPrShellBundleInfo{}, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	info, err := s.resolveInfoLocked(ctx, packageID)
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	raw, err := json.Marshal(selectionDoc{Version: 1, PackageID: packageID})
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if err := s.fsys.MkdirAll(ctx, s.root); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if err := s.fsys.ReplaceFile(ctx, s.root+"/"+selectionFile, raw); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if fl, ok := s.fsys.(Flusher); ok {
		if err := fl.Flush(); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, err
		}
	}
	return info, nil
}

// Selected verifies and returns the currently selected bundle.
func (s *Store) Selected(ctx context.Context) (*Bundle, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sel, err := s.readSelectionLocked()
	if err != nil {
		return nil, err
	}
	if sel == "" {
		return nil, ErrNoSelection
	}
	return s.resolveBundleLocked(ctx, sel)
}

// Remove deletes an unselected, non-active installed bundle archive.
func (s *Store) Remove(ctx context.Context, packageID, activePackageID string) error {
	if s == nil {
		return fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	if !storePackageIDRE.MatchString(packageID) {
		return ErrInvalidBundle
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	sel, _ := s.readSelectionLocked()
	if sel == packageID {
		return ErrBundleSelected
	}
	if activePackageID != "" && activePackageID == packageID {
		return ErrBundleInUse
	}
	arcCand := s.root + "/" + packageID + shellExtension
	if err := s.fsys.RemoveFile(ctx, arcCand); err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
			return ErrBundleNotFound
		}
		return err
	}
	delete(s.infoCache, arcCand)
	if fl, ok := s.fsys.(Flusher); ok {
		_ = fl.Flush()
	}
	return nil
}

// List returns all verified bundles and selection state.
func (s *Store) List(ctx context.Context) (protocol.KitHdmiPrShellInventory, error) {
	if s == nil {
		return protocol.KitHdmiPrShellInventory{}, fmt.Errorf("%w: nil store", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.KitHdmiPrShellInventory{}, err
	}
	keyIDs := make([]string, 0, len(s.opts.TrustedKeys))
	for _, k := range s.opts.TrustedKeys {
		keyIDs = append(keyIDs, KeyID(k))
	}
	sort.Strings(keyIDs)

	seen := map[string]protocol.HdmiPrShellBundleInfo{}
	s.scanRootLocked(ctx, s.factoryRoot, "factory", seen)
	s.scanRootLocked(ctx, s.root, "installed", seen)

	bundles := make([]protocol.HdmiPrShellBundleInfo, 0, len(seen))
	for _, info := range seen {
		bundles = append(bundles, info)
	}
	sort.Slice(bundles, func(i, j int) bool { return bundles[i].PackageID < bundles[j].PackageID })

	sel, _ := s.readSelectionLocked()
	if sel != "" {
		if _, ok := seen[sel]; !ok {
			sel = ""
		}
	}
	return protocol.KitHdmiPrShellInventory{
		Bundles:           bundles,
		SelectedPackageID: sel,
		RequireSignature:  s.PolicyRequired(),
		TrustedKeyIDs:     keyIDs,
	}, nil
}
