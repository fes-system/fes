package fogcast

import (
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

var (
	// ErrDataPartitionExpandBlocked indicates the platform expander refused
	// mutation because an update gate or runtime precondition is active.
	ErrDataPartitionExpandBlocked = errors.New("data partition expand blocked")
	// ErrDataPartitionNothingToExpand indicates the data partition already fills
	// the usable disk capacity.
	ErrDataPartitionNothingToExpand = errors.New("data partition already fills disk")
)

type libraryStorageCatalog interface {
	MediaStorage(context.Context) (catalog.MediaStorage, error)
	RemoveUnusedMedia(context.Context) (catalog.UnusedMediaCleanup, error)
	RemoveUnusedMediaObject(context.Context, string) (catalog.UnusedMediaCleanup, error)
}

// DataPartitionExpander inspects and expands or creates the appliance data
// partition (FESDATA3) on kit hosts.
type DataPartitionExpander interface {
	InspectDataPartition(context.Context) (hostclient.DataPartitionStatus, error)
	ExpandDataPartition(context.Context) (hostclient.DataPartitionExpandResult, error)
}

// SetDataPartitionExpander configures optional data-partition inspection and
// expansion on a kit host.
func (s *Service) SetDataPartitionExpander(expander DataPartitionExpander) {
	if s != nil {
		s.dataExpander = expander
	}
}

// LibraryStorage is the library's stored media and the space left on the
// volume that holds the catalog. Disk figures are zero when unknown.
type LibraryStorage struct {
	catalog.MediaStorage
	DiskFreeBytes  int64                           `json:"disk_free_bytes"`
	DiskTotalBytes int64                           `json:"disk_total_bytes"`
	DataPartition  *hostclient.DataPartitionStatus `json:"data_partition,omitempty"`
}

// UnusedMediaCleanup is what a cleanup removed and the storage after it.
type UnusedMediaCleanup struct {
	DeletedObjects int64          `json:"deleted_objects"`
	DeletedBytes   int64          `json:"deleted_bytes"`
	Storage        LibraryStorage `json:"storage"`
}

func (s *Service) withDisk(media catalog.MediaStorage) LibraryStorage {
	storage := LibraryStorage{MediaStorage: media}
	if s.storageDir != "" {
		storage.DiskFreeBytes, storage.DiskTotalBytes = diskSpace(s.storageDir)
	}
	return storage
}

// LibraryStorage reports media use without changing anything.
func (s *Service) LibraryStorage(ctx context.Context) (LibraryStorage, error) {
	store, ok := s.catalog.(libraryStorageCatalog)
	if !ok {
		return LibraryStorage{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	media, err := store.MediaStorage(ctx)
	if err != nil {
		return LibraryStorage{}, mapCoreMediaError(err)
	}
	storage := s.withDisk(media)
	if s.dataExpander != nil {
		if dp, dpErr := s.dataExpander.InspectDataPartition(ctx); dpErr == nil && dp.Available {
			storage.DataPartition = &dp
		}
	}
	return storage, nil
}

// ExpandDataPartition expands or creates the appliance data partition under
// lifecycle admission so it never races a game launch or session edit.
func (s *Service) ExpandDataPartition(ctx context.Context) (hostclient.DataPartitionExpandResult, error) {
	if s.dataExpander == nil {
		return hostclient.DataPartitionExpandResult{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return hostclient.DataPartitionExpandResult{}, err
	}
	defer release()

	result, err := s.dataExpander.ExpandDataPartition(ctx)
	if err != nil {
		if errors.Is(err, ErrDataPartitionExpandBlocked) || errors.Is(err, ErrDataPartitionNothingToExpand) {
			return hostclient.DataPartitionExpandResult{}, canonicalError(protocol.CodeBusy, err)
		}
		return hostclient.DataPartitionExpandResult{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}

	if store, ok := s.catalog.(libraryStorageCatalog); ok {
		if media, merr := store.MediaStorage(ctx); merr == nil {
			withDisk := s.withDisk(media)
			result.Storage.MediaObjects = withDisk.MediaObjects
			result.Storage.MediaBytes = withDisk.MediaBytes
			result.Storage.UnusedObjects = withDisk.UnusedObjects
			result.Storage.UnusedBytes = withDisk.UnusedBytes
			result.Storage.CatalogBytes = withDisk.CatalogBytes
			result.Storage.FreeBytes = withDisk.FreeBytes
			result.Storage.DiskFreeBytes = withDisk.DiskFreeBytes
			result.Storage.DiskTotalBytes = withDisk.DiskTotalBytes
		}
	}
	if result.Storage.DataPartition == nil {
		if dp, dpErr := s.dataExpander.InspectDataPartition(ctx); dpErr == nil && dp.Available {
			result.Storage.DataPartition = &dp
		}
	}
	return result, nil
}

// RemoveUnusedMedia deletes media no title uses. It holds lifecycle
// admission so it does not interleave with launch preparation or title edits
// in this host; the catalog transaction guards other processes.
func (s *Service) RemoveUnusedMedia(ctx context.Context) (UnusedMediaCleanup, error) {
	return s.cleanUnusedMedia(ctx, func(store libraryStorageCatalog) (catalog.UnusedMediaCleanup, error) {
		return store.RemoveUnusedMedia(ctx)
	})
}

// RemoveUnusedMediaObject deletes one object by its media ID, under the same
// admission. It refuses an object that a title uses.
func (s *Service) RemoveUnusedMediaObject(ctx context.Context, mediaID string) (UnusedMediaCleanup, error) {
	return s.cleanUnusedMedia(ctx, func(store libraryStorageCatalog) (catalog.UnusedMediaCleanup, error) {
		return store.RemoveUnusedMediaObject(ctx, mediaID)
	})
}

func (s *Service) cleanUnusedMedia(ctx context.Context, remove func(libraryStorageCatalog) (catalog.UnusedMediaCleanup, error)) (UnusedMediaCleanup, error) {
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return UnusedMediaCleanup{}, err
	}
	defer release()
	store, ok := s.catalog.(libraryStorageCatalog)
	if !ok {
		return UnusedMediaCleanup{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	result, err := remove(store)
	if err != nil {
		return UnusedMediaCleanup{}, mapCoreMediaError(err)
	}
	return UnusedMediaCleanup{
		DeletedObjects: result.DeletedObjects,
		DeletedBytes:   result.DeletedBytes,
		Storage:        s.withDisk(result.Storage),
	}, nil
}

type zx81SaveStorageCatalog interface {
	ListAllZX81Saves(context.Context) ([]catalog.ZX81SaveEntry, error)
	DeleteZX81Save(context.Context, string, string) (catalog.UnusedMediaCleanup, error)
}

// ListAllZX81Saves is Settings › Storage's view of every program SAVE kept.
func (s *Service) ListAllZX81Saves(ctx context.Context) ([]catalog.ZX81SaveEntry, error) {
	if s == nil {
		return nil, nil
	}
	store, ok := s.catalog.(zx81SaveStorageCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	saves, err := store.ListAllZX81Saves(ctx)
	return saves, mapCoreMediaError(err)
}

// DeleteZX81Save forgets one saved program, under the same admission as
// unused-media cleanup, and frees its bytes when nothing else uses them.
func (s *Service) DeleteZX81Save(ctx context.Context, gameID, mediaID string) (UnusedMediaCleanup, error) {
	store, ok := s.catalog.(zx81SaveStorageCatalog)
	if !ok {
		return UnusedMediaCleanup{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return s.cleanUnusedMedia(ctx, func(libraryStorageCatalog) (catalog.UnusedMediaCleanup, error) {
		return store.DeleteZX81Save(ctx, gameID, mediaID)
	})
}
