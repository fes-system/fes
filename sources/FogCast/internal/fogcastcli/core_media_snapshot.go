package fogcastcli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/amigatracks"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreMediaSnapshot struct {
	file     *os.File
	inPlace  bool // file is the caller's own, not a copy
	size     int64
	mediaID  string
	closed   bool
	closeErr error
}

// isIPF reports an Amiga floppy that the host converts as it imports it.
func (s *coreMediaSnapshot) isIPF() bool {
	head := make([]byte, amigatracks.HeadBytes)
	_, err := s.file.ReadAt(head, 0)
	return err == nil && amigatracks.IsIPF(head)
}

func (s *coreMediaSnapshot) Close() error {
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	if err := s.file.Close(); err != nil {
		s.closeErr = fmt.Errorf("close media snapshot: %w", err)
	}
	if s.inPlace {
		return s.closeErr
	}
	if err := os.Remove(s.file.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.closeErr = errors.Join(s.closeErr, fmt.Errorf("remove media snapshot: %w", err))
	}
	return s.closeErr
}

func snapshotCoreMedia(ctx context.Context, path string) (*coreMediaSnapshot, error) {
	return snapshotMediaFile(ctx, path, catalog.MaxCoreMediaBytes, func(int64) bool { return true }, invalidCoreMediaSnapshot())
}

// snapshotHardDisk hashes a raw hard-disk image and uploads it from its own
// file, since a copy of a large image may not fit beside it. If the file changes
// in between, the host's digest differs and the command fails.
func snapshotHardDisk(ctx context.Context, path string) (*coreMediaSnapshot, error) {
	source, size, err := openMediaFile(ctx, path, catalog.MaxHardDiskMediaBytes, protocol.AdmitHardDiskImportSize, invalidHardDiskSnapshot())
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	n, err := copyMedia(ctx, hash, source, size)
	if err == nil && n != size {
		err = invalidHardDiskSnapshot()
	}
	if err == nil {
		_, err = source.Seek(0, io.SeekStart)
	}
	if err != nil {
		return nil, errors.Join(err, source.Close())
	}
	return &coreMediaSnapshot{file: source, inPlace: true, size: size, mediaID: hex.EncodeToString(hash.Sum(nil))}, nil
}

func snapshotCd(ctx context.Context, path string) (*coreMediaSnapshot, error) {
	if strings.EqualFold(filepath.Ext(path), ".cue") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		plan, err := protocol.PlanCueDisc(path)
		if err != nil {
			return nil, err
		}
		stream, err := protocol.OpenCueDiscStream(plan)
		if err != nil {
			return nil, invalidCdSnapshot()
		}
		defer stream.Close()
		return snapshotMediaReader(ctx, stream, plan.TotalBytes, catalog.MaxCdMediaBytes, invalidCdSnapshot())
	}
	return snapshotMediaFile(ctx, path, catalog.MaxCdMediaBytes, func(size int64) bool {
		return protocol.AdmitAtapiCdSize(size) && size%int64(protocol.AtapiCdSectorBytes) == 0
	}, invalidCdSnapshot())
}

func snapshotMediaFile(ctx context.Context, path string, limit int64, admit func(int64) bool, invalid error) (*coreMediaSnapshot, error) {
	source, size, err := openMediaFile(ctx, path, limit, admit, invalid)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	return snapshotMediaReader(ctx, source, size, limit, invalid)
}

func openMediaFile(ctx context.Context, path string, limit int64, admit func(int64) bool, invalid error) (*os.File, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > limit || !admit(before.Size()) {
		return nil, 0, invalid
	}
	source, err := os.Open(path)
	if err != nil {
		return nil, 0, invalid
	}
	opened, err := source.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) || opened.Size() != before.Size() {
		_ = source.Close()
		return nil, 0, invalid
	}
	return source, opened.Size(), nil
}

// copyMedia copies source until its end, one byte past size, or cancellation.
func copyMedia(ctx context.Context, to io.Writer, source io.Reader, size int64) (int64, error) {
	source = io.LimitReader(source, size+1)
	buffer := make([]byte, 64<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			total += int64(n)
			if _, err := to.Write(buffer[:n]); err != nil {
				return total, err
			}
		}
		if readErr == io.EOF {
			return total, ctx.Err()
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

// The snapshot fixes both the upload identity and length before opening HTTP.
func snapshotCoreMediaReader(ctx context.Context, source io.Reader, size int64) (*coreMediaSnapshot, error) {
	return snapshotMediaReader(ctx, source, size, catalog.MaxCoreMediaBytes, invalidCoreMediaSnapshot())
}

func snapshotMediaReader(ctx context.Context, source io.Reader, size, limit int64, invalid error) (_ *coreMediaSnapshot, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if size < 1 || size > limit {
		return nil, invalid
	}
	file, err := os.CreateTemp("", "fogcast-media-snapshot-*")
	if err != nil {
		return nil, err
	}
	snapshot := &coreMediaSnapshot{file: file, size: size}
	defer func() {
		if err != nil {
			err = errors.Join(err, snapshot.Close())
		}
	}()
	hash := sha256.New()
	total, err := copyMedia(ctx, io.MultiWriter(file, hash), source, size)
	if err != nil {
		return nil, err
	}
	if total != size {
		return nil, invalid
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	snapshot.mediaID = hex.EncodeToString(hash.Sum(nil))
	return snapshot, nil
}

func invalidCoreMediaSnapshot() error {
	return &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("core media must be a regular file of 1..%d bytes", catalog.MaxCoreMediaBytes)}
}

func invalidHardDiskSnapshot() error {
	return &protocol.APIError{Code: protocol.CodeBadRequest, Message: fmt.Sprintf("hard-disk image must be a regular file of %d to %d bytes in whole %d-byte sectors", protocol.AtaDiskMinBytes, catalog.MaxHardDiskMediaBytes, protocol.AtaDiskSectorBytes)}
}

func invalidCdSnapshot() error {
	return protocol.CdImageRequestError()
}
