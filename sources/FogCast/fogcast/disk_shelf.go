package fogcast

import (
	"bytes"
	"context"
	"crypto/rand"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/atarist"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/pcdisk"
	"github.com/fes-system/fes/sources/software/protocol"
)

// What a new shelf disk holds.
const (
	ShelfContentsBlank   = "blank"
	ShelfContentsFreeDOS = "freedos"
)

// Shelf drives: the package media format a shelf's disks are, named by the
// writable floppy interface a core's package declares.
const (
	ShelfDriveC64     = "c64-d64"
	ShelfDriveAtariSt = "atari-st-floppy"
	ShelfDrivePcxt    = "pcxt-floppy"
)

// shelfFamily is one computer's shelf: one per core ID, so a disk is never
// offered to another computer (core screens decision 3). drive is the
// floppy its installed packages declare; unit is the drive its disks go in,
// which keys what a kit saves for them.
type shelfFamily struct {
	coreID string
	drive  string
	unit   uint8
	// image makes a new disk for an installed package of this core.
	image func(s *Service, ctx context.Context, descriptor corepackage.Descriptor, req ShelfNewDisk) ([]byte, error)
}

type shelfDriveSpec struct {
	unit  uint8
	image func(s *Service, ctx context.Context, descriptor corepackage.Descriptor, req ShelfNewDisk) ([]byte, error)
}

var shelfDrives = map[string]shelfDriveSpec{
	ShelfDriveC64:     {unit: protocol.C64DiskUnit, image: newC64ShelfImage},
	ShelfDriveAtariSt: {unit: protocol.AtariStFloppyUnit, image: newAtariStShelfImage},
	ShelfDrivePcxt:    {unit: protocol.PcxtFloppyUnit, image: newPcxtShelfImage},
}

// shelfDriveOf is the writable floppy a package declares, if any.
func shelfDriveOf(d corepackage.Descriptor) (string, bool) {
	switch {
	case d.Format == 3 && d.ROM != nil && d.ROM.Role == "firmware" && corepackage.DeclaresWritableC64Disk(d):
		return ShelfDriveC64, true
	case corepackage.ValidateWritableAtariStLibraryDiskPackage(d) == nil:
		return ShelfDriveAtariSt, true
	case pcxtWritableFloppyPackage(d):
		return ShelfDrivePcxt, true
	}
	return "", false
}

// shelfFamilyFor finds coreID's shelf from its installed packages: a core
// has a shelf when one of them declares a writable floppy the host can make
// disks for. Packages are read in package-ID order, so a core whose
// packages declare different floppies always gets the same one.
func (s *Service) shelfFamilyFor(ctx context.Context, coreID string) (shelfFamily, error) {
	if s.corePackages == nil {
		return shelfFamily{}, errShelfFamily
	}
	values, err := s.corePackages.List(ctx)
	if err != nil {
		return shelfFamily{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	sort.Slice(values, func(i, j int) bool { return values[i].PackageID < values[j].PackageID })
	for _, value := range values {
		if value.Descriptor.Core.ID != coreID {
			continue
		}
		if drive, ok := shelfDriveOf(value.Descriptor); ok {
			spec := shelfDrives[drive]
			return shelfFamily{coreID: coreID, drive: drive, unit: spec.unit, image: spec.image}, nil
		}
	}
	return shelfFamily{}, errShelfFamily
}

// What the kit holds for a shelf disk beside its imported image.
const (
	ShelfKeptNone    = "none"
	ShelfKeptChanges = "changes"
	ShelfKeptDamaged = "damaged"
	ShelfKeptUnknown = "unknown"
)

// ShelfDisk is one library disk on a family's shelf. Made is true
// for a disk a person made here, a new blank disk or a copy. KeptRevision
// names what the kit has saved for the disk, which a later change must
// still find. A kit saves a disk at Stop whether or not it was written to,
// so a disk can have a KeptRevision and Kept "none".
type ShelfDisk struct {
	GameID       string `json:"game_id"`
	Title        string `json:"title"`
	PackageID    string `json:"package_id"`
	MediaID      string `json:"media_id"`
	Size         int64  `json:"size"`
	Made         bool   `json:"made"`
	Kept         string `json:"kept"`
	KeptRevision string `json:"kept_revision,omitempty"`
	InDrive      bool   `json:"in_drive"`
}

// DiskShelf is the shelf as one kit sees it. Saved changes live on a
// kit, so KeptKnown is false when that kit could not be asked; the shelf
// then lists only the disks made here, each with Kept "unknown".
type DiskShelf struct {
	// Drive is the floppy the core's packages declare: ShelfDriveC64,
	// ShelfDriveAtariSt or ShelfDrivePcxt. It says what disks the shelf makes and takes.
	Drive     string      `json:"drive"`
	Target    string      `json:"target"`
	TargetID  string      `json:"target_id"`
	KeptKnown bool        `json:"kept_known"`
	Disks     []ShelfDisk `json:"disks"`
}

// ShelfNewDisk asks for a new disk on a shelf. Title is the disk's name in
// the library. A C64 disk is a 35-track D64, blank or a copy of Field Notes 64.
// An ST disk is blank, and zero geometry is the 720 KiB disk.
// A PC/XT disk is 360 KiB and takes no geometry; Contents is blank (the
// default) or freedos, a copy of the bundled FreeDOS boot disk.
type ShelfNewDisk struct {
	Title     string
	PackageID string
	Contents  string
	Tracks    int
	Heads     int
	Sectors   int
}

type mediaRecordClient interface {
	InspectMediaRecord(context.Context, protocol.MediaRecordIdentity) (protocol.MediaRecord, error)
	InspectMediaRecords(context.Context, []protocol.MediaRecordIdentity) ([]protocol.MediaRecord, error)
	ExportMediaRecord(context.Context, protocol.MediaRecordDiscard) ([]byte, error)
	DiscardMediaRecord(context.Context, protocol.MediaRecordDiscard) (protocol.MediaRecord, error)
}

type shelfDiskCatalog interface {
	MarkShelfDisk(context.Context, string) error
	ShelfDisks(context.Context, string) (map[string]struct{}, error)
}

type shelfKit struct {
	client   serviceClient
	records  mediaRecordClient
	target   string
	targetID string
}

var (
	errShelfDisk       = &protocol.APIError{Code: protocol.CodeBadRequest, Message: "that is not a disk on this shelf", Phase: "request"}
	errShelfFamily     = &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "that computer has no disk shelf", Phase: "request"}
	errShelfContents   = &protocol.APIError{Code: protocol.CodeBadRequest, Message: "that computer cannot make a disk like that", Phase: "request"}
	errShelfNoNotes    = &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "this host has no usable Field Notes 64 disk to copy", Phase: "admission"}
	errShelfNoFreeDOS  = &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "this host has no FreeDOS disk to copy", Phase: "admission"}
	errShelfName       = &protocol.APIError{Code: protocol.CodeBadRequest, Message: "a game or disk already has that name", Phase: "request"}
	errShelfKitRunning = &protocol.APIError{Code: protocol.CodeBusy, Message: "stop the running computer before discarding saved changes", Phase: "admission"}
	errShelfInDrive    = &protocol.APIError{Code: protocol.CodeBusy, Message: "the disk is in the drive; stop the computer first", Phase: "admission"}
	errShelfDamaged    = &protocol.APIError{Code: protocol.CodeIncompatibleData, Message: "the disk's saved changes are damaged and cannot be copied", Phase: "core_data"}
	errShelfChanged    = &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "the disk's saved changes are not the ones shown; refresh and retry", Phase: "core_data"}
	errShelfNotMade    = &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "only a disk made here can be renamed or deleted", Phase: "request"}
	errShelfNoChanges  = &protocol.APIError{Code: protocol.CodeStaleRevision, Message: "the disk has no saved changes", Phase: "core_data"}
)

// shelfKit resolves the kit whose saved changes this request is about: the
// session's target, or the selected one.
func (s *Service) shelfKit(ctx context.Context) (shelfKit, error) {
	if SessionTargetFromContext(ctx) != "" || s.protocolAdmissionEnabled() {
		if _, err := s.refreshTargetAdmission(ctx); err != nil {
			return shelfKit{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	client, ok := s.clientForSessionContextLocked(ctx)
	target := SessionTargetFromContext(ctx)
	if target == "" {
		target = s.selectedTarget
	}
	s.targetMu.RUnlock()
	if !ok {
		return shelfKit{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	records, ok := client.(mediaRecordClient)
	if !ok {
		return shelfKit{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	health, err := client.Health(ctx)
	if err != nil {
		return shelfKit{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return shelfKit{client: client, records: records, target: target, targetID: health.TargetID}, nil
}

func (f shelfFamily) identity(entry catalog.CoreEntry) protocol.MediaRecordIdentity {
	slot, _ := entry.Slot(f.unit)
	return protocol.MediaRecordIdentity{CoreID: entry.CoreID, GameID: entry.GameID, BaseMediaID: slot.MediaID, Unit: f.unit}
}

func shelfKept(record protocol.MediaRecord) (string, string) {
	switch record.State {
	case protocol.MediaRecordPresent:
		if record.Changed {
			return ShelfKeptChanges, record.Revision
		}
		// Saved at Stop without a write: the image is still the original.
		return ShelfKeptNone, record.Revision
	case protocol.MediaRecordCorrupt:
		return ShelfKeptDamaged, record.Revision
	}
	return ShelfKeptNone, ""
}

// shelfEntry is the disk a title keeps its saved changes on. A PC/XT title
// with no disk of its own starts from the bundled FreeDOS disk and keeps what
// is written to it under that image, so the shelf treats the title as a game
// disk with that image: listed once it has changes, copied and taken back to
// the original like one, never renamed or deleted (Deano, 21 November 2026).
func (s *Service) shelfEntry(drive string, entry catalog.CoreEntry) catalog.CoreEntry {
	if drive != ShelfDrivePcxt || entry.HasMedia() {
		return entry
	}
	if boot, ok := s.bundledDisk(entry.CoreID); ok && boot.Size == protocol.PcxtFloppyBytes {
		entry.Media = []catalog.SlotMedia{{Unit: protocol.PcxtFloppyUnit, Role: protocol.DiskRole, MediaID: boot.MediaID}}
	}
	return entry
}

func (f shelfFamily) holds(entry catalog.CoreEntry) bool {
	slot, ok := entry.Slot(f.unit)
	return entry.CoreID == f.coreID && ok && slot.Role == protocol.DiskRole && slot.MediaID != ""
}

// hostPlaysGame reports a game this host has launched or is launching.
func (s *Service) hostPlaysGame(gameID string) bool {
	s.executionMu.Lock()
	defer s.executionMu.Unlock()
	if s.activeGameID == gameID {
		return true
	}
	for _, play := range s.plays {
		if play.gameID == gameID {
			return true
		}
	}
	return false
}

// statusHoldsDisk reports a disk the kit has in a drive: the game it
// launched, or a library disk inserted into a running session, which binds
// the drive to that disk's game whatever the session's game is.
func statusHoldsDisk(status protocol.Status, gameID string) bool {
	if status.GameID != nil && *status.GameID == gameID {
		return true
	}
	if status.CorePackage == nil {
		return false
	}
	for _, unit := range status.CorePackage.MediaUnits {
		if unit.Persistence != nil && unit.Persistence.GameID == gameID {
			return true
		}
	}
	return false
}

// DiskShelf lists one family's disks made here and its game disks with
// saved changes. It changes nothing. The kit is asked under lifecycle admission,
// like every other target read; when a launch or stop holds admission
// beyond the request timeout, the shelf answers with saved changes unknown.
func (s *Service) DiskShelf(parent context.Context, coreID string) (DiskShelf, error) {
	family, err := s.shelfFamilyFor(parent, coreID)
	if err != nil {
		return DiskShelf{}, err
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	wait, stopWaiting := serviceTimeout(ctx, max(s.requestTimeout, time.Second))
	release, admitErr := s.acquireLifecycle(wait)
	stopWaiting()
	if admitErr == nil {
		defer release()
	}
	marks, ok := s.catalog.(shelfDiskCatalog)
	if !ok {
		return DiskShelf{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	all, err := s.CoreEntries(ctx)
	if err != nil {
		return DiskShelf{}, err
	}
	made, err := marks.ShelfDisks(ctx, family.coreID)
	if err != nil {
		return DiskShelf{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	var entries []catalog.CoreEntry
	for _, entry := range all {
		if entry = s.shelfEntry(family.drive, entry); family.holds(entry) {
			entries = append(entries, entry)
		}
	}
	shelf := DiskShelf{Drive: family.drive, Disks: []ShelfDisk{}}
	records := map[string]protocol.MediaRecord{}
	var running protocol.Status
	if kit, err := s.shelfKit(ctx); admitErr == nil && err == nil {
		shelf.Target, shelf.TargetID, shelf.KeptKnown = kit.target, kit.targetID, true
		var ids []protocol.MediaRecordIdentity
		for _, entry := range entries {
			if id := family.identity(entry); id.Valid() {
				ids = append(ids, id)
			}
		}
		for start := 0; start < len(ids) && shelf.KeptKnown; start += protocol.MaxMediaRecordBatch {
			batch := ids[start:min(len(ids), start+protocol.MaxMediaRecordBatch)]
			got, err := kit.records.InspectMediaRecords(ctx, batch)
			if err != nil || len(got) != len(batch) {
				shelf.KeptKnown = false
				break
			}
			for i, record := range got {
				records[batch[i].GameID] = record
			}
		}
		// A status the kit cannot give leaves only this host's own plays.
		running, _ = kit.client.Status(ctx)
	}
	for _, entry := range entries {
		_, isMade := made[entry.GameID]
		slot, _ := entry.Slot(family.unit)
		disk := ShelfDisk{
			GameID: entry.GameID, Title: entry.Title, PackageID: entry.PackageID, MediaID: slot.MediaID,
			Made: isMade, Kept: ShelfKeptUnknown,
			InDrive: s.hostPlaysGame(entry.GameID) || statusHoldsDisk(running, entry.GameID),
		}
		if shelf.KeptKnown {
			disk.Kept, disk.KeptRevision = shelfKept(records[entry.GameID])
		}
		if !isMade && disk.Kept != ShelfKeptChanges && disk.Kept != ShelfKeptDamaged {
			continue
		}
		media, err := s.CoreMedia(ctx, slot.MediaID)
		if err != nil {
			return DiskShelf{}, err
		}
		disk.Size = media.Size
		shelf.Disks = append(shelf.Disks, disk)
	}
	sort.SliceStable(shelf.Disks, func(i, j int) bool {
		a, b := strings.ToLower(shelf.Disks[i].Title), strings.ToLower(shelf.Disks[j].Title)
		if a != b {
			return a < b
		}
		return shelf.Disks[i].GameID < shelf.Disks[j].GameID
	})
	return shelf, nil
}

// Use the printable subset shared by PETSCII and FAT. The 1541 accepts
// sixteen label bytes, GEMDOS and DOS accept eleven.
func shelfVolumeLabel(title string, width int) string {
	var label strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(title)) {
		if label.Len() == width {
			break
		}
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == ' ' || r == '-' {
			label.WriteRune(r)
		}
	}
	if name := strings.TrimSpace(label.String()); name != "" {
		return name
	}
	return "DISK"
}

func atariStBlankSizeError(descriptor corepackage.Descriptor, size int64) error {
	if err := corepackage.ValidateWritableAtariStLibraryDiskPackage(descriptor); err != nil {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	for _, declared := range protocol.DeclaredCoreMediaCapabilities(descriptor) {
		if declared.Role == protocol.DiskRole && declared.Format == "atari-st-floppy" {
			if size < declared.MinBytes || size > declared.MaxBytes || !protocol.AdmitAtariStFloppySize(size) {
				return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "blank ST disk geometry is outside this package", Phase: "request"}
			}
			return nil
		}
	}
	return canonicalError(protocol.CodeUnsupportedOperation, nil)
}

// shelfNameFree refuses a name another title of this core already has, so
// the caller gets a plain reason instead of a selection conflict.
func (s *Service) shelfNameFree(ctx context.Context, coreID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 120 {
		return canonicalError(protocol.CodeBadRequest, nil)
	}
	entries, err := s.CoreEntries(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.CoreID == coreID && entry.Title == title {
			return errShelfName
		}
	}
	return nil
}

func shelfSlots(mediaID string) []catalog.SlotMedia {
	return []catalog.SlotMedia{{Unit: 0, Role: protocol.DiskRole, MediaID: mediaID}}
}

// Caller holds lifecycle admission.
func (s *Service) addShelfDiskLocked(ctx context.Context, title, packageID string, inputs coreEntryInputs) (catalog.CoreEntry, error) {
	marks, ok := s.catalog.(shelfDiskCatalog)
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	entry, err := s.writeCoreEntryLocked(ctx, "", title, "", packageID, inputs, false, nil)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	// The entry is written, so finish the pair even if the caller has gone;
	// an unmarked disk would show as a game and could not be managed here.
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := marks.MarkShelfDisk(markCtx, entry.GameID); err != nil {
		if dropErr := s.dropNewShelfDiskLocked(markCtx, entry.GameID); dropErr != nil {
			return catalog.CoreEntry{}, dropErr
		}
		return catalog.CoreEntry{}, mapCoreEntryError(err)
	}
	return entry, nil
}

// dropNewShelfDiskLocked takes back a disk this operation has just added.
// The caller holds lifecycle admission, so no kit can have started it;
// the usual removal checks would refuse while any kit runs.
func (s *Service) dropNewShelfDiskLocked(ctx context.Context, gameID string) error {
	store, ok := s.catalog.(removableCoreEntryCatalog)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
		if err := store.RemoveCoreEntry(ctx, gameID); err != nil {
			return mapCoreEntryError(err)
		}
		if err := m.RemoveGameReferences(ctx, gameID); err != nil {
			return canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		return nil
	})
}

// NewShelfDisk makes a new disk and puts it on coreID's shelf under its
// name. Each disk gets its own serial number, so it is its own library
// medium and never meets another disk's saved changes.
func (s *Service) NewShelfDisk(parent context.Context, coreID string, req ShelfNewDisk) (ShelfDisk, error) {
	family, err := s.shelfFamilyFor(parent, coreID)
	if err != nil {
		return ShelfDisk{}, err
	}
	if protocol.ValidateDigest(req.PackageID) != nil {
		return ShelfDisk{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	inspection, err := s.installedCoreInspection(ctx, req.PackageID)
	if err != nil {
		return ShelfDisk{}, err
	}
	if inspection.Descriptor.Core.ID != family.coreID {
		return ShelfDisk{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	image, err := family.image(s, ctx, inspection.Descriptor, req)
	if err != nil {
		return ShelfDisk{}, err
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return ShelfDisk{}, err
	}
	defer release()
	if err := s.shelfNameFree(ctx, family.coreID, req.Title); err != nil {
		return ShelfDisk{}, err
	}
	entry, err := s.addShelfDiskLocked(ctx, req.Title, req.PackageID, coreEntryInputs{newDisk: image})
	if err != nil {
		return ShelfDisk{}, err
	}
	slot, _ := entry.Slot(family.unit)
	return ShelfDisk{
		GameID: entry.GameID, Title: entry.Title, PackageID: entry.PackageID, MediaID: slot.MediaID,
		Size: int64(len(image)), Made: true, Kept: ShelfKeptNone,
	}, nil
}

// newC64ShelfImage gives a blank disk or a private copy of Field Notes 64
// its own label and disk ID. No user disk is ever a template.
func newC64ShelfImage(s *Service, ctx context.Context, d corepackage.Descriptor, req ShelfNewDisk) ([]byte, error) {
	if drive, ok := shelfDriveOf(d); !ok || drive != ShelfDriveC64 {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if req.Tracks != 0 || req.Heads != 0 || req.Sectors != 0 {
		return nil, errShelfContents
	}
	var image []byte
	switch req.Contents {
	case "", ShelfContentsBlank:
		image = blankC64Disk()
	case protocol.FieldNotes64:
		disk, ok := s.bundledDisk(d.Core.ID)
		if !ok || !disk.IsFieldNotes64() {
			return nil, errShelfNoNotes
		}
		image, ok = s.bundledDiskImage(ctx, disk)
		if !ok || !isNotebookDisk(image) {
			return nil, errShelfNoNotes
		}
	default:
		return nil, errShelfContents
	}
	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, canonicalError(protocol.CodeInternal, err)
	}
	labelC64Disk(image, req.Title, id)
	return image, nil
}

func labelC64Disk(image []byte, title string, id [2]byte) {
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	bam := image[c64BAM:]
	for i := 144; i < 160; i++ {
		bam[i] = 0xa0
	}
	copy(bam[144:160], shelfVolumeLabel(title, 16))
	first, last := digits[int(id[0])%len(digits)], int(id[1])%len(digits)
	// A notebook can keep its template's label, but needs a distinct disk ID.
	if first == bam[162] && digits[last] == bam[163] {
		last = (last + 1) % len(digits)
	}
	bam[162], bam[163] = first, digits[last]
}

const c64BAM = 17 * 21 * 256 // track 18 sector 0

// The signed template has a standard BAM pointing to 18/1 and NOTES as
// its first closed PRG. Check the layout before replacing the volume label.
func isNotebookDisk(image []byte) bool {
	if int64(len(image)) != protocol.C64DiskBytes {
		return false
	}
	bam, directory := image[c64BAM:c64BAM+256], image[c64BAM+256:c64BAM+512]
	return bytes.Equal(bam[:4], []byte{18, 1, 'A', 0}) &&
		directory[2] == 0x82 && directory[3] != 0 &&
		bytes.Equal(directory[5:21], append([]byte("NOTES"), bytes.Repeat([]byte{0xa0}, 11)...))
}

// A blank 1541 volume reserves the BAM and an empty directory in 18/1.
// Keep the rest of track 18 free for directory growth.
func blankC64Disk() []byte {
	image := make([]byte, protocol.C64DiskBytes)
	bam := image[c64BAM:]
	copy(bam, []byte{18, 1, 'A', 0})
	for track := 1; track <= 35; track++ {
		sectors := 17
		switch {
		case track <= 17:
			sectors = 21
		case track <= 24:
			sectors = 19
		case track <= 30:
			sectors = 18
		}
		entry := bam[track*4:][:4]
		for sector := 0; sector < sectors; sector++ {
			if track == 18 && sector < 2 {
				continue
			}
			entry[0]++
			entry[1+sector/8] |= 1 << (sector % 8)
		}
	}
	for i := 160; i < 171; i++ {
		bam[i] = 0xa0
	}
	copy(bam[165:], "2A")
	bam[257] = 0xff
	return image
}

// newAtariStShelfImage formats a blank ST disk at the requested geometry.
func newAtariStShelfImage(_ *Service, _ context.Context, descriptor corepackage.Descriptor, req ShelfNewDisk) ([]byte, error) {
	if req.Contents != "" && req.Contents != ShelfContentsBlank {
		return nil, errShelfContents
	}
	var serial [3]byte
	if _, err := rand.Read(serial[:]); err != nil {
		return nil, canonicalError(protocol.CodeInternal, err)
	}
	disk, err := atarist.FormatSerial(shelfVolumeLabel(req.Title, 11), req.Tracks, req.Heads, req.Sectors, serial)
	if err != nil {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "blank ST disk geometry is invalid", Phase: "request"}
	}
	if err := atariStBlankSizeError(descriptor, int64(len(disk.Bytes))); err != nil {
		return nil, err
	}
	return disk.Bytes, nil
}

// newPcxtShelfImage makes a 360 KiB PC/XT disk: blank, or a copy of the
// bundled FreeDOS boot disk under the new disk's own label and serial.
func newPcxtShelfImage(s *Service, ctx context.Context, descriptor corepackage.Descriptor, req ShelfNewDisk) ([]byte, error) {
	if req.Tracks != 0 || req.Heads != 0 || req.Sectors != 0 {
		return nil, errShelfContents
	}
	if !pcxtWritableFloppyPackage(descriptor) {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	var serial [4]byte
	if _, err := rand.Read(serial[:]); err != nil {
		return nil, canonicalError(protocol.CodeInternal, err)
	}
	label := shelfVolumeLabel(req.Title, 11)
	if req.Contents == "" || req.Contents == ShelfContentsBlank {
		return pcdisk.Blank(label, serial)
	}
	if req.Contents != ShelfContentsFreeDOS {
		return nil, errShelfContents
	}
	disk, ok := s.bundledDisk(descriptor.Core.ID)
	if !ok {
		return nil, errShelfNoFreeDOS
	}
	boot, ok := s.bundledDiskImage(ctx, disk)
	if !ok {
		return nil, errShelfNoFreeDOS
	}
	image, err := pcdisk.Named(boot, label, serial)
	if err != nil {
		return nil, errShelfNoFreeDOS
	}
	return image, nil
}

// shelfDisk is one disk and what its kit holds for it, read under
// lifecycle admission so no launch of this host moves it meanwhile.
