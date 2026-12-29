// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/protocol"
)

// StagedSoundFontsKept bounds host-staged <sha256>.sf2 files. User-placed files
// such as default.sf2 are never evicted by staging.
const StagedSoundFontsKept = 4

// SoundFontPath returns the storage path for a staged SoundFont by lowercase SHA-256.
func (s *Store) SoundFontPath(sha string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeSoundFontsRootLocked() + "/" + sha + ".sf2"
}

// ProbeSoundFont reports whether a staged SoundFont matching sha exists with a valid size.
func (s *Store) ProbeSoundFont(ctx context.Context, sha string) (protocol.SoundFontStatus, error) {
	if !digest(sha) {
		return protocol.SoundFontStatus{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.SoundFontStatus{}, err
	}
	defer func() { _ = s.observe() }()
	info, err := fs.Stat(s.files, s.activeSoundFontsRootLocked()+"/"+sha+".sf2")
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return protocol.SoundFontStatus{}, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return protocol.SoundFontStatus{SHA256: sha}, nil
		}
		return protocol.SoundFontStatus{}, err
	}
	if !info.Mode().IsRegular() || !protocol.AdmitSoundFontSize(info.Size()) {
		return protocol.SoundFontStatus{SHA256: sha}, nil
	}
	return protocol.SoundFontStatus{
		SHA256: sha,
		Size:   info.Size(),
		Staged: true,
	}, nil
}

// RemoveStagedSoundFont deletes a staged SoundFont by lowercase SHA-256.
func (s *Store) RemoveStagedSoundFont(ctx context.Context, sha string) error {
	if !digest(sha) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	w, err := s.removableLibraryFSLocked()
	if err != nil {
		return err
	}
	target := s.activeSoundFontsRootLocked() + "/" + sha + ".sf2"
	s.invalidateCacheLocked()
	if err := w.RemoveFile(ctx, target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s.mapStorageWriteErrLocked(err)
	}
	_ = s.flushVolumeLocked()
	return nil
}

// StageSoundFont streams a RIFF/sfbk SoundFont (.sf2) to staged storage, verifies
// its header, exact byte count, and SHA-256 digest, and evicts oldest host-staged
// <64-hex>.sf2 entries beyond StagedSoundFontsKept without touching user files.
func (s *Store) StageSoundFont(ctx context.Context, sha string, size int64, body io.Reader) (protocol.SoundFontStatus, error) {
	if !digest(sha) || !protocol.AdmitSoundFontSize(size) || body == nil {
		return protocol.SoundFontStatus{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.SoundFontStatus{}, err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return protocol.SoundFontStatus{}, err
	}
	root := s.activeSoundFontsRootLocked()
	finalPath := path.Join(root, sha+".sf2")
	s.invalidateCacheLocked()
	if err := w.MkdirAll(ctx, root); err != nil {
		return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(err)
	}
	s.evictSoundFontsLocked(ctx, w, root, sha)

	if fb, ok := s.files.(interface {
		FreeBytes(context.Context, string) (uint64, bool)
	}); ok {
		if free, valid := fb.FreeBytes(ctx, root+"/probe"); valid && free < uint64(size)+stagedDiskMinHeadroom {
			return protocol.SoundFontStatus{}, ErrNoSpace
		}
	}

	tmpName := fmt.Sprintf(".stage-%d", stageSequence.Add(1))
	tmpPath := path.Join(root, tmpName)

	if opener, ok := s.files.(interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	}); ok {
		st, err := s.stageSoundFontStreamLocked(ctx, w, opener, tmpPath, finalPath, sha, size, body)
		if !errors.Is(err, errors.ErrUnsupported) {
			return st, err
		}
	}

	// Non-streaming fallback (e.g. FAT32 or test fs.MapFS) capped strictly in RAM.
	if size > maxBufferedDiskImageBytes {
		return protocol.SoundFontStatus{}, ErrNoSpace
	}
	buf := make([]byte, int(size))
	n, err := readExactStreamBuffer(ctx, body, buf)
	if err != nil {
		return protocol.SoundFontStatus{}, errors.Join(ErrTransferFailed, err)
	}
	if n < size {
		return protocol.SoundFontStatus{}, ErrTransferFailed
	}
	if !protocol.ValidateSoundFontHeader(buf[:min(12, len(buf))]) {
		return protocol.SoundFontStatus{}, ErrInvalidSoundFont
	}
	if n != size || sha256Hex(buf) != sha {
		return protocol.SoundFontStatus{}, ErrDigestMismatch
	}
	if err := s.atomicReplaceLocked(ctx, w, root, finalPath, buf); err != nil {
		return protocol.SoundFontStatus{}, err
	}
	return protocol.SoundFontStatus{SHA256: sha, Size: size, Staged: true}, nil
}

func (s *Store) stageSoundFontStreamLocked(
	ctx context.Context,
	w writableLibraryFS,
	opener interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	},
	tmpPath, finalPath, sha string,
	size int64,
	body io.Reader,
) (protocol.SoundFontStatus, error) {
	sf, err := opener.OpenWriteStream(ctx, tmpPath)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return protocol.SoundFontStatus{}, err
		}
		return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(err)
	}
	keep := false
	defer func() {
		if sf != nil {
			_ = sf.Close()
		}
		if !keep {
			if rm, ok := w.(removableLibraryFS); ok {
				_ = rm.RemoveFile(context.Background(), tmpPath)
				_ = s.flushVolumeLocked()
			}
		}
	}()

	hash := sha256.New()
	var head [12]byte
	headN := 0
	chunk := make([]byte, 64<<10)
	var total, sinceSync int64
	stalled := 0
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return protocol.SoundFontStatus{}, errors.Join(ErrTransferFailed, ctxErr)
		}
		n, readErr := io.LimitReader(body, size+1-total).Read(chunk)
		if n > 0 {
			stalled = 0
			if headN < len(head) {
				headN += copy(head[headN:], chunk[:n])
			}
			if _, writeErr := hash.Write(chunk[:n]); writeErr != nil {
				return protocol.SoundFontStatus{}, writeErr
			}
			if _, writeErr := sf.Write(chunk[:n]); writeErr != nil {
				return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(writeErr)
			}
			total += int64(n)
			sinceSync += int64(n)
			if sinceSync >= stagedDiskSyncInterval {
				sinceSync = 0
				if syncErr := sf.Sync(); syncErr != nil {
					return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(syncErr)
				}
			}
		} else if readErr == nil {
			stalled++
			if stalled >= 100 {
				return protocol.SoundFontStatus{}, errors.Join(ErrTransferFailed, io.ErrNoProgress)
			}
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return protocol.SoundFontStatus{}, errors.Join(ErrTransferFailed, readErr)
		}
		if total > size {
			return protocol.SoundFontStatus{}, ErrDigestMismatch
		}
	}
	if total < size {
		return protocol.SoundFontStatus{}, ErrTransferFailed
	}
	if !protocol.ValidateSoundFontHeader(head[:headN]) {
		return protocol.SoundFontStatus{}, ErrInvalidSoundFont
	}
	if hex.EncodeToString(hash.Sum(nil)) != sha {
		return protocol.SoundFontStatus{}, ErrDigestMismatch
	}
	if err := sf.Sync(); err != nil {
		return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if err := sf.Close(); err != nil {
		sf = nil
		return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(err)
	}
	sf = nil

	if err := renameReplacingLocked(ctx, w, tmpPath, finalPath); err != nil {
		return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if err := s.flushVolumeLocked(); err != nil {
		return protocol.SoundFontStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if observed := s.observe(); observed != nil {
		return protocol.SoundFontStatus{}, observed
	}
	keep = true
	return protocol.SoundFontStatus{SHA256: sha, Size: size, Staged: true}, nil
}

// LoadStagedSoundFont verifies the RIFF/sfbk header and full-file SHA-256 of a
// staged SoundFont while streaming it into parse without double-buffering in RAM.
// On header or digest corruption, it removes the staged file and returns ErrDigestMismatch.
func (s *Store) LoadStagedSoundFont(ctx context.Context, sha string, parse func(r io.Reader, size int64) error) (int64, error) {
	if !digest(sha) || parse == nil {
		return 0, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return 0, err
	}
	defer func() { _ = s.observe() }()
	target := s.activeSoundFontsRootLocked() + "/" + sha + ".sf2"
	f, err := s.files.Open(target)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return 0, s.retire(err)
		}
		return 0, err
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() || !protocol.AdmitSoundFontSize(info.Size()) {
		_ = f.Close()
		s.removeCorruptStagedLocked(ctx, target)
		return 0, ErrDigestMismatch
	}
	size := info.Size()
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || !protocol.ValidateSoundFontHeader(head[:]) {
		_ = f.Close()
		s.removeCorruptStagedLocked(ctx, target)
		return 0, ErrDigestMismatch
	}
	hash := sha256.New()
	_, _ = hash.Write(head[:])

	// Tee the remainder through hash while parse reads sequentially from head+body.
	tee := io.TeeReader(f, hash)
	combined := io.MultiReader(bytesReader(head[:]), tee)
	parseErr := parse(combined, size)

	// Always drain remaining bytes so SHA-256 covers the entire file even if parse stopped early.
	if _, drainErr := io.Copy(io.Discard, tee); drainErr != nil {
		_ = f.Close()
		if errors.Is(drainErr, fat.ErrMutation) {
			return 0, s.retire(drainErr)
		}
		return 0, drainErr
	}
	closeErr := f.Close()
	if closeErr != nil {
		return 0, closeErr
	}
	if hex.EncodeToString(hash.Sum(nil)) != sha {
		s.removeCorruptStagedLocked(ctx, target)
		return 0, ErrDigestMismatch
	}
	if parseErr != nil {
		return 0, parseErr
	}
	return size, nil
}

type sliceReader struct {
	b []byte
	i int
}

func bytesReader(b []byte) io.Reader { return &sliceReader{b: b} }

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

func hasSf2Extension(name string) bool {
	if len(name) < 5 {
		return false
	}
	ext := strings.ToLower(name[len(name)-4:])
	return ext == ".sf2"
}

// DiscoverDefaultSoundFont checks <root>/default.sf2 first, then returns the
// lexicographically first regular *.sf2 file in <root>, matching Linux discovery.
func (s *Store) DiscoverDefaultSoundFont(ctx context.Context) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return "", false, err
	}
	defer func() { _ = s.observe() }()
	root := s.activeSoundFontsRootLocked()
	preferred := root + "/default.sf2"
	if info, err := fs.Stat(s.files, preferred); err == nil && info.Mode().IsRegular() && protocol.AdmitSoundFontSize(info.Size()) {
		return preferred, true, nil
	} else if errors.Is(err, fat.ErrMutation) {
		return "", false, s.retire(err)
	}
	entries, err := fs.ReadDir(s.files, root)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return "", false, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	var candidates []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".stage-") || !hasSf2Extension(name) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr == nil && info.Mode().IsRegular() && protocol.AdmitSoundFontSize(info.Size()) {
			candidates = append(candidates, root+"/"+name)
		}
	}
	if len(candidates) == 0 {
		return "", false, nil
	}
	sort.Strings(candidates)
	return candidates[0], true, nil
}

// LoadSoundFontFile opens a SoundFont file by relative store path, checks its
// RIFF/sfbk header and size bounds, and streams it to parse.
func (s *Store) LoadSoundFontFile(ctx context.Context, filePath string, parse func(r io.Reader, size int64) error) error {
	if !pathOK(filePath) || parse == nil {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	defer func() { _ = s.observe() }()
	f, err := s.files.Open(filePath)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return s.retire(err)
		}
		return err
	}
	defer f.Close()
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() || !protocol.AdmitSoundFontSize(info.Size()) {
		return ErrInvalidSoundFont
	}
	var head [12]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || !protocol.ValidateSoundFontHeader(head[:]) {
		return ErrInvalidSoundFont
	}
	return parse(io.MultiReader(bytesReader(head[:]), f), info.Size())
}

// evictSoundFontsLocked removes unfinished .stage-* files and least-recently-used
// host-staged <64-hex>.sf2 files, never touching default.sf2 or user files.
func (s *Store) evictSoundFontsLocked(ctx context.Context, w writableLibraryFS, root, keepSHA string) {
	rm, ok := w.(removableLibraryFS)
	if !ok {
		return
	}
	entries, err := fs.ReadDir(s.files, root)
	if err != nil {
		return
	}
	type stagedEntry struct {
		name    string
		modTime time.Time
	}
	var files []stagedEntry
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".stage-") {
			_ = rm.RemoveFile(ctx, path.Join(root, name))
			continue
		}
		entrySHA, ok := strings.CutSuffix(name, ".sf2")
		if !ok || !digest(entrySHA) || entrySHA == keepSHA {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr == nil && info.Mode().IsRegular() {
			files = append(files, stagedEntry{name: name, modTime: info.ModTime()})
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].modTime.Equal(files[j].modTime) {
			return files[i].modTime.After(files[j].modTime)
		}
		return files[i].name < files[j].name
	})
	for i := StagedSoundFontsKept - 1; i < len(files); i++ {
		_ = rm.RemoveFile(ctx, path.Join(root, files[i].name))
	}
}
