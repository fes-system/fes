package fogcast

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"
	"github.com/fes-system/fes/sources/software/protocol"
)

// librarySourceCatalog is deliberately independent of the active target.
// A source lists local cassette entries and never selects or launches a kit.
type librarySourceCatalog interface {
	CoreEntries(context.Context) ([]catalog.CoreEntry, error)
	CoreMediaInfo(context.Context, string) (catalog.CoreMedia, error)
	OpenCoreMedia(context.Context, string) (catalog.CoreMedia, io.ReadCloser, error)
	CoreEntryExpansion(context.Context, string) (catalog.CoreEntryExpansion, error)
	CoreEntrySlotExpansions(context.Context, string) ([]catalog.CoreEntrySlotExpansion, error)
}

// LibrarySourceEntries returns the locally owned cassette entries whose
// installed package reads ZX81 .p programs. Firmware and expansion selections
// remain with their own host.
func (s *Service) LibrarySourceEntries(ctx context.Context) ([]catalog.CoreEntry, error) {
	if s == nil || s.catalog == nil {
		return nil, errors.New("library source catalog unavailable")
	}
	store, ok := s.catalog.(librarySourceCatalog)
	if !ok {
		return nil, errors.New("library source catalog unavailable")
	}
	entries, err := store.CoreEntries(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]catalog.CoreEntry, 0)
	for _, entry := range entries {
		slot, ok := entry.Slot(protocol.Zx81TapeUnit)
		if !ok || slot.Role != "cassette" ||
			protocol.ValidateGameID(entry.GameID) != nil || protocol.ValidateDigest(entry.PackageID) != nil ||
			protocol.ValidateDigest(slot.MediaID) != nil || strings.TrimSpace(entry.Title) == "" {
			continue
		}
		// Only a cassette the entry's own installed package reads as a ZX81
		// .p program is shared; the reader applies the same check.
		inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
		if err != nil || inspection.Descriptor.Core.ID != entry.CoreID || !protocol.ReadsZX81ProgramTapes(inspection.Descriptor) {
			continue
		}
		if remote, ok := s.catalog.(interface {
			IsRemoteSourceEntry(context.Context, string) (bool, error)
		}); ok {
			isRemote, err := remote.IsRemoteSourceEntry(ctx, entry.GameID)
			if err != nil {
				return nil, err
			}
			if isRemote {
				continue
			}
		}
		legacy, err := store.CoreEntryExpansion(ctx, entry.GameID)
		if err != nil {
			return nil, err
		}
		slots, err := store.CoreEntrySlotExpansions(ctx, entry.GameID)
		if err != nil {
			return nil, err
		}
		if legacy.ExpansionID != "" || len(slots) != 0 {
			continue
		}
		media, err := store.CoreMediaInfo(ctx, slot.MediaID)
		if errors.Is(err, catalog.ErrCoreMediaNotFound) || errors.Is(err, catalog.ErrInvalidCoreMedia) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if media.MediaID != slot.MediaID || media.Size < 1 || media.Size > 16384 {
			continue
		}
		// Limit the wire to identities needed by the receiving kit. In
		// particular, never forward a source-host firmware selection.
		result = append(result, catalog.CoreEntry{GameID: entry.GameID, Title: entry.Title,
			CoreID: entry.CoreID, PackageID: entry.PackageID,
			Media: []catalog.SlotMedia{{Unit: slot.Unit, Role: slot.Role, MediaID: slot.MediaID}}})
	}
	return result, nil
}

// LibrarySourceContentAdvertises restricts object access to exported titles.
func (s *Service) LibrarySourceContentAdvertises(ctx context.Context, id meshcontent.ContentID) (bool, error) {
	if id.Validate() != nil {
		return false, nil
	}
	entries, err := s.LibrarySourceEntries(ctx)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if slot, ok := entry.Slot(protocol.Zx81TapeUnit); ok && slot.MediaID == id.Digest {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) OpenLibrarySourceContent(ctx context.Context, id meshcontent.ContentID) (io.ReadCloser, error) {
	allowed, err := s.LibrarySourceContentAdvertises(ctx, id)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, os.ErrNotExist
	}
	store := s.catalog.(librarySourceCatalog)
	media, body, err := store.OpenCoreMedia(ctx, id.Digest)
	if err != nil {
		if errors.Is(err, catalog.ErrCoreMediaNotFound) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	if media.MediaID != id.Digest || media.Size < 1 || media.Size > 16384 {
		body.Close()
		return nil, os.ErrNotExist
	}
	return body, nil
}
