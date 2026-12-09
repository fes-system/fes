package fogcast

import (
	"context"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

type libraryStorageCatalog interface {
	MediaStorage(context.Context) (catalog.MediaStorage, error)
	RemoveUnusedMedia(context.Context) (catalog.UnusedMediaCleanup, error)
}

// LibraryStorage is the library's stored media and the space left on the
// volume that holds the catalog. Disk figures are zero when unknown.
type LibraryStorage struct {
	catalog.MediaStorage
	DiskFreeBytes  int64 `json:"disk_free_bytes"`
	DiskTotalBytes int64 `json:"disk_total_bytes"`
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
	return s.withDisk(media), nil
}

// RemoveUnusedMedia deletes media no title uses. It holds lifecycle
// admission so it does not interleave with launch preparation or title edits
// in this host; the catalog transaction guards other processes.
func (s *Service) RemoveUnusedMedia(ctx context.Context) (UnusedMediaCleanup, error) {
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return UnusedMediaCleanup{}, err
	}
	defer release()
	store, ok := s.catalog.(libraryStorageCatalog)
	if !ok {
		return UnusedMediaCleanup{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	result, err := store.RemoveUnusedMedia(ctx)
	if err != nil {
		return UnusedMediaCleanup{}, mapCoreMediaError(err)
	}
	return UnusedMediaCleanup{
		DeletedObjects: result.DeletedObjects,
		DeletedBytes:   result.DeletedBytes,
		Storage:        s.withDisk(result.Storage),
	}, nil
}
