// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	de25StandardProfile    = runtimeadmission.DE25LinuxComputerProfile
	de25MisterShellProfile = runtimeadmission.DE25MisterShellProfile
)

// WithDE25StandardCores enables package selection and execution for all 13
// DE25 standard cores (de25-linux-computer-v1) over the shared mixed-role shell.
// Existing native profiles remain unchanged.
func (l *ProgramLoader) WithDE25StandardCores() (*ProgramLoader, error) {
	if l == nil || l.boot == nil || l.menu == nil || l.spectrum48 != nil || l.de25Standard ||
		l.platform.ProgrammingProfile != NativeComputerProfile {
		return nil, errors.New("native fabric: DE25 standard cores require the matched mixed-role platform")
	}
	paired := *l
	paired.de25Standard = true
	return &paired, nil
}

// WithDE25StandardScanout enables F2SDRAM (scanout bridge) release alongside
// standard cores when paired with the FES_NANO_PR_SHELL continuous SMMU SID 13
// firmware profile.
func (l *ProgramLoader) WithDE25StandardScanout() (*ProgramLoader, error) {
	if l == nil || l.boot == nil || l.menu == nil || !l.de25Standard || l.de25StandardScanout {
		return nil, errors.New("native fabric: DE25 standard scanout requires DE25 standard core loading")
	}
	paired := *l
	paired.de25StandardScanout = true
	return &paired, nil
}

func (l *ProgramLoader) decodeStandardShell(compiled []byte, requireFirmware bool) (*uploadShellProgram, error) {
	var record uploadShellRecord
	if err := decodeCompleteRecord(compiled, 8192, &record); err != nil {
		return nil, err
	}
	base := l.control.ArchitecturalLWBase + l.control.BridgeBase
	if record.Format != 1 ||
		(record.Scope != "nano-compiled-spectrum48-program-v1" && record.Scope != "nano-compiled-de25-program-v1") ||
		record.BootContextSHA256 != hex.EncodeToString(l.boot.digest[:]) ||
		!nonzeroDigest(record.HandoffSHA256) || !nonzeroDigest(record.PackageID) || !nonzeroDigest(record.CoreSHA256) ||
		record.ComputerCPUBase != base+uint64(cg.FesDe25ComputerPeripheralOffset) ||
		record.ScanoutCPUBase != base+uint64(cg.FesDe25ScanoutPeripheralOffset) ||
		l.control.FabricStop == nil || record.ProbeCPUBase != l.control.FabricStop.ProbeCPUBase ||
		record.CoreSize <= 0 || record.CoreSize > MaxProgramBytes || record.CoreSize%4 != 0 ||
		l.configuration.ChunkBytes <= 0 || len(record.ChunkSHA384) != (record.CoreSize-1)/l.configuration.ChunkBytes+1 ||
		len(record.ChunkSHA384) > maxProgramChunks {
		return nil, errors.New("native fabric: DE25 standard shell record differs from the owned boot platform")
	}
	if requireFirmware && (!nonzeroDigest(record.ROMSourceSHA256) || !nonzeroDigest(record.ROMReceiptSHA256)) {
		return nil, errors.New("native fabric: DE25 firmware-upload shell record requires ROM digests")
	}
	if _, err := BuildWords(record.BuildID); err != nil {
		return nil, err
	}
	hashes := append([]string{record.CoreSHA384}, record.ChunkSHA384...)
	for _, d := range hashes {
		if !validHex(d, 96) || d == strings.Repeat("0", 96) {
			return nil, errors.New("native fabric: DE25 standard shell payload hashes incomplete")
		}
	}
	config := l.configuration
	config.PackageID, config.BuildID = record.PackageID, record.BuildID
	config.CoreSize, config.CoreSHA256, config.CoreSHA384 = record.CoreSize, record.CoreSHA256, record.CoreSHA384
	config.ChunkSHA384 = record.ChunkSHA384
	configRaw, err := canonicalProgramRecord(config)
	if err != nil {
		return nil, err
	}
	return &uploadShellProgram{record, bytes.Clone(compiled), config, configRaw}, nil
}

func (l *ProgramLoader) deriveStandardShell(selection *packagestore.Selection, payload []byte, coreSHA384 string, chunkSHA384 []string, hasFirmware bool) (*uploadShellProgram, error) {
	if l == nil || l.boot == nil || l.control.FabricStop == nil {
		return nil, errors.New("native fabric: DE25 standard shell requires initialized loader")
	}
	i := selection.Inspection()
	d := i.Descriptor
	if d.Target.Platform != l.platform.Platform || d.Target.Device != l.platform.Device ||
		d.Payload.Size <= 0 || d.Payload.Size > MaxProgramBytes || d.Payload.Size%4 != 0 {
		return nil, errors.New("native fabric: selection differs from DE25 standard platform")
	}
	if coreSHA384 == "" || len(chunkSHA384) == 0 {
		if len(payload) != int(d.Payload.Size) {
			return nil, errors.New("native fabric: core size differs from compiled package")
		}
		cfg := l.configuration
		cfg.CoreSize = int(d.Payload.Size)
		cfg.CoreSHA256 = d.Payload.SHA256
		if err := populateProgramConfiguration(&cfg, payload); err != nil {
			return nil, err
		}
		if cfg.CoreSHA256 != d.Payload.SHA256 {
			return nil, errors.New("native fabric: core SHA-256 differs from package descriptor")
		}
		coreSHA384 = cfg.CoreSHA384
		chunkSHA384 = cfg.ChunkSHA384
	}
	var romSourceSHA256, romReceiptSHA256 string
	if hasFirmware {
		linked := selection.Linked()
		if linked == nil || linked.Receipt().ROMLink == nil {
			return nil, errors.New("native fabric: DE25 firmware-upload package requires its retained firmware receipt")
		}
		romSourceSHA256 = linked.Receipt().ROMLink.SourceSHA256
		romReceiptSHA256 = linked.ReceiptSHA256()
	}
	base := l.control.ArchitecturalLWBase + l.control.BridgeBase
	record := uploadShellRecord{
		Format:            1,
		Scope:             "nano-compiled-de25-program-v1",
		BootContextSHA256: hex.EncodeToString(l.boot.digest[:]),
		HandoffSHA256:     l.control.HandoffSHA256,
		PackageID:         i.PackageID,
		BuildID:           d.Build.ID,
		CoreSize:          int(d.Payload.Size),
		CoreSHA256:        d.Payload.SHA256,
		CoreSHA384:        coreSHA384,
		ChunkSHA384:       slices.Clone(chunkSHA384),
		ROMSourceSHA256:   romSourceSHA256,
		ROMReceiptSHA256:  romReceiptSHA256,
		ComputerCPUBase:   base + uint64(cg.FesDe25ComputerPeripheralOffset),
		ScanoutCPUBase:    base + uint64(cg.FesDe25ScanoutPeripheralOffset),
		ProbeCPUBase:      l.control.FabricStop.ProbeCPUBase,
	}
	raw, err := canonicalProgramRecord(record)
	if err != nil {
		return nil, err
	}
	return l.decodeStandardShell(raw, hasFirmware)
}

func (l *ProgramLoader) preflightDE25Standard(selection *packagestore.Selection) (*StoredConfigurationPlan, error) {
	i := selection.Inspection()
	d := i.Descriptor
	compat, err := runtimeadmission.NewDE25Compatibility()
	if err != nil {
		return nil, err
	}
	if err := compat.CheckArchive(selection.Archive(), i.PackageID); err != nil {
		return nil, err
	}
	minor, capabilities, ok := runtimeadmission.DE25StandardCoreDescriptorCapabilities(d)
	if !ok {
		return nil, fmt.Errorf("native fabric: unsupported DE25 standard core %q", d.Core.ID)
	}
	hasFirmware := runtimeadmission.DeclaresFirmwareUpload(d)
	hasWindow := runtimeadmission.DeclaresDE25HPSWindow(d)
	hasAta := runtimeadmission.DeclaresDE25AtaPaged(d)

	var shell *uploadShellProgram
	var payload []byte
	metadata := selection.Metadata()
	if len(metadata) > 0 {
		shell, err = l.decodeStandardShell(metadata, hasFirmware)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(metadata, shell.raw) {
			return nil, errors.New("native fabric: selection differs from DE25 standard shell record")
		}
	} else {
		if d.Target.Platform != l.platform.Platform || d.Target.Device != l.platform.Device ||
			d.Payload.Size <= 0 || d.Payload.Size > MaxProgramBytes || d.Payload.Size%4 != 0 {
			return nil, errors.New("native fabric: selection differs from DE25 standard platform")
		}
		key := preflightCacheKey{
			packageID:  i.PackageID,
			buildID:    d.Build.ID,
			coreSHA256: d.Payload.SHA256,
			coreSize:   int(d.Payload.Size),
			chunkBytes: l.configuration.ChunkBytes,
		}
		if cached, coreSHA384, chunkSHA384, ok := l.planCache.get(key); ok {
			shell, err = l.deriveStandardShell(selection, nil, coreSHA384, chunkSHA384, hasFirmware)
			if err != nil {
				return nil, err
			}
			payload = cached
		} else {
			l.planCache.recordExtract()
			payload, err = io.ReadAll(io.LimitReader(selection.Archive().Payload(), d.Payload.Size+1))
			if err != nil {
				return nil, err
			}
			shell, err = l.deriveStandardShell(selection, payload, "", nil, hasFirmware)
			if err != nil {
				return nil, err
			}
			if err := checkConfigurationBytes(shell.configuration, payload); err != nil {
				return nil, err
			}
			l.planCache.put(key, payload, shell.configuration.CoreSHA384, shell.configuration.ChunkSHA384)
		}
	}
	r := shell.record
	if i.PackageID != r.PackageID || d.Build.ID != r.BuildID ||
		d.Target.Platform != l.platform.Platform || d.Target.Device != l.platform.Device ||
		d.Payload.Size != int64(r.CoreSize) || d.Payload.SHA256 != r.CoreSHA256 {
		return nil, errors.New("native fabric: selection differs from DE25 standard shell record")
	}

	var firmware []byte
	if hasFirmware {
		if d.Format != 3 || d.ROM == nil || d.ROM.Role != "firmware" || !computer.ValidFirmwareUploadSize(d.ROM.SourceSize) {
			return nil, errors.New("native fabric: DE25 firmware-upload package requires valid format-3 ROM")
		}
		linked := selection.Linked()
		if linked == nil || linked.Inspection().PackageID != i.PackageID || linked.ReceiptSHA256() != r.ROMReceiptSHA256 {
			return nil, errors.New("native fabric: DE25 firmware-upload package requires its retained firmware receipt")
		}
		receipt := linked.Receipt()
		if receipt.PackageID != i.PackageID || receipt.ROMLink == nil || !receipt.ROMLink.ValidFor(d) ||
			receipt.ROMLinks != nil || receipt.PartsComposition != nil ||
			receipt.ROMLink.SourceSHA256 != r.ROMSourceSHA256 || receipt.ROMLink.ProgrammedSHA256 != r.CoreSHA256 {
			return nil, errors.New("native fabric: DE25 firmware receipt differs from retained firmware or payload")
		}
		reader, err := linked.Source(d.ROM.ID, d.ROM.Role)
		if err != nil {
			return nil, err
		}
		firmware, err = io.ReadAll(io.LimitReader(reader, d.ROM.SourceSize+1))
		sum := sha256.Sum256(firmware)
		if err != nil || int64(len(firmware)) != d.ROM.SourceSize || hex.EncodeToString(sum[:]) != r.ROMSourceSHA256 {
			return nil, errors.New("native fabric: DE25 uploaded firmware differs from retained receipt")
		}
	} else {
		if (d.Format != 2 && d.Format != 6) || selection.Linked() != nil {
			return nil, errors.New("native fabric: DE25 format-2 standard package cannot carry linked ROMs")
		}
	}

	if payload == nil {
		key := preflightCacheKey{
			packageID:  i.PackageID,
			buildID:    d.Build.ID,
			coreSHA256: shell.configuration.CoreSHA256,
			coreSize:   shell.configuration.CoreSize,
			chunkBytes: shell.configuration.ChunkBytes,
		}
		if cached, coreSHA384, chunkSHA384, ok := l.planCache.get(key); ok {
			if coreSHA384 != shell.configuration.CoreSHA384 || !slices.Equal(chunkSHA384, shell.configuration.ChunkSHA384) {
				return nil, errors.New("native fabric: staged core differs from compiled package")
			}
			payload = cached
		} else {
			l.planCache.recordExtract()
			payload, err = io.ReadAll(io.LimitReader(selection.Archive().Payload(), d.Payload.Size+1))
			if err != nil {
				return nil, err
			}
			if err := checkConfigurationBytes(shell.configuration, payload); err != nil {
				return nil, err
			}
			l.planCache.put(key, payload, shell.configuration.CoreSHA384, shell.configuration.ChunkSHA384)
		}
	}

	tape, disk, media0Fmt, media0BaseSHA, media1Fmt, media1BaseSHA, media1Req, err := admitStandardInitialMedia(selection, d, capabilities, hasWindow, hasAta)
	if err != nil {
		return nil, err
	}

	id := fabricmodel.PackageIdentity{
		PackageID:               i.PackageID,
		BuildID:                 d.Build.ID,
		CoreID:                  d.Core.ID,
		ABI:                     d.ABI.ID,
		Major:                   uint16(d.ABI.Major),
		Minor:                   uint16(d.ABI.Minor),
		Platform:                d.Target.Platform,
		Device:                  d.Target.Device,
		ProgrammingProfile:      d.Target.ProgrammingProfile,
		ActivationReceiptSHA256: r.ROMReceiptSHA256,
		ProgrammedSHA256:        r.CoreSHA256,
	}
	hasCoherentArena := false
	for _, iface := range d.Interfaces {
		if iface.ID == runtimeadmission.DE25CoherentArenaInterfaceID && iface.Required && iface.Major == 1 && iface.Minor == 0 {
			hasCoherentArena = true
			break
		}
	}
	p := &selectedProgram{
		role:             programRoleStandard,
		standardCore:     true,
		standardScanout:  l.de25StandardScanout,
		coherentArena:    hasCoherentArena,
		hasHPSWindow:     hasWindow,
		hasAtaPaged:      hasAta,
		hasFirmware:      hasFirmware,
		loader:           l,
		identity:         id,
		configuration:    shell.configuration,
		configurationRaw: shell.configRaw,
		computer: computerMap{
			CPUBase:      r.ComputerCPUBase,
			Span:         cg.FesDe25ComputerSpan,
			Minor:        minor,
			Capabilities: capabilities,
			BuildID:      r.BuildID,
		},
		controlRaw:   shell.raw,
		computerRaw:  shell.raw,
		firmware:      firmware,
		descriptor:    d,
		tape:          tape,
		disk:          disk,
		media0Format:  media0Fmt,
		media0BaseSHA: media0BaseSHA,
		media1Format:  media1Fmt,
		media1BaseSHA: media1BaseSHA,
		media1Req:     media1Req,
		romReceipt:    r.ROMReceiptSHA256,
	}
	digest, ok := decodeSHA256Hex(shell.configuration.CoreSHA256)
	return &StoredConfigurationPlan{state: &storedConfigurationPlan{
		v:                l.boot,
		program:          p,
		selection:        selection,
		control:          shell.raw,
		configuration:    shell.configRaw,
		payload:          payload,
		payloadDigest:    digest,
		payloadValidated: ok,
	}}, nil
}

// A direct (format 2) package shares the full-configuration transfer with
// the standard shell. Its actual device protocol is chosen only after
// inspecting and admitting the retained archive.
func (l *ProgramLoader) preflightDE25Direct(selection *packagestore.Selection) (*StoredConfigurationPlan, error) {
	i := selection.Inspection()
	d := i.Descriptor
	compat, err := runtimeadmission.NewDE25Compatibility()
	if err != nil {
		return nil, err
	}
	if err := compat.CheckArchive(selection.Archive(), i.PackageID); err != nil {
		return nil, err
	}
	dreamcast := d.Target.ProgrammingProfile == protocol.DreamcastProfile
	isCoreV2 := d.Target.ProgrammingProfile == runtimeadmission.DE25CoreV2Profile
	if dreamcast {
		if !protocol.DeclaresDreamcast(d) || !l.de25StandardScanout {
			return nil, errors.New("native fabric: Dreamcast requires the CPU HDMI package and standard scanout platform")
		}
		if len(selection.Tape()) != 0 && selection.TapeFormat() != packagestore.DreamcastGDIFormat {
			return nil, errors.New("native fabric: Dreamcast requires a GDI descriptor")
		}
	} else if isCoreV2 {
		if err := runtimeadmission.CheckDE25CoreV2Contract(d); err != nil {
			return nil, err
		}
	} else if err := runtimeadmission.CheckDE25MisterShellContract(d); err != nil {
		return nil, err
	}
	if (d.Format != 2 && d.Format != 6) || selection.Linked() != nil || selection.DiskRequest() != (packagestore.TapeRequest{}) {
		return nil, errors.New("native fabric: DE25 direct package cannot carry linked ROMs or disks")
	}
	hasWindow := runtimeadmission.DeclaresDE25HPSWindow(d)

	var shell *uploadShellProgram
	var payload []byte
	metadata := selection.Metadata()
	if len(metadata) > 0 {
		shell, err = l.decodeStandardShell(metadata, false)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(metadata, shell.raw) {
			return nil, errors.New("native fabric: selection differs from DE25 direct package record")
		}
	} else {
		if d.Target.Platform != l.platform.Platform || d.Target.Device != l.platform.Device ||
			d.Payload.Size <= 0 || d.Payload.Size > MaxProgramBytes || d.Payload.Size%4 != 0 {
			return nil, errors.New("native fabric: selection differs from DE25 standard platform")
		}
		key := preflightCacheKey{
			packageID:  i.PackageID,
			buildID:    d.Build.ID,
			coreSHA256: d.Payload.SHA256,
			coreSize:   int(d.Payload.Size),
			chunkBytes: l.configuration.ChunkBytes,
		}
		if cached, coreSHA384, chunkSHA384, ok := l.planCache.get(key); ok {
			shell, err = l.deriveStandardShell(selection, nil, coreSHA384, chunkSHA384, false)
			if err != nil {
				return nil, err
			}
			payload = cached
		} else {
			l.planCache.recordExtract()
			payload, err = io.ReadAll(io.LimitReader(selection.Archive().Payload(), d.Payload.Size+1))
			if err != nil {
				return nil, err
			}
			shell, err = l.deriveStandardShell(selection, payload, "", nil, false)
			if err != nil {
				return nil, err
			}
			if err := checkConfigurationBytes(shell.configuration, payload); err != nil {
				return nil, err
			}
			l.planCache.put(key, payload, shell.configuration.CoreSHA384, shell.configuration.ChunkSHA384)
		}
	}
	r := shell.record
	if i.PackageID != r.PackageID || d.Build.ID != r.BuildID ||
		d.Target.Platform != l.platform.Platform || d.Target.Device != l.platform.Device ||
		d.Payload.Size != int64(r.CoreSize) || d.Payload.SHA256 != r.CoreSHA256 {
		return nil, errors.New("native fabric: selection differs from DE25 direct package record")
	}
	if payload == nil {
		key := preflightCacheKey{
			packageID:  i.PackageID,
			buildID:    d.Build.ID,
			coreSHA256: shell.configuration.CoreSHA256,
			coreSize:   shell.configuration.CoreSize,
			chunkBytes: shell.configuration.ChunkBytes,
		}
		if cached, coreSHA384, chunkSHA384, ok := l.planCache.get(key); ok {
			if coreSHA384 != shell.configuration.CoreSHA384 || !slices.Equal(chunkSHA384, shell.configuration.ChunkSHA384) {
				return nil, errors.New("native fabric: staged core differs from compiled package")
			}
			payload = cached
		} else {
			l.planCache.recordExtract()
			payload, err = io.ReadAll(io.LimitReader(selection.Archive().Payload(), d.Payload.Size+1))
			if err != nil {
				return nil, err
			}
			if err := checkConfigurationBytes(shell.configuration, payload); err != nil {
				return nil, err
			}
			l.planCache.put(key, payload, shell.configuration.CoreSHA384, shell.configuration.ChunkSHA384)
		}
	}

	var tape []byte
	if !dreamcast {
		tape = selection.Tape()
	}
	var media0BaseSHA string
	media0Ext := strings.TrimPrefix(strings.ToLower(path.Ext(selection.TapeRequest().Path)), ".")
	if len(tape) != 0 && isCoreV2 {
		declaresStorage := false
		for _, iface := range d.Interfaces {
			if (iface.ID == cg.FesCoreInterfaceStorageRomLoadID || iface.ID == cg.FesCoreInterfaceStorageRemovableID) &&
				iface.Major == 1 && iface.Minor == 0 && iface.Required {
				declaresStorage = true
				break
			}
		}
		if !declaresStorage || int64(len(tape)) < int64(cg.FesCoreMediaMinBytes) || int64(len(tape)) > int64(cg.FesCoreMediaMaxBytes) {
			return nil, errors.New("native fabric: fes.core 2.0 initial media requires declared storage interface within bounds")
		}
		if d.Format == 6 && d.Media != nil {
			matched := false
			for _, slot := range d.Media.Slots {
				if slot.TargetIndex == 0 && (slot.Transport == "rom-load" || slot.Transport == "removable") {
					if int64(len(tape)) < slot.MinBytes || int64(len(tape)) > slot.MaxBytes {
						return nil, errors.New("native fabric: fes.core 2.0 initial media size outside unit 0 slot bounds")
					}
					matched = true
					break
				}
			}
			if !matched {
				return nil, errors.New("native fabric: fes.core 2.0 initial media requires a declared unit 0 slot")
			}
		}
		media0BaseSHA = sha256HexBytes(tape)
	} else if len(tape) != 0 {
		declaresBlob := false
		for _, iface := range d.Interfaces {
			if iface.ID == "fes.media.blob" && iface.Major == 1 && iface.Minor == 0 && iface.Required {
				declaresBlob = true
				break
			}
		}
		var cartridge mistershell.Cartridge
		var err error
		if d.Core.ID == protocol.MisterN64Core {
			if !declaresBlob || int64(len(tape)) > int64(mistershell.N64MaximumBytes) {
				return nil, errors.New("native fabric: MiSTer shell N64 initial media requires declared fes.media.blob within 64 MiB")
			}
			cartridge, err = mistershell.ParseCartridgeLimit(tape, mistershell.N64MaximumBytes)
		} else {
			if !declaresBlob || int64(len(tape)) > protocol.MaxMediaStreamBytes {
				return nil, errors.New("native fabric: MiSTer shell initial media requires declared fes.media.blob within 32 MiB")
			}
			cartridge, err = mistershell.ParseCartridge(tape)
		}
		if err != nil {
			return nil, err
		}
		media0BaseSHA = sha256HexBytes(cartridge.Game())
	}

	id := fabricmodel.PackageIdentity{
		PackageID:          i.PackageID,
		BuildID:            d.Build.ID,
		CoreID:             d.Core.ID,
		ABI:                d.ABI.ID,
		Major:              uint16(d.ABI.Major),
		Minor:              uint16(d.ABI.Minor),
		Platform:           d.Target.Platform,
		Device:             d.Target.Device,
		ProgrammingProfile: d.Target.ProgrammingProfile,
		ProgrammedSHA256:   r.CoreSHA256,
	}
	hasCoherentArena := false
	for _, iface := range d.Interfaces {
		if iface.ID == runtimeadmission.DE25CoherentArenaInterfaceID && iface.Required && iface.Major == 1 && iface.Minor == 0 {
			hasCoherentArena = true
			break
		}
	}
	p := &selectedProgram{
		role:             programRoleStandard,
		standardCore:     true,
		standardScanout:  l.de25StandardScanout,
		misterShell:      !dreamcast && !isCoreV2,
		coreV2:           isCoreV2,
		coherentArena:    hasCoherentArena,
		dreamcast:        dreamcast,
		hasHPSWindow:     hasWindow,
		loader:           l,
		identity:         id,
		configuration:    shell.configuration,
		configurationRaw: shell.configRaw,
		computer: computerMap{
			CPUBase: r.ComputerCPUBase,
			Span:    cg.FesMisterShellSpan,
			Minor:   uint16(d.ABI.Minor),
			BuildID: r.BuildID,
		},
		controlRaw:    shell.raw,
		computerRaw:   shell.raw,
		descriptor:    d,
		tape:          tape,
		media0Ext:     media0Ext,
		media0BaseSHA: media0BaseSHA,
	}
	if dreamcast {
		// Native capture owns the window at 0x10400. The GD-ROM mailbox
		// follows that window, separate from the computer GP aperture.
		p.computer.CPUBase = dreamcastBase
		p.computer.Span = dreamcastSpan
	} else if isCoreV2 {
		p.computer.Span = cg.FesDe25ComputerSpan
	}
	digest, ok := decodeSHA256Hex(shell.configuration.CoreSHA256)
	return &StoredConfigurationPlan{state: &storedConfigurationPlan{
		v:                l.boot,
		program:          p,
		selection:        selection,
		control:          shell.raw,
		configuration:    shell.configRaw,
		payload:          payload,
		payloadDigest:    digest,
		payloadValidated: ok,
	}}, nil
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func admitStandardInitialMedia(selection *packagestore.Selection, d corepackage.Descriptor, capabilities uint32, hasWindow, hasAta bool) (tape, disk []byte, media0Fmt, media0BaseSHA, media1Fmt, media1BaseSHA string, media1Req packagestore.TapeRequest, err error) {
	unit0 := selection.Tape()
	unit0Fmt := selection.TapeFormat()
	if len(unit0) != 0 {
		media0BaseSHA = sha256HexBytes(unit0)
		switch unit0Fmt {
		case "":
			if capabilities&cg.FesComputerCapabilityMediaZx81Tape == 0 {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: ZX81 tape requires cassette media capability")
			}
			tape = unit0
			media0Fmt = ""
		case packagestore.SpectrumTapeFormat:
			if !protocol.DeclaresSpectrumTape(d) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: Spectrum tape requires a declared Spectrum cassette unit")
			}
			tape, err = protocol.ConvertSpectrumTape(unit0, computer.MaxInitialSpectrumTapeBytes)
			if err != nil {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.Join(errors.New("native fabric: Spectrum tape conversion"), err)
			}
			media0Fmt = packagestore.SpectrumTapeFormat
		case packagestore.SpectrumFullTapeFormat:
			if capabilities&cg.FesComputerCapabilityMediaSpectrumTape == 0 {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: Spectrum media requires cassette capability")
			}
			tape = unit0
			media0Fmt = unit0Fmt
		case packagestore.SpectrumSnapshotFormat:
			if capabilities&cg.FesComputerCapabilityMediaSpectrumTape == 0 {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: Spectrum snapshot requires cassette capability")
			}
			machine, zxrs, snapErr := computer.ConvertSpectrumSNA(unit0)
			if snapErr != nil {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.Join(errors.New("native fabric: Spectrum snapshot conversion"), snapErr)
			}
			if !computer.SpectrumSnapshotMachineSupported(d, machine) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, fmt.Errorf("native fabric: core %s does not support Spectrum snapshot machine class %d", d.Core.ID, machine)
			}
			tape = zxrs
			media0Fmt = unit0Fmt
		case packagestore.SpectrumDiskFormat:
			if !hasMediaCapability(capabilities, cg.FesComputerCapabilityMediaSpectrumDisk) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: Spectrum disk requires a declared Spectrum disk unit")
			}
			tape = unit0
			media0Fmt = unit0Fmt
		case packagestore.C64DiskFormat:
			if capabilities&cg.FesComputerCapabilityMediaC64Disk == 0 || len(unit0) != int(cg.FesComputerC64DiskBytes) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: C64 initial media requires a declared 35-track D64 unit")
			}
			// In the standard service these two buffers are indexed by
			// mailbox unit. A C64 keeps its disk and its save key on unit 0.
			tape = unit0
			media0Fmt = unit0Fmt
		case packagestore.AtariStFloppyFormat, packagestore.AtariStIpfFormat, packagestore.AtariStZipFormat:
			if capabilities&cg.FesComputerCapabilityMediaAtariStFloppy == 0 {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid Atari ST floppy geometry or capability")
			}
			image, convErr := resolveAtariStInitialMedia(unit0Fmt, unit0, d)
			if convErr != nil {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, convErr
			}
			geom := capabilities&cg.FesComputerCapabilityMediaAtariStFloppyGeometry != 0
			rawTracks := len(image) == int(computer.AtariStTrackImageBytes) && corepackage.DeclaresAtariStTracks(d)
			if !computer.AtariStSizeAdmitted(uint32(len(image)), geom) && !rawTracks {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid Atari ST floppy geometry or capability")
			}
			tape = image
			media0Fmt = packagestore.AtariStFloppyFormat
			media0BaseSHA = sha256HexBytes(image)
		case packagestore.PcxtFloppyFormat:
			if capabilities&(cg.FesComputerCapabilityMediaPcxtFloppy|cg.FesComputerCapabilityMediaPcFloppy) == 0 || len(unit0) == 0 || len(unit0)%512 != 0 {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid PC floppy size or capability")
			}
			tape = unit0
			media0Fmt = unit0Fmt
		default:
			return nil, nil, "", "", "", "", packagestore.TapeRequest{}, fmt.Errorf("native fabric: unsupported unit-0 media format %q", unit0Fmt)
		}
	}

	unit1 := selection.Disk()
	unit1Fmt := selection.DiskFormat()
	unit1Req := selection.DiskRequest()
	if unit1Req != (packagestore.TapeRequest{}) {
		switch unit1Fmt {
		case packagestore.AtaDiskFormat:
			if !hasAta || !hasWindow {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: ATA disk requires paged ATA and HPS window interfaces")
			}
			media1Fmt = packagestore.AtaDiskFormat
			media1BaseSHA = unit1Req.SHA256
			media1Req = unit1Req
		case packagestore.AtapiCdFormat:
			if capabilities&cg.FesComputerCapabilityMediaAtapiCd == 0 || !hasWindow {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: ATAPI CD requires fes.media.atapi-cd and HPS window interfaces")
			}
			media1Fmt = packagestore.AtapiCdFormat
			media1BaseSHA = unit1Req.SHA256
			media1Req = unit1Req
		case packagestore.AtariStFloppyFormat:
			if capabilities&cg.FesComputerCapabilityMediaAtariStFloppy == 0 || !computer.AtariStSizeAdmitted(uint32(len(unit1)), capabilities&cg.FesComputerCapabilityMediaAtariStFloppyGeometry != 0) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid Atari ST unit-1 floppy geometry or capability")
			}
			disk = unit1
			media1Fmt = unit1Fmt
			media1BaseSHA = sha256HexBytes(unit1)
		case packagestore.PcxtFloppyFormat:
			if capabilities&(cg.FesComputerCapabilityMediaPcxtFloppy|cg.FesComputerCapabilityMediaPcFloppy) == 0 || len(unit1) == 0 || len(unit1)%512 != 0 {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid PC unit-1 floppy size or capability")
			}
			disk = unit1
			media1Fmt = unit1Fmt
			media1BaseSHA = sha256HexBytes(unit1)
		case packagestore.PcFloppyFormat:
			if capabilities&cg.FesComputerCapabilityMediaPcFloppy == 0 || !hasWindow || !protocol.AdmitPcFloppySize(int64(len(unit1))) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid PC floppy size or capability")
			}
			disk = unit1
			media1Fmt = unit1Fmt
			media1BaseSHA = sha256HexBytes(unit1)
		case packagestore.SpectrumDiskFormat:
			disk = unit1
			media1Fmt = unit1Fmt
			media1BaseSHA = sha256HexBytes(unit1)
		case packagestore.C64TapeFormat:
			if capabilities&cg.FesComputerCapabilityMediaC64Tape == 0 || !protocol.ValidC64Tape(unit1) {
				return nil, nil, "", "", "", "", packagestore.TapeRequest{}, errors.New("native fabric: invalid C64 TAP unit-1 media")
			}
			disk = unit1
			media1Fmt = unit1Fmt
			media1BaseSHA = sha256HexBytes(unit1)
		default:
			return nil, nil, "", "", "", "", packagestore.TapeRequest{}, fmt.Errorf("native fabric: unsupported unit-1 media format %q", unit1Fmt)
		}
	}
	return tape, disk, media0Fmt, media0BaseSHA, media1Fmt, media1BaseSHA, media1Req, nil
}

func hasMediaCapability(caps, flag uint32) bool {
	return caps&flag != 0
}
