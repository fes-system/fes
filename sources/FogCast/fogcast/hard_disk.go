package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// hardDiskActivationBudget is the least time a launch gets to stage its disk
// (a large one gets HardDiskImportBudget), including the runtime's window
// writes and the core's CRC pass before execution starts.
const hardDiskActivationBudget = 300 * time.Second

type hardDiskCatalog interface {
	ImportHardDiskMediaStream(context.Context, int64, io.Reader) (catalog.CoreMedia, bool, error)
	SetCoreEntryDiskGeometry(context.Context, string, string, string, *protocol.DiskGeometry) (catalog.CoreEntry, error)
}

// hardDiskImportRate is the slowest link a hard-disk import is given time
// for, about 1 Mbit/s: a 128 MiB image gets about 18 minutes.
const hardDiskImportRate = 128 << 10

// HardDiskImportBudget is the time an import of size bytes may take. The
// CLI waits this long plus its own margin.
func HardDiskImportBudget(size int64) time.Duration {
	return time.Minute + time.Duration(size/hardDiskImportRate)*time.Second
}

// HardDiskMedia is an imported raw image and the geometry its master boot
// record implies, or why it implies none. Such an image is still stored; its
// entry needs a geometry override before it can launch.
type HardDiskMedia struct {
	catalog.CoreMedia
	Geometry      *protocol.DiskGeometry `json:"geometry,omitempty"`
	GeometryError string                 `json:"geometry_error,omitempty"`
}

// ImportHardDiskMedia stores a raw hard-disk image of any size some core takes;
// selection and launch check the package's own limit. It never selects the
// image for an entry.
func (s *Service) ImportHardDiskMedia(parent context.Context, size int64, body io.Reader) (HardDiskMedia, bool, error) {
	store, ok := s.catalog.(hardDiskCatalog)
	if !ok {
		return HardDiskMedia{}, false, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if !protocol.AdmitHardDiskImportSize(size) {
		return HardDiskMedia{}, false, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request",
			Message: protocol.HardDiskImportSizeMessage}
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, HardDiskImportBudget(size)))
	defer cancel()
	// The catalog hashes every byte it stores, so the partition table is kept
	// as it streams past rather than read back.
	var first startCapture
	value, created, err := store.ImportHardDiskMediaStream(ctx, size, io.TeeReader(body, &first))
	if err != nil {
		return HardDiskMedia{}, false, mapCoreMediaError(err)
	}
	media := HardDiskMedia{CoreMedia: value}
	if geometry, err := protocol.InferDiskGeometryFor(first.start, value.Size, protocol.AtaDiskLargeMaxBytes); err != nil {
		media.GeometryError = err.Error()
	} else {
		media.Geometry = &geometry
	}
	return media, created, nil
}

// startCapture keeps the first DiskStartBytes written to it.
type startCapture struct{ start []byte }

func (c *startCapture) Write(p []byte) (int, error) {
	if room := int(protocol.DiskStartBytes) - len(c.start); room > 0 {
		c.start = append(c.start, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// SetCoreEntryDiskGeometry overrides the inferred geometry of an entry's
// selected hard disk for the next launch, or with nil restores inference.
func (s *Service) SetCoreEntryDiskGeometry(parent context.Context, gameID, expectedPackage, expectedMedia string, geometry *protocol.DiskGeometry) (catalog.CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackage) != nil || protocol.ValidateDigest(expectedMedia) != nil {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	defer release()
	store, ok := s.catalog.(hardDiskCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	entry, err := store.SetCoreEntryDiskGeometry(ctx, gameID, expectedPackage, expectedMedia, geometry)
	if err != nil {
		return catalog.CoreEntry{}, mapCoreMediaError(err)
	}
	return entry, nil
}

// hardDiskSource is an AT launch's disk: the staged identity and the
// verified catalog snapshot to upload when the kit does not hold it yet.
type hardDiskSource struct {
	disk   protocol.StagedDisk
	reader io.ReadCloser
}

func (d *hardDiskSource) Close() error {
	if d == nil || d.reader == nil {
		return nil
	}
	err := d.reader.Close()
	d.reader = nil
	if err != nil {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return nil
}

// readHardDisk opens a hard-disk slot with its launch geometry: the entry's
// override or the one its partition table implies. A table that implies
// none refuses the launch with the reason.
func (s *Service) readHardDisk(ctx context.Context, slot catalog.SlotMedia, override *protocol.DiskGeometry, maxBytes int64) (*hardDiskSource, error) {
	if slot.Role != protocol.HardDiskRole || protocol.ValidateDigest(slot.MediaID) != nil {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission",
			Message: "select a hard-disk image for this AT entry"}
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	media, reader, err := store.OpenCoreMedia(ctx, slot.MediaID)
	if err != nil {
		return nil, mapCoreMediaError(err)
	}
	if media.MediaID != slot.MediaID || !protocol.AdmitAtaDiskSizeFor(media.Size, maxBytes) {
		return nil, errors.Join(protocol.HardDiskRequestErrorFor(maxBytes), reader.Close())
	}
	start := make([]byte, protocol.DiskStartBytes)
	if _, err := io.ReadFull(reader, start); err != nil {
		return nil, errors.Join(canonicalError(protocol.CodeInternal, safeContextError(err)), reader.Close())
	}
	geometry, err := protocol.InferDiskGeometryFor(start, media.Size, maxBytes)
	if override != nil {
		geometry, err = *override, nil
	}
	if err != nil {
		return nil, errors.Join(&protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true,
			Message: "the hard disk image can't start as it is: " + err.Error()}, reader.Close())
	}
	disk := protocol.StagedDisk{SHA256: media.MediaID, Size: media.Size, Geometry: geometry}
	if !disk.ValidFor(maxBytes) {
		return nil, errors.Join(protocol.HardDiskRequestErrorFor(maxBytes), reader.Close())
	}
	return &hardDiskSource{disk: disk, reader: readCloser{Reader: io.MultiReader(bytes.NewReader(start), reader), Closer: reader}}, nil
}

// machineCoreClient is the kit surface of AT library launches.
type machineCoreClient interface {
	DiskImage(context.Context, string) (protocol.DiskImageStatus, error)
	StageDiskImage(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, error)
	LoadLibraryMachineCore(context.Context, int64, io.Reader, string, protocol.LibraryMachineBinding) (protocol.Status, error)
}

// stageHardDisk uploads the disk only when the kit does not already hold a
// copy with its digest, so relaunching does not move the image again. A kit
// without the staging route predates hard-disk launches.
func stageHardDisk(ctx context.Context, client machineCoreClient, source *hardDiskSource) error {
	return stageDiskImage(ctx, client, source.disk.SHA256, source.disk.Size, source.reader)
}

func stageDiskImage(ctx context.Context, client machineCoreClient, sha string, size int64, reader io.Reader) error {
	held, err := client.DiskImage(ctx, sha)
	if err != nil {
		return kitDiskStagingError(err)
	}
	if held.Staged && held.SHA256 == sha && held.Size == size {
		return nil
	}
	staged, err := client.StageDiskImage(ctx, sha, size, reader)
	if err != nil {
		return kitDiskStagingError(err)
	}
	if !staged.Staged || staged.SHA256 != sha || staged.Size != size {
		return canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return nil
}

func kitDiskStagingError(err error) error {
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeUnsupportedOperation {
		return apiErr
	}
	return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
}

type readCloser struct {
	io.Reader
	io.Closer
}
