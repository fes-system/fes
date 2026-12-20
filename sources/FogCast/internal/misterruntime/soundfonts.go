package misterruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// SoundFontRoot holds General MIDI SoundFont (.sf2) files on FESDATA3 p3.
// Host-staged files are stored as <sha256>.sf2; user-placed files such as
// default.sf2 are never evicted by staging.
const SoundFontRoot = "/media/fat/fogcast/soundfonts"

// soundfontsKept bounds host-staged <sha256>.sf2 files on the data partition.
const soundfontsKept = 4

func WithSoundFontRoot(path string) RuntimeOption {
	return func(runtime *Runtime) {
		runtime.soundFontRoot = path
	}
}

func (r *Runtime) soundFontPath(sha string) string {
	return filepath.Join(r.soundFontRoot, sha+".sf2")
}

func (r *Runtime) stagedSoundFont(sha string) (int64, bool) {
	if r.soundFontRoot == "" || !protocol2Hex64.MatchString(sha) {
		return 0, false
	}
	info, err := os.Lstat(r.soundFontPath(sha))
	if err != nil || !info.Mode().IsRegular() || !protocol.AdmitSoundFontSize(info.Size()) {
		return 0, false
	}
	return info.Size(), true
}

// SoundFont reports whether a SoundFont is staged and marks it recently used.
func (r *Runtime) SoundFont(ctx context.Context, sha string) (protocol.SoundFontStatus, *protocol.APIError) {
	if r.soundFontRoot == "" {
		return protocol.SoundFontStatus{}, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(sha) {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont identity is invalid", Phase: "request"}
	}
	size, ok := r.stagedSoundFont(sha)
	if !ok {
		return protocol.SoundFontStatus{SHA256: sha}, nil
	}
	now := time.Now()
	_ = os.Chtimes(r.soundFontPath(sha), now, now)
	return protocol.SoundFontStatus{SHA256: sha, Size: size, Staged: true}, nil
}

// StageSoundFont stores a verified RIFF/sfbk SoundFont under its SHA-256 digest.
func (r *Runtime) StageSoundFont(ctx context.Context, sha string, size int64, body io.Reader) (result protocol.SoundFontStatus, apiErr *protocol.APIError) {
	if r.soundFontRoot == "" {
		return result, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(sha) || !protocol.AdmitSoundFontSize(size) || body == nil {
		return result, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont upload is invalid", Phase: "request"}
	}
	if err := os.MkdirAll(r.soundFontRoot, 0o700); err != nil {
		return result, soundFontStorageError()
	}
	r.evictSoundFonts(sha)
	var stat syscall.Statfs_t
	if err := syscall.Statfs(r.soundFontRoot, &stat); err == nil {
		if uint64(stat.Bavail)*uint64(stat.Bsize) < uint64(size)+(16<<20) {
			return result, &protocol.APIError{Code: protocol.CodeCacheFull, Message: protocol.SoundFontStorageFullMessage, Phase: "request"}
		}
	}
	temporary, err := os.CreateTemp(r.soundFontRoot, ".stage-*")
	if err != nil {
		return result, soundFontStorageError()
	}
	keep := false
	defer func() {
		_ = temporary.Close()
		if !keep {
			_ = os.Remove(temporary.Name())
		}
	}()
	hash := sha256.New()
	header := &sf2HeaderCapture{}
	file := &stageWriter{Writer: temporary, sync: temporary.Sync, syncEvery: diskImageSyncInterval}
	written, err := io.Copy(io.MultiWriter(file, hash, header), io.LimitReader(&contextReader{ctx: ctx, reader: body}, size+1))
	if err != nil {
		if file.err != nil {
			return result, soundFontWriteError(file.err)
		}
		return result, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "SoundFont upload did not complete", Phase: "request"}
	}
	if !protocol.ValidateSoundFontHeader(header.buf[:header.n]) {
		return result, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont must be a valid RIFF sfbk file", Phase: "request"}
	}
	if written != size || hex.EncodeToString(hash.Sum(nil)) != sha {
		return result, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "SoundFont bytes differ from their digest", Phase: "request"}
	}
	if err := temporary.Sync(); err != nil {
		return result, soundFontWriteError(err)
	}
	if err := temporary.Close(); err != nil {
		return result, soundFontWriteError(err)
	}
	if os.Rename(temporary.Name(), r.soundFontPath(sha)) != nil {
		return result, soundFontStorageError()
	}
	keep = true
	if directory, err := os.Open(r.soundFontRoot); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return protocol.SoundFontStatus{SHA256: sha, Size: size, Staged: true}, nil
}

type sf2HeaderCapture struct {
	buf [12]byte
	n   int
}

func (c *sf2HeaderCapture) Write(p []byte) (int, error) {
	if c.n < len(c.buf) {
		copied := copy(c.buf[c.n:], p)
		c.n += copied
	}
	return len(p), nil
}

func soundFontWriteError(err error) *protocol.APIError {
	if errors.Is(err, syscall.ENOSPC) {
		return &protocol.APIError{Code: protocol.CodeCacheFull, Message: protocol.SoundFontStorageFullMessage, Phase: "request"}
	}
	return soundFontStorageError()
}

func soundFontStorageError() *protocol.APIError {
	return &protocol.APIError{Code: protocol.CodeInternal, Message: "SoundFont could not be stored on the kit", Phase: "request"}
}

// evictSoundFonts removes unfinished .stage-* files and least-recently-used
// host-staged <64-hex>.sf2 files, never touching default.sf2 or user files.
func (r *Runtime) evictSoundFonts(current string) {
	entries, err := os.ReadDir(r.soundFontRoot)
	if err != nil {
		return
	}
	type staged struct {
		name string
		used time.Time
	}
	var files []staged
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".stage-") {
			_ = os.Remove(filepath.Join(r.soundFontRoot, name))
			continue
		}
		sha, ok := strings.CutSuffix(name, ".sf2")
		if !ok || !protocol2Hex64.MatchString(sha) || sha == current {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, staged{name, info.ModTime()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].used.After(files[j].used) })
	for index, f := range files {
		if index >= soundfontsKept-1 {
			_ = os.Remove(filepath.Join(r.soundFontRoot, f.name))
		}
	}
}

func stagedSoundFontMatches(path, sha string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var head [12]byte
	if _, err := io.ReadFull(file, head[:]); err != nil || !protocol.ValidateSoundFontHeader(head[:]) {
		return false
	}
	hash := sha256.New()
	_, _ = hash.Write(head[:])
	if _, err := io.Copy(hash, file); err != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == sha
}

func (r *Runtime) resolveStagedSoundFont(machine *protocol.LibraryMachineBinding) (*midiRequest, *protocol.APIError) {
	if machine == nil || (machine.MidiEnabled == nil && machine.SoundFont == nil) {
		return nil, nil
	}
	if machine.MidiEnabled != nil && !*machine.MidiEnabled {
		return &midiRequest{Enabled: false}, nil
	}
	if machine.SoundFont == nil {
		return &midiRequest{Enabled: true}, nil
	}
	if !machine.SoundFont.Valid() {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont binding is invalid", Phase: "admission"}
	}
	if r.soundFontRoot == "" {
		return nil, unsupportedOperationError()
	}
	path := r.soundFontPath(machine.SoundFont.SHA256)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont is not staged on the kit", Phase: "admission"}
	}
	if err != nil || !info.Mode().IsRegular() || !protocol.AdmitSoundFontSize(info.Size()) || !stagedSoundFontMatches(path, machine.SoundFont.SHA256) {
		_ = os.Remove(path)
		return nil, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedSoundFontCorruptMessage, Phase: "admission"}
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	machine.SoundFont.Size = info.Size()
	return &midiRequest{Enabled: true, SoundFontPath: path}, nil
}
