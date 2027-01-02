// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
)

// These private records describe compatibility assertions, not authentication
// or observations of running hardware. The platform record is compiled by the
// board builder; a selected package may only request an exact match to it.
type programPlatform struct {
	Format                 int    `json:"format"`
	Scope                  string `json:"scope"`
	Platform               string `json:"platform"`
	Device                 string `json:"device"`
	ProgrammingProfile     string `json:"programming_profile"`
	ABI                    string `json:"abi"`
	Major                  uint16 `json:"abi_major"`
	Minor                  uint16 `json:"abi_minor"`
	ControlABI             uint32 `json:"control_abi"`
	HPSIOHash              string `json:"hps_io_hash"`
	PFGIdentity            string `json:"pfg_identity"`
	HPSParametersSHA256    string `json:"hps_parameters_sha256"`
	HPSConfigurationSHA256 string `json:"hps_configuration_sha256"`
	MasterInventorySHA256  string `json:"master_inventory_sha256"`
}

type programPlatformSource struct {
	Format            int             `json:"format"`
	Scope             string          `json:"scope"`
	BootContextSHA256 string          `json:"boot_context_sha256"`
	Platform          programPlatform `json:"platform"`
}

type selectedProgramRecord struct {
	Format    int             `json:"format"`
	Scope     string          `json:"scope"`
	PackageID string          `json:"package_id"`
	BuildID   string          `json:"build_id"`
	Platform  programPlatform `json:"platform"`
	Control   hpsControlMap   `json:"control"`
	Computer  computerMap     `json:"computer"`
}

type selectedROMProgramRecord struct {
	selectedProgramRecord
	ROM              romControlMap `json:"rom"`
	ROMReceiptSHA256 string        `json:"rom_receipt_sha256"`
}

// decodeCompleteRecord rejects missing, duplicate, unknown and noncanonical
// fields recursively, including a missing false-valued hardware assertion.
func decodeCompleteRecord(raw []byte, limit int, value any) error {
	if len(raw) == 0 || len(raw) > limit {
		return errors.New("native fabric: bounded complete program record required")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("native fabric: trailing program record")
	}
	canonical, err := canonicalProgramRecord(value)
	if err != nil || !bytes.Equal(raw, canonical) {
		return errors.New("native fabric: program record is incomplete or noncanonical")
	}
	return nil
}

func canonicalProgramRecord(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var fields any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&fields); err != nil {
		return nil, err
	}
	raw, err = json.Marshal(fields)
	return append(raw, '\n'), err
}

// ProgramLoader keeps immutable boot/platform facts separate from each
// retained program. Construct it only from board-compiled source and maps.
// It permits the compiled contained computer resources. The normal profile
// additionally requires shared ABI semantics and native driver support. Neither
// path supplies a new master, data release or BootHandoffVerifier.
type ProgramLoader struct {
	boot            *HPSContextVerifier
	platform        programPlatform
	configuration   coldConfigurationMap
	control         hpsControlMap
	computer        computerMap
	support         *runtimeadmission.DriverSupport
	uploadSupport   *runtimeadmission.DriverSupport
	compatibility   *runtimeadmission.RuntimeCompatibility
	menu            *menuProgramDriver
	spectrum48      *uploadShellProgram
	sharedCoreShell     bool
	de25Standard        bool
	de25StandardScanout bool
	planCache           *preflightCache
}

func NewProgramLoader(boot *HPSContextVerifier, compiledSource, control, configuration, computerRaw []byte) (*ProgramLoader, error) {
	if boot == nil {
		return nil, errors.New("native fabric: immutable boot verifier required")
	}
	var source programPlatformSource
	if err := decodeCompleteRecord(compiledSource, 8192, &source); err != nil {
		return nil, err
	}
	p, c := source.Platform, boot.context
	if source.Format != 1 || source.Scope != "nano-program-platform-source-v1" || source.BootContextSHA256 != hex.EncodeToString(boot.digest[:]) ||
		p.Format != 2 || p.Scope != "nano-contained-program-platform-v2" ||
		p.Platform != c.Platform || p.Device != c.Device || p.ProgrammingProfile != c.ProgrammingProfile ||
		p.ABI != c.ABI || p.Major != c.Major || p.Minor != c.Minor || p.ControlABI != c.ControlABI ||
		p.HPSIOHash != c.HPSIOHash || p.PFGIdentity != c.PFGIdentity ||
		!nonzeroDigest(p.HPSParametersSHA256) || !nonzeroDigest(p.HPSConfigurationSHA256) || !nonzeroDigest(p.MasterInventorySHA256) {
		return nil, errors.New("native fabric: program platform differs from compiled boot source")
	}
	ctrl, err := boot.checkedControlMap(control)
	if err != nil {
		return nil, err
	}
	config, err := boot.configurationMap(configuration)
	if err != nil {
		return nil, err
	}
	comp, err := boot.checkedComputerMap(control, computerRaw)
	if err != nil {
		return nil, err
	}
	if heldROMProfile(boot.context.ProgrammingProfile) {
		controlSHA, computerSHA := sha256.Sum256(control), sha256.Sum256(computerRaw)
		if boot.rom == nil || boot.rom.ControlMapSHA256 != hex.EncodeToString(controlSHA[:]) || boot.rom.ComputerMapSHA256 != hex.EncodeToString(computerSHA[:]) {
			return nil, errors.New("native fabric: loader lacks its compiled held-ROM resources")
		}
	}
	interfaces := []runtimeadmission.Contract{{ID: "fes.embedded.control", Major: 1}}
	if boot.rom != nil {
		interfaces = append(interfaces, runtimeadmission.Contract{ID: "fes.embedded.rom", Major: 1})
	}
	if p.ProgrammingProfile == NativeComputerProfile {
		// checkedComputerMap fixes capabilities to video, HID and ZX81 tape;
		// checkedROMMap fixes the separate firmware transport. Selections cannot
		// advertise drivers or enlarge these board-compiled resources.
		interfaces = []runtimeadmission.Contract{{ID: "fes.video.fixed-720p60", Major: 1},
			{ID: "fes.keyboard.hid", Major: 1}, {ID: "fes.media.zx81-tape", Major: 1},
			{ID: "fes.embedded.rom", Major: 1}}
	}
	drivers := []runtimeadmission.Driver{{
		Profile: p.ProgrammingProfile, ABI: runtimeadmission.Contract{ID: p.ABI, Major: int64(p.Major), Minor: int64(p.Minor)}, Interfaces: interfaces,
	}}
	loader := &ProgramLoader{
		boot:          boot,
		platform:      p,
		configuration: config,
		control:       ctrl,
		computer:      comp,
		planCache:     newPreflightCache(preflightCacheMaxEntries, preflightCacheMaxBytes),
	}
	if p.ProgrammingProfile == NativeComputerProfile {
		semantic, err := runtimeadmission.NewNanoComputerCompatibility()
		if err != nil {
			return nil, err
		}
		loader.compatibility, err = runtimeadmission.NewRuntimeCompatibility(semantic, drivers)
		if err == nil {
			loader.uploadSupport, err = runtimeadmission.NewDriverSupport(runtimeadmission.Target{Platform: p.Platform, Device: p.Device},
				[]runtimeadmission.Driver{spectrum48UploadDriver(), c64UploadDriver()})
		}
	} else {
		loader.support, err = runtimeadmission.NewDriverSupport(runtimeadmission.Target{Platform: p.Platform, Device: p.Device}, drivers)
	}
	if err != nil {
		return nil, err
	}
	return loader, nil
}

// selectedProgram is private, fully retained and never modified after preflight.
// Public observations, caller maps and package metadata cannot construct it.
type selectedProgram struct {
	role             programRole
	menu             *selectedMenuProgram
	loader           *ProgramLoader
	identity         fabricmodel.PackageIdentity
	configuration    coldConfigurationMap
	computer         computerMap
	controlRaw       []byte
	configurationRaw []byte
	computerRaw      []byte
	rom              []byte
	firmware         []byte
	romReceipt       string
	tape             []byte
	disk             []byte
	standardCore     bool
	standardScanout  bool
	misterShell      bool
	coreV2           bool
	coherentArena    bool
	dreamcast        bool
	disc             *dreamcastDisc
	hasHPSWindow     bool
	hasAtaPaged      bool
	hasFirmware      bool
	descriptor       corepackage.Descriptor
	media0Format     string
	media0Ext        string
	media0BaseSHA    string
	media1Format     string
	media1BaseSHA    string
	media1Req        packagestore.TapeRequest
}

// Preflight validates the selected package and its retained metadata while SD
// remains usable. Payload digests are derived from that archive, never a
// compiled per-core table. No firmware call or reservation occurs here.
func (l *ProgramLoader) Preflight(selection *packagestore.Selection) (*StoredConfigurationPlan, error) {
	if l == nil || l.boot == nil || selection == nil {
		return nil, errors.New("native fabric: program loader and retained selection required")
	}
	i := selection.Inspection()
	d := i.Descriptor
	switch d.Target.ProgrammingProfile {
	case c64Profile:
		if l.sharedCoreShell {
			return l.preflightUpload(selection, nil)
		}
	case HPSFirstMenuProfile:
		return l.preflightMenu(selection)
	case spectrum48Profile:
		if l.spectrum48 != nil || l.sharedCoreShell {
			return l.preflightUpload(selection, l.spectrum48)
		}
	case de25StandardProfile:
		if l.de25Standard {
			return l.preflightDE25Standard(selection)
		}
	case de25MisterShellProfile, runtimeadmission.DE25LinuxDreamcastProfile, runtimeadmission.DE25CoreV2Profile:
		if l.de25Standard {
			return l.preflightDE25Direct(selection)
		}
	}
	p := l.platform
	if d.Target.ProgrammingProfile != p.ProgrammingProfile {
		return nil, errors.New("native fabric: selected programming profile has no matching compiled platform")
	}
	var record selectedProgramRecord
	romMode := l.boot.rom != nil
	var romRecord *romControlMap
	var romReceipt string
	if romMode {
		var rr selectedROMProgramRecord
		if err := decodeCompleteRecord(selection.Metadata(), 16<<10, &rr); err != nil {
			return nil, err
		}
		record, romRecord, romReceipt = rr.selectedProgramRecord, &rr.ROM, rr.ROMReceiptSHA256
	} else {
		if err := decodeCompleteRecord(selection.Metadata(), 16<<10, &record); err != nil {
			return nil, err
		}
	}
	format, scope := int64(2), "nano-selected-program-v1"
	if romMode {
		format, scope = 3, "nano-selected-rom-program-v1"
	}
	if record.Format != 1 || record.Scope != scope || record.Platform != p ||
		record.PackageID != i.PackageID || record.BuildID != d.Build.ID ||
		d.Format != format || (!romMode && selection.Linked() != nil) || d.Target.Platform != p.Platform || d.Target.Device != p.Device ||
		d.ABI.ID != p.ABI || d.ABI.Major != int64(p.Major) || d.ABI.Minor != int64(p.Minor) ||
		d.Payload.Size <= 0 || d.Payload.Size > MaxProgramBytes || d.Payload.Size%4 != 0 {
		return nil, errors.New("native fabric: selected package differs from the contained platform contract")
	}
	if _, err := BuildWords(d.Build.ID); err != nil {
		return nil, err
	}
	var admissionErr error
	if l.platform.ProgrammingProfile == NativeComputerProfile {
		admissionErr = l.compatibility.CheckArchive(selection.Archive(), i.PackageID)
	} else {
		admissionErr = l.support.CheckArchive(selection.Archive(), i.PackageID)
	}
	if admissionErr != nil {
		return nil, admissionErr
	}
	tape := selection.Tape()
	if len(tape) != 0 {
		declared := false
		for _, iface := range d.Interfaces {
			declared = declared || iface.ID == "fes.media.zx81-tape" && iface.Major == 1 && iface.Minor == 0
		}
		if selection.TapeFormat() != "" || p.ProgrammingProfile != NativeComputerProfile || !declared ||
			len(tape) < int(cg.FesComputerZx81TapeMinBytes) || len(tape) > int(cg.FesDe25ComputerZx81TapeMaxBytes) {
			return nil, errors.New("native fabric: selected package and native driver must support this tape")
		}
	}
	id := fabricmodel.PackageIdentity{PackageID: i.PackageID, BuildID: d.Build.ID, ProgrammedSHA256: d.Payload.SHA256,
		CoreID: d.Core.ID, Platform: d.Target.Platform, Device: d.Target.Device, ProgrammingProfile: d.Target.ProgrammingProfile,
		ABI: d.ABI.ID, Major: uint16(d.ABI.Major), Minor: uint16(d.ABI.Minor)}
	target := l.boot.context
	target.PackageID, target.BuildID = id.PackageID, id.BuildID
	control, err := canonicalProgramRecord(record.Control)
	if err != nil {
		return nil, err
	}
	ctrl, err := checkedControlMapFor(target, control)
	if err != nil {
		return nil, err
	}
	// The selected compiler handoff may differ. All addresses, stop policy and
	// bridge geometry must equal the platform's compiled maps.
	normal := ctrl
	normal.PackageID, normal.BuildID, normal.HandoffSHA256 = l.control.PackageID, l.control.BuildID, l.control.HandoffSHA256
	normalRaw, _ := canonicalProgramRecord(normal)
	compiledRaw, _ := canonicalProgramRecord(l.control)
	if !bytes.Equal(normalRaw, compiledRaw) {
		return nil, errors.New("native fabric: selected control map changes platform hardware")
	}
	computerRaw, err := canonicalProgramRecord(record.Computer)
	if err != nil {
		return nil, err
	}
	comp, err := checkedComputerMapFor(target, control, computerRaw)
	if err != nil {
		return nil, err
	}
	normalComp := comp
	normalComp.PackageID, normalComp.BuildID = l.computer.PackageID, l.computer.BuildID
	normalComp.ControlMapSHA256, normalComp.HandoffSHA256 = l.computer.ControlMapSHA256, l.computer.HandoffSHA256
	normalComp.EndpointSHA256, normalComp.WrapperSHA256 = l.computer.EndpointSHA256, l.computer.WrapperSHA256
	if normalComp != l.computer {
		return nil, errors.New("native fabric: selected computer changes platform hardware")
	}
	var romImage []byte
	if romMode {
		romRaw, err := canonicalProgramRecord(romRecord)
		if err != nil {
			return nil, err
		}
		rm, err := checkedROMMapFor(target, control, computerRaw, romRaw)
		if err != nil {
			return nil, err
		}
		normal := rm
		bootROM := l.boot.rom
		normal.PackageID, normal.BuildID = bootROM.PackageID, bootROM.BuildID
		normal.ControlMapSHA256, normal.ComputerMapSHA256, normal.HandoffSHA256 = bootROM.ControlMapSHA256, bootROM.ComputerMapSHA256, bootROM.HandoffSHA256
		normal.Bytes, normal.SourceSHA256 = bootROM.Bytes, bootROM.SourceSHA256
		normalRaw, _ := canonicalProgramRecord(normal)
		compiledRaw, _ := canonicalProgramRecord(bootROM)
		linked := selection.Linked()
		if !bytes.Equal(normalRaw, compiledRaw) || linked == nil || !nonzeroDigest(romReceipt) || linked.ReceiptSHA256() != romReceipt ||
			linked.Inspection().PackageID != i.PackageID || d.ROM == nil || d.ROM.Role != "firmware" || int64(rm.Bytes) != d.ROM.SourceSize {
			return nil, errors.New("native fabric: retained ROM or resources differ from selected program")
		}
		receipt := linked.Receipt()
		if receipt.PackageID != i.PackageID || receipt.ROMLink == nil || !receipt.ROMLink.ValidFor(d) || receipt.ROMLinks != nil || receipt.PartsComposition != nil {
			return nil, errors.New("native fabric: complete held-ROM activation receipt required")
		}
		reader, err := linked.Source(d.ROM.ID, "firmware")
		if err != nil {
			return nil, err
		}
		romImage, err = io.ReadAll(io.LimitReader(reader, d.ROM.SourceSize+1))
		sum := sha256.Sum256(romImage)
		if err != nil || len(romImage) != rm.Bytes || hex.EncodeToString(sum[:]) != receipt.ROMLink.SourceSHA256 {
			return nil, errors.New("native fabric: retained ROM bytes differ from private receipt")
		}
		id.ActivationReceiptSHA256 = romReceipt
	}
	data, config, err := l.loadConfiguredPayload(selection, id.PackageID, id.BuildID, id.ProgrammedSHA256, int(d.Payload.Size))
	if err != nil {
		return nil, err
	}
	if romMode {
		if _, _, err := programROMExtension(config.CoreSize, romImage); err != nil {
			return nil, err
		}
	}
	configurationRaw, err := canonicalProgramRecord(config)
	if err != nil {
		return nil, err
	}
	program := &selectedProgram{loader: l, identity: id, configuration: config, computer: comp,
		controlRaw: control, configurationRaw: configurationRaw, computerRaw: computerRaw, rom: romImage, romReceipt: romReceipt, tape: tape}
	if l.menu != nil {
		program.role = programRoleComputer
	}
	digest, ok := decodeSHA256Hex(config.CoreSHA256)
	return &StoredConfigurationPlan{state: &storedConfigurationPlan{v: l.boot, program: program, selection: selection,
		control: bytes.Clone(control), configuration: bytes.Clone(configurationRaw), payload: data,
		payloadDigest: digest, payloadValidated: ok}}, nil
}

func (l *ProgramLoader) loadConfiguredPayload(selection *packagestore.Selection, packageID, buildID, coreSHA256 string, coreSize int) ([]byte, coldConfigurationMap, error) {
	config := l.configuration
	config.PackageID, config.BuildID, config.CoreSHA256, config.CoreSize = packageID, buildID, coreSHA256, coreSize
	key := preflightCacheKey{
		packageID:  packageID,
		buildID:    buildID,
		coreSHA256: coreSHA256,
		coreSize:   coreSize,
		chunkBytes: config.ChunkBytes,
	}
	if payload, coreSHA384, chunkSHA384, ok := l.planCache.get(key); ok {
		config.CoreSHA384 = coreSHA384
		config.ChunkSHA384 = chunkSHA384
		return payload, config, nil
	}
	l.planCache.recordExtract()
	data, err := io.ReadAll(io.LimitReader(selection.Archive().Payload(), int64(coreSize)+1))
	if err != nil {
		return nil, coldConfigurationMap{}, err
	}
	if err := populateProgramConfiguration(&config, data); err != nil {
		return nil, coldConfigurationMap{}, err
	}
	l.planCache.put(key, data, config.CoreSHA384, config.ChunkSHA384)
	return data, config, nil
}

func (l *ProgramLoader) program(transfer *ConfigurationTransfer) (*selectedProgram, error) {
	if l == nil || transfer == nil || transfer.binding == nil || transfer.binding.verifier != l.boot ||
		transfer.binding.program == nil || transfer.binding.program.loader != l {
		return nil, errors.New("native fabric: transfer belongs to another program loader")
	}
	return transfer.binding.program, nil
}

func (l *ProgramLoader) OpenComputer(ctx context.Context, transfer *ConfigurationTransfer, limits computer.Limits) (*ComputerSession, error) {
	p, err := l.program(transfer)
	if err != nil {
		return nil, err
	}
	if p.role == programRoleMenu {
		return nil, errors.New("native fabric: menu completion cannot open computer controls")
	}
	return l.boot.OpenComputer(ctx, p.controlRaw, p.computerRaw, transfer, limits)
}

func (l *ProgramLoader) RetireConfiguration(transfer *ConfigurationTransfer, source HPSBootObservation) (ConfigurationRetirement, error) {
	p, err := l.program(transfer)
	if err != nil {
		return ConfigurationRetirement{}, err
	}
	return l.boot.RetireConfiguration(transfer, source, p.configurationRaw)
}

// Identity is the retained requested program, not a live FPGA observation.
func (p *StoredConfigurationPlan) Identity() fabricmodel.PackageIdentity {
	if p == nil || p.state == nil {
		return fabricmodel.PackageIdentity{}
	}
	if p.state.program != nil {
		return p.state.program.identity
	}
	return p.state.v.Identity()
}

func (t *ConfigurationTransfer) ProgramIdentity() (fabricmodel.PackageIdentity, bool) {
	if t == nil || t.binding == nil || t.binding.verifier == nil {
		return fabricmodel.PackageIdentity{}, false
	}
	if t.binding.program != nil {
		return t.binding.program.identity, true
	}
	return t.binding.verifier.Identity(), true
}

// Kept local so descriptor assertions never become a boot verification call.
func (v *HPSContextVerifier) programConfiguration(control, raw []byte, p *selectedProgram) (coldConfigurationMap, error) {
	menu := p != nil && p.loader != nil && p.loader.boot == v && p.loader.menu != nil && p.role == programRoleMenu && p.menu != nil
	firmwareOK := p != nil && ((p.standardCore && !p.hasFirmware) || computer.ValidFirmwareUploadSize(int64(len(p.firmware))))
	upload := p != nil && p.loader != nil && p.loader.boot == v && (p.loader.spectrum48 != nil || p.loader.sharedCoreShell || p.loader.de25Standard) &&
		p.role.isUploadShell() && firmwareOK && len(p.rom) == 0
	prShell := p != nil && p.loader != nil && p.loader.boot == v && p.role == programRolePRShell && len(p.rom) == 0
	if v != nil && v.rom != nil && !menu && !upload && !prShell && (p == nil || len(p.rom) == 0) {
		return coldConfigurationMap{}, errors.New("native fabric: ROM configuration requires its retained selected program")
	}
	if p == nil {
		if _, err := v.checkedControlMap(control); err != nil {
			return coldConfigurationMap{}, err
		}
		return v.configurationMap(raw)
	}
	if p.loader == nil || p.loader.boot != v || !bytes.Equal(control, p.controlRaw) || !bytes.Equal(raw, p.configurationRaw) {
		return coldConfigurationMap{}, errors.New("native fabric: selected program maps differ from retained binding")
	}
	return p.configuration, nil
}

// ROMReceiptSHA256 is cached retained-content evidence, not live ROM completion.
func (p *StoredConfigurationPlan) ROMReceiptSHA256() string {
	if p == nil || p.state == nil || p.state.program == nil {
		return ""
	}
	return p.state.program.romReceipt
}
