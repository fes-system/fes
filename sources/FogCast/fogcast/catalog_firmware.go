package fogcast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/protocol"
)

var catalogFirmwareIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

// InstallCatalogFirmware keeps one firmware object from the catalog (ADR
// 0014): body is the entry's archive, already checked against the entry's
// digest by the caller. The host unpacks it beside its other catalog
// objects, replacing an older copy of the same id, and imports it so it is
// the default for its core from now on.
func (s *Service) InstallCatalogFirmware(ctx context.Context, id string, size int64, body io.Reader) error {
	s.bundledFirmwareMu.Lock()
	dir := s.firmwareCatalogDir
	s.bundledFirmwareMu.Unlock()
	if dir == "" {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if !catalogFirmwareIDRE.MatchString(id) || size < 1 || size > bundledfirmware.MaxArchiveBytes {
		return canonicalError(protocol.CodeBadRequest, errors.New("invalid firmware id or size"))
	}
	data, err := io.ReadAll(io.LimitReader(body, size+1))
	if err != nil {
		return canonicalError(protocol.CodeBadRequest, safeContextError(err))
	}
	if int64(len(data)) != size {
		return canonicalError(protocol.CodeBadRequest, errors.New("firmware archive is not its declared size"))
	}
	// One install at a time: each reads the store to find what it replaces.
	s.firmwareInstallMu.Lock()
	defer s.firmwareInstallMu.Unlock()
	undo, done, err := installFirmwareObject(dir, id, data)
	if err != nil {
		if errors.Is(err, errFirmwareStore) {
			return canonicalError(protocol.CodeCorePackageStoreUnavailable, err)
		}
		return canonicalError(protocol.CodeInvalidArchive, err)
	}
	defer done()
	// The object counts only once the host has imported it; otherwise the
	// store goes back to what it held, so the old default stays. The store
	// has changed on disk by now, so the reloads run to the end even if the
	// request goes away: a cancelled reload would publish no firmware at all.
	// The rollback reload gets its own deadline: the first one may have
	// failed by running out of time.
	reload := func() map[string]bool {
		reloadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firmwareReloadTimeout)
		defer cancel()
		return s.reloadFirmware(reloadCtx)
	}
	if !reload()[id] {
		undo()
		reload()
		return canonicalError(protocol.CodeCorePackageStoreUnavailable, fmt.Errorf("firmware %s did not import", id))
	}
	return nil
}

// firmwareReloadTimeout bounds the reloads after an install, which no longer
// follow the request's own deadline.
const firmwareReloadTimeout = 2 * time.Minute

var errFirmwareStore = errors.New("catalog firmware store is unavailable")

// installFirmwareObject unpacks data into dir/<id>. The new copy is
// unpacked and checked beside the old one first, so a bad archive leaves
// the store as it was. Installed, it takes the place of the old copy of
// the same id and of any other object serving the same kind, core and
// ROM, since the host loads only one of those. undo puts the store back as
// it was; done removes what was replaced.
func installFirmwareObject(dir, id string, data []byte) (undo, done func(), err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	incoming, err := os.MkdirTemp(dir, ".incoming-")
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	cleanup := func() { _ = os.RemoveAll(incoming) }
	fw, err := bundledfirmware.Extract(data, filepath.Join(incoming, id))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	// What the new object replaces: its own id, and any other object
	// serving the same kind, core and ROM.
	replaced := []string{id}
	entries, err := os.ReadDir(dir)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == id || strings.HasPrefix(name, ".") || !entry.IsDir() {
			continue
		}
		other, err := bundledfirmware.LoadDir(filepath.Join(dir, name))
		if err == nil && other.Kind == fw.Kind && other.CoreID == fw.CoreID && other.ROMID == fw.ROMID {
			replaced = append(replaced, name)
		}
	}
	aside := filepath.Join(incoming, "replaced")
	if err := os.Mkdir(aside, 0o755); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	var moved []string
	restore := func() {
		for _, name := range moved {
			_ = os.Rename(filepath.Join(aside, name), filepath.Join(dir, name))
		}
	}
	for _, name := range replaced {
		err := os.Rename(filepath.Join(dir, name), filepath.Join(aside, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			restore()
			cleanup()
			return nil, nil, fmt.Errorf("%w: %v", errFirmwareStore, err)
		}
		moved = append(moved, name)
	}
	target := filepath.Join(dir, id)
	if err := os.Rename(filepath.Join(incoming, id), target); err != nil {
		restore()
		cleanup()
		return nil, nil, fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	undo = func() {
		_ = os.RemoveAll(target)
		restore()
	}
	return undo, cleanup, nil
}
