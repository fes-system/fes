// SPDX-License-Identifier: GPL-3.0-or-later

// Package packagestore retains core packages and selected ROM inputs before
// containing their storage device. It performs no compatibility admission or
// FPGA operation; those remain the runtime's responsibility.
package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
)

// Lease belongs exclusively to this store. LastReceipt is cached firmware
// evidence, not a fresh hardware observation. Actual FPGA transitions must
// also check the live firmware bridge owner/generation.
type Lease interface {
	LastReceipt() (sdcontrol.Receipt, bool)
	Quiesce() error
	Resume() error
}

// ReturnLease explicitly supports crossing a completed fabric return. The
// provider must check that return in secure firmware before releasing SD;
// cold-only leases have no automatic adoption path.
type ReturnLease interface {
	Lease
	ResumeAfterReturn(owner, generation uint64) error
}

type Source struct{ ID, Role, Path, SHA256 string }
type Part struct{ ID, Path, SHA256 string }
type Request struct {
	Path, PackageID, ReceiptSHA256 string
	MetadataPath, MetadataSHA256   string
	Sources                        []Source
	Parts                          []Part
	Tape                           TapeRequest
	Disk                           TapeRequest
}

var (
	ErrRetired = errors.New("package store: storage ownership uncertain; lease retained")
	ErrState   = errors.New("package store: stale or invalid storage handoff")
)

type Store struct {
	mu               sync.Mutex
	files            fs.FS
	lease            Lease
	last             sdcontrol.Receipt
	returned         sdcontrol.Receipt
	retired          bool
	cache            *retainCache
	savesRoot        string
	prefsPath        string
	allowCreatePrefs bool
	coreDataRoot     string
	mediaDataRoot    string
	diskImagesRoot   string
	soundFontsRoot   string
	openBasePaths    map[string]int
}

// Selection contains only privately retained archive/linker bytes. No open
// filesystem handle or mutable source slice escapes.
type Selection struct {
	store              *Store
	generation         uint64
	archive            *corepackage.Archive
	linked             *corepackage.LinkedArchive
	metadata           []byte
	tape               []byte
	tapeFormat         string
	tapeMeta           TapeRequest
	disk               []byte
	diskFormat         string
	diskMeta           TapeRequest
	initialGameID      string
	initialBaseMediaID string
}

// InitialGameID returns the library game ID bound to initial uploaded media, if any.
func (p *Selection) InitialGameID() string {
	if p == nil {
		return ""
	}
	return p.initialGameID
}

// InitialBaseMediaID returns the base media digest bound to initial uploaded media, if any.
func (p *Selection) InitialBaseMediaID() string {
	if p == nil {
		return ""
	}
	return p.initialBaseMediaID
}

// Metadata is a private copy of a bounded, explicitly selected attachment. Its
// digest is an integrity assertion; the runtime must validate its package and
// platform binding before it can influence a launch.
func (p *Selection) Metadata() []byte {
	if p == nil {
		return nil
	}
	return bytes.Clone(p.metadata)
}

func (p *Selection) Archive() *corepackage.Archive {
	if p == nil {
		return nil
	}
	return p.archive
}
func (p *Selection) Linked() *corepackage.LinkedArchive {
	if p == nil {
		return nil
	}
	return p.linked
}
func (p *Selection) Inspection() corepackage.Inspection {
	if p == nil || p.archive == nil {
		return corepackage.Inspection{}
	}
	return p.archive.Inspection()
}

// Handoff can only be produced after successful firmware containment (or
// active retention on a Shared store). It is invalidated when this store changes
// lease generation. Its receipt is not FPGA authority.
type Handoff struct {
	store      *Store
	selection  *Selection
	receipt    sdcontrol.Receipt
	returned   sdcontrol.Receipt
	concurrent bool
}

// Concurrent reports whether this handoff keeps a shared SD lease active.
func (h *Handoff) Concurrent() bool {
	return h != nil && h.concurrent
}

// SameStore reports whether h and other belong to the same underlying Store.
func (h *Handoff) SameStore(other *Handoff) bool {
	return h != nil && other != nil && h.store != nil && h.store == other.store
}

// OwnsHandoff compares private store identity only. It does not validate a
// current lease, resume storage or grant fabric access.
func (s *Store) OwnsHandoff(h *Handoff) bool {
	return s != nil && h != nil && h.store == s && h.selection != nil
}

func (s *Store) retainOpenBasePathLocked(p string) {
	if s == nil || p == "" {
		return
	}
	p = path.Clean(p)
	if s.openBasePaths == nil {
		s.openBasePaths = make(map[string]int)
	}
	s.openBasePaths[p]++
}

func (s *Store) isOpenBasePathLocked(p string) bool {
	if s == nil || p == "" || len(s.openBasePaths) == 0 {
		return false
	}
	return s.openBasePaths[path.Clean(p)] > 0
}

func (s *Store) releaseOpenBasePathLocked(p string) {
	if s == nil || p == "" || s.openBasePaths == nil {
		return
	}
	p = path.Clean(p)
	if n := s.openBasePaths[p]; n <= 1 {
		delete(s.openBasePaths, p)
	} else {
		s.openBasePaths[p] = n - 1
	}
}

func (s *Store) releaseOpenBasePath(p string) {
	if s == nil || p == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseOpenBasePathLocked(p)
}

func (h *Handoff) Receipt() sdcontrol.Receipt {
	if h == nil {
		return sdcontrol.Receipt{}
	}
	return h.receipt
}

// ReturnedFrom identifies the closed fabric return that preceded this store's
// SD cycle. It is cached provenance, not a live bridge or activation grant.
func (h *Handoff) ReturnedFrom() sdcontrol.Receipt {
	if h == nil {
		return sdcontrol.Receipt{}
	}
	return h.returned
}
func (h *Handoff) Selection() (*Selection, error) {
	if h == nil || h.store == nil {
		return nil, ErrState
	}
	s := h.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		return nil, ErrRetired
	}
	if h.concurrent {
		if !s.last.Shared || !s.last.Active || !s.last.Prepared || s.last != h.receipt || s.returned != h.returned || h.selection == nil {
			return nil, ErrState
		}
	} else if s.last.Active || s.last != h.receipt || s.returned != h.returned || h.selection == nil {
		return nil, ErrState
	}
	if err := s.observe(); err != nil {
		return nil, err
	}
	return h.selection, nil
}

// SelectionAfterReturn verifies a fresh containment from the original store.
// Its private predecessor prevents an unrelated store with matching cached
// receipts from substituting a selection. Live fabric ownership is separate.
func (h *Handoff) SelectionAfterReturn(previous *Handoff, owner, generation uint64) (*Selection, error) {
	if h == nil || previous == nil || h.store == nil || h.store != previous.store || previous.selection == nil ||
		owner == 0 || generation == 0 || generation > ^uint64(0)-3 || previous.receipt.Owner != owner ||
		previous.receipt.Generation >= generation || h.returned != (sdcontrol.Receipt{Owner: owner, Generation: generation}) ||
		h.receipt != (sdcontrol.Receipt{Owner: owner, Generation: generation + 3}) {
		return nil, ErrState
	}
	return h.Selection()
}

func New(files fs.FS, lease Lease) (*Store, error) {
	if files == nil || lease == nil {
		return nil, ErrState
	}
	r, ok := lease.LastReceipt()
	if !ok || r.Owner == 0 || r.Generation == 0 || !r.Active || !r.Prepared {
		return nil, ErrState
	}
	return &Store{files: files, lease: lease, last: r}, nil
}

// Shared reports whether this store uses an opt-in concurrent SD lease.
func (s *Store) Shared() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last.Shared
}

// ActiveReceipt checks this store's cached lease while it is usable. It makes
// no firmware call and grants no FPGA authority; transitions must independently
// compare fresh secure ownership. A changed lease permanently retires the store.
func (s *Store) ActiveReceipt() (sdcontrol.Receipt, error) {
	if s == nil {
		return sdcontrol.Receipt{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.observe(); err != nil {
		return sdcontrol.Receipt{}, err
	}
	if !s.last.Active || !s.last.Prepared {
		return sdcontrol.Receipt{}, ErrState
	}
	return s.last, nil
}

func (s *Store) retire(err error) error {
	s.retired = true
	s.invalidateCacheLocked()
	return errors.Join(ErrRetired, err)
}
func (s *Store) observe() error {
	if s.retired {
		return ErrRetired
	}
	r, ok := s.lease.LastReceipt()
	if !ok || r != s.last {
		return s.retire(ErrState)
	}
	return nil
}
func digest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if c < '0' || c > '9' && c < 'a' || c > 'f' {
			return false
		}
	}
	return true
}
func pathOK(value string) bool { return value != "." && fs.ValidPath(value) }

func retainArchive(ctx context.Context, files fs.FS, path string) (archive *corepackage.Archive, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	f, err := files.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := f.Close(); e != nil {
			archive = nil
			err = errors.Join(err, e)
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("package store: archive is not a regular file")
	}
	return corepackage.RetainArchive(ctx, info.Size(), f)
}
func readInput(ctx context.Context, files fs.FS, path string, limit int64, wantSize int64, wantDigest string) (data []byte, err error) {
	if wantDigest == "" {
		return nil, errors.New("package store: expected input digest required")
	}
	return readBoundedInput(ctx, files, path, limit, wantSize, wantDigest)
}

func readBoundedInput(ctx context.Context, files fs.FS, path string, limit int64, wantSize int64, wantDigest string) (data []byte, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	f, err := files.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := f.Close(); e != nil {
			data = nil
			err = errors.Join(err, e)
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit || wantSize >= 0 && info.Size() != wantSize {
		return nil, fmt.Errorf("package store: selected input size differs or exceeds its bound")
	}
	data = make([]byte, int(info.Size())+1)
	sum := sha256.New()
	offset, stalled := 0, 0
	for offset < len(data) {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		chunk := data[offset:min(offset+(64<<10), len(data))]
		n, e := f.Read(chunk)
		if n < 0 || n > len(chunk) {
			return nil, errors.New("package store: invalid reader count")
		}
		sum.Write(chunk[:n])
		offset += n
		runtime.Gosched()
		if e != nil && !errors.Is(e, io.EOF) {
			return nil, e
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if errors.Is(e, io.EOF) {
			break
		}
	}
	if int64(offset) != info.Size() {
		return nil, errors.New("package store: selected input length changed")
	}
	data = data[:offset]
	if wantDigest != "" && hex.EncodeToString(sum.Sum(nil)) != wantDigest {
		return nil, errors.New("package store: selected input digest differs")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

type preloadedFileInfo struct {
	name string
	size int64
}

func (i preloadedFileInfo) Name() string       { return path.Base(i.name) }
func (i preloadedFileInfo) Size() int64        { return i.size }
func (i preloadedFileInfo) Mode() fs.FileMode  { return 0o444 }
func (i preloadedFileInfo) ModTime() time.Time { return time.Time{} }
func (i preloadedFileInfo) IsDir() bool        { return false }
func (i preloadedFileInfo) Sys() any           { return nil }

type preloadedFile struct {
	*bytes.Reader
	info preloadedFileInfo
}

func (f *preloadedFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *preloadedFile) Close() error               { return nil }

type preloadedSizeFile struct {
	info preloadedFileInfo
}

func (f *preloadedSizeFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *preloadedSizeFile) Read([]byte) (int, error)   { return 0, fs.ErrInvalid }
func (f *preloadedSizeFile) Close() error               { return nil }

type preloadedFilesFS struct {
	preloaded map[string][]byte
	sizes     map[string]int64
	fallback  fs.FS
}

func (p preloadedFilesFS) Open(name string) (fs.File, error) {
	if data, ok := p.preloaded[name]; ok {
		return &preloadedFile{
			Reader: bytes.NewReader(data),
			info:   preloadedFileInfo{name: name, size: int64(len(data))},
		}, nil
	}
	if size, ok := p.sizes[name]; ok {
		return &preloadedSizeFile{
			info: preloadedFileInfo{name: name, size: size},
		}, nil
	}
	return p.fallback.Open(name)
}

// Retain validates a package and, where its existing format supports it,
// links exactly selected ROM/part inputs. Rejected content leaves a healthy
// active SD lease alone. Device failure retires the store without auto-stop.
func (s *Store) Retain(ctx context.Context, request Request) (*Selection, error) {
	return s.retain(ctx, request, nil, nil)
}

// RetainWithPreloaded behaves like Retain while satisfying any paths present
// in preloaded from memory instead of opening them from s.files. This lets
// callers stage network-backed media (such as /smb0) before pausing Ethernet
// for hardware containment while preserving full size and digest validation.
func (s *Store) RetainWithPreloaded(ctx context.Context, request Request, preloaded map[string][]byte) (*Selection, error) {
	return s.retain(ctx, request, preloaded, nil)
}

// RetainWithPreloadedSizes behaves like RetainWithPreloaded and additionally
// satisfies Stat-only size checks (such as demand-paged ATA/CD images) from
// preloadedSizes without opening those paths on s.files while Ethernet is paused.
func (s *Store) RetainWithPreloadedSizes(ctx context.Context, request Request, preloaded map[string][]byte, preloadedSizes map[string]int64) (*Selection, error) {
	return s.retain(ctx, request, preloaded, preloadedSizes)
}

func (s *Store) retain(ctx context.Context, request Request, preloaded map[string][]byte, preloadedSizes map[string]int64) (selection *Selection, err error) {
	if s == nil || ctx == nil {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.observe(); err != nil {
		return nil, err
	}
	if !s.last.Active || !s.last.Prepared {
		return nil, ErrState
	}
	defer func() {
		if e := s.observe(); e != nil {
			selection = nil
			err = errors.Join(err, e)
		}
	}()
	files := s.files
	if len(preloaded) > 0 || len(preloadedSizes) > 0 {
		files = preloadedFilesFS{preloaded: preloaded, sizes: preloadedSizes, fallback: s.files}
	}
	if s.cache != nil {
		if err = validateRequest(request); err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		key := makeCacheKey(request)
		if entry, ok := s.cache.get(key); ok {
			return &Selection{
				store:      s,
				generation: s.last.Generation,
				archive:    entry.archive,
				linked:     entry.linked,
				metadata:   entry.metadata,
				tape:       entry.tape,
				tapeFormat: entry.tapeFormat,
				tapeMeta:   entry.tapeMeta,
				disk:       entry.disk,
				diskFormat: entry.diskFormat,
				diskMeta:   entry.diskMeta,
			}, nil
		}
		selection, err = retainSelection(ctx, files, request)
		if err == nil {
			selection.store = s
			selection.generation = s.last.Generation
			s.cache.put(key, selection, selectionSizeBytes(selection))
		}
		return selection, err
	}
	selection, err = retainSelection(ctx, files, request)
	if err == nil {
		selection.store = s
		selection.generation = s.last.Generation
	}
	return selection, err
}

func validateRequest(request Request) error {
	if !pathOK(request.Path) || !digest(request.PackageID) || len(request.Sources) > 2 || len(request.Parts) > 2 {
		return ErrState
	}
	if (request.MetadataPath == "") != (request.MetadataSHA256 == "") ||
		request.MetadataPath != "" && (!pathOK(request.MetadataPath) || !digest(request.MetadataSHA256)) {
		return ErrState
	}
	if err := request.Tape.Validate(); err != nil {
		return err
	}
	if err := request.Disk.Validate(); err != nil {
		return err
	}
	for _, v := range request.Sources {
		if !pathOK(v.Path) || !digest(v.SHA256) {
			return ErrState
		}
	}
	for _, v := range request.Parts {
		if !pathOK(v.Path) || !digest(v.ID) || !digest(v.SHA256) {
			return ErrState
		}
	}
	return nil
}

// The normal storage path and in-memory install preparation share one validator.
// An unbound selection has no storage handoff or programming authority.
func retainSelection(ctx context.Context, files fs.FS, request Request) (selection *Selection, err error) {
	if ctx == nil || files == nil {
		return nil, ErrState
	}
	if err := validateRequest(request); err != nil {
		return nil, err
	}
	archive, err := retainArchive(ctx, files, request.Path)
	if err != nil {
		return nil, err
	}
	inspection := archive.Inspection()
	if inspection.PackageID != request.PackageID {
		return nil, errors.New("package store: retained package differs from selection")
	}
	selection = &Selection{archive: archive}
	if request.MetadataPath != "" {
		selection.metadata, err = readInput(ctx, files, request.MetadataPath, 16<<10, -1, request.MetadataSHA256)
		if err != nil {
			return nil, err
		}
	}
	if request.Tape != (TapeRequest{}) {
		selection.tapeFormat = request.Tape.Format
		selection.tapeMeta = request.Tape
		if request.Tape.Format == AtaDiskFormat || request.Tape.Format == AtapiCdFormat {
			if err = validateRegularSize(ctx, files, request.Tape.Path, request.Tape.Size); err != nil {
				return nil, err
			}
		} else {
			selection.tape, err = readInput(ctx, files, request.Tape.Path, int64(request.Tape.InputLimit()), request.Tape.Size, request.Tape.SHA256)
			if err != nil {
				return nil, err
			}
		}
	}
	if request.Disk != (TapeRequest{}) {
		selection.diskFormat = request.Disk.Format
		selection.diskMeta = request.Disk
		if request.Disk.Format == AtaDiskFormat || request.Disk.Format == AtapiCdFormat {
			if err = validateRegularSize(ctx, files, request.Disk.Path, request.Disk.Size); err != nil {
				return nil, err
			}
		} else {
			selection.disk, err = readInput(ctx, files, request.Disk.Path, int64(request.Disk.InputLimit()), request.Disk.Size, request.Disk.SHA256)
			if err != nil {
				return nil, err
			}
		}
	}
	if inspection.Descriptor.Format == 2 || inspection.Descriptor.Format == 6 {
		if len(request.Sources) != 0 || len(request.Parts) != 0 || request.ReceiptSHA256 != "" {
			return nil, ErrState
		}
		return selection, nil
	}
	if !digest(request.ReceiptSHA256) {
		return nil, errors.New("package store: expected ROM activation receipt required")
	}
	d := inspection.Descriptor
	requirements := d.ROMs
	if d.Format == 3 && d.ROM != nil {
		requirements = []corepackage.ROMRequirement{{ID: d.ROM.ID, Role: d.ROM.Role, SourceSize: d.ROM.SourceSize}}
	}
	if len(requirements) != len(request.Sources) {
		return nil, errors.New("package store: ROM selection count differs")
	}
	sources := make([]corepackage.ROMSource, len(requirements))
	for i, r := range requirements {
		v := request.Sources[i]
		if v.ID != r.ID || v.Role != r.Role {
			return nil, errors.New("package store: ROM selection identity or order differs")
		}
		data, e := readInput(ctx, files, v.Path, r.SourceSize, r.SourceSize, v.SHA256)
		if e != nil {
			return nil, e
		}
		sources[i] = corepackage.ROMSource{ID: v.ID, Role: v.Role, Data: data}
	}
	parts := make([]corepackage.PartInput, len(request.Parts))
	for i, p := range request.Parts {
		data, e := readInput(ctx, files, p.Path, expansion.MaxArchiveBytes, -1, p.SHA256)
		if e != nil {
			return nil, e
		}
		parts[i] = corepackage.PartInput{ID: p.ID, Archive: data}
	}
	selection.linked, err = archive.LinkROMs(ctx, sources, parts...)
	if err != nil {
		return nil, err
	}
	if selection.linked.ReceiptSHA256() != request.ReceiptSHA256 {
		return nil, errors.New("package store: ROM activation receipt differs")
	}
	return selection, nil
}

// Contain serializes with every retain, closes no active file handle, and
// publishes a handoff only after firmware independently drains/resets SD.
func (s *Store) Contain(selection *Selection) (*Handoff, error) {
	if s == nil {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		return nil, ErrRetired
	}
	if !s.last.Active || selection == nil || selection.store != s || selection.generation != s.last.Generation {
		return nil, ErrState
	}
	if err := s.observe(); err != nil {
		return nil, err
	}
	if err := s.quiesce(); err != nil {
		return nil, err
	}
	return &Handoff{store: s, selection: selection, receipt: s.last, returned: s.returned}, nil
}

// RetainActive publishes a concurrent handoff while keeping a Shared store's
// SD lease active and prepared. Legacy closed-bridge stores return ErrState.
func (s *Store) RetainActive(selection *Selection) (*Handoff, error) {
	if s == nil {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		return nil, ErrRetired
	}
	if !s.last.Shared || !s.last.Active || !s.last.Prepared || selection == nil || selection.store != s || selection.generation != s.last.Generation {
		return nil, ErrState
	}
	if err := s.observe(); err != nil {
		return nil, err
	}
	return &Handoff{store: s, selection: selection, receipt: s.last, returned: s.returned, concurrent: true}, nil
}

// Quiesce closes owned storage without publishing a programming handoff. It is
// used after final settings writes, when no package will be programmed.
func (s *Store) Quiesce() error {
	if s == nil {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.observe(); err != nil {
		return err
	}
	if !s.last.Active || !s.last.Prepared {
		return ErrState
	}
	return s.quiesce()
}

// Caller holds s.mu and has verified the active lease.
func (s *Store) quiesce() error {
	before := s.last
	if before.Generation == ^uint64(0) {
		return s.retire(ErrState)
	}
	if err := s.lease.Quiesce(); err != nil {
		return s.retire(err)
	}
	after, ok := s.lease.LastReceipt()
	if !ok || after.Owner != before.Owner || after.Generation != before.Generation+1 || after.Active || after.Prepared {
		return s.retire(ErrState)
	}
	s.last = after
	return nil
}

// Resume explicitly reopens the same controller/card. Previous storage
// handoffs and selections cannot authorize another containment cycle.
func (s *Store) Resume() error {
	if s == nil {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.observe(); err != nil {
		return err
	}
	if s.last.Active {
		return ErrState
	}
	before := s.last
	if before.Generation > ^uint64(0)-2 {
		return s.retire(ErrState)
	}
	if err := s.lease.Resume(); err != nil {
		return s.retire(err)
	}
	after, ok := s.lease.LastReceipt()
	if !ok || after.Owner != before.Owner || after.Generation != before.Generation+2 || !after.Active || !after.Prepared {
		return s.retire(ErrState)
	}
	s.last = after
	return nil
}

// ResumeAfterReturn explicitly changes from retained-package/core ownership
// to a new SD lease. The exact returned owner/generation must come from the
// runtime's successful core closure. The real lease independently validates it
// in firmware and rediscovers the same card before any filesystem access.
func (s *Store) ResumeAfterReturn(owner, generation uint64) error {
	if s == nil {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumeAfterReturn(owner, generation)
}

// ResumeAfterReturn reopens only the store which issued this still-current
// containment handoff. A copy shares its store; forged and stale handoffs
// cannot select another filesystem. Firmware independently checks the return.
func (h *Handoff) ResumeAfterReturn(owner, generation uint64) error {
	if h == nil || h.store == nil {
		return ErrState
	}
	s := h.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.selection == nil || s.last != h.receipt || s.returned != h.returned {
		return ErrState
	}
	return s.resumeAfterReturn(owner, generation)
}

func (s *Store) resumeAfterReturn(owner, generation uint64) error {
	if err := s.observe(); err != nil {
		return err
	}
	if s.last.Shared || s.last.Active || s.last.Prepared || owner != s.last.Owner ||
		generation <= s.last.Generation || generation > ^uint64(0)-3 {
		return ErrState
	}
	lease, supported := s.lease.(ReturnLease)
	if !supported {
		return ErrState
	}
	if err := lease.ResumeAfterReturn(owner, generation); err != nil {
		return s.retire(err)
	}
	after, valid := lease.LastReceipt()
	if !valid || after != (sdcontrol.Receipt{Owner: owner, Generation: generation + 2, Active: true, Prepared: true}) {
		return s.retire(ErrState)
	}
	s.last = after
	s.returned = sdcontrol.Receipt{Owner: owner, Generation: generation}
	return nil
}
