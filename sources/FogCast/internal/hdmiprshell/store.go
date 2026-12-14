//go:build unix

package hdmiprshell

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

const (
	FactoryRoot     = "/usr/share/mister-runtime/hdmi-pr-shells"
	PersistentRoot  = "/run/fogcast/fesdata3/hdmi-pr-shells"
	DevelopmentRoot = "/tmp/fogcast-development/hdmi-pr-shells"
)

var (
	packageIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	stageRE     = regexp.MustCompile(`^(?:\.hdmiprshell-|[0-9a-f]{64}-)[0-9a-f]{32}$`)
	selectTmpRE = regexp.MustCompile(`^\.selection-[0-9a-f]{32}\.tmp$`)
)

type selectionDoc struct {
	Version   int    `json:"version"`
	PackageID string `json:"package_id"`
}

// Store manages installed .fhshell bundles alongside an optional read-only factory root
// and enforces Ed25519 trust policy on install, list, resolve, and select.
type Store struct {
	mu            sync.Mutex
	installedRoot string
	factoryRoot   string
	opts          VerifyOptions
}

func OpenStore(installedRoot, factoryRoot string, opts VerifyOptions) (*Store, error) {
	if installedRoot == "" {
		return nil, errors.New("hdmi-pr-shell: missing installed store root")
	}
	if opts.RequireSignature && len(opts.TrustedKeys) == 0 {
		return nil, errors.New("hdmi-pr-shell: require_signature needs at least one trusted public key")
	}
	if err := os.MkdirAll(installedRoot, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(installedRoot, ".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	if err := os.Chmod(lockPath, 0o600); err != nil {
		return nil, err
	}
	s := &Store{
		installedRoot: installedRoot,
		factoryRoot:   factoryRoot,
		opts:          opts,
	}
	s.cleanupStale()
	return s, nil
}

func (s *Store) cleanupStale() {
	entries, err := os.ReadDir(s.installedRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if stageRE.MatchString(name) || selectTmpRE.MatchString(name) {
			_ = os.RemoveAll(filepath.Join(s.installedRoot, name))
		}
	}
}

func (s *Store) lock(ctx context.Context) (func(), error) {
	if ctx == nil {
		return nil, errors.New("hdmi-pr-shell: missing lock context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.installedRoot, ".lock"), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			_ = f.Close()
			return nil, err
		}
		t := time.NewTimer(15 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
}

func randomHex16() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Install verifies an incoming .fhshell tar stream (including Ed25519 signature if
// trusted keys or require_signature are active) and publishes it atomically under
// `<installedRoot>/<package_id>` with 0444 read-only member files.
func (s *Store) Install(ctx context.Context, length int64, reader io.Reader) (protocol.HdmiPrShellBundleInfo, bool, error) {
	verified, err := VerifyArchive(ctx, length, reader, s.opts)
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	pkgID := verified.Info.PackageID

	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock(ctx)
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	defer unlock()

	if existing, err := VerifyDirectory(filepath.Join(s.installedRoot, pkgID), s.opts, "installed"); err == nil && existing.Info.PackageID == pkgID {
		return existing.Info, false, nil
	}
	suffix, err := randomHex16()
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	stage := filepath.Join(s.installedRoot, pkgID+"-"+suffix)
	if err := os.Mkdir(stage, 0o755); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.RemoveAll(stage)
		}
	}()
	for name, data := range verified.Members {
		dst := filepath.Join(stage, name)
		if err := os.WriteFile(dst, data, 0o444); err != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, err
		}
	}
	dest := filepath.Join(s.installedRoot, pkgID)
	// Remove corrupt partial entry if existing failed verification above.
	if _, lerr := os.Lstat(dest); lerr == nil {
		if rmErr := os.RemoveAll(dest); rmErr != nil {
			return protocol.HdmiPrShellBundleInfo{}, false, rmErr
		}
	}
	if err := os.Rename(stage, dest); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	keepStage = true
	confirmed, err := VerifyDirectory(dest, s.opts, "installed")
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, false, err
	}
	return confirmed.Info, true, nil
}

func (s *Store) readSelectionLocked() (string, error) {
	raw, err := os.ReadFile(filepath.Join(s.installedRoot, "selection.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var doc selectionDoc
	if json.Unmarshal(raw, &doc) != nil || doc.Version != 1 || !packageIDRE.MatchString(doc.PackageID) {
		return "", ErrInvalidBundle
	}
	return doc.PackageID, nil
}

func (s *Store) resolveLocked(packageID string) (string, protocol.HdmiPrShellBundleInfo, error) {
	if !packageIDRE.MatchString(packageID) {
		return "", protocol.HdmiPrShellBundleInfo{}, ErrInvalidBundle
	}
	if s.factoryRoot != "" {
		cand := filepath.Join(s.factoryRoot, packageID)
		if v, err := VerifyDirectory(cand, s.opts, "factory"); err == nil && v.Info.PackageID == packageID {
			return cand, v.Info, nil
		}
	}
	cand := filepath.Join(s.installedRoot, packageID)
	v, err := VerifyDirectory(cand, s.opts, "installed")
	if err != nil {
		return "", protocol.HdmiPrShellBundleInfo{}, err
	}
	if v.Info.PackageID != packageID {
		return "", protocol.HdmiPrShellBundleInfo{}, ErrInvalidBundle
	}
	return cand, v.Info, nil
}

// VerifyDirectory enforces this store's configured Ed25519 trust policy on a path.
func (s *Store) VerifyDirectory(dir string) (protocol.HdmiPrShellBundleInfo, error) {
	v, err := VerifyDirectory(dir, s.opts, "installed")
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	return v.Info, nil
}

func (s *Store) PolicyRequired() bool {
	return s.opts.RequireSignature || len(s.opts.TrustedKeys) > 0
}

// Resolve verifies and returns the bundle directory and info for packageID
// (checking factory root before installed root).
func (s *Store) Resolve(ctx context.Context, packageID string) (string, protocol.HdmiPrShellBundleInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", protocol.HdmiPrShellBundleInfo{}, err
	}
	defer unlock()
	return s.resolveLocked(packageID)
}

// Select validates packageID under trust policy and persists selection.json atomically.
func (s *Store) Select(ctx context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock(ctx)
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	defer unlock()
	_, info, err := s.resolveLocked(packageID)
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	raw, err := json.Marshal(selectionDoc{Version: 1, PackageID: packageID})
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	suffix, err := randomHex16()
	if err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	tmp := filepath.Join(s.installedRoot, ".selection-"+suffix+".tmp")
	if err := os.WriteFile(tmp, raw, 0o444); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	if err := os.Rename(tmp, filepath.Join(s.installedRoot, "selection.json")); err != nil {
		_ = os.Remove(tmp)
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	return info, nil
}

// Selected returns the directory and verified info for the currently selected bundle.
func (s *Store) Selected(ctx context.Context) (string, protocol.HdmiPrShellBundleInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", protocol.HdmiPrShellBundleInfo{}, err
	}
	defer unlock()
	sel, err := s.readSelectionLocked()
	if err != nil {
		return "", protocol.HdmiPrShellBundleInfo{}, err
	}
	if sel == "" {
		return "", protocol.HdmiPrShellBundleInfo{}, ErrNoSelection
	}
	return s.resolveLocked(sel)
}

// Remove deletes an unselected, non-active installed bundle by packageID.
func (s *Store) Remove(ctx context.Context, packageID, activePackageID string) error {
	if !packageIDRE.MatchString(packageID) {
		return ErrInvalidBundle
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	sel, _ := s.readSelectionLocked()
	if sel == packageID {
		return ErrBundleSelected
	}
	if activePackageID != "" && activePackageID == packageID {
		return ErrBundleInUse
	}
	target := filepath.Join(s.installedRoot, packageID)
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return ErrBundleNotFound
	}
	return os.RemoveAll(target)
}

// List returns all verified bundles (factory + installed), selection, and trust status.
func (s *Store) List(ctx context.Context) (protocol.KitHdmiPrShellInventory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock(ctx)
	if err != nil {
		return protocol.KitHdmiPrShellInventory{}, err
	}
	defer unlock()

	keyIDs := make([]string, 0, len(s.opts.TrustedKeys))
	for _, k := range s.opts.TrustedKeys {
		keyIDs = append(keyIDs, KeyID(k))
	}
	sort.Strings(keyIDs)

	seen := map[string]protocol.HdmiPrShellBundleInfo{}
	scanRoot := func(root, source string) {
		if root == "" {
			return
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if !packageIDRE.MatchString(entry.Name()) {
				continue
			}
			v, err := VerifyDirectory(filepath.Join(root, entry.Name()), s.opts, source)
			if err != nil || v.Info.PackageID != entry.Name() {
				continue
			}
			if _, exists := seen[entry.Name()]; !exists {
				seen[entry.Name()] = v.Info
			}
		}
	}
	scanRoot(s.factoryRoot, "factory")
	scanRoot(s.installedRoot, "installed")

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
