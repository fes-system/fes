package fogcast

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/amigatracks"
	"github.com/fes-system/fes/sources/software/internal/spectrumdisks"
	"github.com/fes-system/fes/sources/software/internal/spectrumsnapshots"
	"github.com/fes-system/fes/sources/software/internal/spectrumtapes"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreMediaCatalog interface {
	ImportCoreMediaStream(context.Context, int64, io.Reader) (catalog.CoreMedia, bool, error)
	CoreMediaInfo(context.Context, string) (catalog.CoreMedia, error)
	OpenCoreMedia(context.Context, string) (catalog.CoreMedia, io.ReadCloser, error)
	CreateCoreMediaEntry(context.Context, string, string, string, []catalog.SlotMedia) (catalog.CoreEntry, error)
	SelectCoreEntryMedia(context.Context, string, string, uint8, string, string, string) (catalog.CoreEntry, error)
}

// ImportCoreMedia snapshots a bounded asset into the existing catalog. Import
// never selects media for an entry or mutates a running session.
func (s *Service) ImportCoreMedia(parent context.Context, size int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return catalog.CoreMedia{}, false, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	size, body, err := importedImage(size, body)
	if err != nil {
		return catalog.CoreMedia{}, false, err
	}
	value, created, storeErr := store.ImportCoreMediaStream(ctx, size, body)
	return value, created, mapCoreMediaError(storeErr)
}

// importedImage is what the library keeps of a file: its bytes, or the raw
// tracks of a disk in an IPF file, which an Amiga's drive plays.
func importedImage(size int64, body io.Reader) (int64, io.Reader, error) {
	if size > amigatracks.MaxIPFBytes {
		return size, body, nil
	}
	file := bufio.NewReader(body)
	if head, _ := file.Peek(amigatracks.HeadBytes); !amigatracks.IsIPF(head) {
		return size, file, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, size+1))
	if err != nil || int64(len(data)) != size {
		return 0, nil, canonicalError(protocol.CodeBadRequest, nil)
	}
	image, err := amigatracks.FromIPF(data)
	if err != nil {
		return 0, nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request", Message: err.Error(), ForUser: true}
	}
	return int64(len(image)), bytes.NewReader(image), nil
}

func (s *Service) CoreMedia(ctx context.Context, id string) (catalog.CoreMedia, error) {
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return catalog.CoreMedia{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	value, err := store.CoreMediaInfo(ctx, id)
	return value, mapCoreMediaError(err)
}

// CoreMediaCapabilities is an offline declaration projection. The running
// target remains the authority for actual active capability and delivery.
func (s *Service) CoreMediaCapabilities(ctx context.Context, id string) (protocol.CoreMediaCapabilities, error) {
	inspection, err := s.installedCoreInspection(ctx, id)
	if err != nil {
		return protocol.CoreMediaCapabilities{}, err
	}
	return protocol.CoreMediaCapabilities{
		PackageID: inspection.PackageID, Source: "declared-contract",
		Compatibility: "unknown", ImportMaxBytes: catalog.MaxCoreMediaBytes,
		Media: protocol.DeclaredCoreMediaCapabilities(inspection.Descriptor),
	}, nil
}

// SelectCoreEntryMedia changes one unit's slot for the next launch. The
// expected package and media identities prevent stale clients overwriting
// another selection.
func (s *Service) SelectCoreEntryMedia(parent context.Context, gameID, expectedPackage string, unit uint8, expectedMedia, role, mediaID string) (catalog.CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackage) != nil || !protocol.ValidMediaUnit(unit) ||
		(expectedMedia != "" && protocol.ValidateDigest(expectedMedia) != nil) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	defer release()
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	entry, err := s.CoreEntry(ctx, gameID)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	cur, _ := entry.Slot(unit)
	if entry.PackageID != expectedPackage || cur.MediaID != expectedMedia {
		return catalog.CoreEntry{}, mapCoreEntryError(catalog.ErrCoreEntryConflict)
	}
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	if inspection.Descriptor.Core.ID != entry.CoreID {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeInvalidArchive, nil)
	}
	if mediaID != "" || role != "" {
		if err := s.validateCoreSlotForEntry(ctx, inspection.Descriptor, unit, role, mediaID); err != nil {
			return catalog.CoreEntry{}, err
		}
	}
	selected, err := store.SelectCoreEntryMedia(ctx, gameID, expectedPackage, unit, expectedMedia, role, mediaID)
	return selected, mapCoreMediaError(err)
}

type coreEntryMediaSetCatalog interface {
	SetCoreEntryMediaSet(context.Context, string, string, uint8, string, []string, []catalog.SetMedia) (catalog.CoreEntry, error)
}

// SetCoreEntryMediaSet replaces disks 2 to N of one unit's disk set. Each disk
// must fit the unit declared by the installed package. Launch starts from
// disk 1; the others are available during play.
func (s *Service) SetCoreEntryMediaSet(parent context.Context, gameID, expectedPackage string, unit uint8, expectedMedia string, expectedMore []string, more []catalog.SetMedia) (catalog.CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackage) != nil || !protocol.ValidMediaUnit(unit) || protocol.ValidateDigest(expectedMedia) != nil ||
		catalog.ValidateCoreEntryMediaSetIDs(expectedMedia, expectedMore) != nil || catalog.ValidateCoreEntryMediaSet(expectedMedia, more) != nil {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	store, ok := s.catalog.(coreEntryMediaSetCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	defer release()
	entry, err := s.CoreEntry(ctx, gameID)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	slot, ok := entry.Slot(unit)
	if entry.PackageID != expectedPackage || !ok || slot.MediaID != expectedMedia || !slices.Equal(catalog.SetMediaIDs(slot.More), expectedMore) {
		return catalog.CoreEntry{}, mapCoreEntryError(catalog.ErrCoreEntryConflict)
	}
	if slot.Role != protocol.DiskRole && slot.Role != protocol.CassetteRole && slot.Role != protocol.FloppyRole && slot.Role != protocol.CDRole {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	if inspection.Descriptor.Core.ID != entry.CoreID {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeInvalidArchive, nil)
	}
	for _, m := range more {
		if !setMediaNameFitsRole(inspection.Descriptor, slot.Role, m.MediaName) {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		if err := s.validateCoreSlotForEntry(ctx, inspection.Descriptor, unit, slot.Role, m.MediaID); err != nil {
			return catalog.CoreEntry{}, err
		}
	}
	updated, err := store.SetCoreEntryMediaSet(ctx, gameID, expectedPackage, unit, expectedMedia, expectedMore, more)
	return updated, mapCoreMediaError(err)
}

// setMediaNameFitsRole keeps a set disk's name to the live change its drive
// takes: a disk name for a disk drive, a tape name for a cassette deck.
func setMediaNameFitsRole(descriptor corepackage.Descriptor, role, name string) bool {
	if role == protocol.FloppyRole {
		return protocol.AdmitPcFloppyName(name, protocol.DeclaredFloppyDisks(descriptor))
	}
	if role == protocol.CDRole {
		return protocol.AdmitAtapiCdName(name)
	}
	if role == protocol.DiskRole {
		return protocol.AdmitComputerDiskName(name) || protocol.AdmitSpectrumDiskName(name)
	}
	return protocol.AdmitTapeMediaName(name) || protocol.AdmitZx80TapeMediaName(name) || protocol.AdmitSpectrumCassetteName(name)
}

type coreEntryMediaNameCatalog interface {
	SetCoreEntryMediaName(context.Context, string, string, uint8, string, string) (catalog.CoreEntry, error)
}

// SetCoreEntryMediaName records the basename an imported medium on unit was
// chosen under. A stale selection is a conflict. A family core's title also
// takes a model that loads the file; no other launch input changes.
func (s *Service) SetCoreEntryMediaName(parent context.Context, gameID, expectedPackage string, unit uint8, mediaID, name string) (catalog.CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackage) != nil || !protocol.ValidMediaUnit(unit) ||
		protocol.ValidateDigest(mediaID) != nil || !catalog.AdmitSlotMediaName("blob", name) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	store, ok := s.catalog.(coreEntryMediaNameCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	entry, err := store.SetCoreEntryMediaName(ctx, gameID, expectedPackage, unit, mediaID, name)
	if err == nil {
		// The file stays chosen; the launch tries again.
		if err := s.pickModelForMedia(ctx, entry); err != nil {
			log.Printf("title %s keeps its model for %s until it starts: %v", gameID, name, err)
		}
	}
	return entry, mapCoreMediaError(err)
}

// coreEntryMedia is one validated, opened slot snapshot ready for launch
// delivery. This is capability-based: a core ID never chooses content.
type coreEntryMedia struct {
	io.ReadCloser
	mediaID string
	size    int64
	stream  bool
	// staged says the kit already holds the stream, so there is nothing to send.
	staged bool
	// extension is the file's own, when its name is known.
	extension string
	// unit names the fes.computer media unit a removable disk is inserted
	// into. Selected writable disks are included in ROM activation before
	// CPU release. Nil keeps the launch-time load_media delivery.
	unit *uint8
}

func (m *coreEntryMedia) Close() error {
	if err := m.ReadCloser.Close(); err != nil {
		return canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return nil
}

func closeCoreEntryMediaList(items []*coreEntryMedia) error {
	var err error
	for _, m := range items {
		if m != nil {
			err = errors.Join(err, m.Close())
		}
	}
	return err
}

func declaredCapabilityForSlot(descriptor corepackage.Descriptor, unit uint8, role string) (*protocol.CoreMediaCapability, bool) {
	if unit == 0 {
		role = savedZx81TapeRole(descriptor, role)
	}
	for _, declared := range protocol.DeclaredCoreMediaCapabilities(descriptor) {
		if declared.Unit != nil {
			if *declared.Unit == unit && declared.Role == role {
				capCopy := declared
				return &capCopy, true
			}
			continue
		}
		if unit == 0 && declared.Role == role {
			capCopy := declared
			return &capCopy, true
		}
	}
	return nil, false
}

func (s *Service) validateCoreEntrySlots(ctx context.Context, descriptor corepackage.Descriptor, media []catalog.SlotMedia) error {
	seen := make(map[uint8]bool, len(media))
	for _, slot := range media {
		if err := catalog.ValidateSlotMedia(slot); err != nil {
			return mapCoreMediaError(err)
		}
		if seen[slot.Unit] {
			return canonicalError(protocol.CodeBadRequest, nil)
		}
		seen[slot.Unit] = true
		if err := s.validateCoreSlotForEntry(ctx, descriptor, slot.Unit, slot.Role, slot.MediaID); err != nil {
			return err
		}
		for _, m := range slot.More {
			if !setMediaNameFitsRole(descriptor, slot.Role, m.MediaName) {
				return canonicalError(protocol.CodeBadRequest, nil)
			}
			if err := s.validateCoreSlotForEntry(ctx, descriptor, slot.Unit, slot.Role, m.MediaID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) validateCoreSlotForEntry(ctx context.Context, descriptor corepackage.Descriptor, unit uint8, role, id string) error {
	media, err := s.readCoreEntrySlot(ctx, descriptor, unit, role, id, "")
	if err != nil || media == nil {
		return err
	}
	return media.Close()
}

func (s *Service) readCoreEntrySlots(ctx context.Context, descriptor corepackage.Descriptor, entry catalog.CoreEntry) ([]*coreEntryMedia, error) {
	if len(entry.Media) == 0 {
		return nil, nil
	}
	out := make([]*coreEntryMedia, 0, len(entry.Media))
	for _, slot := range entry.Media {
		m, err := s.readCoreEntrySlot(ctx, descriptor, slot.Unit, slot.Role, slot.MediaID, slot.Name)
		if err != nil {
			return nil, errors.Join(err, closeCoreEntryMediaList(out))
		}
		if m != nil {
			out = append(out, m)
		}
	}
	return out, nil
}

// savedZx81TapeRole keeps setups saved as blob launchable after the ZX81
// package moved to the cassette unit. A descriptor that still declares blob
// keeps that role.
func savedZx81TapeRole(descriptor corepackage.Descriptor, role string) string {
	if role != "blob" || !protocol.DeclaresZx81Tape(descriptor) {
		return role
	}
	for _, declared := range protocol.DeclaredCoreMediaCapabilities(descriptor) {
		if declared.Role == "blob" {
			return role
		}
	}
	return protocol.CassetteRole
}

// readCoreEntrySlot opens one slot's medium. name is the file name it was
// imported under, or empty.
func (s *Service) readCoreEntrySlot(ctx context.Context, descriptor corepackage.Descriptor, unit uint8, role, id, name string) (*coreEntryMedia, error) {
	if role == "" && id == "" {
		return nil, nil
	}
	if !(protocol.MediaSlot{Unit: unit, Role: role}).Valid() || protocol.ValidateDigest(id) != nil {
		return nil, canonicalError(protocol.CodeBadRequest, nil)
	}
	if de25PCE(descriptor) && (protocol.PceDiscExtension(protocol.MediaExtension(name)) || catalog.IsPceCDImage(name)) {
		return nil, directCDPackageError("scan the disc in a PC Engine CD games folder, with its System Card in that folder's BIOS folder")
	}
	capability, ok := declaredCapabilityForSlot(descriptor, unit, role)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	media, err := store.CoreMediaInfo(ctx, id)
	if err != nil {
		return nil, mapCoreMediaError(err)
	}
	if media.Size < capability.MinBytes || media.Size > capability.MaxBytes || (capability.Interface == protocol.AtariStFloppyInterface() && !protocol.AdmitAtariStFloppySize(media.Size)) {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request",
			Message: fmt.Sprintf("selected %s media is %d bytes; package contract accepts %d..%d bytes", role, media.Size, capability.MinBytes, capability.MaxBytes)}
	}
	if capability.Interface == protocol.AtaDiskInterface() {
		// The fixed disk travels through kit staging at launch (readHardDisk),
		// never as a media-unit insert; selection only checks its size.
		if !protocol.AdmitAtaDiskSizeFor(media.Size, capability.MaxBytes) {
			return nil, protocol.HardDiskRequestErrorFor(capability.MaxBytes)
		}
		return &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(nil)), mediaID: id, size: media.Size, unit: capability.Unit}, nil
	}
	if capability.Interface == protocol.PcFloppyInterface() {
		// Each floppy drive (A: unit 1, B: unit 2) validates its own size geometry.
		if err := validatePcFloppyUnitSize(unit, media.Size, protocol.DeclaredFloppyDisks(descriptor)); err != nil {
			return nil, err
		}
		return &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(nil)), mediaID: id, size: media.Size, unit: capability.Unit}, nil
	}
	if capability.Interface == protocol.AtapiCdInterface() {
		// CD-ROM images travel via kit staging at launch or live insert, never load_media.
		if !protocol.AdmitAtapiCdSize(media.Size) {
			return nil, protocol.CdImageRequestError()
		}
		return &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(nil)), mediaID: id, size: media.Size, unit: capability.Unit}, nil
	}
	opened, reader, err := store.OpenCoreMedia(ctx, id)
	if err != nil {
		return nil, mapCoreMediaError(err)
	}
	if opened != media {
		closeErr := (&coreEntryMedia{ReadCloser: reader}).Close()
		return nil, errors.Join(canonicalError(protocol.CodeInternal, nil), closeErr)
	}
	if capability.Interface == protocol.AtariStFloppyInterface() && media.Size != protocol.AtariStFloppyBytes {
		data, readErr := io.ReadAll(io.LimitReader(reader, media.Size+1))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || int64(len(data)) != media.Size || !corepackage.ValidAtariStBase(data, corepackage.DeclaresAtariStGeometry(descriptor)) {
			return nil, protocol.DiskMediaRequestError()
		}
		reader = io.NopCloser(bytes.NewReader(data))
	}
	size := media.Size
	if capability.Interface == protocol.C64TapeInterface() {
		tap, err := readC64Tape(reader, media.Size)
		if err != nil {
			return nil, err
		}
		reader = io.NopCloser(bytes.NewReader(tap))
	}
	if capability.Interface == protocol.SpectrumTapeInterface() {
		stream, err := spectrumCassetteStream(descriptor, "", reader, media.Size)
		if err != nil {
			return nil, err
		}
		reader, size = io.NopCloser(bytes.NewReader(stream)), int64(len(stream))
	}
	if capability.Interface == protocol.SpectrumDiskInterface() {
		// A launch disk carries the boot flag: the core boots it once it is in.
		image, err := spectrumDiskImage(reader, media.Size, protocol.SpectrumDiskSystems(descriptor), true)
		if err != nil {
			return nil, err
		}
		reader, size = io.NopCloser(bytes.NewReader(image)), int64(len(image))
	}
	// OpenCoreMedia returns a verified private snapshot, not a live SQL cursor.
	entryMedia := &coreEntryMedia{ReadCloser: reader, mediaID: id, size: size, stream: capability.Interface == protocol.MediaStreamInterface(), extension: protocol.MediaExtension(name), unit: capability.Unit}
	withBoot, err := withMisterBootROMs(descriptor, s.awaitMisterBootFiles(ctx, descriptor, entryMedia.extension), entryMedia)
	if err != nil {
		return nil, errors.Join(err, entryMedia.Close())
	}
	return withBoot, nil
}

func readC64Tape(reader io.ReadCloser, size int64) ([]byte, error) {
	data, readErr := io.ReadAll(io.LimitReader(reader, size+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || int64(len(data)) != size {
		return nil, errors.Join(canonicalError(protocol.CodeInternal, nil), readErr, closeErr)
	}
	if !protocol.ValidC64Tape(data) {
		return nil, protocol.C64TapeRequestError()
	}
	return data, nil
}

// spectrumCassetteStream reads a stored .tzx, .tap, .pzx or .csw image and
// converts it to the PZX stream fes.media.spectrum-tape 2.0 plays, or a .z80,
// .sna or .szx snapshot that descriptor runs to its restore stream. A tape or
// snapshot name decides which it is. Library media and inserts by digest have
// no name (""), and then the content decides: .tap has no signature, so a
// snapshot's bytes can tile as .tap blocks and a .tap can be the size of a
// snapshot. TZX, PZX and CSW signatures keep those images on the tape path
// before snapshot probing. A file with a ZXST signature is a snapshot, and
// another valid snapshot is taken as one unless every .tap block also passes
// the ROM loader's checksum. It closes reader.
func spectrumCassetteStream(descriptor corepackage.Descriptor, name string, reader io.ReadCloser, size int64) ([]byte, error) {
	data, readErr := io.ReadAll(io.LimitReader(reader, size+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || int64(len(data)) != size {
		return nil, errors.Join(canonicalError(protocol.CodeInternal, nil), readErr, closeErr)
	}
	snapshot := spectrumsnapshots.Admit(name)
	if name == "" {
		snapshot = bytes.HasPrefix(data, []byte("ZXST")) ||
			!spectrumtapes.HasSignature(data) && spectrumsnapshots.Recognize(data) && !spectrumtapes.CheckedTAP(data)
	}
	if snapshot {
		machine, stream, err := spectrumsnapshots.Convert(data)
		if err != nil {
			return nil, protocol.SnapshotConversionError(err)
		}
		if !protocol.SpectrumSnapshotRuns(descriptor, machine) {
			return nil, protocol.SnapshotConversionError(errors.New(snapshotMachineNames[machine] + " snapshots do not run on this package"))
		}
		return stream, nil
	}
	pzx, err := protocol.ConvertSpectrumTape(data, int(protocol.SpectrumTapeMaxBytes))
	if err != nil {
		return nil, protocol.CassetteConversionError(err)
	}
	return pzx, nil
}

// spectrumDiskImage reads a stored disk image written for one of the package's
// disk systems and converts it to the raw track image fes.media.spectrum-disk 1.0
// reads, flagged to boot when a launch inserts it. It closes reader.
func spectrumDiskImage(reader io.ReadCloser, size int64, systems []spectrumdisks.System, boot bool) ([]byte, error) {
	data, readErr := io.ReadAll(io.LimitReader(reader, size+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || int64(len(data)) != size {
		return nil, errors.Join(canonicalError(protocol.CodeInternal, nil), readErr, closeErr)
	}
	disk, err := spectrumdisks.Read(data)
	if err == nil && !slices.Contains(systems, disk.System) {
		err = spectrumdisks.ErrWrongSystem
	}
	if err != nil {
		return nil, protocol.SpectrumDiskConversionError(err)
	}
	image, err := spectrumdisks.Convert(data, disk.System, boot)
	if err != nil {
		return nil, protocol.SpectrumDiskConversionError(err)
	}
	return image, nil
}

var snapshotMachineNames = map[spectrumsnapshots.Machine]string{
	spectrumsnapshots.Machine48K: "48K", spectrumsnapshots.Machine128K: "128K", spectrumsnapshots.MachinePlus3: "+2A/+3",
}

func mapCoreMediaError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, catalog.ErrInvalidCoreMedia):
		return canonicalError(protocol.CodeBadRequest, nil)
	case errors.Is(err, catalog.ErrCoreMediaNotFound):
		return canonicalError(protocol.CodeROMNotFound, nil)
	case errors.Is(err, catalog.ErrCoreMediaInUse):
		return canonicalError(protocol.CodeBusy, nil)
	default:
		return mapCoreEntryError(err)
	}
}
