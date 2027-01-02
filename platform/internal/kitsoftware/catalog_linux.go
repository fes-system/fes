package kitsoftware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
)

const catalogRecordLimit = 64 << 10
const catalogTransitionRetention = 3

// catalogSpaceMargin is the headroom kept free beyond the bytes a catalog copy
// needs. The kit data partition is small (about 5.8 GB) and each checkpoint is
// a full copy of the live catalog (about 178 MB), so an activation that starts
// with less than one copy plus this margin free is refused before it mutates
// anything instead of failing halfway with ENOSPC.
const catalogSpaceMargin = 64 << 20

// catalogRestoreMargin is the headroom a restore asks retention to reclaim. A
// restore is never refused for space: it returns the kit to a known catalog,
// and the helper may need only one copy (or none) when the live catalog already
// matches, so a refusal could block a recovery that would have succeeded.
const catalogRestoreMargin = 8 << 20

// ErrInsufficientSpace reports that the kit data partition cannot hold the
// catalog copy an operation needs, even after retention pruning.
var ErrInsufficientSpace = errors.New("insufficient space")

// CatalogTransitions uses the existing software worker lock. The caller must
// positively verify hostRoot as persistent FESDATA3 storage before opening it,
// and call Apply/Recover only after the controller has stopped the whole group.
// The SQLite helper belongs to an authenticated, retained repaired-image factory
// release; legacy candidate and baseline bundles need not contain that helper.
type CatalogTransitions struct {
	repository                       *FileRepository
	root, hostRoot, database, helper string
	resolve                          func(context.Context, string) (string, error)
	identities                       catalogDirectories
	journalIdentity                  catalogDirectory
	// command is instance-local injection for filesystem/journal tests.
	command   func(context.Context, string, []string) (catalogImage, error)
	removeAll func(string) error
	// freeBytes reports the bytes available to unprivileged writers on the
	// filesystem holding path. Nil uses statfs; tests inject a fake.
	freeBytes func(string) (uint64, error)
	// beforeJournalWrite is instance-local fault injection for journal writes.
	beforeJournalWrite func() error
	// refused records operations whose Apply failed before any journal record
	// became durable. Nothing touches the catalog before that record exists, so
	// Recover of such an operation in the same process has nothing to restore.
	refusedMu sync.Mutex
	refused   map[string]bool
}

type catalogDirectory struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

type catalogDirectories struct {
	Root  catalogDirectory `json:"root"`
	State catalogDirectory `json:"state"`
}

// catalogImage is the helper's stopped, checkpointed SQLite image identity.
type catalogImage struct {
	Present bool   `json:"present"`
	Schema  int    `json:"schema"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

type catalogRecord struct {
	Version  int     `json:"version"`
	Sequence uint64  `json:"sequence"`
	Request  Request `json:"request"`
	Previous string  `json:"previous"`
	// Source is the verified bundle that actually ran before Stop. A held-back
	// selection may have run the image's factory instead of Previous.
	Source      string             `json:"source"`
	HostRoot    string             `json:"host_root"`
	Directories catalogDirectories `json:"directories"`
	Helper      string             `json:"helper"`
	// preparing cannot have changed logical catalog contents: only an inspect
	// or WAL checkpoint was permitted. prepared is durable before any restore
	// or candidate startup, so recovery must restore its before snapshot.
	Phase          string       `json:"phase"`
	Before         catalogImage `json:"before"`
	Target         string       `json:"target,omitempty"`
	RecoverySource catalogImage `json:"recovery_source"`
}

// OpenCatalogTransitions opens a journal adjacent to the durable software
// repository. resolve authenticates the complete release for each requested
// helper ID and returns its root. It must also resolve retained older helpers.
func OpenCatalogTransitions(repository *FileRepository, hostRoot, helper string, resolve func(context.Context, string) (string, error)) (*CatalogTransitions, error) {
	if repository == nil || resolve == nil || !software.ValidID(helper) || !filepath.IsAbs(hostRoot) || filepath.Clean(hostRoot) != hostRoot {
		return nil, errors.New("invalid kit catalog transition configuration")
	}
	if err := repository.check(); err != nil {
		return nil, err
	}
	repoInfo, err := repository.dir.Stat()
	if err != nil {
		return nil, err
	}
	repoStat, ok := repoInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.New("software repository filesystem identity unavailable")
	}
	if err := catalogRealAncestors(hostRoot); err != nil {
		return nil, err
	}
	parentInfo, err := os.Stat(filepath.Dir(hostRoot))
	if err != nil {
		return nil, err
	}
	parentStat, ok := parentInfo.Sys().(*syscall.Stat_t)
	if !ok || parentStat.Dev != repoStat.Dev {
		return nil, errors.New("kit catalog parent is outside the software repository filesystem")
	}
	// Do not create unverified ancestors. The caller has already mounted and
	// verified FESDATA3, and the software repository is on that same volume.
	for _, path := range []string{hostRoot, filepath.Join(hostRoot, "state")} {
		if err := catalogPrivateDirectory(path); err != nil {
			return nil, err
		}
	}
	identities, err := catalogRootIdentities(hostRoot)
	if err != nil {
		return nil, err
	}
	if uint64(repoStat.Dev) != identities.Root.Device {
		return nil, errors.New("kit catalog is outside the software repository filesystem")
	}
	root := filepath.Join(repository.root, "catalog-transitions")
	if err := catalogPrivateDirectory(root); err != nil {
		return nil, err
	}
	journalIdentity, err := catalogDirectoryIdentity(root)
	if err != nil {
		return nil, err
	}
	m := &CatalogTransitions{repository: repository, root: root, hostRoot: hostRoot,
		database: filepath.Join(hostRoot, "state", "library.sqlite3"), helper: helper,
		resolve: resolve, identities: identities, journalIdentity: journalIdentity}
	return m, nil
}

func catalogPrivateDirectory(path string) error {
	if err := catalogRealAncestors(path); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return fmt.Errorf("catalog journal requires a private real directory: %s", path)
	}
	return catalogSyncDirectory(filepath.Dir(path))
}

func catalogRealAncestors(path string) error {
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("kit catalog ancestor is not a real directory")
		}
		if parent == string(filepath.Separator) {
			break
		}
	}
	return nil
}

func catalogDirectoryIdentity(path string) (catalogDirectory, error) {
	if err := catalogRealAncestors(path); err != nil {
		return catalogDirectory{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return catalogDirectory{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 {
		return catalogDirectory{}, errors.New("kit catalog root is not a real directory")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return catalogDirectory{}, errors.New("kit catalog directory identity unavailable")
	}
	return catalogDirectory{Device: uint64(stat.Dev), Inode: stat.Ino}, nil
}

func catalogRootIdentities(root string) (catalogDirectories, error) {
	a, err := catalogDirectoryIdentity(root)
	if err != nil {
		return catalogDirectories{}, err
	}
	b, err := catalogDirectoryIdentity(filepath.Join(root, "state"))
	if err != nil {
		return catalogDirectories{}, err
	}
	if a.Device != b.Device {
		return catalogDirectories{}, errors.New("kit catalog state is on a different filesystem")
	}
	return catalogDirectories{Root: a, State: b}, nil
}

func (m *CatalogTransitions) check(op Operation, phase string) error {
	if err := m.repository.check(); err != nil {
		return err
	}
	journal, err := catalogDirectoryIdentity(m.root)
	if err != nil {
		return err
	}
	if journal != m.journalIdentity {
		return errors.New("catalog journal storage identity changed")
	}
	now, err := catalogRootIdentities(m.hostRoot)
	if err != nil {
		return err
	}
	if now != m.identities {
		return errors.New("kit catalog storage identity changed")
	}
	s, err := m.repository.Read()
	if err != nil {
		return err
	}
	p := s.Pending
	if p == nil || p.Request != op.Request || p.Previous != op.Previous || p.Phase != phase || s.Generation != op.Generation {
		return ErrConflict
	}
	return nil
}

func (m *CatalogTransitions) opRoot(id string) string   { return filepath.Join(m.root, id) }
func (m *CatalogTransitions) snapshot(id string) string { return filepath.Join(m.opRoot(id), "before") }

func (m *CatalogTransitions) read(id string) (catalogRecord, error) {
	var record catalogRecord
	if !software.ValidID(id) {
		return record, errors.New("invalid catalog operation identity")
	}
	if _, err := catalogDirectoryIdentity(m.opRoot(id)); err != nil {
		return record, err
	}
	path := filepath.Join(m.opRoot(id), "operation.json")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return record, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return record, err
	}
	if !info.Mode().IsRegular() || info.Size() > catalogRecordLimit || info.Mode().Perm() != 0600 {
		return record, errors.New("invalid catalog operation journal")
	}
	decoder := json.NewDecoder(io.LimitReader(f, catalogRecordLimit+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return record, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return record, errors.New("trailing catalog operation journal")
	}
	if record.Version != 1 || record.Sequence == 0 || record.Request.ID != id || !software.ValidID(record.Request.Candidate) || !software.ValidID(record.Previous) || !software.ValidID(record.Source) || !software.ValidID(record.Helper) || record.HostRoot != m.hostRoot || record.Directories != m.identities {
		return record, errors.New("catalog operation journal identity mismatch")
	}
	switch record.Phase {
	case "preparing":
	case "prepared", "applied", "recovering", "recovered":
		if err := record.Before.validate(); err != nil {
			return record, err
		}
	default:
		return record, errors.New("invalid catalog operation phase")
	}
	if record.Target != "" && (!software.ValidID(record.Target) || record.Target == id) {
		return record, errors.New("invalid catalog restore target")
	}
	if record.Phase == "recovering" {
		if err := record.RecoverySource.validate(); err != nil {
			return record, err
		}
	}
	return record, nil
}

func (image catalogImage) validate() error {
	if !image.Present {
		if image.Schema != 0 || image.Size != 0 || image.SHA256 != "" {
			return errors.New("invalid absent catalog image")
		}
		return nil
	}
	if image.Schema < 0 || image.Size <= 0 || !software.ValidID(image.SHA256) {
		return errors.New("invalid catalog image identity")
	}
	return nil
}

func (m *CatalogTransitions) write(record catalogRecord, op Operation, phase string) error {
	if err := m.check(op, phase); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > catalogRecordLimit {
		return errors.New("catalog operation journal too large")
	}
	root := m.opRoot(record.Request.ID)
	if err := catalogPrivateDirectory(root); err != nil {
		return err
	}
	if m.beforeJournalWrite != nil {
		if err := m.beforeJournalWrite(); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(root, ".operation-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(name, filepath.Join(root, "operation.json")); err != nil {
		return err
	}
	return catalogSyncDirectory(root)
}

func catalogSyncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (m *CatalogTransitions) records() ([]catalogRecord, error) {
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return nil, err
	}
	var records []catalogRecord
	sequences := map[uint64]bool{}
	for _, entry := range entries {
		if !software.ValidID(entry.Name()) || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil, errors.New("foreign catalog transition entry")
		}
		record, err := m.read(entry.Name())
		if err != nil {
			return nil, err
		}
		if sequences[record.Sequence] {
			return nil, errors.New("duplicate catalog transition sequence")
		}
		sequences[record.Sequence] = true
		records = append(records, record)
	}
	return records, nil
}

// prune retains the newest records, active operation records, and the bounded
// rollback/readability evidence for the current and previous selections. It
// also retains records linked by a kept record's Target. It only removes a
// directory from the journal after atomically moving it outside the journal;
// partial recursive deletion therefore cannot make records() reject the tree.
func (m *CatalogTransitions) prune() error {
	if err := m.repository.check(); err != nil {
		return err
	}
	journal, err := catalogDirectoryIdentity(m.root)
	if err != nil {
		return err
	}
	if journal != m.journalIdentity {
		return errors.New("catalog journal storage identity changed")
	}
	identities, err := catalogRootIdentities(m.hostRoot)
	if err != nil {
		return err
	}
	if identities != m.identities {
		return errors.New("kit catalog storage identity changed")
	}
	records, err := m.records()
	if err != nil {
		return err
	}
	state, err := m.repository.Read()
	if err != nil {
		return err
	}
	keep := make(map[string]bool)
	markID := func(id string) {
		if software.ValidID(id) {
			keep[id] = true
		}
	}
	// Start with the newest N by journal sequence.
	slices.SortFunc(records, func(a, b catalogRecord) int {
		if a.Sequence > b.Sequence {
			return -1
		}
		if a.Sequence < b.Sequence {
			return 1
		}
		return 0
	})
	for i, record := range records {
		if i < catalogTransitionRetention {
			markID(record.Request.ID)
		}
	}
	if state.Pending != nil {
		markID(state.Pending.ID)
	}
	if state.Unreleased != nil {
		markID(state.Unreleased.ID)
	}

	// Apply looks up a rollback snapshot by the target bundle in Source, not
	// Request.Candidate: Source is the bundle that ran before the transition.
	// Keep the newest usable snapshot for the current and previous selections.
	// An unknown legacy recovery target also needs observed schema evidence;
	// retain only the schema Pareto frontier for those same two selections.
	selectionSources := map[string]bool{}
	if software.ValidID(state.Selected) {
		selectionSources[state.Selected] = true
	}
	if software.ValidID(state.Previous) {
		selectionSources[state.Previous] = true
	}
	newestSource := make(map[string]bool)
	maxSchema := make(map[string]int)
	for _, record := range records { // sequence descending
		// Apply skips records with Request.Generation > op.Generation, so a
		// higher-generation record must not shadow an eligible rollback snapshot.
		if !selectionSources[record.Source] || record.Request.Generation > state.Generation {
			continue
		}
		if !newestSource[record.Source] && record.Phase != "preparing" {
			markID(record.Request.ID)
			newestSource[record.Source] = true
		}
		if record.Phase == "preparing" || !record.Before.Present {
			continue
		}
		if schema, exists := maxSchema[record.Source]; !exists || record.Before.Schema > schema {
			markID(record.Request.ID)
			maxSchema[record.Source] = record.Before.Schema
		}
	}

	byID := make(map[string]catalogRecord, len(records))
	for _, record := range records {
		byID[record.Request.ID] = record
	}
	// A record's rollback snapshot may be used when the record itself remains.
	for changed := true; changed; {
		changed = false
		for id := range keep {
			record, exists := byID[id]
			if exists && record.Target != "" && !keep[record.Target] {
				keep[record.Target] = true
				changed = true
			}
		}
	}

	retiredRoot := filepath.Join(m.repository.root, "catalog-transition-retired")
	if err := catalogPrivateDirectory(retiredRoot); err != nil {
		return err
	}
	removeAll := m.removeAll
	if removeAll == nil {
		removeAll = os.RemoveAll
	}
	// A prior prune may have renamed an eligible operation out of the journal
	// and then failed partway through removal. Retry those private, ID-named
	// directories on every later successful prune so they cannot strand large
	// snapshots indefinitely.
	retiredEntries, err := os.ReadDir(retiredRoot)
	if err != nil {
		return err
	}
	for _, entry := range retiredEntries {
		if !software.ValidID(entry.Name()) || !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("foreign retired catalog transition entry")
		}
		path := filepath.Join(retiredRoot, entry.Name())
		if _, err := catalogDirectoryIdentity(path); err != nil {
			return err
		}
		if err := removeAll(path); err != nil {
			return fmt.Errorf("remove previously retired catalog transition %s: %w", entry.Name(), err)
		}
		if err := catalogSyncDirectory(retiredRoot); err != nil {
			return err
		}
	}
	for _, record := range records {
		id := record.Request.ID
		if keep[id] {
			continue
		}
		victim := m.opRoot(id)
		if _, err := catalogDirectoryIdentity(victim); err != nil {
			return err
		}
		retired := filepath.Join(retiredRoot, id)
		if _, err := os.Lstat(retired); err == nil {
			return fmt.Errorf("catalog transition retirement destination already exists: %s", id)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(victim, retired); err != nil {
			return err
		}
		// Persist the journal removal before attempting recursive deletion.
		if err := errors.Join(catalogSyncDirectory(m.root), catalogSyncDirectory(retiredRoot)); err != nil {
			return err
		}
		if err := removeAll(retired); err != nil {
			return err
		}
		if err := catalogSyncDirectory(retiredRoot); err != nil {
			return err
		}
	}
	return nil
}

func catalogFreeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// liveCatalogSize is the size of the live catalog database plus its WAL, the
// most a checkpoint or retained copy of it can occupy. Absent files count as 0.
func (m *CatalogTransitions) liveCatalogSize() (int64, error) {
	var total int64
	for _, path := range []string{m.database, m.database + "-wal"} {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += info.Size()
	}
	return total, nil
}

// timeLimit bounds one Apply or Recover. Each reads and writes whole catalogs
// about 20 times at most, so the limit grows with the largest one it may meet:
// the live catalog or any kept snapshot. A DE25's SD card measured about 14 MB/s
// per pass with a cold cache, which needs about 1.5 seconds per MiB. The rest is
// margin for a slower card.
func (m *CatalogTransitions) timeLimit() time.Duration {
	// An unreadable size only shortens the limit.
	largest, _ := m.liveCatalogSize()
	snapshots, _ := filepath.Glob(filepath.Join(m.root, "*", "before", "catalog.sqlite3"))
	for _, path := range snapshots {
		if info, err := os.Lstat(path); err == nil {
			largest = max(largest, info.Size())
		}
	}
	return 3*time.Minute + time.Duration(largest>>20)*3*time.Second
}

// ensureFree makes sure the journal filesystem has at least need bytes free.
// When it is short it applies the normal retention pruning, which never
// removes a snapshot needed for rollback, and checks again. If it is still
// short it fails with ErrInsufficientSpace without touching any state.
func (m *CatalogTransitions) ensureFree(need int64, what string) error {
	free := m.freeBytes
	if free == nil {
		free = catalogFreeBytes
	}
	avail, err := free(m.root)
	if err != nil {
		return err
	}
	if need < 0 || uint64(need) <= avail {
		return nil
	}
	if err := m.prune(); err != nil {
		log.Printf("software catalog transition retention before %s: %v", what, err)
	}
	avail, err = free(m.root)
	if err != nil {
		return err
	}
	if uint64(need) <= avail {
		return nil
	}
	return fmt.Errorf("%w for %s: need %d bytes free, have %d after pruning old catalog transitions", ErrInsufficientSpace, what, need, avail)
}

// ensureCheckpointSpace requires room for a full copy of the live catalog plus
// the margin, after retention pruning, or fails with ErrInsufficientSpace.
func (m *CatalogTransitions) ensureCheckpointSpace() error {
	live, err := m.liveCatalogSize()
	if err != nil {
		return err
	}
	return m.ensureFree(live+catalogSpaceMargin, "catalog checkpoint")
}

// reclaimForRestore applies retention when a restore's copies might not fit,
// but never refuses the restore. A recovery that cannot restore leaves the kit
// blocked, and the helper knows better than an estimate whether it needs space.
func (m *CatalogTransitions) reclaimForRestore(snapshot int64, what string) {
	live, err := m.liveCatalogSize()
	if err != nil {
		return
	}
	if err := m.ensureFree(live+snapshot+catalogRestoreMargin, what); err != nil {
		log.Printf("software catalog %v: attempting the restore anyway", err)
	}
}

// createJournalRecord writes an operation's first (preparing) record. Recovery
// of a refused activation needs it, so it is attempted whenever any space
// remains. Only when the write itself hits ENOSPC does it prune and retry once.
// If no record can be made durable, nothing has touched the catalog, and the
// operation is remembered so Recover can finish it without a journal.
func (m *CatalogTransitions) createJournalRecord(record catalogRecord, op Operation) error {
	err := m.write(record, op, "applying")
	if err != nil {
		// A failed write can leave the operation directory without its record.
		// records() rejects such a directory, which would make pruning and every
		// later activation fail, so remove it before pruning or retrying.
		m.discardUnpublished(op.ID)
	}
	if errors.Is(err, syscall.ENOSPC) {
		m.pruneBestEffort()
		err = m.write(record, op, "applying")
		if err != nil {
			m.discardUnpublished(op.ID)
		}
	}
	if err == nil {
		return nil
	}
	if _, readErr := m.read(op.ID); errors.Is(readErr, os.ErrNotExist) {
		m.refusedMu.Lock()
		if m.refused == nil {
			m.refused = map[string]bool{}
		}
		m.refused[op.ID] = true
		m.refusedMu.Unlock()
	}
	return err
}

// discardUnpublished removes an operation directory that never received its
// record. It holds only temporary files, never a snapshot.
func (m *CatalogTransitions) discardUnpublished(id string) {
	root := m.opRoot(id)
	if _, err := os.Lstat(filepath.Join(root, "operation.json")); !errors.Is(err, os.ErrNotExist) {
		return
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return
	}
	if err := os.RemoveAll(root); err != nil {
		log.Printf("software catalog journal: remove unpublished %s: %v", id, err)
	}
	_ = catalogSyncDirectory(m.root)
}

func (m *CatalogTransitions) refusedBeforeJournal(id string) bool {
	m.refusedMu.Lock()
	defer m.refusedMu.Unlock()
	return m.refused[id]
}

func (m *CatalogTransitions) pruneBestEffort() {
	if err := m.prune(); err != nil {
		log.Printf("software catalog transition retention: %v", err)
	}
}

// Apply first preserves this operation's live catalog. A known target bundle
// receives its prior snapshot only when the live schema is newer. Unknown
// legacy targets are attempted with the protected live catalog; startup must
// reject one that cannot reopen it, after which Recover restores this operation.
func (m *CatalogTransitions) Apply(ctx context.Context, op Operation, source string) (err error) {
	// A failed activation still applies retention. Otherwise a full partition
	// stays full: the success-only prune never runs and every later activation
	// fails the same way.
	defer func() {
		if err != nil {
			m.pruneBestEffort()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, m.timeLimit())
	defer cancel()
	if err := m.check(op, "applying"); err != nil {
		return err
	}
	if !software.ValidID(source) {
		return errors.New("catalog checkpoint requires the actual source bundle")
	}
	record, err := m.read(op.ID)
	if errors.Is(err, os.ErrNotExist) {
		records, err := m.records()
		if err != nil {
			return err
		}
		var sequence uint64
		for _, item := range records {
			if item.Sequence > sequence {
				sequence = item.Sequence
			}
		}
		if sequence == math.MaxUint64 {
			return errors.New("catalog transition sequence exhausted")
		}
		record = catalogRecord{Version: 1, Sequence: sequence + 1, Request: op.Request, Previous: op.Previous, Source: source,
			HostRoot: m.hostRoot, Directories: m.identities, Helper: m.helper, Phase: "preparing"}
		if err := m.createJournalRecord(record, op); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if record.Request != op.Request || record.Previous != op.Previous || record.Source != source {
		return ErrConflict
	}
	if record.Phase == "applied" {
		if err := m.verifySnapshot(ctx, record); err != nil {
			return err
		}
		m.pruneBestEffort()
		return nil
	}
	if record.Phase != "preparing" && record.Phase != "prepared" {
		return ErrConflict
	}
	if record.Phase == "preparing" {
		// An interrupted checkpoint never authorizes candidate startup. The
		// helper publishes exclusively; a preparation interrupted before its
		// journal update is recovered without authorizing candidate startup.
		// The checkpoint is a full copy of the live catalog: refuse before
		// copying when it cannot fit. The preparing record is already durable,
		// so Recover handles this failure like any interrupted preparation.
		if err := m.ensureCheckpointSpace(); err != nil {
			return err
		}
		before, err := m.run(ctx, record.Helper, "checkpoint", "--database", m.database, "--snapshot", m.snapshot(op.ID))
		if err != nil {
			return err
		}
		record.Before, record.Phase = before, "prepared"
		records, err := m.records()
		if err != nil {
			return err
		}
		var target *catalogRecord
		knownHelper := op.Candidate == m.helper
		for _, item := range records {
			if item.Helper == op.Candidate {
				knownHelper = true
			}
			if item.Request.ID == op.ID || item.Source != op.Candidate || item.Phase == "preparing" || item.Request.Generation > op.Generation {
				continue
			}
			if target == nil || item.Sequence > target.Sequence {
				copy := item
				target = &copy
			}
		}
		if target != nil && record.Before.Present && target.Before.Present && record.Before.Schema > target.Before.Schema {
			// During image-trial reconciliation the factory host may still use
			// tmpfs while this durable snapshot is older. Its own authenticated
			// schema command proves it can read a later live catalog without
			// restoring that stale snapshot. Never probe an unknown old bundle.
			supported := -1
			if knownHelper {
				supported, err = m.supportedSchema(ctx, op.Candidate)
				if err != nil {
					return err
				}
			}
			if supported < record.Before.Schema {
				if err := m.verifySnapshot(ctx, *target); err != nil {
					return err
				}
				record.Target = target.Request.ID
			}
		}
		if err := m.write(record, op, "applying"); err != nil {
			return err
		}
	}
	if err := m.verifySnapshot(ctx, record); err != nil {
		return err
	}
	if record.Target != "" {
		target, err := m.read(record.Target)
		if err != nil {
			return err
		}
		if target.Source != op.Candidate || target.Before.Schema >= record.Before.Schema {
			return errors.New("catalog rollback snapshot does not match target bundle")
		}
		if err := m.verifySnapshot(ctx, target); err != nil {
			return err
		}
		if err := m.check(op, "applying"); err != nil {
			return err
		}
		// The restore retains the displaced live catalog and may stage the snapshot.
		m.reclaimForRestore(target.Before.Size, "catalog rollback restore")
		if _, err := m.run(ctx, record.Helper, "restore", "--database", m.database, "--snapshot", m.snapshot(record.Target), "--retain", filepath.Join(m.opRoot(op.ID), "rollback-retain"), "--expected-current-schema", fmt.Sprint(record.Before.Schema)); err != nil {
			return err
		}
	}
	record.Phase = "applied"
	if err := m.write(record, op, "applying"); err != nil {
		return err
	}
	m.pruneBestEffort()
	return nil
}

// Recover restores this operation's own pre-activation catalog, including when
// the failed candidate was itself a return to an older baseline. The helper
// retains the displaced catalog and rejects a replay after unrelated writes.
func (m *CatalogTransitions) Recover(ctx context.Context, op Operation, target string) (err error) {
	// A failed recovery also applies retention, for the same reason as Apply.
	defer func() {
		if err != nil {
			m.pruneBestEffort()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, m.timeLimit())
	defer cancel()
	if err := m.check(op, "recovering"); err != nil {
		return err
	}
	record, err := m.read(op.ID)
	if errors.Is(err, os.ErrNotExist) && m.refusedBeforeJournal(op.ID) {
		// Apply never made a journal record durable, and the checkpoint and any
		// restore only follow that record. The live catalog was never touched.
		return nil
	}
	if err != nil {
		return fmt.Errorf("catalog recovery requires its operation journal: %w", err)
	}
	if record.Request != op.Request || record.Previous != op.Previous {
		return ErrConflict
	}
	if record.Phase == "preparing" {
		// prepared is durable before a restore or candidate Start, so this
		// matching record proves no logical catalog change was authorized.
		current, err := m.run(ctx, record.Helper, "inspect", "--database", m.database)
		if err != nil {
			return err
		}
		return m.recoveryReadable(ctx, record, current, target)
	}
	if err := m.verifySnapshot(ctx, record); err != nil {
		return err
	}
	if err := m.recoveryReadable(ctx, record, record.Before, target); err != nil {
		return err
	}
	if record.Phase == "recovered" {
		current, err := m.run(ctx, record.Helper, "inspect", "--database", m.database)
		if err != nil {
			return err
		}
		if current != record.Before {
			return errors.New("recovered catalog changed before software recovery completed")
		}
		m.pruneBestEffort()
		return nil
	}
	if record.Phase != "recovering" {
		current, err := m.run(ctx, record.Helper, "inspect", "--database", m.database)
		if err != nil {
			return err
		}
		record.RecoverySource = current
		if current == record.Before {
			// The live catalog still is the checkpointed one, as after a switch
			// that failed before its candidate wrote anything. Nothing is
			// displaced, so the restore's copies would only cost time.
			record.Phase = "recovered"
			if err := m.write(record, op, "recovering"); err != nil {
				return err
			}
			m.pruneBestEffort()
			return nil
		}
		record.Phase = "recovering"
		if err := m.write(record, op, "recovering"); err != nil {
			return err
		}
		// The restore retains the displaced catalog and may stage the snapshot.
		// Reclaim space first; the restore itself is never refused for space.
		m.reclaimForRestore(record.Before.Size, "catalog recovery restore")
	}
	if err := m.check(op, "recovering"); err != nil {
		return err
	}
	if _, err := m.run(ctx, record.Helper, "restore", "--database", m.database, "--snapshot", m.snapshot(op.ID), "--retain", filepath.Join(m.opRoot(op.ID), "recovery-retain"), "--expected-current-schema", fmt.Sprint(record.RecoverySource.Schema)); err != nil {
		return err
	}
	record.Phase = "recovered"
	if err := m.write(record, op, "recovering"); err != nil {
		return err
	}
	m.pruneBestEffort()
	return nil
}

// A held-back selection may recover with a different factory from the bundle
// that owned the checkpoint. Prove that actual target can reopen the snapshot
// before replacing live data. An unknown legacy target is never executed as a
// schema probe; its own prior snapshots provide only observed readability.
func (m *CatalogTransitions) recoveryReadable(ctx context.Context, record catalogRecord, image catalogImage, target string) error {
	if !software.ValidID(target) {
		return errors.New("catalog recovery target identity unavailable")
	}
	if target == record.Source || !image.Present {
		return nil
	}
	records, err := m.records()
	if err != nil {
		return err
	}
	knownHelper := target == m.helper
	var observed *catalogRecord
	for _, item := range records {
		if item.Helper == target {
			knownHelper = true
		}
		if item.Source == target && item.Phase != "preparing" && item.Before.Present && item.Before.Schema >= image.Schema && (observed == nil || item.Sequence > observed.Sequence) {
			copy := item
			observed = &copy
		}
	}
	if knownHelper {
		supported, err := m.supportedSchema(ctx, target)
		if err != nil {
			return err
		}
		if supported >= image.Schema {
			return nil
		}
		return errors.New("recovery target does not support the checkpoint catalog schema")
	}
	if observed != nil {
		return m.verifySnapshot(ctx, *observed)
	}
	return errors.New("recovery target catalog readability is unproven; preserving current catalog and checkpoint")
}

func (m *CatalogTransitions) verifySnapshot(ctx context.Context, record catalogRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := catalogDirectoryIdentity(m.snapshot(record.Request.ID)); err != nil {
		return err
	}
	metadataPath := filepath.Join(m.snapshot(record.Request.ID), "metadata.json")
	metadata, err := os.OpenFile(metadataPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	info, statErr := metadata.Stat()
	if statErr != nil || !info.Mode().IsRegular() || info.Size() > catalogRecordLimit {
		metadata.Close()
		return errors.New("invalid catalog snapshot metadata file")
	}
	decoder := json.NewDecoder(io.LimitReader(metadata, catalogRecordLimit+1))
	decoder.DisallowUnknownFields()
	var saved catalogImage
	decodeErr := decoder.Decode(&saved)
	var trailing any
	if decodeErr == nil && decoder.Decode(&trailing) != io.EOF {
		decodeErr = errors.New("trailing catalog snapshot metadata")
	}
	closeErr := metadata.Close()
	if err := errors.Join(decodeErr, closeErr); err != nil {
		return err
	}
	if saved != record.Before {
		return errors.New("catalog snapshot metadata changed")
	}
	path := filepath.Join(m.snapshot(record.Request.ID), "catalog.sqlite3")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if !record.Before.Present {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil {
			f.Close()
		}
		return errors.New("absent catalog snapshot contains database")
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != record.Before.Size {
		return errors.New("catalog snapshot size or type changed")
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, catalogContextReader{ctx, f}); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != record.Before.SHA256 {
		return errors.New("catalog snapshot digest changed")
	}
	return nil
}

type catalogContextReader struct {
	context context.Context
	reader  io.Reader
}

func (r catalogContextReader) Read(p []byte) (int, error) {
	if err := r.context.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

type catalogOutput struct{ bytes.Buffer }

func (b *catalogOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > catalogRecordLimit {
		return 0, errors.New("catalog helper output too large")
	}
	return b.Buffer.Write(p)
}

func (m *CatalogTransitions) run(ctx context.Context, helper string, args ...string) (catalogImage, error) {
	var image catalogImage
	if m.command != nil {
		result, err := m.command(ctx, helper, args)
		if err == nil {
			err = result.validate()
		}
		return result, err
	}
	data, err := m.execute(ctx, helper, args...)
	if err != nil {
		return image, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&image); err != nil {
		return image, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return image, errors.New("trailing catalog helper result")
	}
	return image, image.validate()
}

func (m *CatalogTransitions) supportedSchema(ctx context.Context, helper string) (int, error) {
	if m.command != nil {
		result, err := m.command(ctx, helper, []string{"schema"})
		if err != nil {
			return 0, err
		}
		if result.Schema <= 0 {
			return 0, errors.New("invalid catalog helper supported schema")
		}
		return result.Schema, nil
	}
	data, err := m.execute(ctx, helper, "schema")
	if err != nil {
		return 0, err
	}
	var result struct {
		Schema int `json:"schema"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return 0, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return 0, errors.New("trailing catalog helper schema")
	}
	if result.Schema <= 0 {
		return 0, errors.New("invalid catalog helper supported schema")
	}
	return result.Schema, nil
}

func (m *CatalogTransitions) execute(ctx context.Context, helper string, args ...string) ([]byte, error) {
	root, err := m.resolve(ctx, helper)
	if err != nil {
		return nil, fmt.Errorf("authenticate catalog helper: %w", err)
	}
	var stdout, stderr catalogOutput
	command := exec.CommandContext(ctx, filepath.Join(root, "bin", "fogcast-kit"), append([]string{"catalog"}, args...)...)
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("catalog helper %s: %w: %s", args[0], err, stderr.String())
	}
	return stdout.Bytes(), nil
}
