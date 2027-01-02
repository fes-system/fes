// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

const atariSTTrackImageBytes = uint32(2752512)

func isM13LowerHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < want; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isM13AbsPath(p string) bool {
	return len(p) > 0 && len(p) <= 4095 && strings.HasPrefix(p, "/") && !strings.ContainsRune(p, 0)
}

func isM13ValidLibraryGameID(game string) bool {
	if len(game) == 0 || len(game) > 256 || game[0] == '-' || game[len(game)-1] == '-' {
		return false
	}
	hyphen := false
	for i := 0; i < len(game); i++ {
		c := game[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
		if c == '-' && hyphen {
			return false
		}
		hyphen = c == '-'
	}
	return true
}

func isM13Present(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func decodeStrictJSONObject(raw json.RawMessage, dst any) bool {
	if !isM13Present(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if !isM13Present(raw) {
		return nil
	}
	out := make(json.RawMessage, len(raw))
	copy(out, raw)
	return out
}

func isM13PCFloppySizeAdmitted(size uint32) bool {
	switch size {
	case 163840, 184320, 327680, 368640, 737280, 901120, 1228800, 1474560, 1720320, 2752512, 2949120:
		return true
	default:
		return false
	}
}

func inferM13AtariSTGeometry(size uint32) bool {
	matches := 0
	for t := cg.FesComputerAtariStFloppyGeometryMinTracks; t <= cg.FesComputerAtariStFloppyGeometryMaxTracks; t++ {
		for h := cg.FesComputerAtariStFloppyGeometryMinHeads; h <= cg.FesComputerAtariStFloppyGeometryMaxHeads; h++ {
			for s := cg.FesComputerAtariStFloppyGeometryMinSectors; s <= cg.FesComputerAtariStFloppyGeometryMaxSectors; s++ {
				if t*h*s*cg.FesComputerAtariStFloppySectorBytes == size {
					matches++
				}
			}
		}
	}
	return matches == 1
}

type romLinkWire struct {
	ROMID            *string `json:"rom_id"`
	MapSHA256        *string `json:"map_sha256"`
	SourceSHA256     *string `json:"source_sha256"`
	ProgrammedSHA256 *string `json:"programmed_sha256"`
	SourceSize       *int64  `json:"source_size"`
	ProgrammedSize   *int64  `json:"programmed_size"`
}

func isValidROMLink(raw json.RawMessage) bool {
	var link romLinkWire
	if !decodeStrictJSONObject(raw, &link) {
		return false
	}
	if link.ROMID == nil || *link.ROMID == "" || strings.ContainsRune(*link.ROMID, 0) {
		return false
	}
	if link.MapSHA256 == nil || !isM13LowerHexLen(*link.MapSHA256, 64) ||
		link.SourceSHA256 == nil || !isM13LowerHexLen(*link.SourceSHA256, 64) ||
		link.ProgrammedSHA256 == nil || !isM13LowerHexLen(*link.ProgrammedSHA256, 64) {
		return false
	}
	if link.SourceSize == nil || *link.SourceSize <= 0 ||
		link.ProgrammedSize == nil || *link.ProgrammedSize <= 0 {
		return false
	}
	return true
}

type romSourceWire struct {
	ID           *string `json:"id"`
	Role         *string `json:"role"`
	SourceSHA256 *string `json:"source_sha256"`
	SourceSize   *int64  `json:"source_size"`
}

type romLinksWire struct {
	Sources          []romSourceWire `json:"sources"`
	MapSHA256        *string         `json:"map_sha256"`
	ProgrammedSHA256 *string         `json:"programmed_sha256"`
	ProgrammedSize   *int64          `json:"programmed_size"`
}

func isValidROMLinks(raw json.RawMessage) bool {
	var links romLinksWire
	if !decodeStrictJSONObject(raw, &links) || len(links.Sources) != 2 {
		return false
	}
	wantRoles := [2]string{"firmware", "cartridge"}
	var totalSize int64
	for i, src := range links.Sources {
		if src.ID == nil || *src.ID == "" || len(*src.ID) > 96 || strings.ContainsRune(*src.ID, 0) {
			return false
		}
		if src.Role == nil || *src.Role != wantRoles[i] {
			return false
		}
		if src.SourceSHA256 == nil || !isM13LowerHexLen(*src.SourceSHA256, 64) {
			return false
		}
		if src.SourceSize == nil || *src.SourceSize < 1024 || *src.SourceSize > 262144 || *src.SourceSize%1024 != 0 {
			return false
		}
		totalSize += *src.SourceSize
	}
	if *links.Sources[0].ID == *links.Sources[1].ID || totalSize > 262144 {
		return false
	}
	if links.MapSHA256 == nil || !isM13LowerHexLen(*links.MapSHA256, 64) ||
		links.ProgrammedSHA256 == nil || !isM13LowerHexLen(*links.ProgrammedSHA256, 64) {
		return false
	}
	if links.ProgrammedSize == nil || *links.ProgrammedSize < 1 || *links.ProgrammedSize > 33554432 {
		return false
	}
	return true
}

func parseCompositionObject(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	if !isM13Present(raw) {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func (e *Engine) ensureIdleForAdvancedLoadLocked() *ErrorPayload {
	if e.rebootRequired {
		return &ErrorPayload{
			Code:    "idle_failed",
			Message: "runtime requires reboot before loading another core",
			Phase:   "recovery",
		}
	}
	if e.state != "idle" || e.hasActiveBitmap {
		return &ErrorPayload{
			Code:    "busy",
			Message: "stop the active runtime session before loading a core",
			Phase:   "request",
		}
	}
	return nil
}

func (e *Engine) dispatchAdvancedLoad(ctx context.Context, out AdvancedLoaderRequest) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureIdleForAdvancedLoadLocked(); err != nil {
		return e.snapshotLocked(err)
	}
	if e.cfg.AdvancedLoaders == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "advanced core loader is unavailable", Phase: "compatibility"})
	}
	sess, errPayload := e.cfg.AdvancedLoaders.HandleAdvancedLoad(ctx, out)
	if errPayload != nil {
		return e.snapshotLocked(errPayload)
	}
	if sess == nil || sess.ActivePackage == nil || sess.ActivePackage.PackageID != out.PackageID {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "core_mismatch",
			Message: "advanced loader did not return matching active package metadata",
			Phase:   "identity",
		})
	}
	copied := *sess.ActivePackage
	e.activePackage = &copied
	if copied.Descriptor.Core.ID != "" {
		core := copied.Descriptor.Core.ID
		e.activeCore = &core
	} else {
		e.activeCore = nil
	}
	var activeIfaces []Interface
	if sess.ActiveInterfaces != nil {
		activeIfaces = append([]Interface(nil), sess.ActiveInterfaces...)
	} else if derived, compatErr := checkPackageCompatibility(copied.Descriptor, defaultCapabilities()); compatErr == nil {
		activeIfaces = derived
	}
	e.activeInterfaces = activeIfaces
	if len(sess.MediaUnits) > 0 {
		e.mediaUnits = append([]protocol.MediaUnitStatus(nil), sess.MediaUnits...)
	} else {
		e.mediaUnits = nil
	}
	e.shell = sess.Shell
	e.activeOverlay = sess.Overlay
	e.resetInputLocked()
	e.hasActiveBitmap = true
	e.generation++
	e.state = "running_development"
	e.execution = "development"
	e.lastError = nil
	return e.snapshotLocked(nil)
}

func extractInitialMediaGameID(raw json.RawMessage) (string, bool) {
	var obj struct {
		GameID *string `json:"game_id"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil || obj.GameID == nil {
		return "", false
	}
	return *obj.GameID, true
}

// LoadComposedCore validates and dispatches load_composed_core (ADR 0019 Stage 2b M13).
func (e *Engine) LoadComposedCore(ctx context.Context, req Request) Response {
	if !isM13AbsPath(req.PackagePath) || !isM13LowerHexLen(req.PackageID, 64) {
		return e.errorResponse("invalid_request", "invalid composition paths or package identity", "request")
	}
	comp, ok := parseCompositionObject(req.Composition)
	if !ok {
		return e.errorResponse("invalid_request", "load_composed_core requires a composition object", "request")
	}
	if _, isStatic := comp["base_sha256"]; isStatic {
		if isM13Present(req.Expansions) || req.PayloadPath != "" {
			return e.errorResponse("invalid_request", "invalid static composition package", "request")
		}
	} else if isM13Present(req.Expansions) {
		if req.ExpansionPath != "" {
			return e.errorResponse("invalid_request", "invalid composition paths or package identity", "request")
		}
	} else {
		if !isM13AbsPath(req.ExpansionPath) || !isM13AbsPath(req.PayloadPath) {
			return e.errorResponse("invalid_request", "invalid composition paths or package identity", "request")
		}
	}
	return e.dispatchAdvancedLoad(ctx, AdvancedLoaderRequest{
		Operation:     req.Operation,
		PackagePath:   req.PackagePath,
		PackageID:     req.PackageID,
		ExpansionPath: req.ExpansionPath,
		PayloadPath:   req.PayloadPath,
		Composition:   cloneRaw(req.Composition),
		Expansions:    cloneRaw(req.Expansions),
	})
}

// LoadROMCore validates and dispatches load_rom_core, load_rom_library_core,
// and load_rom_composed_core (ADR 0019 Stage 2b M13).
func (e *Engine) LoadROMCore(ctx context.Context, req Request) Response {
	library := req.Operation == "load_rom_library_core"
	composed := req.Operation == "load_rom_composed_core"
	twoSources := isM13Present(req.ROMLinks)
	slots := isM13Present(req.Expansions)
	parts := isM13Present(req.Parts)
	slotGame := composed && slots && !parts && !twoSources && (req.GameID != "" || req.DataRoot != "")
	upload := req.FirmwarePath != ""

	if upload && req.ProgrammedPath != "" {
		return e.errorResponse("invalid_request", "firmware_path cannot be combined with programmed_path", "request")
	}
	if upload && (twoSources || composed) {
		return e.errorResponse("invalid_request", "firmware_path requires a single-ROM plain or library load", "request")
	}
	if twoSources && isM13Present(req.ROMLink) {
		return e.errorResponse("invalid_request", "rom_link and rom_links are mutually exclusive", "request")
	}
	if (isM13Present(req.ATADisk) || isM13Present(req.Floppies) || isM13Present(req.CDImage)) && isM13Present(req.InitialMedia) {
		return e.errorResponse("invalid_request", "a firmware load cannot combine initial_media with ata_disk, floppies or cd_image", "request")
	}
	if !library && (isM13Present(req.ATADisk) || isM13Present(req.Floppies) || isM13Present(req.CDImage)) {
		return e.errorResponse("invalid_request", "ata_disk, floppies and cd_image require load_rom_library_core", "request")
	}
	if !upload && (isM13Present(req.ATADisk) || isM13Present(req.Floppies) || isM13Present(req.CDImage)) {
		return e.errorResponse("invalid_request", "library disks require firmware_path upload", "request")
	}
	if twoSources && isM13Present(req.InitialMedia) {
		return e.errorResponse("invalid_request", "initial_media requires a single-ROM load and object", "request")
	}
	if !isM13AbsPath(req.PackagePath) || !isM13LowerHexLen(req.PackageID, 64) {
		return e.errorResponse("invalid_request", "invalid ROM load paths or identity", "request")
	}
	prog := req.ProgrammedPath
	if upload {
		prog = req.FirmwarePath
	}
	if !isM13AbsPath(prog) {
		return e.errorResponse("invalid_request", "invalid ROM load paths or identity", "request")
	}
	if twoSources {
		if !isValidROMLinks(req.ROMLinks) {
			return e.errorResponse("invalid_request", "invalid ROM links", "request")
		}
	} else if !isValidROMLink(req.ROMLink) {
		return e.errorResponse("invalid_request", "invalid ROM link identity", "request")
	}
	if library || slotGame {
		if !isM13AbsPath(req.DataRoot) {
			return e.errorResponse("invalid_request", "invalid initialized core data root", "request")
		}
		if req.GameID != "" {
			if twoSources || !isM13ValidLibraryGameID(req.GameID) {
				return e.errorResponse("invalid_request", "invalid core-data game identity", "request")
			}
		} else if slotGame {
			return e.errorResponse("invalid_request", "slotted core data requires a game identity", "request")
		}
		if isM13Present(req.InitialMedia) && req.GameID != "" {
			if gameID, ok := extractInitialMediaGameID(req.InitialMedia); !ok || gameID != req.GameID {
				return e.errorResponse("invalid_request", "initial_media game_id must match request game_id", "request")
			}
		}
	}
	if composed {
		if _, ok := parseCompositionObject(req.Composition); !ok {
			return e.errorResponse("invalid_request", "composed ROM load requires a composition object", "request")
		}
		if !parts && !slots && !isM13AbsPath(req.ExpansionPath) {
			return e.errorResponse("invalid_request", "composed ROM load requires expansion_path, expansions, or parts", "request")
		}
	}
	return e.dispatchAdvancedLoad(ctx, AdvancedLoaderRequest{
		Operation:      req.Operation,
		PackagePath:    req.PackagePath,
		PackageID:      req.PackageID,
		DataRoot:       req.DataRoot,
		GameID:         req.GameID,
		FirmwarePath:   req.FirmwarePath,
		ProgrammedPath: req.ProgrammedPath,
		ExpansionPath:  req.ExpansionPath,
		PayloadPath:    req.PayloadPath,
		Composition:    cloneRaw(req.Composition),
		Expansions:     cloneRaw(req.Expansions),
		Parts:          cloneRaw(req.Parts),
		ROMLink:        cloneRaw(req.ROMLink),
		ROMLinks:       cloneRaw(req.ROMLinks),
		InitialMedia:   cloneRaw(req.InitialMedia),
		ATADisk:        cloneRaw(req.ATADisk),
		Floppies:       cloneRaw(req.Floppies),
		CDImage:        cloneRaw(req.CDImage),
	})
}

// LoadInitializedCore validates and dispatches load_initialized_core,
// load_initialized_library_core, and load_initialized_composed_core (ADR 0019 Stage 2b M13).
func (e *Engine) LoadInitializedCore(ctx context.Context, req Request) Response {
	library := req.Operation == "load_initialized_library_core"
	composed := req.Operation == "load_initialized_composed_core"
	if !isM13AbsPath(req.PackagePath) || !isM13AbsPath(req.ProgrammedPath) ||
		!isM13LowerHexLen(req.PackageID, 64) || !isM13LowerHexLen(req.ProgrammedSHA256, 64) {
		return e.errorResponse("invalid_request", "invalid initialized core paths or digest", "request")
	}
	if library && !isM13AbsPath(req.DataRoot) {
		return e.errorResponse("invalid_request", "invalid initialized core data root", "request")
	}
	if composed {
		if _, ok := parseCompositionObject(req.Composition); !ok {
			return e.errorResponse("invalid_request", "initialized composed core requires a composition object", "request")
		}
		if !isM13Present(req.Expansions) && (!isM13AbsPath(req.ExpansionPath) || !isM13AbsPath(req.PayloadPath)) {
			return e.errorResponse("invalid_request", "invalid initialized composition paths", "request")
		}
	}
	return e.dispatchAdvancedLoad(ctx, AdvancedLoaderRequest{
		Operation:        req.Operation,
		PackagePath:      req.PackagePath,
		PackageID:        req.PackageID,
		DataRoot:         req.DataRoot,
		ProgrammedPath:   req.ProgrammedPath,
		ProgrammedSHA256: req.ProgrammedSHA256,
		ExpansionPath:    req.ExpansionPath,
		PayloadPath:      req.PayloadPath,
		Composition:      cloneRaw(req.Composition),
		Expansions:       cloneRaw(req.Expansions),
	})
}

// LoadLibraryCore validates and dispatches load_library_core (ADR 0019 Stage 2b M13).
func (e *Engine) LoadLibraryCore(ctx context.Context, req Request) Response {
	hasInitial := isM13Present(req.InitialMedia)
	hasNet := isM13Present(req.Net)
	if hasInitial && (isM13Present(req.ATADisk) || isM13Present(req.Floppies) || isM13Present(req.CDImage) ||
		isM13Present(req.MIDI) || isM13Present(req.Serial) || hasNet) {
		return e.errorResponse("invalid_request", "library load cannot combine initial_media with ata_disk, floppies, cd_image, midi, serial or net", "request")
	}
	if !isM13AbsPath(req.PackagePath) || !isM13AbsPath(req.DataRoot) || !isM13LowerHexLen(req.PackageID, 64) {
		return e.errorResponse("invalid_request", "invalid core-data package or root", "request")
	}
	if req.GameID != "" && !isM13ValidLibraryGameID(req.GameID) {
		return e.errorResponse("invalid_request", "invalid core-data game identity", "request")
	}
	if hasInitial {
		if hasNet || req.GameID == "" {
			return e.errorResponse("invalid_request", "initial_media game_id must match request game_id", "request")
		}
		if gameID, ok := extractInitialMediaGameID(req.InitialMedia); !ok || gameID != req.GameID {
			return e.errorResponse("invalid_request", "initial_media game_id must match request game_id", "request")
		}
	}
	return e.dispatchAdvancedLoad(ctx, AdvancedLoaderRequest{
		Operation:    req.Operation,
		PackagePath:  req.PackagePath,
		PackageID:    req.PackageID,
		DataRoot:     req.DataRoot,
		GameID:       req.GameID,
		ATADisk:      cloneRaw(req.ATADisk),
		Floppies:     cloneRaw(req.Floppies),
		CDImage:      cloneRaw(req.CDImage),
		MIDI:         cloneRaw(req.MIDI),
		Serial:       cloneRaw(req.Serial),
		Net:          cloneRaw(req.Net),
		InitialMedia: cloneRaw(req.InitialMedia),
	})
}

// InsertLibraryMedia validates and dispatches insert_library_media (ADR 0019 Stage 2b M13).
func (e *Engine) InsertLibraryMedia(ctx context.Context, req Request) Response {
	if !isM13LowerHexLen(req.ExpectedPackageID, 64) || req.ExpectedGeneration == 0 ||
		uint32(req.Unit) >= cg.FesComputerMediaUnitCount {
		return e.errorResponse("invalid_request", "invalid media unit binding", "request")
	}
	minBytes := int64(cg.FesCoreMediaMinBytes)
	maxBytes := int64(cg.FesCoreMediaMaxBytes)
	if uint32(req.Unit) == cg.FesComputerAtapiCdUnit {
		minBytes = int64(cg.FesComputerAtapiCdMinBytes)
		maxBytes = int64(cg.FesComputerAtapiCdMaxBytes)
	}
	if !isM13AbsPath(req.Path) || req.Size < minBytes || req.Size > maxBytes {
		return e.errorResponse("invalid_request", "invalid media unit path or size", "request")
	}
	if !isM13AbsPath(req.DataRoot) || !isM13LowerHexLen(req.BaseMediaID, 64) || !isM13ValidLibraryGameID(req.GameID) {
		return e.errorResponse("invalid_request", "invalid library media identity", "request")
	}
	size := uint32(req.Size)
	pcFloppy := uint32(req.Unit) == cg.FesComputerPcFloppyUnitA || uint32(req.Unit) == cg.FesComputerPcFloppyUnitB
	if pcFloppy {
		if !isM13PCFloppySizeAdmitted(size) {
			return e.errorResponse("invalid_request", "invalid library disk geometry or identity", "request")
		}
	} else {
		if req.Unit != 0 || (size != cg.FesComputerC64DiskBytes && size != cg.FesComputerPcxtFloppyBytes &&
			size != atariSTTrackImageBytes && !inferM13AtariSTGeometry(size)) {
			return e.errorResponse("invalid_request", "invalid library disk geometry or identity", "request")
		}
	}
	var writeProtected bool
	if req.WriteProtected != nil {
		if !pcFloppy {
			return e.errorResponse("invalid_request", "write_protected is for pc386 floppy drives", "request")
		}
		writeProtected = *req.WriteProtected
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activePackage == nil || e.activePackage.PackageID != req.ExpectedPackageID || req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "library media binding mismatch", Phase: "request"})
	}
	if e.cfg.AdvancedLoaders == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "library media insertion is unavailable", Phase: "compatibility"})
	}
	return e.snapshotLocked(e.cfg.AdvancedLoaders.InsertLibraryMedia(ctx, AdvancedLoaderRequest{
		Operation:          req.Operation,
		ExpectedPackageID:  req.ExpectedPackageID,
		ExpectedGeneration: req.ExpectedGeneration,
		Path:               req.Path,
		Size:               size,
		Unit:               req.Unit,
		DataRoot:           req.DataRoot,
		GameID:             req.GameID,
		BaseMediaID:        req.BaseMediaID,
		WriteProtected:     writeProtected,
	}))
}
