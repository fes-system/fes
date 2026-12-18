package fogcast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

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
	if err := installFirmwareObject(dir, id, data); err != nil {
		if errors.Is(err, errFirmwareStore) {
			return canonicalError(protocol.CodeCorePackageStoreUnavailable, err)
		}
		return canonicalError(protocol.CodeInvalidArchive, err)
	}
	s.reloadFirmware(ctx)
	return nil
}

var errFirmwareStore = errors.New("catalog firmware store is unavailable")

// installFirmwareObject unpacks data into dir/<id>. The new copy is
// unpacked and checked beside the old one first, so a bad archive leaves
// the installed object as it was.
func installFirmwareObject(dir, id string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	incoming, err := os.MkdirTemp(dir, ".incoming-")
	if err != nil {
		return fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	defer os.RemoveAll(incoming)
	if _, err := bundledfirmware.Extract(data, filepath.Join(incoming, id)); err != nil {
		return err
	}
	target := filepath.Join(dir, id)
	old := filepath.Join(incoming, "old")
	if err := os.Rename(target, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	if err := os.Rename(filepath.Join(incoming, id), target); err != nil {
		// Put the old copy back so the host keeps what it had.
		_ = os.Rename(old, target)
		return fmt.Errorf("%w: %v", errFirmwareStore, err)
	}
	return nil
}
