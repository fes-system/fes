package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/amigatracks"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

// maxLocalCartridgeBytes bounds source and prepared cartridge bytes when the
// kit host imports a local cartridge into its library.
const maxLocalCartridgeBytes = 8 << 20

// KitHostEntryFrom is KitHostEntry on the first of packageIDs that can start
// the game. The launcher lists the installed cores that play the game's system,
// with the player's choice first; only the host knows which of them take the
// game's file. When none does, the first says why. With anyCopy the player
// chose the game and not a file: a core that can't start gameID may start
// another copy of it, and a copy that can't be prepared gives way to the next
// copy and then to the next core. What is known to fail on a core (hidesOn)
// is tried last. When all fail, the first says why. model is the one the game
// starts on, unless its file needs another.
func (s *Service) KitHostEntryFrom(ctx context.Context, packageIDs []string, gameID string, anyCopy bool, model protocol.KitHostModel) (catalog.CoreEntry, error) {
	if len(packageIDs) == 0 {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	type start struct {
		packageID, gameID string
		fails             bool // it is known not to work
	}
	var starts []start
	if (len(packageIDs) > 1 || anyCopy) && gameID != "" {
		game, err := s.Game(ctx, gameID)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		copies := []catalog.Game{game}
		if anyCopy {
			copies = s.gameCopies(ctx, game)
		}
		for _, id := range packageIDs {
			// A package that can't be read must not stop the others.
			pkg, err := s.installedCoreInspection(ctx, id)
			if err != nil {
				continue
			}
			hides, err := s.hidesOn(ctx, pkg.Descriptor.Core.ID)
			if err != nil {
				return catalog.CoreEntry{}, err
			}
			for _, file := range copies {
				if takesFolderGame(pkg.Descriptor, file) {
					starts = append(starts, start{id, file.ID, hides.why(file) != ""})
				}
			}
		}
		// What is known to fail comes after all that may work.
		slices.SortStableFunc(starts, func(a, b start) int {
			switch {
			case a.fails == b.fails:
				return 0
			case b.fails:
				return -1
			}
			return 1
		})
		if len(starts) > 1 && !anyCopy {
			starts = starts[:1]
		}
	}
	if len(starts) == 0 {
		starts = []start{{packageID: packageIDs[0], gameID: gameID}}
	}
	var firstErr error
	for _, try := range starts {
		entry, err := s.kitHostEntry(ctx, try.packageID, try.gameID, "", model)
		if err == nil {
			return entry, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return catalog.CoreEntry{}, firstErr
}

// gameCopies is game and the other files of its system that hold the same
// game, best first. WHDLoad packages come last: they need more from the BIOS
// folder than a disk does. A disc stays as it is, because the launcher has
// copied that one to the kit.
func (s *Service) gameCopies(ctx context.Context, game catalog.Game) []catalog.Game {
	copies := []catalog.Game{game}
	lister, ok := s.catalog.(interface {
		GameCopies(context.Context, protocol.System, string, []string) ([]catalog.Game, error)
	})
	if !ok || game.GameKey == "" || game.System == protocol.AmigaCD32Platform {
		return copies
	}
	others, err := lister.GameCopies(ctx, game.System, game.GameKey, s.currentPreferredRegions())
	if err != nil {
		return copies // the chosen file can still start
	}
	for _, other := range others {
		if other.ID != game.ID {
			copies = append(copies, other)
		}
	}
	var disks, packages []catalog.Game
	for _, file := range copies {
		if isWHDLoadGame(file) {
			packages = append(packages, file)
		} else {
			disks = append(disks, file)
		}
	}
	return append(disks, packages...)
}

// folderGameExtension is the type of a scanned game's file, in lower case and
// without the dot: of the file inside for a ZIP.
func folderGameExtension(game catalog.Game) string {
	return strings.ToLower(strings.TrimPrefix(path.Ext(game.FileName()), "."))
}

func isWHDLoadGame(game catalog.Game) bool {
	return game.System == amigaSystem && isWHDLoadPackage(folderGameExtension(game))
}

// takesFolderGame reports whether the package takes the kind of file that a
// scanned game is.
func takesFolderGame(descriptor corepackage.Descriptor, game catalog.Game) bool {
	if game.System == protocol.AmigaCD32Platform {
		return protocol.StartsFromCD(descriptor)
	}
	if corepackage.TakesCartridge(descriptor) {
		return true
	}
	if isWHDLoadGame(game) {
		return runsWHDLoad(descriptor)
	}
	_, ok := protocol.FolderMediaFor(descriptor, folderGameExtension(game))
	return ok
}

// KitHostEntry resolves a kit-local package and an optional scanned cartridge
// for it into a durable host entry. The caller supplies identities, never file
// paths, and picks the package: the launcher knows which installed core plays
// the cartridge's system from the catalog.
func (s *Service) KitHostEntry(ctx context.Context, packageID, gameID string) (catalog.CoreEntry, error) {
	return s.kitHostEntry(ctx, packageID, gameID, "", protocol.KitHostModel{})
}

// KitHostMachine is KitHostEntry for the computer on its own, with nothing in
// its drives. system is the one the launcher's catalog gives the core, whose
// BIOS folders hold firmware that FES doesn't bring itself; it may be empty.
// model is the one of a family core to start.
func (s *Service) KitHostMachine(ctx context.Context, packageID string, system protocol.System, model protocol.KitHostModel) (catalog.CoreEntry, error) {
	return s.kitHostEntry(ctx, packageID, "", system, model)
}

// kitHostEntry takes a game's own system over system. Each model has an entry
// of its own, and with it its own saves.
func (s *Service) kitHostEntry(ctx context.Context, packageID, gameID string, system protocol.System, model protocol.KitHostModel) (catalog.CoreEntry, error) {
	if !s.kitHost || !model.Valid() || protocol.ValidateDigest(packageID) != nil || (gameID != "" && protocol.ValidateGameID(gameID) != nil) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	s.kitHostEntryMu.Lock()
	defer s.kitHostEntryMu.Unlock()
	if err := ctx.Err(); err != nil {
		return catalog.CoreEntry{}, err
	}
	cores, err := s.KitHostCores(ctx)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	pkg, err := s.installedCoreInspection(ctx, packageID)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	if pkg.Descriptor.Core.ID == "" || pkg.Descriptor.Core.ID == "fes.menu" || (model.Value != 0 && !protocol.DeclaresMachineModel(pkg.Descriptor)) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	selected := false
	for _, core := range cores {
		if core.CoreID == pkg.Descriptor.Core.ID && core.PackageID == packageID && core.Block != "Hardware unavailable" {
			selected = true
			break
		}
	}
	if !selected {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeStaleRevision, nil)
	}
	title := pkg.Descriptor.Core.Name
	role, mediaID, mediaName, romID := "", "", "", ""
	unit := uint8(0)
	var more []catalog.SetMedia // the other disks of its set
	disc := false
	if gameID != "" {
		game, err := s.Game(ctx, gameID)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		if disc = game.System == protocol.AmigaCD32Platform; disc {
			// The disc stays in its folder: the kit gets a copy ahead of the
			// launch, and the launch finds the disc by the entry's source.
			if !protocol.StartsFromCD(pkg.Descriptor) || !game.RootOnline || game.State != catalog.SourceStateAvailable {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
			}
			title, system = game.Title, game.System
		}
	}
	if gameID != "" && !disc {
		cartridge := corepackage.TakesCartridge(pkg.Descriptor)
		limit := int64(maxLocalCartridgeBytes)
		if !cartridge {
			// A tape or disk may be larger than any cartridge: bound it by
			// the package's largest folder medium, and by its own unit below.
			limit = 0
			for _, medium := range protocol.FolderMedia(pkg.Descriptor) {
				limit = max(limit, medium.MaxBytes)
				if slices.Contains(medium.Extensions, ".ipf") {
					limit = max(limit, protocol.IpfMaxBytes)
				}
			}
			if startsWHDLoad(pkg.Descriptor) {
				limit = max(limit, romsource.MaxPackageBytes)
			}
			if limit == 0 {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
			}
		}
		game, err := s.Game(ctx, gameID)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		if game.System == catalog.CorePlatform || (game.Kind != catalog.SourceKindRaw && game.Kind != catalog.SourceKindZIP) || !game.RootOnline || game.State != catalog.SourceStateAvailable {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		if err := folderDiskSizeError(pkg.Descriptor, game); err != nil {
			return catalog.CoreEntry{}, err
		}
		zipLimit := limit
		if !cartridge {
			zipLimit *= catalog.MaxCoreEntryDisks // a zip may hold a set
		}
		if game.Fingerprint.SourceSize < 1 || (game.Kind == catalog.SourceKindRaw && game.Fingerprint.SourceSize > limit) ||
			(game.Kind == catalog.SourceKindZIP && (game.Fingerprint.SourceSize > zipLimit || game.Fingerprint.ZIPSize < 1 || game.Fingerprint.ZIPSize > limit)) {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		root, game, ok := s.gameSource(game)
		if !ok {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeROMNotFound, nil)
		}
		prepared, err := s.preparer.Prepare(ctx, root, game)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		defer prepared.Remove()
		if prepared.Content.Size < 1 || prepared.Content.Size > limit {
			return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		packaged := !cartridge && startsWHDLoad(pkg.Descriptor) && isWHDLoadPackage(prepared.Content.Extension)
		var media catalog.CoreMedia
		if packaged {
			media, err = s.importWHDLoadGame(ctx, prepared, game.System, pkg.Descriptor)
		} else {
			media, err = s.importPrepared(ctx, prepared, pkg.Descriptor)
		}
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		title, mediaID, system = game.Title, media.MediaID, game.System
		if packaged {
			role, unit = protocol.HardDiskRole, protocol.AtaDiskUnit
		} else if !cartridge {
			// A tape goes in the package's tape unit and a disk in its first
			// disk drive, under its file name, which picks the model that
			// loads it (a ZX80 .o).
			medium, ok := protocol.FolderMediaFor(pkg.Descriptor, prepared.Content.Extension)
			if !ok && strings.EqualFold(prepared.Content.Extension, "ipf") {
				return catalog.CoreEntry{}, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true,
					Message: "This version of the Amiga can't play IPF disks. Update it in Get More."}
			}
			if !ok || !folderMediumTakes(pkg.Descriptor, medium, prepared.Content.Extension, prepared.Content.Size, media.Size) {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
			}
			role, unit = medium.Role, *medium.Unit
			extension := prepared.Content.Extension
			if role == protocol.DiskRole && strings.EqualFold(extension, "ipf") {
				extension = "st" // what the library keeps of it
			}
			mediaName = cartridgeFileName(game, extension, role)
			disks, err := s.preparer.Disks(root, game)
			if err != nil {
				return catalog.CoreEntry{}, err
			}
			if len(disks) > 1 {
				mediaName = zipDiskName(disks[0], role)
				if more, err = s.importMoreDisks(ctx, root, disks[1:], mediaID, pkg.Descriptor, medium); err != nil {
					return catalog.CoreEntry{}, err
				}
			}
		} else if req := pkg.Descriptor.ROM; req != nil && req.Role == "cartridge" {
			if req.SourceSize != prepared.Content.Size {
				return catalog.CoreEntry{}, romAdmissionError()
			}
			romID = req.ID
		} else {
			role, ok = cartridgeSlotRole(pkg.Descriptor, prepared.Content.Extension)
			if !ok {
				return catalog.CoreEntry{}, canonicalError(protocol.CodeBadRequest, nil)
			}
			mediaName = cartridgeFileName(game, prepared.Content.Extension, "blob")
		}
	}
	title = kitHostEntryTitle(title, pkg.Descriptor.Core.ID, model.Name)
	entryMediaID := mediaID
	if romID != "" {
		entryMediaID = ""
	}
	// Provenance distinguishes generated entries from independently configured
	// entries with the same visible title. Never rewrite a user's selection.
	store, ok := s.catalog.(interface {
		KitHostEntry(context.Context, string) (catalog.CoreEntry, bool, error)
		ForgetKitHostEntry(context.Context, string, string) error
		NameKitHostEntryMedia(context.Context, string, string, string) (catalog.CoreEntry, error)
		AllCoreEntries(context.Context) ([]catalog.CoreEntry, error)
	})
	if !ok {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	source := packageID + "\x00" + gameID + "\x00" + mediaID
	for _, disk := range more {
		source += "\x00" + disk.MediaID
	}
	if model.Value != 0 {
		source += fmt.Sprintf("\x00model=%d", model.Value)
	}
	digest := sha256.Sum256([]byte(source))
	identity := fmt.Sprintf("%x", digest)
	entry, found, err := store.KitHostEntry(ctx, identity)
	if err != nil {
		return catalog.CoreEntry{}, err
	}
	var entryMedia []catalog.SlotMedia
	if entryMediaID != "" {
		entryMedia = []catalog.SlotMedia{{Unit: unit, Role: role, MediaID: entryMediaID, Name: mediaName, More: more}}
	}
	if found {
		matches := entry.CoreID == pkg.Descriptor.Core.ID && entry.PackageID == packageID && sameSlotMediaSelection(entry.Media, entryMedia) && !entry.FirmwareRequired
		if matches && pkg.Descriptor.ROM != nil {
			binding, err := s.CoreEntryROM(ctx, entry.GameID, pkg.Descriptor.ROM.ID)
			if err != nil {
				return catalog.CoreEntry{}, err
			}
			switch {
			case romID != "":
				matches = binding.PackageID == packageID && binding.ROMID == romID && binding.MediaID == mediaID
			case pkg.Descriptor.ROM.Role == protocol.FirmwareRole:
				// Firmware the person gave the machine completes the entry; it
				// is not another game. Launch checks it fits the package.
				matches = true
			default:
				matches = binding.MediaID == "" || binding.BundledDefault
			}
		}
		if matches && mediaName != "" && entry.Media[0].Name != mediaName {
			// Older kit software kept no name. The game keeps its entry, and
			// with it its saves.
			if entry, err = store.NameKitHostEntryMedia(ctx, identity, entry.GameID, mediaName); err != nil {
				return catalog.CoreEntry{}, err
			}
		}
		if matches {
			return entry, s.completeKitHostEntry(ctx, entry, pkg.Descriptor, system, model)
		}
		// The user changed this entry. Keep it, and retire only our own
		// mapping before preparing a separate entry for the old identity.
		if err := store.ForgetKitHostEntry(ctx, identity, entry.GameID); err != nil {
			return catalog.CoreEntry{}, err
		}
	}
	retainedTitle := func(title string) (bool, error) {
		retained, ok := s.catalog.(interface {
			ResolveCoreEntryID(context.Context, string, string, string) (string, error)
			RetainedCoreEntry(context.Context, string) (bool, error)
		})
		if !ok {
			return false, nil
		}
		id, err := retained.ResolveCoreEntryID(ctx, title, pkg.Descriptor.Core.ID, packageID)
		if errors.Is(err, catalog.ErrCoreEntryConflict) {
			return true, nil
		}
		if err != nil {
			return false, mapCoreEntryError(err)
		}
		return retained.RetainedCoreEntry(ctx, id)
	}
	for number := 1; number <= 10000; number++ {
		candidateTitle := title
		if number > 1 {
			candidateTitle = fmt.Sprintf("%s (%d)", title, number)
		}
		reserved, err := retainedTitle(candidateTitle)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		if reserved {
			continue
		}
		entries, err := store.AllCoreEntries(ctx)
		if err != nil {
			return catalog.CoreEntry{}, err
		}
		occupied := false
		for _, row := range entries {
			if row.CoreID == pkg.Descriptor.Core.ID && row.Title == candidateTitle {
				occupied = true
				break
			}
		}
		if occupied {
			continue
		}
		kit := &catalog.KitHostEntryIdentity{Identity: identity, SourceGameID: gameID, FolderDisc: disc}
		if romID != "" {
			kit.ROMID = romID
			kit.ROMMediaID = mediaID
			kit.ROMSourceSize = pkg.Descriptor.ROM.SourceSize
		}
		entry, err = s.writeCoreEntry(ctx, "", candidateTitle, "", packageID, entryMedia, "", false, kit)
		if err != nil {
			reserved, retainedErr := retainedTitle(candidateTitle)
			if retainedErr != nil {
				return catalog.CoreEntry{}, retainedErr
			}
			if reserved {
				continue
			}
			// A concurrent user create may have taken the name.
			current, listErr := store.AllCoreEntries(ctx)
			if listErr != nil {
				return catalog.CoreEntry{}, err
			}
			collision := false
			for _, row := range current {
				if row.CoreID == pkg.Descriptor.Core.ID && row.Title == candidateTitle {
					collision = true
					break
				}
			}
			if collision {
				continue
			}
			return catalog.CoreEntry{}, err
		}

		return entry, s.completeKitHostEntry(ctx, entry, pkg.Descriptor, system, model)
	}
	return catalog.CoreEntry{}, canonicalError(protocol.CodeStaleRevision, nil)
}

// completeKitHostEntry gives an entry its firmware and its model.
func (s *Service) completeKitHostEntry(ctx context.Context, entry catalog.CoreEntry, descriptor corepackage.Descriptor, system protocol.System, model protocol.KitHostModel) error {
	if err := s.kitHostFolderFirmware(ctx, entry, descriptor, system); err != nil {
		return err
	}
	return s.kitHostModel(ctx, entry, descriptor, model)
}

// kitHostModel saves the model an entry starts with on the kit: the one asked
// for, or the one its file needs. Unlike a change in Core settings this is not
// the player's edit, so the entry stays the host's own and the next start of
// the same game finds it again.
func (s *Service) kitHostModel(parent context.Context, entry catalog.CoreEntry, descriptor corepackage.Descriptor, model protocol.KitHostModel) error {
	if !protocol.DeclaresMachineModel(descriptor) {
		return nil
	}
	want := model.Value
	if needed := s.modelForMedia(parent, entry, descriptor); needed != nil {
		want = needed(want)
	}
	if want == 0 {
		return nil // what the kit starts a new entry with
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return err
	}
	defer release()
	if s.chosenModelROM(ctx, entry, want) != nil {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true,
			Message: "This model needs a ROM that doesn't come with FES."}
	}
	saved, err := s.inspectInstalledCoreData(ctx, entry.PackageID, entry.GameID, nil)
	if err != nil {
		return err
	}
	if saved.MachineModel == nil {
		return canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	if saved.MachineModel.Model == want {
		return nil
	}
	settings := *saved.MachineModel
	settings.Model = want
	_, err = s.inspectInstalledCoreData(ctx, entry.PackageID, entry.GameID, &protocol.CoreSettingsUpdate{
		ExpectedPackageID: entry.PackageID, ExpectedRevision: saved.Revision, MachineModel: &settings,
	})
	return err
}

// importMoreDisks stores the disks of a zipped set after its first, whose ID
// is first. Equal disks, such as blank ones for saves, are one in the library,
// and a set holds each once.
func (s *Service) importMoreDisks(ctx context.Context, root catalog.Root, disks []catalog.Game, first string, descriptor corepackage.Descriptor, medium protocol.CoreMediaCapability) ([]catalog.SetMedia, error) {
	var more []catalog.SetMedia
	for _, disk := range disks {
		prepared, err := s.preparer.Prepare(ctx, root, disk)
		if err != nil {
			return nil, err
		}
		media, err := s.importPrepared(ctx, prepared, descriptor)
		if err := errors.Join(err, prepared.Remove()); err != nil {
			return nil, err
		}
		if !folderMediumTakes(descriptor, medium, path.Ext(disk.Fingerprint.ZIPMember), disk.Fingerprint.ZIPSize, media.Size) {
			return nil, canonicalError(protocol.CodeBadRequest, nil)
		}
		if media.MediaID != first && !slices.Contains(catalog.SetMediaIDs(more), media.MediaID) {
			more = append(more, catalog.SetMedia{MediaID: media.MediaID, MediaName: zipDiskName(disk, medium.Role)})
		}
	}
	return more, nil
}

// folderMediumTakes reports whether medium of a package takes a file from a
// games folder. size is the file's and stored that of what the library keeps.
func folderMediumTakes(descriptor corepackage.Descriptor, medium protocol.CoreMediaCapability, extension string, size, stored int64) bool {
	if medium.Role == protocol.FloppyRole {
		return protocol.AdmitPcFloppyFile(*medium.Unit, "disk."+strings.TrimPrefix(extension, "."), size, protocol.DeclaredFloppyDisks(descriptor))
	}
	if medium.Interface == protocol.AtariStFloppyInterface() {
		return corepackage.AdmitsAtariStDisk(descriptor, stored)
	}
	return stored >= medium.MinBytes && stored <= medium.MaxBytes
}

// folderDiskSizeError tells the player about a disk image of a size that the
// package's drive does not read.
func folderDiskSizeError(descriptor corepackage.Descriptor, game catalog.Game) error {
	name, size := game.RelativePath, game.Fingerprint.SourceSize
	if game.Kind == catalog.SourceKindZIP {
		name, size = game.Fingerprint.ZIPMember, game.Fingerprint.ZIPSize
	}
	medium, ok := protocol.FolderMediaFor(descriptor, path.Ext(name))
	if !ok || medium.Role != protocol.DiskRole || strings.EqualFold(path.Ext(name), ".ipf") || size >= medium.MinBytes && size <= medium.MaxBytes {
		return nil
	}
	takes := fmt.Sprint(medium.MinBytes >> 10)
	if medium.MaxBytes != medium.MinBytes {
		takes += fmt.Sprintf(" to %d", medium.MaxBytes>>10)
	}
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true,
		Message: fmt.Sprintf("This disk image holds %d KB. The %s reads disks of %s KB.", size>>10, descriptor.Core.Name, takes)}
}

// zipDiskName is the name of one disk of a zipped set. The library keeps the
// sectors or the raw tracks of an Atari ST's IPF file, either as a .st image.
func zipDiskName(disk catalog.Game, role string) string {
	name := path.Base(strings.ReplaceAll(disk.Fingerprint.ZIPMember, `\`, "/"))
	if ext := path.Ext(name); role == protocol.DiskRole && strings.EqualFold(ext, ".ipf") {
		return strings.TrimSuffix(name, ext) + ".st"
	}
	return name
}

// importPrepared stores a prepared file as core media for a package.
func (s *Service) importPrepared(ctx context.Context, prepared *romsource.Prepared, descriptor corepackage.Descriptor) (catalog.CoreMedia, error) {
	reader, err := prepared.Open()
	if err != nil {
		return catalog.CoreMedia{}, err
	}
	ipf := strings.EqualFold(prepared.Content.Extension, "ipf")
	if medium, ok := protocol.FolderMediaFor(descriptor, prepared.Content.Extension); ipf && ok && medium.Interface == protocol.AtariStFloppyInterface() {
		file, err := io.ReadAll(reader)
		if err := errors.Join(err, reader.Close()); err != nil {
			return catalog.CoreMedia{}, err
		}
		image, err := amigatracks.AtariSTFromIPF(file, corepackage.DeclaresAtariStTracks(descriptor))
		if err != nil {
			return catalog.CoreMedia{}, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", Message: err.Error(), ForUser: true}
		}
		media, _, err := s.ImportCoreMedia(ctx, int64(len(image)), bytes.NewReader(image))
		return media, err
	}
	media, _, err := s.ImportCoreMedia(ctx, prepared.Content.Size, reader)
	if err := errors.Join(err, reader.Close()); err != nil {
		return catalog.CoreMedia{}, err
	}
	// The library keeps an Amiga's IPF file as raw tracks.
	if media.MediaID != prepared.Content.SHA256 && !(ipf && media.Size == protocol.TrackImageBytes) {
		return catalog.CoreMedia{}, canonicalError(protocol.CodeInternal, nil)
	}
	return media, nil
}

// kitHostFolderFirmware gives a folder game's entry the package's firmware
// from the BIOS folder of the game's system (catalog.BIOSFolder), where the
// games page puts a package's firmware file: the first plain file there of
// exactly the firmware's size, and for an Amiga the Kickstart that starts the
// model, zipped or not (amigaFirmware). An entry that has firmware, or a package with
// bundled firmware, keeps what it has. With no such file the entry gets the
// firmware the player last chose for the same core, and with none it asks for
// a file when it starts.
func (s *Service) kitHostFolderFirmware(ctx context.Context, entry catalog.CoreEntry, descriptor corepackage.Descriptor, system protocol.System) error {
	req := descriptor.ROM
	if system == "" || req == nil || req.Role != protocol.FirmwareRole || req.SourceSize < 1 {
		return nil
	}
	if _, ok := s.bundledFirmwareFor(entry.CoreID, req); ok {
		return nil
	}
	current, err := s.CoreEntryROM(ctx, entry.GameID, req.ID)
	if err != nil || current.MediaID != "" {
		return err
	}
	mediaID, ok := s.folderFirmware(ctx, entry.CoreID, system, req.SourceSize)
	if !ok && s.awaitShareBIOS(ctx) {
		mediaID, ok = s.folderFirmware(ctx, entry.CoreID, system, req.SourceSize)
	}
	if !ok {
		// The player chose a file for another game on this machine before.
		store, isStore := s.catalog.(interface {
			CoreFirmware(context.Context, string, string, int64) (string, error)
		})
		if !isStore {
			return nil
		}
		if mediaID, err = store.CoreFirmware(ctx, entry.CoreID, req.ID, req.SourceSize); err != nil || mediaID == "" {
			return err
		}
	}
	_, err = s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, req.ID, "", mediaID)
	return err
}

// folderFirmware stores the firmware of size bytes that coreID takes from the
// BIOS folders of system as core media.
func (s *Service) folderFirmware(ctx context.Context, coreID string, system protocol.System, size int64) (string, bool) {
	dirs := s.SystemBIOSFolders(system)
	if own, ok := amigaKickstartsFor(coreID); ok {
		for _, rom := range amigaFirmware(own, dirs, size) {
			data, err := rom.data()
			if err != nil {
				continue
			}
			if media, _, err := s.ImportCoreMedia(ctx, rom.size, bytes.NewReader(data)); err == nil {
				return media.MediaID, true
			}
		}
		return "", false
	}
	for _, dir := range dirs {
		for _, path := range sizedBIOSFiles(dir, []int64{size}) {
			if mediaID, ok := s.importBIOSFile(ctx, path, size); ok {
				return mediaID, true
			}
		}
	}
	return "", false
}

// importBIOSFile stores path, which must still be size bytes, as core media.
func (s *Service) importBIOSFile(ctx context.Context, path string, size int64) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return "", false
	}
	media, _, err := s.ImportCoreMedia(ctx, size, file)
	return media.MediaID, err == nil
}

// cartridgeFileName is the name a scanned file goes to the core under, which
// tells a MiSTer core the file's type (a ZIP's is its member's), or empty when
// the name can't be kept.
func cartridgeFileName(game catalog.Game, extension, role string) string {
	name := path.Base(game.RelativePath)
	name = strings.TrimSuffix(name, path.Ext(name)) + "." + extension
	if !catalog.AdmitSlotMediaName(role, name) {
		return ""
	}
	return name
}

// cartridgeSlotRole is the role a scanned cartridge fills in the package. A
// package that declares its slots takes the file in the one that lists its
// extension; any other takes it as its one blob.
func cartridgeSlotRole(descriptor corepackage.Descriptor, extension string) (string, bool) {
	if descriptor.Format != 6 || descriptor.Media == nil {
		return "blob", true
	}
	for _, declared := range protocol.DeclaredCoreMediaCapabilities(descriptor) {
		if len(declared.Extensions) == 0 || slices.Contains(declared.Extensions, "."+strings.ToLower(extension)) {
			return declared.Role, true
		}
	}
	return "", false
}

// kitHostEntryTitle names an entry, with its model in brackets when it has one.
func kitHostEntryTitle(name, coreID, model string) string {
	if model != "" {
		model = " (" + model + ")"
	}
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r)+len(model) > 240 {
			break
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		b.WriteString(coreID)
	}
	return b.String() + model
}

// KitHostCores reports the agent's verified selected factory and durable
// publications without rehashing them during launcher startup. Launch still
// inspects the selected package through the host package view.
func (s *Service) KitHostCores(ctx context.Context) ([]localcores.Core, error) {
	if !s.kitHost {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	list := s.kitHostInventory
	if list == nil {
		list = localcores.NewClient(localcores.DefaultSocket).List
	}
	cores, err := list(ctx)
	if err != nil {
		return nil, canonicalError(protocol.CodeMiSTerUnavailable, err)
	}
	return cores, nil
}
