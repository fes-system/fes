package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/protocol"
)

var bundledFirmwareLogf = log.Printf

// LoadFirmware imports each valid object in catalogDir, then in bundledDir,
// into the core-media store: firmware, kept as the default for its core's
// named ROM, and disks, kept for their core. An object from the catalog wins
// over a bundled one for the same core and ROM (ADR 0014). An object that
// fails validation or import is logged and skipped; it never stops the host.
// Import is idempotent: the media ID is the image's SHA-256. Either
// directory may be empty or missing.
func (s *Service) LoadFirmware(ctx context.Context, bundledDir, catalogDir string) {
	s.bundledFirmwareMu.Lock()
	s.firmwareBundledDir, s.firmwareCatalogDir = bundledDir, catalogDir
	s.bundledFirmwareMu.Unlock()
	s.reloadFirmware(ctx)
}

// reloadFirmware imports the configured directories again, after the
// catalog has added an object, and reports the ids it imported.
func (s *Service) reloadFirmware(ctx context.Context) map[string]bool {
	s.firmwareLoadMu.Lock()
	defer s.firmwareLoadMu.Unlock()
	s.bundledFirmwareMu.Lock()
	bundledDir, catalogDir := s.firmwareBundledDir, s.firmwareCatalogDir
	s.bundledFirmwareMu.Unlock()
	var objects []bundledfirmware.Firmware
	fromCatalog := map[string]bool{}
	taken := map[[3]string]bool{}
	for _, dir := range []string{catalogDir, bundledDir} {
		if dir == "" {
			continue
		}
		loaded, problems := bundledfirmware.Load(dir)
		for _, problem := range problems {
			bundledFirmwareLogf("fogcast: skip %v", problem)
		}
		for _, fw := range loaded {
			key := [3]string{fw.Kind, fw.CoreID, fw.ROMID}
			if taken[key] {
				continue
			}
			taken[key] = true
			fromCatalog[fw.ID] = dir == catalogDir
			objects = append(objects, fw)
		}
	}
	imported := map[string]bool{}
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return imported
	}
	var loaded []protocol.BundledFirmware
	var disks []protocol.BundledDisk
	var soundFonts []protocol.BundledSoundFont
	for _, fw := range objects {
		media, _, err := store.ImportCoreMediaStream(ctx, fw.Size, bytes.NewReader(fw.Image))
		if err != nil || media.MediaID != fw.SHA256 || media.Size != fw.Size {
			bundledFirmwareLogf("fogcast: skip bundled %s %s: import failed: %v", fw.Kind, fw.ID, err)
			continue
		}
		imported[fw.ID] = true
		if fw.Kind == bundledfirmware.KindDisk {
			disks = append(disks, protocol.BundledDisk{
				ID: fw.ID, Name: fw.Name, Version: fw.Version, CoreID: fw.CoreID, Size: fw.Size,
				MediaID: media.MediaID, Licence: fw.Licence, LicenceName: fw.LicenceName,
				LicenceText: fw.LicenceText, Notice: fw.Notice,
				Origins: bundledLocations(fw.Origins), Sources: bundledLocations(fw.Sources),
				Catalog: fromCatalog[fw.ID],
			})
			continue
		}
		if fw.Kind == bundledfirmware.KindSoundFont {
			soundFonts = append(soundFonts, protocol.BundledSoundFont{
				ID: fw.ID, Name: fw.Name, Version: fw.Version, CoreID: fw.CoreID, Size: fw.Size,
				MediaID: media.MediaID, Licence: fw.Licence, LicenceName: fw.LicenceName,
				LicenceText: fw.LicenceText, Notice: fw.Notice,
				Origins: bundledLocations(fw.Origins), Sources: bundledLocations(fw.Sources),
				Catalog: fromCatalog[fw.ID],
			})
			continue
		}
		item := protocol.BundledFirmware{
			ID: fw.ID, Name: fw.Name, Version: fw.Version, CoreID: fw.CoreID, ROMID: fw.ROMID,
			Size: fw.Size, MediaID: media.MediaID, Licence: fw.Licence, LicenceName: fw.LicenceName,
			LicenceText: fw.LicenceText, Notice: fw.Notice, OriginURL: fw.Origins[0].URL,
			Catalog: fromCatalog[fw.ID],
		}
		// Firmware is taken from one archive and has at most one source
		// tarball, which is what the list's flat fields carry.
		if len(fw.Sources) > 0 {
			item.SourceURL, item.SourceSHA256 = fw.Sources[0].URL, fw.Sources[0].SHA256
		}
		loaded = append(loaded, item)
	}
	s.bundledFirmwareMu.Lock()
	s.bundledFirmware = loaded
	s.bundledDisks = disks
	s.bundledSoundFonts = soundFonts
	s.bundledFirmwareMu.Unlock()
	return imported
}

func bundledLocations(in []bundledfirmware.Location) []protocol.BundledLocation {
	var out []protocol.BundledLocation
	for _, l := range in {
		out = append(out, protocol.BundledLocation{URL: l.URL, SHA256: l.SHA256})
	}
	return out
}

// BundledFirmware lists the firmware this host selects by default and the
// disks it ships. Each firmware says whether an installed package's firmware
// ROM (its declared id and size) is the one it fits, the same match a launch
// makes, so a launcher needs no table of ROM contracts.
func (s *Service) BundledFirmware(ctx context.Context) (protocol.BundledFirmwareList, error) {
	fits := map[[3]string]bool{}
	if s.corePackages != nil {
		values, err := s.corePackages.List(ctx)
		if err != nil {
			return protocol.BundledFirmwareList{}, canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		for _, v := range values {
			if rom := v.Descriptor.ROM; rom != nil && rom.Role == protocol.FirmwareRole {
				fits[[3]string{v.Descriptor.Core.ID, rom.ID, fmt.Sprint(rom.SourceSize)}] = true
			}
		}
	}
	s.bundledFirmwareMu.Lock()
	defer s.bundledFirmwareMu.Unlock()
	list := protocol.BundledFirmwareList{
		Firmware:   append([]protocol.BundledFirmware{}, s.bundledFirmware...),
		Disks:      append([]protocol.BundledDisk(nil), s.bundledDisks...),
		SoundFonts: append([]protocol.BundledSoundFont(nil), s.bundledSoundFonts...),
	}
	for i := range list.Firmware {
		fw := &list.Firmware[i]
		fw.FitsInstalled = fits[[3]string{fw.CoreID, fw.ROMID, fmt.Sprint(fw.Size)}]
	}
	return list, nil
}

// bundledDiskImage reads the bytes of the disk this host ships for coreID,
// checked against the digest it was imported under.
func (s *Service) bundledDiskImage(ctx context.Context, coreID string) ([]byte, error) {
	disk, ok := s.bundledDisk(coreID)
	store, isStore := s.catalog.(coreMediaCatalog)
	if !ok || !isStore {
		return nil, errShelfNoFreeDOS
	}
	_, reader, err := store.OpenCoreMedia(ctx, disk.MediaID)
	if err != nil {
		return nil, errShelfNoFreeDOS
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, disk.Size+1))
	if err != nil || int64(len(data)) != disk.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != disk.MediaID {
		return nil, errShelfNoFreeDOS
	}
	return data, nil
}

// bundledSoundFont is the SoundFont this host ships for coreID, if any.
func (s *Service) bundledSoundFont(coreID string) (protocol.BundledSoundFont, bool) {
	s.bundledFirmwareMu.Lock()
	defer s.bundledFirmwareMu.Unlock()
	for _, sf := range s.bundledSoundFonts {
		if sf.CoreID == coreID {
			return sf, true
		}
	}
	return protocol.BundledSoundFont{}, false
}

// bundledSoundFontFor returns the SoundFont matching coreID, or the host's
// sole bundled GM SoundFont when a PC core does not carry a dedicated entry.
func (s *Service) bundledSoundFontFor(coreID string) (protocol.BundledSoundFont, bool) {
	if sf, ok := s.bundledSoundFont(coreID); ok {
		return sf, true
	}
	s.bundledFirmwareMu.Lock()
	defer s.bundledFirmwareMu.Unlock()
	if len(s.bundledSoundFonts) == 1 {
		return s.bundledSoundFonts[0], true
	}
	return protocol.BundledSoundFont{}, false
}

// bundledDisk is the disk this host ships for coreID, if any.
func (s *Service) bundledDisk(coreID string) (protocol.BundledDisk, bool) {
	s.bundledFirmwareMu.Lock()
	defer s.bundledFirmwareMu.Unlock()
	for _, d := range s.bundledDisks {
		if d.CoreID == coreID {
			return d, true
		}
	}
	return protocol.BundledDisk{}, false
}

func (s *Service) bundledFirmwareFor(coreID string, rom *corepackage.ROM) (protocol.BundledFirmware, bool) {
	if rom == nil || rom.Role != protocol.FirmwareRole {
		return protocol.BundledFirmware{}, false
	}
	s.bundledFirmwareMu.Lock()
	defer s.bundledFirmwareMu.Unlock()
	for _, fw := range s.bundledFirmware {
		if fw.CoreID == coreID && fw.ROMID == rom.ID && fw.Size == rom.SourceSize {
			return fw, true
		}
	}
	return protocol.BundledFirmware{}, false
}

// defaultBundledFirmware returns the current built-in object only while the
// title has no saved selection. Defaults are derived for reads and launches;
// saving one would make a later bundle update look like a user's choice.
func (s *Service) defaultBundledFirmware(ctx context.Context, entry catalog.CoreEntry, requirement *corepackage.ROM) (protocol.BundledFirmware, bool) {
	if requirement == nil || requirement.Role != protocol.FirmwareRole {
		return protocol.BundledFirmware{}, false
	}
	roms, ok := s.catalog.(coreROMCatalog)
	if !ok {
		return protocol.BundledFirmware{}, false
	}
	selected, err := roms.CoreEntryROM(ctx, entry.GameID, requirement.ID)
	if err != nil || selected.MediaID != "" {
		return protocol.BundledFirmware{}, false
	}
	return s.bundledFirmwareFor(entry.CoreID, requirement)
}

func bundledFirmwareSelection(entry catalog.CoreEntry, requirement *corepackage.ROM, fw protocol.BundledFirmware) catalog.CoreEntryROM {
	return catalog.CoreEntryROM{
		GameID: entry.GameID, PackageID: entry.PackageID, ROMID: requirement.ID,
		MediaID: fw.MediaID, SourceSize: requirement.SourceSize, BundledDefault: true,
	}
}
