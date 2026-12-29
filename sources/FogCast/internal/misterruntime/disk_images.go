package misterruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// DiskImageRoot holds hard-disk base images by digest, as <sha256>.img. The
// runtime reads one at launch and writes it into the DDR window; the guest's
// changes live in the media-data delta, so a staged image never changes.
const DiskImageRoot = "/media/fat/fogcast/disk-images"

// diskImagesKept bounds the staged images on the SD card. The least recently
// launched image goes first; a relaunch of it stages it again.
const diskImagesKept = 4

// diskImageHeadroom stays free on the card beside a staged image.
const diskImageHeadroom = 16 << 20

// diskImageSyncInterval flushes staged disk-image writes in bounded slices so
// a multi-gigabyte upload does not accumulate hundreds of MiB of dirty SD page
// cache and stall concurrent /v1/kit/renew calls during the final fsync.
const diskImageSyncInterval = 16 << 20

func WithDiskImageRoot(path string) RuntimeOption {
	return func(runtime *Runtime) {
		runtime.diskImageRoot = path
	}
}

func (r *Runtime) diskImagePath(sha string) string {
	return filepath.Join(r.diskImageRoot, sha+".img")
}

// removeDiskImage removes a staged image with its chunk list and disc source.
func (r *Runtime) removeDiskImage(sha string) {
	_ = os.Remove(chunkListPath(r.diskImagePath(sha)))
	_ = os.Remove(discSourcePath(r.diskImagePath(sha)))
	_ = os.Remove(r.diskImagePath(sha))
}

// stagedDiskImage reports a staged image's size, or false when there is no
// regular file of an admitted size under its digest.
func (r *Runtime) stagedDiskImage(sha string) (int64, bool) {
	if r.diskImageRoot == "" || !protocol2Hex64.MatchString(sha) {
		return 0, false
	}
	info, err := os.Lstat(r.diskImagePath(sha))
	if err != nil || !info.Mode().IsRegular() || (!protocol.AdmitStagedDiskImageSize(info.Size()) && !protocol.AdmitNDSCardSize(info.Size())) {
		return 0, false
	}
	return info.Size(), true
}

// The four files for a DS launch may all have the same FAT timestamp as
// an older image. Keep the last four uses in order to break those ties.
func (r *Runtime) noteDiskImage(sha string) {
	r.imageUseMu.Lock()
	defer r.imageUseMu.Unlock()
	i := slices.Index(r.imageUse[:], sha)
	if i < 0 {
		i = len(r.imageUse) - 1
	}
	copy(r.imageUse[1:i+1], r.imageUse[:i])
	r.imageUse[0] = sha
}

// DiskImage reports whether an image is staged and marks it recently used.
func (r *Runtime) DiskImage(ctx context.Context, sha string) (protocol.DiskImageStatus, *protocol.APIError) {
	if r.diskImageRoot == "" {
		return protocol.DiskImageStatus{}, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(sha) {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disk image identity is invalid", Phase: "request"}
	}
	size, ok := r.stagedDiskImage(sha)
	if !ok {
		return protocol.DiskImageStatus{SHA256: sha}, nil
	}
	now := time.Now()
	_ = os.Chtimes(r.diskImagePath(sha), now, now)
	r.noteDiskImage(sha)
	return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
}

// StageDiskImage writes body under its digest after verifying it. It first
// makes room: a full card would otherwise fail every retry before anything
// was evicted.
func (r *Runtime) StageDiskImage(ctx context.Context, sha string, size int64, body io.Reader) (result protocol.DiskImageStatus, apiErr *protocol.APIError) {
	if r.diskImageRoot == "" {
		return result, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(sha) || (!protocol.AdmitStagedDiskImageSize(size) && !protocol.AdmitNDSCardSize(size)) || body == nil {
		return result, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disk image upload is invalid", Phase: "request"}
	}
	return r.stageImage(ctx, sha, size, body)
}

// stageImage stores body as an image. An empty sha takes the digest of the
// bytes as they are written.
func (r *Runtime) stageImage(ctx context.Context, sha string, size int64, body io.Reader) (result protocol.DiskImageStatus, apiErr *protocol.APIError) {
	if err := os.MkdirAll(r.diskImageRoot, 0o700); err != nil {
		return result, diskImageStorageError()
	}
	if !r.makeDiskImageRoom(sha, size) {
		return result, &protocol.APIError{Code: protocol.CodeCacheFull, Message: protocol.DiskImageStorageFullMessage, Phase: "request"}
	}
	temporary, err := os.CreateTemp(r.diskImageRoot, ".stage-*")
	if err != nil {
		return result, diskImageStorageError()
	}
	keep := false
	defer func() {
		_ = temporary.Close()
		if !keep {
			_ = os.Remove(temporary.Name())
		}
	}()
	hash := sha256.New()
	file := &stageWriter{Writer: temporary, sync: temporary.Sync, syncEvery: diskImageSyncInterval}
	var chunks chunkHasher
	written, err := io.Copy(io.MultiWriter(file, hash, &chunks), io.LimitReader(&contextReader{ctx: ctx, reader: body}, size+1))
	if err != nil {
		if file.err != nil {
			return result, diskImageWriteError(file.err)
		}
		return result, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "disk image upload did not complete", Phase: "request"}
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if sha == "" {
		sha = digest
	}
	if written != size || digest != sha {
		return result, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "disk image bytes differ from their digest", Phase: "request"}
	}
	if err := temporary.Sync(); err != nil {
		return result, diskImageWriteError(err)
	}
	if err := temporary.Close(); err != nil {
		return result, diskImageWriteError(err)
	}
	if os.Rename(temporary.Name(), r.diskImagePath(sha)) != nil {
		return result, diskImageStorageError()
	}
	keep = true
	r.noteDiskImage(sha)
	if protocol.AdmitAtaDiskSizeFor(size, protocol.AtaDiskLargeMaxBytes) {
		// Best effort: without its list the runtime hashes the whole image at
		// the next launch and writes the list itself.
		_ = writeChunkList(r.diskImagePath(sha), sha, size, chunks.sums())
	}
	if directory, err := os.Open(r.diskImageRoot); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
}

// stageWriter remembers a failed write (or periodic flush), so a failure of
// the card is not reported as a failed upload.
type stageWriter struct {
	io.Writer
	sync      func() error
	syncEvery int64
	pending   int64
	err       error
}

func (w *stageWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		w.err = err
		return n, err
	}
	w.pending += int64(n)
	if w.sync != nil && w.syncEvery > 0 && w.pending >= w.syncEvery {
		w.pending = 0
		if syncErr := w.sync(); syncErr != nil {
			w.err = syncErr
			return n, syncErr
		}
	}
	return n, nil
}

func diskImageWriteError(err error) *protocol.APIError {
	if errors.Is(err, syscall.ENOSPC) {
		return &protocol.APIError{Code: protocol.CodeCacheFull, Message: protocol.DiskImageStorageFullMessage, Phase: "request"}
	}
	return diskImageStorageError()
}

// removeCorruptStagedDisk drops a staged image the runtime found differing
// from its digest, so the probe stops reporting it and the next launch
// stages it again.
func (r *Runtime) removeCorruptStagedDisk(disk *ataDiskRequest) {
	if disk != nil && disk.Path == r.diskImagePath(disk.BaseMediaID) {
		r.removeDiskImage(disk.BaseMediaID)
	}
}

type stagedImage struct {
	sha  string
	size int64
	used time.Time
}

// makeDiskImageRoom removes uploads that never finished and all but the most
// recently used diskImagesKept-1 images other than current, then as many more
// as size bytes need, least recently used first. It reports false, and
// removes none for space, when even all of them would not make room. The
// running core's image frees nothing until the core stops, so the space is
// measured again; that image goes last, as the most recently used.
func (r *Runtime) makeDiskImageRoom(current string, size int64) bool {
	images := r.otherDiskImages(current)
	for len(images) >= diskImagesKept {
		r.removeDiskImage(images[len(images)-1].sha)
		images = images[:len(images)-1]
	}
	return r.reserveDiskBytes(images, size)
}

// Only the supplied cache entries may be discarded for this operation.
func (r *Runtime) reserveDiskBytes(images []stagedImage, size int64) bool {
	need := size + diskImageHeadroom
	free, ok := diskImageSpace(r.diskImageRoot)
	if !ok {
		return true
	}
	kept := imagesThatFit(images, free, need)
	if kept < 0 {
		return false
	}
	for _, image := range images[kept:] {
		r.removeDiskImage(image.sha)
	}
	free, ok = diskImageSpace(r.diskImageRoot)
	return !ok || free >= need
}

// diskImageSpace returns the bytes that can still be written under root.
var diskImageSpace = func(root string) (int64, bool) {
	var stat syscall.Statfs_t
	if syscall.Statfs(root, &stat) != nil {
		return 0, false
	}
	return int64(stat.Bavail) * int64(stat.Bsize), true
}

// imagesThatFit returns how many of images, most recently used first, may stay
// when need bytes must be free, or -1 when they all go and it is not enough.
func imagesThatFit(images []stagedImage, free, need int64) int {
	kept := len(images)
	for ; free < need && kept > 0; kept-- {
		free += images[kept-1].size
	}
	if free < need {
		return -1
	}
	return kept
}

// otherDiskImages lists the images other than current, most recently used
// first. It removes unfinished uploads, and chunk lists and disc sources without an
// image.
func (r *Runtime) otherDiskImages(current string) []stagedImage {
	entries, err := os.ReadDir(r.diskImageRoot)
	if err != nil {
		return nil
	}
	var images []stagedImage
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".stage-") {
			// A staging upload that did not finish; uploads are serialized.
			_ = os.Remove(filepath.Join(r.diskImageRoot, name))
			continue
		}
		image, ok := strings.CutSuffix(name, chunkListSuffix)
		if !ok {
			image, ok = strings.CutSuffix(name, discSourceSuffix)
		}
		if ok {
			if _, err := os.Lstat(filepath.Join(r.diskImageRoot, image)); errors.Is(err, os.ErrNotExist) {
				_ = os.Remove(filepath.Join(r.diskImageRoot, name))
			}
			continue
		}
		sha, ok := strings.CutSuffix(name, ".img")
		if !ok || !protocol2Hex64.MatchString(sha) || sha == current {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			images = append(images, stagedImage{sha, info.Size(), info.ModTime()})
		}
	}
	r.imageUseMu.Lock()
	recent := r.imageUse
	r.imageUseMu.Unlock()
	rank := func(sha string) int {
		if i := slices.Index(recent[:], sha); i >= 0 {
			return i
		}
		return len(recent)
	}
	sort.Slice(images, func(i, j int) bool {
		if images[i].used.Equal(images[j].used) {
			return rank(images[i].sha) < rank(images[j].sha)
		}
		return images[i].used.After(images[j].used)
	})
	return images
}

func diskImageStorageError() *protocol.APIError {
	return &protocol.APIError{Code: protocol.CodeInternal, Message: "disk image could not be stored on the kit", Phase: "request"}
}

func stagedImageMatches(path, sha string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == sha
}

// resolveStagedFloppies fills each launch floppy's size from its staged file.
func (r *Runtime) resolveStagedFloppies(machine *protocol.LibraryMachineBinding, disks protocol.FloppyDisks) ([]floppyRequest, *protocol.APIError) {
	if machine == nil || len(machine.Floppies) == 0 {
		return nil, nil
	}
	requests := make([]floppyRequest, 0, len(machine.Floppies))
	for i := range machine.Floppies {
		f := &machine.Floppies[i]
		size, ok := r.stagedDiskImage(f.SHA256)
		if !ok {
			return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "floppy image is not staged on the kit", Phase: "admission"}
		}
		f.Size = size
		if !f.Valid() || !protocol.PcFloppyDriveReads(f.Unit, size, disks) {
			return nil, protocol.PcFloppySizeError(f.Unit, size, disks)
		}
		// A floppy is small enough to check on every launch: a copy that no
		// longer matches its digest is removed, so the next launch stages it.
		if !stagedImageMatches(r.diskImagePath(f.SHA256), f.SHA256) {
			_ = os.Remove(r.diskImagePath(f.SHA256))
			return nil, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedFloppyCorruptMessage, Phase: "admission"}
		}
		requests = append(requests, floppyRequest{Unit: f.Unit, Path: r.diskImagePath(f.SHA256), Size: size,
			DataRoot: MediaDataRoot, BaseMediaID: f.SHA256, WriteProtected: f.WriteProtected})
	}
	if !machine.Valid() {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "one launch floppy per drive", Phase: "admission"}
	}
	return requests, nil
}

// resolveStagedDisk fills a launch binding's disk size from its staged file
// and validates it against the package's exact ATA disk ceiling (128 MiB on
// DE10, 2 GiB or more on DE25 paged ATA).
func (r *Runtime) resolveStagedDisk(machine *protocol.LibraryMachineBinding, maxBytes int64) (*ataDiskRequest, *protocol.APIError) {
	if machine == nil || machine.Disk == nil {
		return nil, nil
	}
	size, ok := r.stagedDiskImage(machine.Disk.SHA256)
	if !ok {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "hard-disk image is not staged on the kit", Phase: "admission"}
	}
	machine.Disk.Size = size
	if !machine.Disk.ValidFor(maxBytes) {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: protocol.HardDiskRequestErrorFor(maxBytes).Message, Phase: "admission"}
	}
	g := machine.Disk.Geometry
	return &ataDiskRequest{Path: r.diskImagePath(machine.Disk.SHA256), Size: size, BaseMediaID: machine.Disk.SHA256,
		DataRoot: MediaDataRoot, Cylinders: g.Cylinders, Heads: g.Heads, SectorsPerTrack: g.SectorsPerTrack,
		Translation: g.Translation}, nil
}

// resolveStagedCD validates the launch CD image on the kit and fills its size.
// saveMemory says that the core keeps a save memory per game and disc.
func (r *Runtime) resolveStagedCD(machine *protocol.LibraryMachineBinding, saveMemory bool) (*cdImageRequest, *protocol.APIError) {
	if machine == nil || machine.CD == nil {
		return nil, nil
	}
	if !machine.CD.Valid() {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "CD image binding is invalid", Phase: "admission"}
	}
	if r.diskImageRoot == "" {
		return nil, unsupportedOperationError()
	}
	path := r.diskImagePath(machine.CD.SHA256)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "CD image is not staged on the kit", Phase: "admission"}
	}
	if err != nil || !info.Mode().IsRegular() || !protocol.AdmitAtapiCdSize(info.Size()) || !stagedImageMatches(path, machine.CD.SHA256) {
		_ = os.Remove(path)
		return nil, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: protocol.StagedCdCorruptMessage, Phase: "admission"}
	}
	machine.CD.Size = info.Size()
	cd := &cdImageRequest{Path: path, Size: info.Size(), BaseMediaID: machine.CD.SHA256}
	if saveMemory {
		cd.DataRoot = MediaDataRoot
	}
	return cd, nil
}
