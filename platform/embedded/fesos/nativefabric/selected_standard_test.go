// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	g "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func standardPackageFixture(
	t *testing.T,
	loader *ProgramLoader,
	spec runtimeadmission.DE25StandardCore,
	firmwareSize int,
	tape packagestore.TapeRequest,
	disk packagestore.TapeRequest,
) (packagestore.Request, map[string][]byte, []byte, []byte) {
	t.Helper()
	fixtures := "../../../../sources/FogCast/corepackage/testdata/core-bundle-v3"
	dir := t.TempDir()
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	payload := read("payloads/fes-fixture.rbf")

	var extra strings.Builder
	emitIface := func(id string, major, minor uint16, required bool) {
		extra.WriteString(fmt.Sprintf(`
[[interfaces]]
id = %q
major = %d
minor = %d
required = %v
`, id, major, minor, required))
	}
	// Emit DE25 standard shell interfaces matching runtimeadmission.de25StandardShell.
	emitIface("fes.video.fixed-720p60", 1, 0, true)
	emitIface("fes.audio.pcm-s16-stereo-48k", 1, 0, true)
	emitIface("fes.fabric.de25-scanout", 1, 3, true)
	emitIface("fes.video.session-display", 1, 0, true)
	emitIface("fes.fabric.video.display-plane", 1, 0, true)
	if spec.Gamepad {
		emitIface("fes.gamepad.ports", 1, 0, true)
	}
	if !spec.KeyEvents {
		emitIface("fes.keyboard.hid", 1, 0, true)
	}
	for _, ifc := range spec.Interfaces {
		emitIface(ifc.ID, ifc.Major, ifc.Minor, ifc.Required)
	}

	var rom []byte
	var linked *corepackage.LinkedArchive
	payloadSum := fmt.Sprintf("%x", sha256.Sum256(payload))
	formatVer := 2
	hasFirmware := spec.FirmwareBytes[0] > 0
	if hasFirmware {
		formatVer = 3
		if firmwareSize == 0 {
			firmwareSize = int(spec.FirmwareBytes[0])
		}
		romMap := fmt.Appendf(nil,
			`{"format":1,"device":%q,"encoding":"gp-firmware-upload-v1","base_sha256":%q,"source_size":%d}`,
			loader.platform.Device, payloadSum, firmwareSize,
		)
		if err := os.WriteFile(filepath.Join(dir, "rom-map.json"), romMap, 0600); err != nil {
			t.Fatal(err)
		}
		extra.WriteString(fmt.Sprintf(`
[rom]
id = "firmware"
role = "firmware"
source_size = %d
file = "rom-map.json"
size = %d
sha256 = %q
`, firmwareSize, len(romMap), fmt.Sprintf("%x", sha256.Sum256(romMap))))
	}

	manifest := fmt.Sprintf(`format = %d

[core]
id = %q
name = %q
description = "Synthetic DE25 standard test bundle."
version = "1.0.0"

[target]
platform = %q
device = %q
programming_profile = %q

[payload]
file = "core.rbf"
size = %d
sha256 = %q

[abi]
id = "fes.computer"
major = 1
minor = %d

[build]
id = "0123456789abcdef0123456789abcdef"
repository = "https://example.invalid/fes-standard"
revision = "1111111111111111111111111111111111111111"
recipe_sha256 = "2222222222222222222222222222222222222222222222222222222222222222"
toolchain = "synthetic fixture generator 1.0 (test-only)"
%s
`, formatVer, spec.ID, spec.ID, loader.platform.Platform, loader.platform.Device,
		runtimeadmission.DE25LinuxComputerProfile, len(payload), payloadSum, spec.ABIMinor, extra.String())

	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "core.rbf"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := corepackage.CanonicalArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := corepackage.RetainArchive(t.Context(), int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	inspection := archive.Inspection()
	d := inspection.Descriptor

	base := loader.control.ArchitecturalLWBase + loader.control.BridgeBase
	chunks := make([]string, (len(payload)-1)/loader.configuration.ChunkBytes+1)
	for idx := range chunks {
		start := idx * loader.configuration.ChunkBytes
		end := min(start+loader.configuration.ChunkBytes, len(payload))
		chunks[idx] = fmt.Sprintf("%x", sha512.Sum384(payload[start:end]))
	}
	record := uploadShellRecord{
		Format:            1,
		Scope:             "nano-compiled-de25-program-v1",
		BootContextSHA256: hex.EncodeToString(loader.boot.digest[:]),
		HandoffSHA256:     strings.Repeat("1", 64),
		PackageID:         inspection.PackageID,
		BuildID:           d.Build.ID,
		CoreSize:          len(payload),
		CoreSHA256:        d.Payload.SHA256,
		CoreSHA384:        fmt.Sprintf("%x", sha512.Sum384(payload)),
		ChunkSHA384:       chunks,
		ComputerCPUBase:   base + uint64(cg.FesDe25ComputerPeripheralOffset),
		ScanoutCPUBase:    base + uint64(cg.FesDe25ScanoutPeripheralOffset),
		ProbeCPUBase:      loader.control.FabricStop.ProbeCPUBase,
	}

	prefix := "FES/" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(spec.ID))
	files := map[string][]byte{
		prefix + ".FCP": raw,
	}
	req := packagestore.Request{
		Path:         prefix + ".FCP",
		PackageID:    inspection.PackageID,
		MetadataPath: prefix + ".JSN",
		Tape:         tape,
		Disk:         disk,
	}
	if d.Format == 3 && d.ROM != nil {
		rom = bytes.Repeat([]byte{0x42, 0x99}, int(d.ROM.SourceSize)/2)
		linked, err = archive.LinkROMs(t.Context(), []corepackage.ROMSource{{ID: d.ROM.ID, Role: d.ROM.Role, Data: rom}})
		if err != nil {
			t.Fatal(err)
		}
		record.ROMSourceSHA256 = fmt.Sprintf("%x", sha256.Sum256(rom))
		record.ROMReceiptSHA256 = linked.ReceiptSHA256()
		req.ReceiptSHA256 = linked.ReceiptSHA256()
		req.Sources = []packagestore.Source{{
			ID:     d.ROM.ID,
			Role:   d.ROM.Role,
			Path:   prefix + ".ROM",
			SHA256: record.ROMSourceSHA256,
		}}
		files[prefix+".ROM"] = rom
	}
	metadata := programJSON(t, record)
	req.MetadataSHA256 = fmt.Sprintf("%x", sha256.Sum256(metadata))
	files[prefix+".JSN"] = metadata
	return req, files, rom, payload
}

func TestDE25StandardCoresPreflightAll13Cores(t *testing.T) {
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range runtimeadmission.DE25StandardCores() {
		t.Run(spec.ID, func(t *testing.T) {
			req, files, rom, _ := standardPackageFixture(t, loader, spec, int(spec.FirmwareBytes[0]), packagestore.TapeRequest{}, packagestore.TapeRequest{})
			for k, v := range files {
				r.f.files.files[k] = &fstest.MapFile{Data: v}
			}
			sel, err := r.f.store.Retain(t.Context(), req)
			if err != nil {
				t.Fatalf("Retain failed for %s: %v", spec.ID, err)
			}
			sharedOnly, _ := r.f.loader.WithSharedCoreShell()
			if plan, err := sharedOnly.Preflight(sel); err == nil || plan != nil {
				t.Fatalf("WithSharedCoreShell unexpectedly admitted %s", spec.ID)
			}
			plan, err := loader.Preflight(sel)
			if err != nil {
				t.Fatalf("Preflight failed for %s: %v", spec.ID, err)
			}
			if plan.Identity().CoreID != spec.ID {
				t.Fatalf("got CoreID %q, want %q", plan.Identity().CoreID, spec.ID)
			}
			if len(rom) != len(plan.state.program.firmware) {
				t.Fatalf("firmware size mismatch: got %d want %d", len(plan.state.program.firmware), len(rom))
			}
		})
	}
}

type standardMockPort struct {
	cpu     *computerCPU
	minor   uint16
	caps    uint32
	buildID string
	gpo     uint32
	gpi     uint32
	held    bool
	onHold  func()
	fetches uint32

	// Firmware upload state
	onFirmwareWord  func()
	fwBegin         [2]uint16
	fwExpectedBytes uint32
	fwState         uint16
	fwBuf           []byte
	firmware        []byte

	// Persistence data state
	dataWords [72]uint16
	dataCount uint16
	dataTag   uint16
	dataMajor uint16
	dataMinor uint16
	dataWrite bool

	// Wall clock
	wallWords [3]uint16
	wallSynced bool

	// ATA disk state
	ataSectors   uint32
	ataPrepared  bool
	ataCommitted bool

	// PC floppy units 1..2 state
	pcFloppies [3]struct {
		prepared      bool
		committed     bool
		wp            bool
		frozen        bool
		dirty         bool
		ejectProbe    bool
		ejectRejected bool
		sectors       uint32
		cylinders     uint16
		heads         uint16
		spt           uint16
		crc           uint32
		commitWords   [8]uint16
		controls      []uint32
	}

	// ATAPI CD unit 3 state
	atapiCd struct {
		prepared  bool
		committed bool
		controls  []uint32
	}

	// Media units
	mediaUnits [2]struct {
		data            []byte
		dirty           bool
		frozen          bool
		savedAuthorized bool
		frozenAtBegin   bool
		frozenAtEject   bool
		resumeCount     int
		epoch           uint16
	}
	mediaBegin [4]uint16
	mediaMin   uint32
	mediaMax   uint32
	mediaBuf   []byte
	snapOffset uint32
	snapLen    uint32
	snapTag    uint16
	snapMajor  uint16
	snapMinor  uint16
	kbEvents   int

	snapshotBatches int
}

func newStandardMockPort(cpu *computerCPU, minor uint16, caps uint32, buildID string, dataCount uint16) *standardMockPort {
	p := &standardMockPort{
		cpu:       cpu,
		minor:     minor,
		caps:      caps,
		buildID:   buildID,
		held:      true,
		dataCount: dataCount,
		dataTag:   uint16(cg.FesComputerPc386MachineTag),
		dataMajor: computer.Pc386MachineLayout.Major,
		dataMinor: computer.Pc386MachineLayout.Minor,
		snapTag:   uint16(cg.FesComputerPcxtFloppyLayoutTag),
		snapMajor: uint16(cg.FesComputerPcxtFloppyLayoutMajor),
		snapMinor: uint16(cg.FesComputerPcxtFloppyLayoutMinor),
		gpi:       cg.FesComputerSignature,
	}
	if caps&cg.FesComputerCapabilityMachineModel != 0 {
		layout := computer.MachineModelLayout
		p.dataCount, p.dataTag, p.dataMajor, p.dataMinor = layout.WordCount, layout.Tag, layout.Major, layout.Minor
	}
	return p
}

func (p *standardMockPort) idWord(index uint32) uint16 {
	switch index {
	case cg.FesComputerIdentityMagic0Index:
		return uint16(cg.FesComputerIdentityMagic0)
	case cg.FesComputerIdentityMagic1Index:
		return uint16(cg.FesComputerIdentityMagic1)
	case cg.FesComputerIdentityTransportMajorIndex:
		return uint16(cg.FesComputerTransportMajor)
	case cg.FesComputerIdentityTransportMinorIndex:
		return uint16(cg.FesComputerTransportMinor)
	case cg.FesComputerIdentityAbiTagIndex:
		return uint16(cg.FesComputerAbiTag)
	case cg.FesComputerIdentityAbiMajorIndex:
		return uint16(cg.FesComputerABIMajor)
	case cg.FesComputerIdentityAbiMinorIndex:
		return p.minor
	case cg.FesComputerIdentityCapabilitiesIndex:
		return uint16(p.caps)
	case cg.FesComputerIdentityCapabilitiesHighIndex:
		return uint16(p.caps >> 16)
	default:
		if index >= cg.FesComputerIdentityBuildIDStartIndex && index < cg.FesComputerIdentityBuildIDStartIndex+8 {
			b, _ := hex.DecodeString(p.buildID)
			i := int(index - cg.FesComputerIdentityBuildIDStartIndex)
			return uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		return 0
	}
}

func (p *standardMockPort) Read32(offset uint32) (uint32, error) {
	switch offset {
	case cg.FesDe25ComputerIdOffset:
		return cg.FesDe25ComputerIdentity, nil
	case cg.FesDe25ComputerVersionOffset:
		return cg.FesDe25ComputerVersion, nil
	case cg.FesDe25ComputerStatusOffset:
		return cg.FesDe25ComputerStatusReady, nil
	case cg.FesDe25ComputerGpoOffset:
		return p.gpo, nil
	case cg.FesDe25ComputerGpiOffset:
		return p.gpi, nil
	case cg.FesDe25ComputerFaultOffset:
		return 0, nil
	case cg.FesDe25ComputerFetchCountOffset, cg.FesDe25ComputerFetchAddressOffset:
		// Standard Linux DE25 cores (de25-linux-computer-v1) do not map 0x1c and use
		// 0x18 for VIDEO_STATUS; reading fetch counters would trigger an Avalon SLVERR.
		return 0, fmt.Errorf("unexpected standard core read offset 0x%x (SLVERR)", offset)
	}
	return 0, fmt.Errorf("unexpected read offset 0x%x", offset)
}

func (p *standardMockPort) Write32(offset uint32, word uint32) error {
	if offset != cg.FesDe25ComputerGpoOffset {
		return fmt.Errorf("unexpected write offset 0x%x", offset)
	}
	p.gpo = word
	opcode := (word >> 24) & 0x7f
	index := (word >> 16) & 0xff
	arg := uint16(word)

	var resp uint16
	var errFlag bool
	switch opcode {
	case cg.FesComputerOpcodeIdentity:
		resp = p.idWord(index)
	case cg.FesComputerOpcodeExecution:
		p.held = arg == uint16(cg.FesComputerExecutionHoldReset)
		if p.held && p.onHold != nil {
			p.onHold()
		}
		if !p.held {
			p.fetches++
		}
	case cg.FesFirmwareUploadOpcodeBegin:
		if index < 2 {
			p.fwBegin[index] = arg
		}
		if index == 0 {
			p.fwBuf = p.fwBuf[:0]
			p.fwState = uint16(cg.FesFirmwareUploadStateLoading)
		} else if index == 1 {
			size := int(uint32(p.fwBegin[0]) | uint32(p.fwBegin[1])<<16)
			if cap(p.fwBuf) < size {
				p.fwBuf = make([]byte, 0, size)
			}
		}
	case cg.FesFirmwareUploadOpcodeData:
		if p.onFirmwareWord != nil {
			p.onFirmwareWord()
		}
		p.fwBuf = append(p.fwBuf, byte(arg), byte(arg>>8))
	case cg.FesFirmwareUploadOpcodeCommit:
		size := int(uint32(p.fwBegin[0]) | uint32(p.fwBegin[1])<<16)
		if size > 0 && len(p.fwBuf) >= size {
			p.firmware = bytes.Clone(p.fwBuf[:size])
			p.fwState = uint16(cg.FesFirmwareUploadStateReady)
		}
	case cg.FesFirmwareUploadOpcodeInfo:
		size := p.fwExpectedBytes
		if size == 0 {
			size = uint32(p.fwBegin[0]) | uint32(p.fwBegin[1])<<16
		}
		rec := uint32(len(p.fwBuf))
		state := p.fwState
		if state == 0 && p.fwExpectedBytes != 0 {
			state = uint16(cg.FesFirmwareUploadStateEmpty)
		}
		switch index {
		case cg.FesFirmwareUploadInfoBytesLow:
			resp = uint16(size)
		case cg.FesFirmwareUploadInfoBytesHigh:
			resp = uint16(size >> 16)
		case cg.FesFirmwareUploadInfoState:
			resp = state
		case cg.FesFirmwareUploadInfoReceivedLow:
			resp = uint16(rec)
		case cg.FesFirmwareUploadInfoReceivedHigh:
			resp = uint16(rec >> 16)
		}
	case cg.FesComputerOpcodeDataInfo:
		switch index {
		case cg.FesComputerDataInfoWordCountIndex:
			resp = p.dataCount
		case cg.FesComputerDataInfoLayoutTagIndex:
			resp = p.dataTag
		case cg.FesComputerDataInfoLayoutMajorIndex:
			resp = p.dataMajor
		case cg.FesComputerDataInfoLayoutMinorIndex:
			resp = p.dataMinor
		}
	case cg.FesComputerOpcodeDataControl:
		switch uint32(arg) {
		case cg.FesComputerDataBegin:
			p.dataWrite = true
		case cg.FesComputerDataCommit, cg.FesComputerDataFreeze, cg.FesComputerDataResume:
			p.dataWrite = false
		}
	case cg.FesComputerOpcodeDataWrite:
		if p.dataWrite && int(index) < len(p.dataWords) {
			p.dataWords[index] = arg
		}
	case cg.FesComputerOpcodeDataRead:
		if int(index) < len(p.dataWords) {
			resp = p.dataWords[index]
		}
	case cg.FesComputerOpcodeWallClock:
		if index < 4 {
			p.wallWords[min(index, 2)] = arg
			if index == 3 {
				p.wallSynced = true
			}
		}
	case cg.FesComputerOpcodeDiskInfo:
		unit := index / cg.FesComputerDiskInfoStride
		field := index % cg.FesComputerDiskInfoStride
		if unit == cg.FesComputerAtaDiskUnit {
			switch field {
			case cg.FesComputerDiskInfoStateField:
				if p.ataCommitted {
					resp = uint16(cg.FesComputerMediaStateReady)
				} else {
					resp = uint16(cg.FesComputerMediaStateEmpty)
				}
			case cg.FesComputerDiskInfoMinLoField:
				resp = uint16(cg.FesDe25AtaPagedMinSectors)
			case cg.FesComputerDiskInfoMinHiField:
				resp = uint16(cg.FesDe25AtaPagedMinSectors >> 16)
			case cg.FesComputerDiskInfoMaxLoField:
				resp = uint16(cg.FesDe25AtaPagedMaxSectors & 0xffff)
			case cg.FesComputerDiskInfoMaxHiField:
				resp = uint16(cg.FesDe25AtaPagedMaxSectors >> 16)
			case cg.FesComputerDiskInfoFlagsField:
				resp = 0
			}
		} else if unit == cg.FesComputerPcFloppyUnitA || unit == cg.FesComputerPcFloppyUnitB {
			fl := &p.pcFloppies[unit]
			switch field {
			case cg.FesComputerDiskInfoStateField:
				if fl.committed {
					resp = uint16(cg.FesComputerMediaStateReady)
				} else {
					resp = uint16(cg.FesComputerMediaStateEmpty)
				}
			case cg.FesComputerDiskInfoFlagsField:
				if fl.dirty {
					resp |= uint16(cg.FesComputerDiskFlagDirtyMask)
				}
				if fl.frozen {
					resp |= uint16(cg.FesComputerDiskFlagFrozenMask)
				}
			}
		} else if unit == cg.FesComputerAtapiCdUnit {
			switch field {
			case cg.FesComputerDiskInfoMinLoField:
				resp = uint16(cg.FesComputerAtapiCdMinBytes)
			case cg.FesComputerDiskInfoMinHiField:
				resp = uint16(cg.FesComputerAtapiCdMinBytes >> 16)
			case cg.FesComputerDiskInfoMaxLoField:
				resp = uint16(cg.FesComputerAtapiCdMaxBytes & 0xffff)
			case cg.FesComputerDiskInfoMaxHiField:
				resp = uint16(cg.FesComputerAtapiCdMaxBytes >> 16)
			case cg.FesComputerDiskInfoChunkSectorsField:
				resp = 4
			case cg.FesComputerDiskInfoStateField:
				if p.atapiCd.committed {
					resp = uint16(cg.FesComputerMediaStateReady)
				} else {
					resp = uint16(cg.FesComputerMediaStateEmpty)
				}
			}
		}
	case cg.FesComputerOpcodeDiskCommit:
		unit := index / cg.FesComputerDiskCommitWordCount
		field := index % cg.FesComputerDiskCommitWordCount
		if unit == 0 {
			if !p.ataPrepared {
				errFlag = true
				resp = uint16(cg.FesComputerErrorInvalidState)
			} else if index == 0 {
				p.ataSectors = uint32(arg)
			} else if index == 1 {
				p.ataSectors |= uint32(arg) << 16
			}
		} else if unit == cg.FesComputerPcFloppyUnitA || unit == cg.FesComputerPcFloppyUnitB {
			p.pcFloppies[unit].commitWords[field] = arg
		}
	case cg.FesComputerOpcodeDiskControl:
		if index == cg.FesComputerAtaDiskUnit {
			switch uint32(arg) {
			case cg.FesComputerDiskControlPrepare:
				p.ataPrepared, p.ataCommitted = true, false
			case cg.FesComputerDiskControlCommit:
				p.ataPrepared, p.ataCommitted = false, true
			}
		} else if index == cg.FesComputerAtapiCdUnit {
			p.atapiCd.controls = append(p.atapiCd.controls, uint32(arg))
			switch uint32(arg) {
			case cg.FesComputerDiskControlPrepare:
				p.atapiCd.prepared = true
				p.atapiCd.committed = false
			case cg.FesComputerDiskControlCommit:
				p.atapiCd.prepared = false
				p.atapiCd.committed = true
			case cg.FesComputerDiskControlEject:
				p.atapiCd.prepared = false
				p.atapiCd.committed = false
			}
		} else if index == cg.FesComputerPcFloppyUnitA || index == cg.FesComputerPcFloppyUnitB {
			fl := &p.pcFloppies[index]
			fl.controls = append(fl.controls, uint32(arg))
			switch uint32(arg) {
			case cg.FesComputerDiskControlPrepare:
				fl.prepared = true
				fl.committed = false
				fl.frozen = false
				fl.dirty = false
			case cg.FesComputerDiskControlCommit:
				fl.prepared = false
				fl.committed = true
				fl.frozen = false
				fl.sectors = uint32(fl.commitWords[0]) | uint32(fl.commitWords[1])<<16
				fl.cylinders = fl.commitWords[2]
				fl.heads = fl.commitWords[3]
				fl.spt = fl.commitWords[4]
				fl.crc = uint32(fl.commitWords[5]) | uint32(fl.commitWords[6])<<16
				fl.wp = fl.commitWords[7]&uint16(cg.FesComputerDiskCommitWriteProtectMask) != 0
			case cg.FesComputerDiskControlFreeze:
				if !fl.committed || fl.ejectProbe {
					errFlag = true
					resp = uint16(cg.FesComputerErrorInvalidState)
				} else {
					fl.frozen = true
				}
			case cg.FesComputerDiskControlSaved:
				fl.dirty = false
			case cg.FesComputerDiskControlResume:
				fl.frozen = false
			case cg.FesComputerDiskControlEject:
				if fl.ejectRejected {
					fl.committed = false
					fl.frozen = false
					fl.dirty = false
					fl.ejectProbe = true
					errFlag = true
					resp = uint16(cg.FesComputerErrorInvalidState)
				} else {
					fl.prepared = false
					fl.committed = false
					fl.wp = false
					fl.frozen = false
					fl.dirty = false
				}
			}
		}
	case cg.FesComputerOpcodeMediaInfo:
		unit := index / cg.FesComputerMediaInfoStride
		field := index % cg.FesComputerMediaInfoStride
		if int(unit) < len(p.mediaUnits) {
			minB, maxB := p.mediaMin, p.mediaMax
			if unit == 1 && p.caps&cg.FesComputerCapabilityMediaC64Tape != 0 {
				minB, maxB = cg.FesComputerC64TapeMinBytes, cg.FesComputerC64TapeMaxBytes
			}
			if maxB == 0 {
				minB, maxB = 512, 3<<20
			}
			switch field {
			case cg.FesComputerMediaInfoMinLoField:
				resp = uint16(minB)
			case cg.FesComputerMediaInfoMinHiField:
				resp = uint16(minB >> 16)
			case cg.FesComputerMediaInfoMaxLoField:
				resp = uint16(maxB)
			case cg.FesComputerMediaInfoMaxHiField:
				resp = uint16(maxB >> 16)
			case cg.FesComputerMediaInfoChunkMaxField:
				resp = uint16(cg.FesComputerMediaChunkMaxBytes)
			case cg.FesComputerMediaInfoStateField:
				if p.mediaUnits[unit].data != nil {
					resp = uint16(cg.FesComputerMediaStateReady)
				} else {
					resp = uint16(cg.FesComputerMediaStateEmpty)
				}
			}
		}
	case cg.FesComputerOpcodeMediaBegin:
		unit := index / cg.FesComputerMediaHeaderStride
		field := index % cg.FesComputerMediaHeaderStride
		if unit == 0 && field == 0 && p.mediaUnits[0].frozen && !p.mediaUnits[0].savedAuthorized {
			errFlag = true
			resp = uint16(cg.FesComputerErrorInvalidState)
			break
		}
		p.mediaBegin[field] = arg
		if field == 0 {
			if unit == 0 {
				p.mediaUnits[0].frozenAtBegin = p.mediaUnits[0].frozen
				p.mediaUnits[0].frozen = false
				p.mediaUnits[0].savedAuthorized = false
			}
			p.mediaBuf = p.mediaBuf[:0]
		} else if field == 1 {
			total := int(uint32(p.mediaBegin[0]) | uint32(p.mediaBegin[1])<<16)
			if cap(p.mediaBuf) < total {
				p.mediaBuf = make([]byte, 0, total)
			}
		}
	case cg.FesComputerOpcodeMediaData:
		p.mediaBuf = append(p.mediaBuf, byte(arg), byte(arg>>8))
	case cg.FesComputerOpcodeMediaCommit:
		if int(index) < len(p.mediaUnits) {
			total := int(uint32(p.mediaBegin[cg.FesComputerMediaBeginTotalLoWord]) | uint32(p.mediaBegin[cg.FesComputerMediaBeginTotalHiWord])<<16)
			if len(p.mediaBuf) >= total {
				p.mediaUnits[index].data = bytes.Clone(p.mediaBuf[:total])
				p.mediaUnits[index].dirty = false
				p.mediaUnits[index].epoch++
			}
		}
	case cg.FesComputerOpcodeMediaEject:
		if int(index) < len(p.mediaUnits) {
			if index == 0 && p.mediaUnits[0].frozen && !p.mediaUnits[0].savedAuthorized {
				errFlag = true
				resp = uint16(cg.FesComputerErrorInvalidState)
				break
			}
			p.mediaUnits[index].frozenAtEject = p.mediaUnits[index].frozen
			p.mediaUnits[index].data = nil
			p.mediaUnits[index].dirty = false
			p.mediaUnits[index].frozen = false
			p.mediaUnits[index].savedAuthorized = false
			p.mediaUnits[index].epoch++
		}
	case cg.FesComputerOpcodeMediaSnapshotInfo:
		unit := index / cg.FesComputerMediaSnapshotInfoStride
		field := index % cg.FesComputerMediaSnapshotInfoStride
		if int(unit) < len(p.mediaUnits) {
			u := p.mediaUnits[unit]
			switch field {
			case cg.FesComputerMediaSnapshotFlagsField:
				if u.data != nil {
					resp = uint16(cg.FesComputerMediaSnapshotReadyMask)
					if u.dirty {
						resp |= uint16(cg.FesComputerMediaSnapshotDirtyMask)
					}
					if u.frozen {
						resp |= uint16(cg.FesComputerMediaSnapshotFrozenMask)
					}
				}
			case cg.FesComputerMediaSnapshotLayoutTagField:
				resp = p.snapTag
			case cg.FesComputerMediaSnapshotLayoutMajorField:
				resp = p.snapMajor
			case cg.FesComputerMediaSnapshotLayoutMinorField:
				resp = p.snapMinor
			case cg.FesComputerMediaSnapshotSizeLoField:
				resp = uint16(len(u.data))
			case cg.FesComputerMediaSnapshotSizeHiField:
				resp = uint16(len(u.data) >> 16)
			case cg.FesComputerMediaSnapshotChunkMaxField:
				resp = uint16(cg.FesComputerMediaChunkMaxBytes)
			case cg.FesComputerMediaSnapshotEpochField:
				resp = u.epoch
			}
		}
	case cg.FesComputerOpcodeMediaSnapshotControl:
		if int(index) < len(p.mediaUnits) {
			switch uint32(arg) {
			case cg.FesComputerMediaSnapshotFreeze:
				p.mediaUnits[index].frozen = true
				p.mediaUnits[index].savedAuthorized = false
			case cg.FesComputerMediaSnapshotResume:
				p.mediaUnits[index].frozen = false
				p.mediaUnits[index].savedAuthorized = false
				p.mediaUnits[index].resumeCount++
			case cg.FesComputerMediaSnapshotSaved:
				if !p.mediaUnits[index].frozen {
					errFlag = true
					resp = uint16(cg.FesComputerErrorInvalidState)
				} else {
					p.mediaUnits[index].dirty = false
					p.mediaUnits[index].savedAuthorized = true
				}
			}
		}
	case cg.FesComputerOpcodeMediaSnapshotChunk:
		unit := index / 3
		field := index % 3
		switch field {
		case 0:
			p.snapOffset = (p.snapOffset & 0xffff0000) | uint32(arg)
		case 1:
			p.snapOffset = (p.snapOffset & 0x0000ffff) | (uint32(arg) << 16)
		case 2:
			_ = unit
			p.snapLen = uint32(arg)
		}
	case cg.FesComputerOpcodeMediaSnapshotData:
		// Read from unit 0 (or active unit) snapshot chunk.
		data := p.mediaUnits[0].data
		off := int(p.snapOffset) + int(index)*2
		if off+1 < len(data) {
			resp = uint16(data[off]) | uint16(data[off+1])<<8
		} else if off < len(data) {
			resp = uint16(data[off])
		}
	case cg.FesComputerOpcodeKeyboardEvent:
		p.kbEvents++
		resp = uint16(cg.FesComputerKeyboardStatusAcceptedMask)
	case cg.FesComputerOpcodeKeyboardStatus:
		resp = uint16(cg.FesComputerKeyboardStatusAcceptedMask)
	}

	p.gpi = cg.FesComputerSignature | uint32(resp)
	if errFlag {
		p.gpi |= cg.FesComputerErrorMask
	}
	if word&cg.FesComputerRequestMask != 0 {
		p.gpi |= cg.FesComputerAckMask
	}
	return nil
}

func TestDE25RunningMachineModel(t *testing.T) {
	for _, tc := range []struct {
		core, profile, pick string
		want                uint16
	}{
		{"fes.zx81", "fes-zx81", "ts1500", 3},
		{"fes.c64", "fes-c64", "c64c-ntsc", 5},
		{"fes.spectrum", "", "", 2}, // The medium selects the +3.
	} {
		t.Run(tc.core, func(t *testing.T) {
			ctx := t.Context()
			r, _ := mixedMenuTest(t)
			f := r.f
			loader, err := f.loader.WithDE25StandardCores()
			if err != nil {
				t.Fatal(err)
			}
			lease := &sharedTestLease{r: f.lease.r}
			lease.r.Shared = true
			store, err := packagestore.New(&rwStandardFS{MapFS: f.files.files}, lease)
			if err != nil {
				t.Fatal(err)
			}
			f.s.state.loader, f.s.state.store = loader, store
			spec, _ := runtimeadmission.FindDE25StandardCore(tc.core)
			minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities(tc.core)
			if tc.core == "fes.c64" {
				// Add the family core's interfaces to the single-model fixture.
				spec.Interfaces = append(slices.Clone(spec.Interfaces),
					runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfacePersistenceWordsID, Major: 1, Required: true},
					runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfaceMachineModelID, Major: 1, Required: true})
				spec.ABIMinor, minor = 1, 1
				caps |= cg.FesComputerCapabilityPersistenceWords | cg.FesComputerCapabilityMachineModel
			}
			port := newStandardMockPort(f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
			port.fwExpectedBytes = uint32(spec.FirmwareBytes[0])
			port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
			f.cpu.port = port
			f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: f.cpu, port: port}
			var tape packagestore.TapeRequest
			if tc.core == "fes.spectrum" {
				sna := makeStandardSNA48()
				tape = packagestore.TapeRequest{Path: FESData3GamesRoot + "/spectrum-plus3/game.sna", Format: packagestore.SpectrumSnapshotFormat,
					SHA256: fmt.Sprintf("%x", sha256.Sum256(sna)), Size: int64(len(sna))}
				f.files.files[tape.Path] = &fstest.MapFile{Data: sna}
				port.mediaMin, port.mediaMax = cg.FesComputerSpectrumTapeMinBytes, cg.FesComputerSpectrumTapeMaxBytes
			}
			req, files, _, _ := standardPackageFixture(t, loader, spec, 0, tape, packagestore.TapeRequest{})
			for path, data := range files {
				f.files.files[path] = &fstest.MapFile{Data: data}
			}
			prefs := &ProgramPreferences{}
			if err := f.s.AttachPreferences(prefs); err != nil {
				t.Fatal(err)
			}
			if tc.profile != "" {
				record := machineOptionRecord(t, tc.profile, tc.core, req.PackageID)
				b := &ProgramBackend{service: f.s, entries: []ProgramEntry{{ID: "title", Request: req}}}
				b.SetCoreOptionRecords([]corecatalog.CoreRecord{record})
				var profiles coreoptions.Profiles
				pinOption(t, &profiles, b.CoreOptionTargets()[0], coreoptions.Game, "model", tc.pick)
				writeOptionProfiles(t, prefs, profiles)
			}
			session, err := f.s.launchEntry(ctx, 0, ProgramEntry{ID: "title", Request: req})
			if err != nil {
				t.Fatal(err)
			}
			gen := session.Generation()
			writeOptionProfiles(t, prefs, nil) // A next-launch edit cannot change this session.
			if got, ok := f.s.RunningMachineModel(tc.core, req.PackageID, gen); !ok || got != tc.want || port.dataWords[0] != got {
				t.Fatalf("model %d, known %t, committed %d, want %d", got, ok, port.dataWords[0], tc.want)
			}
			if _, ok := f.s.RunningMachineModel("other", req.PackageID, gen); ok {
				t.Fatal("model visible to another core")
			}
			if _, ok := f.s.RunningMachineModel(tc.core, "other", gen); ok {
				t.Fatal("model visible to another package")
			}
			if _, ok := f.s.RunningMachineModel(tc.core, req.PackageID, gen+1); ok {
				t.Fatal("model visible to another generation")
			}
			if _, err := f.s.Return(ctx, session); err != nil {
				t.Fatal(err)
			}
			if _, ok := f.s.RunningMachineModel(tc.core, req.PackageID, gen); ok {
				t.Fatal("model still available after Stop")
			}
			if tc.core == "fes.zx81" {
				clear(port.dataWords[:])
				raw := files[req.Path]
				up, err := packagestore.ParseUploadedCore(ctx, int64(len(raw)), bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				next, err := f.s.LaunchUploaded(ctx, f.s.Status().Generation, up, false)
				if err != nil {
					t.Fatal(err)
				}
				if got, ok := f.s.RunningMachineModel(tc.core, req.PackageID, next.Generation()); !ok || got != 0 {
					t.Fatalf("fresh volatile launch got %d, known %t", got, ok)
				}
			}
		})
	}
}

func TestDE25StandardFirmwareBudgets(t *testing.T) {
	for _, tc := range []struct {
		name      string
		wordDelay time.Duration
		holdDelay time.Duration
		wantError string
	}{
		{"slow upload", 250 * time.Millisecond, 400 * time.Millisecond, ""},
		{"aggregate control deadline", 250 * time.Millisecond, 500 * time.Millisecond, "limit=1s"},
		{"firmware deadline", 375 * time.Millisecond, 0, "limit=3s"},
		{"individual acknowledgement deadline", time.Second, 0, "reason=ack-deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := mixedMenuTest(t)
			f := r.f
			loader, err := f.loader.WithDE25StandardCores()
			if err != nil {
				t.Fatal(err)
			}
			spec, _ := runtimeadmission.FindDE25StandardCore("fes.c64")
			req, files, rom, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
			for k, v := range files {
				f.files.files[k] = &fstest.MapFile{Data: v}
			}
			minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities(spec.ID)
			port := newStandardMockPort(f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
			port.fwExpectedBytes = uint32(len(rom))
			port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
			f.cpu.port = port
			f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: f.cpu, port: port}
			f.s.state.loader = loader

			// The two Holds bracket the upload. Advance time on eight separate
			// word acknowledgements so a slow transfer can still meet each ACK.
			now := time.Unix(100, 0)
			f.s.state.limits.Now = func() time.Time { return now }
			port.onHold = func() { now = now.Add(tc.holdDelay) }
			port.onFirmwareWord = func() {
				if len(port.fwBuf) < 16 {
					now = now.Add(tc.wordDelay)
				}
			}
			_, err = f.s.Launch(t.Context(), 0, req)
			o, ok := f.s.FetchObservation()
			if tc.wantError != "" {
				if !errors.Is(err, computer.ErrLimit) || !strings.Contains(err.Error(), tc.wantError) ||
					!errors.Is(err, ErrProgramRetired) || ok || port.fetches != 0 {
					t.Fatalf("want %q before Run with service retired, got err=%v observation=%v runs=%d", tc.wantError, err, ok, port.fetches)
				}
				return
			}
			if err != nil || !ok || port.fetches != 1 || !bytes.Equal(port.firmware, rom) {
				t.Fatalf("firmware launch failed: err=%v observation=%v runs=%d", err, ok, port.fetches)
			}
			if o.FirmwareBytes != uint32(len(rom)) || o.FirmwareLimitNS != int64(3*time.Second) ||
				o.FirmwareElapsedNS != int64(8*tc.wordDelay) || o.ControlElapsedNS != int64(2*tc.holdDelay) ||
				o.ElapsedNS != o.ControlElapsedNS+o.FirmwareElapsedNS || o.LimitNS != int64(4*time.Second) {
				t.Fatalf("incorrect firmware or control budget: %+v", o)
			}
		})
	}
}

func TestDE25StandardC64DiskSaveAndIndependentTape(t *testing.T) {
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	mem := &rwStandardFS{MapFS: r.f.files.files}
	lease := &sharedTestLease{r: r.f.lease.r}
	lease.r.Shared = true
	store, err := packagestore.New(mem, lease)
	if err != nil {
		t.Fatal(err)
	}
	svc := r.f.s
	svc.state.loader, svc.state.store = loader, store
	spec, ok := runtimeadmission.FindDE25StandardCore("fes.c64")
	if !ok {
		t.Fatal("missing C64 contract")
	}
	disk := bytes.Repeat([]byte{0x64}, int(cg.FesComputerC64DiskBytes))
	tape := []byte("C64-TAPE-RAW\x01\x00\x00\x00\x03\x00\x00\x00\x30\x38\x45")
	input := func(path, format string, data []byte) packagestore.TapeRequest {
		mem.MapFS[path] = &fstest.MapFile{Data: data}
		return packagestore.TapeRequest{Path: path, Format: format, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	req, files, _, _ := standardPackageFixture(t, loader, spec, int(spec.FirmwareBytes[0]),
		input("FES/WORK.D64", packagestore.C64DiskFormat, disk),
		input("FES/TITLE.TAP", packagestore.C64TapeFormat, tape))
	for k, v := range files {
		mem.MapFS[k] = &fstest.MapFile{Data: v}
	}
	backend, err := NewProgramBackend(svc, []ProgramEntry{{ID: "lab", Title: "C64 BASIC", Request: req}})
	if err != nil {
		t.Fatal(err)
	}
	post := func(op, data string) {
		t.Helper()
		request, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/"+op, strings.NewReader(data))
		resp, err := backend.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(resp.Body)
			t.Fatalf("%s: %d %s", op, resp.StatusCode, buf)
		}
	}
	launch := func() *standardMockPort {
		t.Helper()
		minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities(spec.ID)
		p := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
		p.fwExpectedBytes = uint32(spec.FirmwareBytes[0])
		p.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
		p.mediaMin, p.mediaMax = cg.FesComputerC64DiskBytes, cg.FesComputerC64DiskBytes
		p.snapTag = uint16(cg.FesComputerC64DiskLayoutTag)
		p.snapMajor = uint16(cg.FesComputerC64DiskLayoutMajor)
		p.snapMinor = uint16(cg.FesComputerC64DiskLayoutMinor)
		r.f.cpu.port = p
		r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: p}
		post("launch", `{"game_id":"lab"}`)
		status := svc.Status()
		if status.TapeSHA256 != sha256HexBytes(tape) || status.TapeBytes != len(tape) ||
			status.DiskSHA256 != sha256HexBytes(p.mediaUnits[0].data) || status.DiskBytes != len(disk) {
			t.Fatalf("wrong disk or tape at launch: %+v", status)
		}
		if fetch, ok := svc.FetchObservation(); !ok || int(fetch.DiskBytes) != len(disk) || int(fetch.TapeBytes) != len(tape) {
			t.Fatalf("wrong transfer lengths: %+v", fetch)
		}
		if !bytes.Equal(p.mediaUnits[1].data, tape) {
			t.Fatal("initial tape was lost")
		}
		return p
	}
	p := launch()
	if !bytes.Equal(p.mediaUnits[0].data, disk) {
		t.Fatal("initial D64 was lost")
	}
	last := len(disk) - 1
	p.mediaUnits[0].dirty = true
	p.mediaUnits[0].data[last] = 0xfe
	post("media/eject", `{"unit":1}`)
	if status := svc.Status(); status.TapeSHA256 != "" || status.DiskSHA256 != sha256HexBytes(disk) {
		t.Fatal("tape ejection cleared the wrong digest")
	}
	other := bytes.Clone(tape)
	other[len(other)-1] = 0x55
	post("media/swap", fmt.Sprintf(`{"unit":1,"format":%q,"data_base64":%q}`, packagestore.C64TapeFormat, base64.StdEncoding.EncodeToString(other)))
	if !bytes.Equal(p.mediaUnits[1].data, other) || !p.mediaUnits[0].dirty || p.mediaUnits[0].frozen {
		t.Fatal("tape replacement disturbed the unsaved disk")
	}
	if p.snapshotBatches != 0 {
		t.Fatal("tape change read the disk snapshot")
	}
	post("media/save", `{"unit":0}`)
	if p.snapshotBatches != 342 || p.snapOffset != uint32(len(disk))-256 || p.snapLen != 256 {
		t.Fatalf("D64 batches=%d final chunk=%d+%d", p.snapshotBatches, p.snapOffset, p.snapLen)
	}
	if status := svc.Status(); status.TapeSHA256 != sha256HexBytes(other) || status.DiskSHA256 != sha256HexBytes(p.mediaUnits[0].data) {
		t.Fatal("new tape and saved disk have wrong digests")
	}
	if p.mediaUnits[0].dirty || p.mediaUnits[0].frozen {
		t.Fatal("D64 save did not resume the drive")
	}
	post("stop", "{}")
	p = launch()
	if disk[last] != 0x64 || p.mediaUnits[0].data[last] != 0xfe || !bytes.Equal(p.mediaUnits[0].data[:last], disk[:last]) {
		t.Fatal("disk snapshot was truncated, lost or overwrote the base image")
	}
	post("stop", "{}")
}

func TestDE25StandardCoreLifecycleWindowATAAndMediaAPI(t *testing.T) {
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	pc386Spec, ok := runtimeadmission.FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386 spec")
	}

	ataDisk := make([]byte, int(cg.FesDe25AtaPagedMinBytes))
	ataDisk[0] = 0xfa
	ataReq := packagestore.TapeRequest{
		Path:   "FES/HD0.IMG",
		Format: packagestore.AtaDiskFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(ataDisk)),
		Size:   int64(len(ataDisk)),
	}
	req, files, _, _ := standardPackageFixture(t, loader, pc386Spec, int(pc386Spec.FirmwareBytes[0]), packagestore.TapeRequest{}, ataReq)
	files[ataReq.Path] = ataDisk
	for k, v := range files {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	r.f.cpu.port = mockPort

	svc := r.f.s
	svc.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore
	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesDe25AtaPagedWindowOffset)+int(cg.FesDe25AtaPagedWindowBytes))}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base:       0x2000_0000,
			Span:       uint64(len(winMem.buf)),
			Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if err := svc.SetWallClock(func() time.Time { return fixedNow }); err != nil {
		t.Fatal(err)
	}

	pcxtSpec, ok := runtimeadmission.FindDE25StandardCore("fes.pcxt-dos")
	if !ok {
		t.Fatal("missing fes.pcxt-dos spec")
	}
	floppy := bytes.Repeat([]byte{0xeb, 0x3c}, int(cg.FesComputerPcxtFloppyBytes)/2)
	floppyReq := packagestore.TapeRequest{
		Path:   "FES/FD0.IMG",
		Format: packagestore.PcxtFloppyFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(floppy)),
		Size:   int64(len(floppy)),
	}
	pcxtReq, pcxtFiles, _, _ := standardPackageFixture(t, loader, pcxtSpec, int(pcxtSpec.FirmwareBytes[0]), floppyReq, packagestore.TapeRequest{})
	pcxtFiles[floppyReq.Path] = floppy
	for k, v := range pcxtFiles {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{
		{ID: "pc386-dos", Title: "PC/386", Request: req},
		{ID: "pcxt-dos", Title: "PC/XT", Request: pcxtReq},
	})
	if err != nil {
		t.Fatal(err)
	}

	launchReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"pc386-dos"}`))
	resp, err := backend.RoundTrip(launchReq)
	if err != nil || resp.StatusCode != 200 {
		var body []byte
		if resp != nil && resp.Body != nil {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(resp.Body)
			body = buf.Bytes()
		}
		t.Fatalf("launch failed: status=%v err=%v body=%s", resp, err, string(body))
	}
	if !mockPort.ataCommitted || !mockPort.wallSynced {
		t.Fatalf("standard pc386 startup incomplete: ata=%v wall=%v", mockPort.ataCommitted, mockPort.wallSynced)
	}
	fetch, ok := svc.FetchObservation()
	if !ok || fetch.Scope != "nano-de25-standard-fetch-v1" || fetch.Polls != 1 || fetch.Delta != 0 {
		t.Fatalf("unexpected standard FetchObservation: ok=%v obs=%+v", ok, fetch)
	}

	healthReq, _ := http.NewRequest(http.MethodGet, "http://native.invalid/api/v1/health", nil)
	hResp, err := backend.RoundTrip(healthReq)
	if err != nil || hResp.StatusCode != 200 {
		t.Fatalf("health failed: %v", err)
	}
	var healthBody map[string]any
	if err := json.NewDecoder(hResp.Body).Decode(&healthBody); err != nil {
		t.Fatal(err)
	}
	if units, ok := healthBody["media_units"].([]any); !ok || len(units) != 1 {
		t.Fatalf("expected 1 active ATA media_unit in health, got %v", healthBody["media_units"])
	}

	stopReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader(`{}`))
	stopResp, err := backend.RoundTrip(stopReq)
	if err != nil || stopResp.StatusCode != 200 {
		t.Fatalf("stop failed: resp=%v err=%v", stopResp, err)
	}
	if winIO.regs[cg.FesDe25HpsWindowStatusOffset]&cg.FesDe25HpsWindowStatusGranted != 0 {
		t.Fatalf("expected HPS window released after stop")
	}

	// Now launch pcxt-dos with firmware + floppy and test live media swap/save/eject!
	pcxtMinor, pcxtCaps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pcxt-dos")
	pcxtPort := newStandardMockPort(r.f.cpu.computerCPU, pcxtMinor, pcxtCaps, "0123456789abcdef0123456789abcdef", computer.PcxtMachineLayout.WordCount)
	pcxtPort.fwExpectedBytes = uint32(pcxtSpec.FirmwareBytes[0])
	pcxtPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pcxtPort.mediaMin = cg.FesComputerPcxtFloppyBytes
	pcxtPort.mediaMax = cg.FesComputerPcxtFloppyBytes
	pcxtPort.dataTag = uint16(cg.FesComputerPcxtMachineTag)
	pcxtPort.dataMajor = computer.PcxtMachineLayout.Major
	pcxtPort.dataMinor = computer.PcxtMachineLayout.Minor
	r.f.cpu.port = pcxtPort
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pcxtPort}

	launchPCXT, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"pcxt-dos"}`))
	resp2, err := backend.RoundTrip(launchPCXT)
	if err != nil || resp2.StatusCode != 200 {
		var body []byte
		if resp2 != nil && resp2.Body != nil {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(resp2.Body)
			body = buf.Bytes()
		}
		t.Fatalf("pcxt launch failed: status=%v err=%v body=%s", resp2, err, string(body))
	}
	if len(pcxtPort.firmware) != int(pcxtSpec.FirmwareBytes[0]) {
		t.Fatalf("expected pcxt firmware %d bytes, got %d", pcxtSpec.FirmwareBytes[0], len(pcxtPort.firmware))
	}

	floppy2 := bytes.Repeat([]byte{0x90}, int(cg.FesComputerPcxtFloppyBytes))
	swapBody := fmt.Sprintf(`{"unit":0,"format":%q,"data_base64":%q}`, packagestore.PcxtFloppyFormat, base64.StdEncoding.EncodeToString(floppy2))
	swapReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/media/swap", strings.NewReader(swapBody))
	sResp, err := backend.RoundTrip(swapReq)
	if err != nil || sResp.StatusCode != 200 {
		t.Fatalf("media swap failed: resp=%v err=%v", sResp, err)
	}

	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xfe
	_ = crc32.ChecksumIEEE(pcxtPort.mediaUnits[0].data)
	saveReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/media/save", strings.NewReader(`{"unit":0}`))
	saveResp, err := backend.RoundTrip(saveReq)
	if err != nil || saveResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected read-only media save failure (409), got resp=%v err=%v", saveResp, err)
	}
	if pcxtPort.mediaUnits[0].frozen || !pcxtPort.mediaUnits[0].dirty {
		t.Fatalf("expected read-only media save to resume (frozen=%v dirty=%v)", pcxtPort.mediaUnits[0].frozen, pcxtPort.mediaUnits[0].dirty)
	}

	ejectReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/media/eject", strings.NewReader(`{"unit":0}`))
	eResp, err := backend.RoundTrip(ejectReq)
	if err != nil || eResp.StatusCode != 200 {
		t.Fatalf("media eject failed: resp=%v err=%v", eResp, err)
	}

	stopReq2, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader(`{}`))
	if stopResp2, err := backend.RoundTrip(stopReq2); err != nil || stopResp2.StatusCode != 200 {
		t.Fatalf("pcxt stop failed: resp=%v err=%v", stopResp2, err)
	}
}

type batchedStandardCPU struct {
	*reloadCPU
	port *standardMockPort
}

func (b *batchedStandardCPU) WithSpectrumROMBatch(base uint64, send func(computer.IO) error) error {
	return send(b.port)
}
func (b *batchedStandardCPU) WithHeldMediaBatch(base uint64, send func(computer.IO) error) error {
	return send(b.port)
}
func (b *batchedStandardCPU) WithC64SnapshotBatch(base uint64, read func(computer.IO) error) error {
	b.port.snapshotBatches++
	return read(b.port)
}
func (b *batchedStandardCPU) WithLiveMediaBatch(base uint64, send func(computer.IO) error) error {
	return send(b.port)
}

type fakeWindowIO struct {
	mu   sync.Mutex
	regs map[uint32]uint32
}

func (f *fakeWindowIO) Read32(offset uint32) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.regs[offset]
}

func (f *fakeWindowIO) Write32(offset uint32, value uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regs[offset] = value
	if offset == cg.FesDe25HpsWindowCommandOffset {
		switch value {
		case cg.FesDe25HpsWindowCommandGrant:
			f.regs[cg.FesDe25HpsWindowStatusOffset] = cg.FesDe25HpsWindowStatusGranted | cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained
		case cg.FesDe25HpsWindowCommandClear:
			f.regs[cg.FesDe25HpsWindowStatusOffset] = cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained
		}
	}
}

type fakeWindowMem struct {
	mu  sync.Mutex
	buf []byte
	// onSlice runs before the host gets the memory.
	onSlice func(offset, length uint64)
}

func (m *fakeWindowMem) Slice(offset, length uint64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.onSlice != nil {
		m.onSlice(offset, length)
	}
	return m.buf[offset : offset+length], nil
}

func (m *fakeWindowMem) Barrier() {}

type rwStandardFS struct {
	fstest.MapFS
}

func (r *rwStandardFS) MkdirAll(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.MapFS[name] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	return nil
}

func (r *rwStandardFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.MapFS[name] = &fstest.MapFile{Data: bytes.Clone(data), Mode: 0o644}
	return nil
}

func makeStandardSNA48() []byte {
	const size = 27 + 3*(16<<10)
	buf := make([]byte, size)
	buf[0] = 0x3f
	buf[19] = 0x04
	buf[25] = 1
	binary.LittleEndian.PutUint16(buf[23:25], 0x5ffe)
	binary.LittleEndian.PutUint16(buf[27+0x1ffe:27+0x2000], 0x8123)
	return buf
}

func makeStandardSNA128() []byte {
	const size = 27 + 3*(16<<10) + 4 + 5*(16<<10)
	buf := make([]byte, size)
	buf[0] = 0x3f
	buf[19] = 0x04
	buf[25] = 1
	binary.LittleEndian.PutUint16(buf[23:25], 0x8000)
	binary.LittleEndian.PutUint16(buf[27+3*(16<<10):], 0x9000)
	return buf
}

func TestDE25StandardCodexReviewParityFixes(t *testing.T) {
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	rwFS := &rwStandardFS{MapFS: r.f.files.files}
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	store, err := packagestore.New(rwFS, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc := r.f.s
	svc.state.loader = loader
	svc.state.store = store

	pcxtSpec, ok := runtimeadmission.FindDE25StandardCore("fes.pcxt-dos")
	if !ok {
		t.Fatal("missing fes.pcxt-dos spec")
	}
	floppyA := bytes.Repeat([]byte{0x11, 0x22}, int(cg.FesComputerPcxtFloppyBytes)/2)
	floppyAReq := packagestore.TapeRequest{
		Path:   "FES/FLOPPYA.IMG",
		Format: packagestore.PcxtFloppyFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(floppyA)),
		Size:   int64(len(floppyA)),
	}
	reqA, filesA, _, _ := standardPackageFixture(t, loader, pcxtSpec, int(pcxtSpec.FirmwareBytes[0]), floppyAReq, packagestore.TapeRequest{})
	filesA[floppyAReq.Path] = floppyA
	for k, v := range filesA {
		rwFS.MapFS[k] = &fstest.MapFile{Data: v}
	}

	// Second catalog entry sharing the EXACT same core package, different floppy image.
	floppyB := bytes.Repeat([]byte{0x33, 0x44}, int(cg.FesComputerPcxtFloppyBytes)/2)
	floppyBReq := packagestore.TapeRequest{
		Path:   "FES/FLOPPYB.IMG",
		Format: packagestore.PcxtFloppyFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(floppyB)),
		Size:   int64(len(floppyB)),
	}
	rwFS.MapFS[floppyBReq.Path] = &fstest.MapFile{Data: floppyB}
	reqB := reqA
	reqB.Tape = floppyBReq

	// Spectrum fixture with valid 48K .sna and 128K .sna test images.
	specSpec, ok := runtimeadmission.FindDE25StandardCore("fes.spectrum")
	if !ok {
		t.Fatal("missing fes.spectrum spec")
	}
	// A one-model package: a 48K Spectrum that takes tapes and 48K snapshots.
	specSpec.ABIMinor = 0
	specSpec.Interfaces = slices.DeleteFunc(slices.Clone(specSpec.Interfaces), func(i runtimeadmission.DE25StandardInterface) bool {
		return i.ID != cg.FesComputerInterfaceMediaSpectrumTapeID && i.ID != "fes.media.spectrum-snapshot" &&
			i.ID != runtimeadmission.FirmwareUploadInterfaceID
	})
	sna48 := makeStandardSNA48()
	sna48Req := packagestore.TapeRequest{
		Path:   "FES/GAME48.SNA",
		Format: packagestore.SpectrumSnapshotFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(sna48)),
		Size:   int64(len(sna48)),
	}
	reqSpec48, filesSpec, _, _ := standardPackageFixture(t, loader, specSpec, int(specSpec.FirmwareBytes[0]), sna48Req, packagestore.TapeRequest{})
	filesSpec[sna48Req.Path] = sna48
	for k, v := range filesSpec {
		rwFS.MapFS[k] = &fstest.MapFile{Data: v}
	}

	pcxtMinor, pcxtCaps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pcxt-dos")
	pcxtPort := newStandardMockPort(r.f.cpu.computerCPU, pcxtMinor, pcxtCaps, "0123456789abcdef0123456789abcdef", computer.PcxtMachineLayout.WordCount)
	pcxtPort.fwExpectedBytes = uint32(pcxtSpec.FirmwareBytes[0])
	pcxtPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pcxtPort.mediaMin = cg.FesComputerPcxtFloppyBytes
	pcxtPort.mediaMax = cg.FesComputerPcxtFloppyBytes
	pcxtPort.dataTag = uint16(cg.FesComputerPcxtMachineTag)
	pcxtPort.dataMajor = computer.PcxtMachineLayout.Major
	pcxtPort.dataMinor = computer.PcxtMachineLayout.Minor
	r.f.cpu.port = pcxtPort
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pcxtPort}

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesDe25AtaPagedWindowOffset)+int(cg.FesDe25AtaPagedWindowBytes))}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen})
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetWallClock(func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }); err != nil {
		t.Fatal(err)
	}

	// 1. Verify PC386 ATA delta base mismatch is rejected cleanly.
	pc386Spec, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
	ataDisk := make([]byte, int(cg.FesDe25AtaPagedMinBytes))
	ataReq := packagestore.TapeRequest{
		Path:   "FES/HD_MISMATCH.IMG",
		Format: packagestore.AtaDiskFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(ataDisk)),
		Size:   int64(len(ataDisk)),
	}
	req386, files386, _, _ := standardPackageFixture(t, loader, pc386Spec, int(pc386Spec.FirmwareBytes[0]), packagestore.TapeRequest{}, ataReq)
	files386[ataReq.Path] = ataDisk
	for k, v := range files386 {
		rwFS.MapFS[k] = &fstest.MapFile{Data: v}
	}
	plan386, err := loader.Preflight(func() *packagestore.Selection {
		s, e := store.Retain(t.Context(), req386)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}())
	if err != nil {
		t.Fatal(err)
	}
	badAtaKey := svc.state.mediaSaveKey(plan386.Identity(), 1, ataReq.SHA256)
	rwFS.MapFS["FES/SAVES/"+badAtaKey] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	rwFS.MapFS["FES/SAVES/"+badAtaKey+"/COMMIT.JSN"] = &fstest.MapFile{Data: []byte(`{"sectors":2048,"cylinders":2,"heads":16,"sectors_per_track":63,"crc":0,"flags":0,"base_sha256":"deadbeef"}`)}

	prefs := &ProgramPreferences{}
	if err := svc.AttachPreferences(prefs); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(svc, []ProgramEntry{
		{ID: "pcxt-a", Title: "PC/XT A", Request: reqA},
		{ID: "pcxt-b", Title: "PC/XT B", Request: reqB},
		{ID: "spec-sna48", Title: "Spectrum SNA48", Request: reqSpec48},
		{ID: "pc386-mismatch", Title: "PC/386 Mismatch", Request: req386},
	})
	if err != nil {
		t.Fatal(err)
	}

	postJSON := func(path, body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://native.invalid"+path, strings.NewReader(body))
		resp, err := backend.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return resp
	}

	// Both titles share a machine record. Tint belongs only to A.
	backend.SetCoreOptionRecords([]corecatalog.CoreRecord{machineOptionRecord(t, "fes-pcxt", "fes.pcxt-dos", reqA.PackageID)})
	targets := backend.CoreOptionTargets()
	if len(targets) != 2 {
		t.Fatalf("PC/XT targets: %v", targets)
	}
	var profiles coreoptions.Profiles
	pinOption(t, &profiles, targets[0], coreoptions.Game, "mono_tint", "amber")
	writeOptionProfiles(t, prefs, profiles)

	// 1. Launch pcxt-a: mutate persistence word + dirty floppy, live-save floppy, then stop.
	if resp := postJSON("/api/v1/session/launch", `{"game_id":"pcxt-a"}`); resp.StatusCode != 200 {
		t.Fatalf("pcxt-a launch failed: %d", resp.StatusCode)
	}
	if pcxtPort.dataWords[cg.FesComputerPcxtMonoTintIndex] != 2 {
		t.Fatalf("title A lost its tint: %v", pcxtPort.dataWords)
	}
	pcxtPort.dataWords[cg.FesComputerPcxtVideoCardIndex] = 1
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xaa
	if resp := postJSON("/api/v1/session/media/save", `{"unit":0}`); resp.StatusCode != 200 {
		t.Fatalf("writable media/save failed: %d", resp.StatusCode)
	}
	if pcxtPort.mediaUnits[0].dirty || pcxtPort.mediaUnits[0].frozen {
		t.Fatalf("writable media/save left dirty=%v frozen=%v; expected both cleared", pcxtPort.mediaUnits[0].dirty, pcxtPort.mediaUnits[0].frozen)
	}
	if resp := postJSON("/api/v1/session/stop", `{}`); resp.StatusCode != 200 {
		t.Fatalf("pcxt-a stop failed: %d", resp.StatusCode)
	}

	// Clear mock RAM/words to simulate fresh FPGA core reload, then launch pcxt-b (same core+package, different floppy):
	// floppy B must NOT load floppy A's saved bytes, while saved machine words restore.
	pcxtPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pcxtPort.fwBuf = nil
	pcxtPort.fwBegin = [2]uint16{}
	pcxtPort.mediaUnits[0].data = nil
	pcxtPort.mediaUnits[0].dirty = false
	pcxtPort.dataWords = [72]uint16{}
	if resp := postJSON("/api/v1/session/launch", `{"game_id":"pcxt-b"}`); resp.StatusCode != 200 {
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(resp.Body)
		t.Fatalf("pcxt-b launch failed: %d body=%s status=%+v", resp.StatusCode, buf.String(), svc.Status())
	}
	if pcxtPort.dataWords[cg.FesComputerPcxtMonoTintIndex] != 0 {
		t.Fatalf("title A's override leaked into B: %v", pcxtPort.dataWords)
	}
	if pcxtPort.dataWords[cg.FesComputerPcxtVideoCardIndex] != 1 {
		t.Fatalf("persistence words lost on stop/relaunch: got 0x%x want 1", pcxtPort.dataWords[cg.FesComputerPcxtVideoCardIndex])
	}
	if pcxtPort.mediaUnits[0].data[0] != 0x33 {
		t.Fatalf("cross-medium save leak: pcxt-b got byte 0x%x want 0x33", pcxtPort.mediaUnits[0].data[0])
	}
	if resp := postJSON("/api/v1/session/stop", `{}`); resp.StatusCode != 200 {
		t.Fatalf("pcxt-b stop failed: %d", resp.StatusCode)
	}

	// Relaunch pcxt-a: verify floppy A's saved byte (0xaa) restores.
	pcxtPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pcxtPort.fwBuf = nil
	pcxtPort.fwBegin = [2]uint16{}
	pcxtPort.mediaUnits[0].data = nil
	pcxtPort.mediaUnits[0].dirty = false
	if resp := postJSON("/api/v1/session/launch", `{"game_id":"pcxt-a"}`); resp.StatusCode != 200 {
		t.Fatalf("pcxt-a relaunch failed: %d", resp.StatusCode)
	}
	if pcxtPort.mediaUnits[0].data[0] != 0xaa {
		t.Fatalf("expected floppy A saved byte 0xaa, got 0x%x", pcxtPort.mediaUnits[0].data[0])
	}
	if resp := postJSON("/api/v1/session/stop", `{}`); resp.StatusCode != 200 {
		t.Fatalf("pcxt-a relaunch stop failed: %d", resp.StatusCode)
	}

	// 3. Spectrum .sna conversion (48K -> ZXRS) & 128K .sna rejection on 48K core.
	_, specCaps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.spectrum")
	specCaps &^= cg.FesComputerCapabilityMediaSpectrumDisk | cg.FesComputerCapabilityPersistenceWords | cg.FesComputerCapabilityMachineModel
	specPort := newStandardMockPort(r.f.cpu.computerCPU, specSpec.ABIMinor, specCaps, "0123456789abcdef0123456789abcdef", 0)
	specPort.fwExpectedBytes = uint32(specSpec.FirmwareBytes[0])
	specPort.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	specPort.mediaMin = cg.FesComputerSpectrumTapeMinBytes
	specPort.mediaMax = cg.FesComputerSpectrumTapeMaxBytes
	r.f.cpu.port = specPort
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: specPort}

	if resp := postJSON("/api/v1/session/launch", `{"game_id":"spec-sna48"}`); resp.StatusCode != 200 {
		t.Fatalf("spec-sna48 launch failed: %d", resp.StatusCode)
	}
	if _, ok := svc.RunningMachineModel(specSpec.ID, reqSpec48.PackageID, svc.Status().Generation); ok {
		t.Fatal("single-model package reported a machine setting")
	}
	if len(specPort.mediaUnits[0].data) < 8 || string(specPort.mediaUnits[0].data[:4]) != "ZXRS" {
		t.Fatalf("expected .sna to convert to ZXRS stream, got %x", specPort.mediaUnits[0].data[:min(8, len(specPort.mediaUnits[0].data))])
	}
	sna128 := makeStandardSNA128()
	swap128Body := fmt.Sprintf(`{"unit":0,"format":%q,"data_base64":%q}`, packagestore.SpectrumSnapshotFormat, base64.StdEncoding.EncodeToString(sna128))
	if resp := postJSON("/api/v1/session/media/swap", swap128Body); resp.StatusCode == 200 {
		t.Fatalf("expected 128K .sna swap on 48K Spectrum core to fail")
	}
	if resp := postJSON("/api/v1/session/stop", `{}`); resp.StatusCode != 200 {
		t.Fatalf("spec-sna48 stop failed: %d", resp.StatusCode)
	}

	// Also verify 128K .sna is rejected during Preflight on 48K Spectrum core.
	sna128Req := packagestore.TapeRequest{
		Path:   "FES/GAME128.SNA",
		Format: packagestore.SpectrumSnapshotFormat,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(sna128)),
		Size:   int64(len(sna128)),
	}
	reqSpec128, files128, _, _ := standardPackageFixture(t, loader, specSpec, int(specSpec.FirmwareBytes[0]), sna128Req, packagestore.TapeRequest{})
	files128[sna128Req.Path] = sna128
	for k, v := range files128 {
		rwFS.MapFS[k] = &fstest.MapFile{Data: v}
	}
	sel128, err := store.Retain(t.Context(), reqSpec128)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loader.Preflight(sel128); err == nil {
		t.Fatalf("expected Preflight to reject 128K .sna on 48K-only fes.spectrum")
	}

	// 4. ATA base_sha256 mismatch must fail launch instead of mounting stale deltas.
	if resp := postJSON("/api/v1/session/launch", `{"game_id":"pc386-mismatch"}`); resp.StatusCode == 200 {
		t.Fatalf("expected ATA base_sha256 mismatch to reject launch")
	}
}

func TestWithSharedCoreShellAndDE25StandardCores(t *testing.T) {
	r, _ := mixedMenuTest(t)
	sharedLoader, err := r.f.loader.WithSharedCoreShell()
	if err != nil {
		t.Fatalf("WithSharedCoreShell failed: %v", err)
	}
	combined, err := sharedLoader.WithDE25StandardCores()
	if err != nil {
		t.Fatalf("WithDE25StandardCores on shared loader failed: %v", err)
	}

	spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	reqStd, filesStd, _, _ := standardPackageFixture(t, combined, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	for k, v := range filesStd {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}
	selStd, err := r.f.store.Retain(t.Context(), reqStd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := combined.Preflight(selStd); err != nil {
		t.Fatalf("combined loader failed preflight on DE25 standard core: %v", err)
	}
}

type standardScopedCPU struct {
	CPUTransport
	system        *programMenuCPU
	owner, mac    uint64
	active        bool
	checks        int
	wantResetMask uint32
}

func (c *standardScopedCPU) Invoke(a [7]uint64) ([4]uint64, error) {
	if a[0] == uint64(g.FesEmbeddedC64ScopeCall) {
		wantMask := c.wantResetMask
		if wantMask == 0 {
			wantMask = 13
		}
		if !c.active && c.system.kind == programRoleStandard && c.system.state.ResetMask == wantMask &&
			a == [7]uint64{uint64(g.FesEmbeddedC64ScopeCall), 0, c.owner, uint64(g.FesEmbeddedC64ScopeCookie), c.system.state.Generation} {
			return [4]uint64{0, uint64(g.FesEmbeddedC64ScopeTag) << 32, c.system.state.Generation, c.mac}, nil
		}
		if !c.active || c.system.kind != programRoleStandard || c.system.state.ResetMask != wantMask ||
			a != [7]uint64{uint64(g.FesEmbeddedC64ScopeCall), c.mac, c.owner, uint64(g.FesEmbeddedC64ScopeCookie), c.system.state.Generation} {
			return [4]uint64{uint64(g.FesEmbeddedC64ScopeRejected), uint64(g.FesEmbeddedC64ScopeTag) << 32}, nil
		}
		c.checks++
		return [4]uint64{0, uint64(g.FesEmbeddedC64ScopeTag) << 32, c.system.state.Generation, c.mac}, nil
	}
	return c.CPUTransport.Invoke(a)
}

func TestDE25StandardCoreNetworkInMenuOnlyAndLiveKeyboard(t *testing.T) {
	for _, tc := range []struct {
		name        string
		withScanout bool
	}{
		{name: "scanout_released", withScanout: true},
		{name: "held_without_scanout", withScanout: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testDE25StandardCoreNetworkInMenuOnlyAndLiveKeyboard(t, tc.withScanout)
		})
	}
}

func testDE25StandardCoreNetworkInMenuOnlyAndLiveKeyboard(t *testing.T, withScanout bool) {
	ctx := t.Context()
	var scopeCPU *standardScopedCPU
	var zxPort *standardMockPort
	wantMask := uint32(13)
	if withScanout {
		wantMask = 5
	}
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		f.networkInMenuOnly = true
		sharedLoader, err := f.r.f.loader.WithSharedCoreShell()
		if err != nil {
			t.Fatal(err)
		}
		stdLoader, err := sharedLoader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		if withScanout {
			stdLoader, err = stdLoader.WithDE25StandardScanout()
			if err != nil {
				t.Fatal(err)
			}
		}
		f.r.f.loader = stdLoader
		f.cpu.configuration.sharedShell = true
		scopeCPU = &standardScopedCPU{
			CPUTransport:  f.r.f.loader.boot.cpu.(CPUTransport),
			system:        f.cpu,
			owner:         f.cpu.state.Owner,
			mac:           2,
			active:        true,
			wantResetMask: wantMask,
		}
		f.r.f.loader.boot.cpu = scopeCPU
		f.configureC64 = func(options *ProgramMenuOptions) {
			options.StandardMACReceipt = func() (maccontrol.Receipt, bool) {
				return maccontrol.Receipt{Owner: scopeCPU.owner, Generation: scopeCPU.mac, Active: scopeCPU.active, Confirmed: scopeCPU.active}, true
			}
		}
	})

	zx81Spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	zxReq, zxFiles, _, _ := standardPackageFixture(t, f.r.f.loader, zx81Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	for k, v := range zxFiles {
		f.r.f.files.files[k] = &fstest.MapFile{Data: v}
	}
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	zxPort = newStandardMockPort(f.r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	f.r.f.cpu.port = zxPort
	f.r.f.loader.boot.cpu = scopeCPU

	lan, control := newProgramNetwork(t)
	if err := f.s.AttachNetwork(control); err != nil {
		t.Fatal(err)
	}
	lan.stop = func() { scopeCPU.active = false; scopeCPU.mac++ }
	lan.start = func() {
		if f.s.Status().State == ProgramRunning {
			scopeCPU.mac += 2
		}
		scopeCPU.active = true
	}

	backend, err := NewProgramBackend(f.s, []ProgramEntry{
		{ID: "zx81", Title: "ZX81", Request: zxReq},
	})
	if err != nil {
		t.Fatal(err)
	}
	ep := &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(lan.link, "02:00:00:00:00:02")}
	const bearer = "test-standard-scoped-observation-only"
	cfg := agentapi.Provisioning{TargetID: "ae31209a-c49c-4add-a5b1-287b7ea4caf0", Token: bearer, Port: 8181}
	if _, err := backend.NewControllableTargetService(ep, cfg, f.s.Status().Owner, "ae31209a-c49c-4add-a5b1-287b7ea4caf1", nil); err != nil {
		t.Fatal(err)
	}
	base := &url.URL{Scheme: "http", Host: "native-fixture.invalid:8181"}
	wire := &http.Client{Transport: ep}
	authenticated := targetclient.NewClient(base, bearer, wire).WithKitLease(targetclient.NewKitLease(base, bearer, wire, "host", "test"))

	launchReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"zx81"}`))
	resp, err := backend.RoundTrip(launchReq)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("zx81 launch with NetworkInMenuOnly failed: resp=%v err=%v", resp, err)
	}
	if err := lan.link.Available(); err != nil {
		t.Fatalf("expected network to stay available while zx81 is running: %v", err)
	}
	fetch, ok := f.s.FetchObservation()
	if !ok || fetch.Scope != "nano-de25-standard-fetch-v1" || fetch.Polls != 1 || fetch.Delta != 0 {
		t.Fatalf("unexpected zx81 FetchObservation: ok=%v obs=%+v", ok, fetch)
	}
	port := f.s.state.computer.port
	for _, off := range []uint32{cg.FesDe25ComputerFetchCountOffset, cg.FesDe25ComputerFetchAddressOffset} {
		if _, err := port.Read32(off); err == nil {
			t.Fatalf("computerIO allowed standard-core read at 0x%x", off)
		}
	}
	if err := f.s.state.computer.Computer().Keyboard(ctx, [9]uint16{0: 1 << 5}); err != nil {
		t.Fatalf("expected Keyboard while MAC active to succeed: %v", err)
	}
	if !c64LiveMailboxWord(uint32(cg.FesComputerOpcodeKeyboardEvent)<<24) ||
		!c64LiveMailboxWord(uint32(cg.FesComputerOpcodeKeyboardStatus)<<24) ||
		!c64LiveMailboxWord(uint32(cg.FesComputerOpcodeMenuInfo)<<24) ||
		!c64LiveMailboxWord(uint32(cg.FesComputerOpcodeMenuConfigure)<<24) ||
		!c64LiveMailboxWord(uint32(cg.FesComputerOpcodeMenuControl)<<24) {
		t.Fatal("c64LiveMailboxWord rejected KeyboardEvent/KeyboardStatus/MenuInfo/MenuConfigure/MenuControl")
	}
	if c64LiveMailboxWord(uint32(cg.FesComputerOpcodeMenuSubmit)<<24) ||
		c64LiveMailboxWord(uint32(cg.FesComputerOpcodeExecution)<<24) {
		t.Fatal("c64LiveMailboxWord unexpectedly allowed MenuSubmit/Execution")
	}

	status := f.s.Status()
	beforeChecks := scopeCPU.checks
	lease, err := authenticated.KitLeaseStatus(ctx)
	if err != nil || lease.State != "held" || !lease.TargetReady || lease.Owner != "fogcast-agent" || scopeCPU.checks != beforeChecks+1 {
		t.Fatalf("authenticated lease did not use live standard-core proof: lease=%+v err=%v checks=%d before=%d", lease, err, scopeCPU.checks, beforeChecks)
	}
	info, err := authenticated.Status(ctx)
	if withScanout {
		if !f.s.state.scanoutDMAReady || f.s.state.computer.port.want.ResetMask != 5 || f.s.state.computer.port.want.MastersContained {
			t.Fatalf("expected standard core F2SDRAM released on launch: scanoutReady=%v want=%+v", f.s.state.scanoutDMAReady, f.s.state.computer.port.want)
		}
		if !protocol.SessionDisplayCapable(info.CorePackage) {
			t.Fatalf("expected SessionDisplayCapable=true for launched standard core with scanout, got %+v", info.CorePackage.ActiveInterfaces)
		}
	} else {
		if f.s.state.scanoutDMAReady || f.s.state.computer.port.want.ResetMask != 13 || !f.s.state.computer.port.want.MastersContained {
			t.Fatalf("expected standard core F2SDRAM held without scanout: scanoutReady=%v want=%+v", f.s.state.scanoutDMAReady, f.s.state.computer.port.want)
		}
		if protocol.SessionDisplayCapable(info.CorePackage) {
			t.Fatalf("expected SessionDisplayCapable=false without scanout, got %+v", info.CorePackage.ActiveInterfaces)
		}
	}
	if err != nil || info.State != "active" || info.ObservedCore == nil || *info.ObservedCore != "fes.zx81" ||
		info.CorePackage == nil || info.CorePackage.PackageID != status.Identity.PackageID || scopeCPU.checks != beforeChecks+2 {
		t.Fatalf("ordinary target status lost running standard core: info=%+v err=%v checks=%d before=%d", info, err, scopeCPU.checks, beforeChecks)
	}

	stopReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader(`{}`))
	stopResp, err := backend.RoundTrip(stopReq)
	if err != nil || stopResp.StatusCode != 200 {
		var body bytes.Buffer
		if stopResp != nil && stopResp.Body != nil {
			_, _ = body.ReadFrom(stopResp.Body)
		}
		t.Fatalf("zx81 stop failed: resp=%v err=%v body=%s", stopResp, err, body.String())
	}
	if err := lan.link.Available(); err != nil {
		t.Fatalf("expected network to recover in menu after zx81 stop: %v", err)
	}
}

func TestDE25InterfaceDrivenPCP5AndPCFloppyParity(t *testing.T) {
	ctx := context.Background()
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}

	pc386Spec, ok := runtimeadmission.FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386 spec")
	}
	pcp5Spec := pc386Spec
	pcp5Spec.ID = "fes.pcp5"
	pcp5Spec.Gamepad = true
	pcp5Spec.Interfaces = append(append([]runtimeadmission.DE25StandardInterface(nil), pc386Spec.Interfaces...),
		runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true},
	)

	req, files, _, _ := standardPackageFixture(t, loader, pcp5Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	fcoreBytes := files[req.Path]

	_, caps, ok := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	if !ok {
		t.Fatal("missing pc386 caps")
	}
	caps |= cg.FesComputerCapabilityGamepadPorts | cg.FesComputerCapabilityMediaPcFloppy
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, 1, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	r.f.cpu.port = mockPort

	svc := r.f.s
	svc.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	fsWrap := &rwStandardFS{MapFS: r.f.files.files}
	sharedStore, err := packagestore.New(fsWrap, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesDe25AtaPagedWindowOffset)+int(cg.FesDe25AtaPagedWindowBytes))}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base:       0x2000_0000,
			Span:       uint64(len(winMem.buf)),
			Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 18, 7, 30, 0, 0, time.UTC)
	if err := svc.SetWallClock(func() time.Time { return fixedNow }); err != nil {
		t.Fatal(err)
	}

	nic, controller := newProgramNetwork(t)
	if err := svc.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(svc, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:03")}}
	const bearer = "test-pcp5-pcfloppy-token"
	cfg := agentapi.Provisioning{TargetID: "ae31209a-c49c-4add-a5b1-287b7ea4caf2", Token: bearer, Port: 8182}
	if _, err := backend.NewControllableTargetService(ep.rt, cfg, svc.Status().Owner, testProgramBootID, nil); err != nil {
		t.Fatal(err)
	}

	httpCli := &http.Client{Transport: ep}
	leaseTok := mustClaimTestLease(t, ctx, httpCli, "http://native.invalid", bearer)
	doReq := func(method, path string, headers map[string]string, body []byte) *http.Response {
		t.Helper()
		var hReq *http.Request
		var reqErr error
		if body != nil {
			hReq, reqErr = http.NewRequestWithContext(ctx, method, "http://native.invalid"+path, bytes.NewReader(body))
		} else {
			hReq, reqErr = http.NewRequestWithContext(ctx, method, "http://native.invalid"+path, nil)
		}
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		hReq.Header.Set("Authorization", "Bearer "+bearer)
		hReq.Header.Set(agentapi.KitLeaseHeader, leaseTok)
		for k, v := range headers {
			hReq.Header.Set(k, v)
		}
		resp, err := httpCli.Do(hReq)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Capabilities advertises fes.media.pc-floppy and fes.keyboard.events.
	capResp := doReq(http.MethodGet, "/v1/capabilities", nil, nil)
	if capResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/capabilities status = %d", capResp.StatusCode)
	}
	var gotCaps protocol.TargetCapabilities
	_ = json.NewDecoder(capResp.Body).Decode(&gotCaps)
	_ = capResp.Body.Close()
	sawPCFloppy := false
	for _, abi := range gotCaps.ABIs {
		for _, iface := range abi.Interfaces {
			if iface.ID == cg.FesComputerInterfaceMediaPcFloppyID && iface.Major == 1 && iface.Minor == 0 {
				sawPCFloppy = true
			}
		}
	}
	if !sawPCFloppy {
		t.Fatalf("/v1/capabilities missing %s: %+v", cg.FesComputerInterfaceMediaPcFloppyID, gotCaps)
	}

	// 2. Inspect and launch fes.pcp5 over /v1/development/*.
	insResp := doReq(http.MethodPost, "/v1/development/core/inspect", map[string]string{"Content-Type": "application/octet-stream"}, fcoreBytes)
	var ins protocol.CoreInspection
	_ = json.NewDecoder(insResp.Body).Decode(&ins)
	_ = insResp.Body.Close()
	if insResp.StatusCode != http.StatusOK || !ins.Compatible || ins.Descriptor.Core.ID != "fes.pcp5" {
		t.Fatalf("inspect-core(fes.pcp5) = status=%d %+v", insResp.StatusCode, ins)
	}

	loadResp := doReq(http.MethodPost, "/v1/development/core", map[string]string{"Content-Type": "application/octet-stream"}, fcoreBytes)
	var st protocol.Status
	_ = json.NewDecoder(loadResp.Body).Decode(&st)
	_ = loadResp.Body.Close()
	if loadResp.StatusCode != http.StatusOK || st.State != protocol.StateActive || st.CorePackage == nil || st.CorePackage.CoreID != "fes.pcp5" {
		t.Fatalf("POST /v1/development/core = status=%d %+v", loadResp.StatusCode, st)
	}
	if len(st.CorePackage.MediaUnits) != 3 {
		t.Fatalf("expected 3 media units (ATA + A: + B:), got %d: %+v", len(st.CorePackage.MediaUnits), st.CorePackage.MediaUnits)
	}
	for _, u := range st.CorePackage.MediaUnits {
		if !u.Valid() {
			t.Fatalf("invalid MediaUnitStatus reported for unit %d: %+v", u.Unit, u)
		}
		if _, ok := protocol.MediaUnit(st.CorePackage, u.Unit); !ok {
			t.Fatalf("protocol.MediaUnit rejected unit %d: %+v", u.Unit, u)
		}
	}

	floppy144 := bytes.Repeat([]byte{0xeb, 0x3c, 0x90, 0x46}, 1474560/4)
	floppy12 := bytes.Repeat([]byte{0xaa, 0x55, 0x42, 0x21}, 1228800/4)

	unitHeaders := func(unit uint8, contentType bool) map[string]string {
		hdr := make(http.Header)
		protocol.MediaUnitBinding{
			PackageID:  st.CorePackage.PackageID,
			Generation: st.CorePackage.Generation,
			Unit:       unit,
			Target:     "de25-nano",
			TargetID:   cfg.TargetID,
		}.SetHeaders(hdr)
		h := make(map[string]string, len(hdr)+1)
		for k, v := range hdr {
			if len(v) > 0 {
				h[k] = v[0]
			}
		}
		if contentType {
			h["Content-Type"] = "application/octet-stream"
		}
		return h
	}

	// 3. Negative size tests (1.2M rejected in A:, 1.44M rejected in B:).
	badA := doReq(http.MethodPost, "/v1/development/insert-media", unitHeaders(protocol.PcFloppyUnitA, true), floppy12)
	_ = badA.Body.Close()
	if badA.StatusCode != http.StatusBadRequest {
		t.Fatalf("1.2M in A: status = %d, want 400", badA.StatusCode)
	}
	badB := doReq(http.MethodPost, "/v1/development/insert-media", unitHeaders(protocol.PcFloppyUnitB, true), floppy144)
	_ = badB.Body.Close()
	if badB.StatusCode != http.StatusBadRequest {
		t.Fatalf("1.44M in B: status = %d, want 400", badB.StatusCode)
	}

	// 4. Insert 1.44M in A: and 1.2M in B:, check HPS window bytes & CommitFloppy state.
	insA := doReq(http.MethodPost, "/v1/development/insert-media", unitHeaders(protocol.PcFloppyUnitA, true), floppy144)
	var stA protocol.Status
	_ = json.NewDecoder(insA.Body).Decode(&stA)
	_ = insA.Body.Close()
	if insA.StatusCode != http.StatusOK {
		t.Fatalf("insert 1.44M in A: status = %d", insA.StatusCode)
	}
	if uA, ok := protocol.MediaUnit(stA.CorePackage, protocol.PcFloppyUnitA); !ok || uA.State != protocol.MediaUnitReady {
		t.Fatalf("unit A: after insert = %+v (ok=%t)", uA, ok)
	}
	offA := int(cg.FesComputerPcFloppyWindowOffset)
	if !bytes.Equal(winMem.buf[offA:offA+len(floppy144)], floppy144) {
		t.Fatal("HPS window A: bytes mismatch")
	}
	if flA := mockPort.pcFloppies[protocol.PcFloppyUnitA]; !flA.committed || !flA.wp ||
		flA.sectors != 2880 || flA.cylinders != 80 || flA.heads != 2 || flA.spt != 18 || flA.crc != crc32.ChecksumIEEE(floppy144) {
		t.Fatalf("unexpected CommitFloppy A: state: %+v", flA)
	}

	insB := doReq(http.MethodPost, "/v1/development/insert-media", unitHeaders(protocol.PcFloppyUnitB, true), floppy12)
	var stB protocol.Status
	_ = json.NewDecoder(insB.Body).Decode(&stB)
	_ = insB.Body.Close()
	if insB.StatusCode != http.StatusOK {
		t.Fatalf("insert 1.2M in B: status = %d", insB.StatusCode)
	}
	if uB, ok := protocol.MediaUnit(stB.CorePackage, protocol.PcFloppyUnitB); !ok || uB.State != protocol.MediaUnitReady {
		t.Fatalf("unit B: after insert = %+v (ok=%t)", uB, ok)
	}
	offB := int(cg.FesComputerPcFloppyWindowOffset + cg.FesComputerPcFloppyWindowStride)
	if !bytes.Equal(winMem.buf[offB:offB+len(floppy12)], floppy12) {
		t.Fatal("HPS window B: bytes mismatch")
	}
	if flB := mockPort.pcFloppies[protocol.PcFloppyUnitB]; !flB.committed || !flB.wp ||
		flB.sectors != 2400 || flB.cylinders != 80 || flB.heads != 2 || flB.spt != 15 || flB.crc != crc32.ChecksumIEEE(floppy12) {
		t.Fatalf("unexpected CommitFloppy B: state: %+v", flB)
	}

	// 5. Eject B: normally, then verify drained-empty probe fallback on A:.
	ejB := doReq(http.MethodPost, "/v1/development/eject-media", unitHeaders(protocol.PcFloppyUnitB, false), nil)
	var stEjB protocol.Status
	_ = json.NewDecoder(ejB.Body).Decode(&stEjB)
	_ = ejB.Body.Close()
	if ejB.StatusCode != http.StatusOK {
		t.Fatalf("eject B: status = %d", ejB.StatusCode)
	}
	if uB, _ := protocol.MediaUnit(stEjB.CorePackage, protocol.PcFloppyUnitB); uB.State != protocol.MediaUnitEmpty {
		t.Fatalf("unit B: after eject = %+v", uB)
	}
	if uA, _ := protocol.MediaUnit(stEjB.CorePackage, protocol.PcFloppyUnitA); uA.State != protocol.MediaUnitReady {
		t.Fatalf("unit A: should stay ready after ejecting B:, got %+v", uA)
	}

	mockPort.pcFloppies[protocol.PcFloppyUnitA].ejectRejected = true
	ejA := doReq(http.MethodPost, "/v1/development/eject-media", unitHeaders(protocol.PcFloppyUnitA, false), nil)
	var stEjA protocol.Status
	_ = json.NewDecoder(ejA.Body).Decode(&stEjA)
	_ = ejA.Body.Close()
	if ejA.StatusCode != http.StatusOK {
		t.Fatalf("drained-empty eject A: fallback failed: status=%d", ejA.StatusCode)
	}
	if uA, _ := protocol.MediaUnit(stEjA.CorePackage, protocol.PcFloppyUnitA); uA.State != protocol.MediaUnitEmpty {
		t.Fatalf("unit A: after drained-empty fallback = %+v", uA)
	}

	stopResp := doReq(http.MethodPost, "/v1/stop", nil, nil)
	_ = stopResp.Body.Close()
	if stopResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/stop = %d", stopResp.StatusCode)
	}
	if winIO.regs[cg.FesDe25HpsWindowStatusOffset]&cg.FesDe25HpsWindowStatusGranted != 0 {
		t.Fatal("expected HPS window released cleanly on stop")
	}

	// 6. Persistent writable PC floppy save + finish() flush-before-release + reload restore.
	testDE25PersistentPCFloppySaveAndRestore(t, pcp5Spec, floppy144)

	// 7. The same with Amiga disks: the drives take an ADF, and a PC disk is refused.
	adfSpec := pcp5Spec
	adfSpec.Interfaces = append(slices.Clone(pcp5Spec.Interfaces),
		runtimeadmission.DE25StandardInterface{ID: protocol.PcFloppyAdfInterfaceID, Major: 1, Minor: 0, Required: true})
	testDE25PersistentPCFloppySaveAndRestore(t, adfSpec, bytes.Repeat([]byte{0xad}, int(protocol.AdfBytes)))

	// 8. And with raw tracks.
	tracksSpec := adfSpec
	tracksSpec.Interfaces = append(slices.Clone(adfSpec.Interfaces),
		runtimeadmission.DE25StandardInterface{ID: protocol.PcFloppyTracksInterfaceID, Major: 1, Minor: 0})
	testDE25PersistentPCFloppySaveAndRestore(t, tracksSpec, bytes.Repeat([]byte{0xad}, int(protocol.TrackImageBytes)))
}

func testDE25PersistentPCFloppySaveAndRestore(t *testing.T, pcp5Spec runtimeadmission.DE25StandardCore, floppy144 []byte) {
	t.Helper()
	ctx := context.Background()
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	floppyReq := packagestore.TapeRequest{
		Path:   "FES/BOOT144.IMG",
		Format: packagestore.PcFloppyFormat,
		SHA256: sha256HexBytes(floppy144),
		Size:   int64(len(floppy144)),
	}
	req, files, _, _ := standardPackageFixture(t, loader, pcp5Spec, 0, packagestore.TapeRequest{}, floppyReq)
	for k, v := range files {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}
	r.f.files.files[floppyReq.Path] = &fstest.MapFile{Data: floppy144}

	_, caps, ok := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	if !ok {
		t.Fatal("missing pc386 caps")
	}
	caps |= cg.FesComputerCapabilityGamepadPorts | cg.FesComputerCapabilityMediaPcFloppy
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, 1, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	r.f.cpu.port = mockPort

	svc := r.f.s
	svc.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	fsWrap := &rwStandardFS{MapFS: r.f.files.files}
	sharedStore, err := packagestore.New(fsWrap, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesDe25AtaPagedWindowOffset)+int(cg.FesDe25AtaPagedWindowBytes))}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base:       0x2000_0000,
			Span:       uint64(len(winMem.buf)),
			Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 18, 7, 30, 0, 0, time.UTC)
	if err := svc.SetWallClock(func() time.Time { return fixedNow }); err != nil {
		t.Fatal(err)
	}

	backend2, err := NewProgramBackend(svc, []ProgramEntry{{ID: "pcp5", Title: "PC P5", System: "pcp5", Request: req}})
	if err != nil {
		t.Fatal(err)
	}
	launchReq2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"pcp5"}`))
	lResp, err := backend2.RoundTrip(launchReq2)
	if err != nil || lResp.StatusCode != http.StatusOK {
		t.Fatalf("persistent pcp5 launch failed: resp=%v err=%v", lResp, err)
	}
	_ = lResp.Body.Close()
	if flA := mockPort.pcFloppies[protocol.PcFloppyUnitA]; !flA.committed || flA.wp {
		t.Fatalf("expected writable initial floppy in A:, got %+v", flA)
	}
	if len(floppy144) == int(protocol.AdfBytes) {
		if flA := mockPort.pcFloppies[protocol.PcFloppyUnitA]; flA.sectors != 1760 || flA.cylinders != 80 || flA.heads != 2 || flA.spt != 11 {
			t.Fatalf("ADF geometry %+v", flA)
		}
		// Session snapshot must project MediaUnits so Tenfoot sees DF0:/DF1: as live removable drives.
		snapBefore, ok := backend2.snapshot()["core_package"].(*hostclient.SessionCorePackage)
		if !ok || !hostclient.RemovableMediaCapable(snapBefore) {
			t.Fatalf("ADF session snapshot not removable-media capable: %+v", snapBefore)
		}
		liveBefore := hostclient.LiveMediaUnits(snapBefore)
		if len(liveBefore) != 2 ||
			liveBefore[0].Unit != protocol.PcFloppyUnitA || liveBefore[0].State != protocol.MediaUnitReady ||
			liveBefore[1].Unit != protocol.PcFloppyUnitB || liveBefore[1].State != protocol.MediaUnitEmpty ||
			liveBefore[0].MinBytes != uint32(protocol.AdfBytes) || liveBefore[0].MaxBytes != uint32(protocol.AdfBytes) ||
			hostclient.LiveMediaUnitLabel(liveBefore[0]) != "Floppy DF0:" ||
			hostclient.LiveMediaUnitLabel(liveBefore[1]) != "Floppy DF1:" {
			t.Fatalf("unexpected ADF LiveMediaUnits before DF1 swap: %+v", liveBefore)
		}
		if err := svc.SwapPCFloppy(ctx, backend2.session, protocol.PcFloppyUnitB, make([]byte, 1228800), true); !errors.Is(err, computer.ErrArgument) {
			t.Fatalf("PC disk in an Amiga drive: %v", err)
		}
		if err := svc.SwapPCFloppy(ctx, backend2.session, protocol.PcFloppyUnitB, floppy144, true); err != nil || !mockPort.pcFloppies[protocol.PcFloppyUnitB].committed {
			t.Fatalf("ADF in DF1: %v", err)
		}
		snapAfter, ok := backend2.snapshot()["core_package"].(*hostclient.SessionCorePackage)
		if !ok {
			t.Fatalf("missing core_package after DF1 swap")
		}
		liveAfter := hostclient.LiveMediaUnits(snapAfter)
		if len(liveAfter) != 2 || liveAfter[0].State != protocol.MediaUnitReady || liveAfter[1].State != protocol.MediaUnitReady {
			t.Fatalf("unexpected ADF LiveMediaUnits after DF1 swap: %+v", liveAfter)
		}
		if err := svc.SwapPCFloppy(ctx, backend2.session, protocol.PcFloppyUnitB, make([]byte, protocol.TrackImageBytes), true); !errors.Is(err, computer.ErrArgument) {
			t.Fatalf("raw tracks in a drive for ADF images: %v", err)
		}
	} else if len(floppy144) == int(protocol.TrackImageBytes) {
		if flA := mockPort.pcFloppies[protocol.PcFloppyUnitA]; flA.sectors != 5376 || flA.cylinders != 84 || flA.heads != 2 || flA.spt != 32 {
			t.Fatalf("raw track geometry %+v", flA)
		}
		if err := svc.SwapPCFloppy(ctx, backend2.session, protocol.PcFloppyUnitB, make([]byte, protocol.AdfBytes), true); err != nil {
			t.Fatalf("ADF beside raw tracks: %v", err)
		}
	} else if err := svc.SwapPCFloppy(ctx, backend2.session, protocol.PcFloppyUnitB, make([]byte, protocol.AdfBytes), true); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("ADF in a PC drive: %v", err)
	}

	offA := int(cg.FesComputerPcFloppyWindowOffset)
	// Mark A: dirty after launch, mutate byte[0]=0x77, test SaveMedia, then byte[1]=0x88, test Stop flush before ReleaseAfterQuiesce.
	winMem.buf[offA] = 0x77
	mockPort.pcFloppies[protocol.PcFloppyUnitA].dirty = true
	saved, dirty, saveErr := svc.SaveMedia(ctx, backend2.session, protocol.PcFloppyUnitA)
	if saveErr != nil || !dirty || len(saved) != len(floppy144) || saved[0] != 0x77 || mockPort.pcFloppies[protocol.PcFloppyUnitA].frozen {
		t.Fatalf("SaveMedia(unit A) = len=%d dirty=%t err=%v frozen=%t", len(saved), dirty, saveErr, mockPort.pcFloppies[protocol.PcFloppyUnitA].frozen)
	}

	winMem.buf[offA+1] = 0x88
	mockPort.pcFloppies[protocol.PcFloppyUnitA].dirty = true
	stopReq2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader(`{}`))
	stopResp2, err := backend2.RoundTrip(stopReq2)
	if err != nil || stopResp2.StatusCode != http.StatusOK {
		t.Fatalf("persistent pcp5 stop failed: resp=%v err=%v", stopResp2, err)
	}
	_ = stopResp2.Body.Close()
	if winIO.regs[cg.FesDe25HpsWindowStatusOffset]&cg.FesDe25HpsWindowStatusGranted != 0 {
		t.Fatal("expected HPS window released after persistent stop")
	}

	// Relaunch same package+base floppy and verify both saved mutations were restored into A:.
	launchReq3, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"pcp5"}`))
	lResp2, err := backend2.RoundTrip(launchReq3)
	if err != nil || lResp2.StatusCode != http.StatusOK {
		t.Fatalf("relaunch pcp5 failed: resp=%v err=%v", lResp2, err)
	}
	_ = lResp2.Body.Close()
	if winMem.buf[offA] != 0x77 || winMem.buf[offA+1] != 0x88 {
		t.Fatalf("relaunched floppy did not restore saved bytes: got [%#x, %#x], want [0x77, 0x88]", winMem.buf[offA], winMem.buf[offA+1])
	}
}

func TestDE25AtapiCdLifecycleAndGuestLock(t *testing.T) {
	ctx := context.Background()
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	pc386, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
	pcp5CdSpec := pc386
	pcp5CdSpec.ID = "fes.pcp5"
	pcp5CdSpec.Gamepad = true
	pcp5CdSpec.Interfaces = append(append([]runtimeadmission.DE25StandardInterface(nil), pc386.Interfaces...),
		runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true},
		runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfaceMediaAtapiCdID, Major: 1, Minor: 0, Required: true},
	)
	req, files, _, _ := standardPackageFixture(t, loader, pcp5CdSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	fcoreBytes := files[req.Path]
	for k, v := range files {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}

	_, caps, ok := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	if !ok {
		t.Fatal("missing pc386 caps")
	}
	caps |= cg.FesComputerCapabilityGamepadPorts | cg.FesComputerCapabilityMediaPcFloppy | cg.FesComputerCapabilityMediaAtapiCd
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, 1, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	r.f.cpu.port = mockPort
	r.f.loader.boot.cpu = r.f.cpu

	svc := r.f.s
	svc.state.loader = loader
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore

	winSpan := int(cg.FesDe25AtaPagedWindowOffset) + int(cg.FesDe25AtaPagedWindowBytes)
	winMem := &fakeWindowMem{buf: make([]byte, winSpan)}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base:       0x2000_0000,
			Span:       uint64(len(winMem.buf)),
			Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}
	fixedNow := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	if err := svc.SetWallClock(func() time.Time { return fixedNow }); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{{ID: "pcp5", Title: "PC P5", System: "pcp5", Request: req}})
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{service: svc, owner: svc.Status().Owner, bootID: testProgramBootID},
		backend:       backend,
	}

	// 1. Capabilities include fes.media.atapi-cd 1.0.
	tCaps, apiErr := target.Capabilities(ctx)
	if apiErr != nil {
		t.Fatalf("Capabilities failed: %v", apiErr)
	}
	var foundAtapi bool
	for _, abi := range tCaps.ABIs {
		for _, iface := range abi.Interfaces {
			if iface.ID == cg.FesComputerInterfaceMediaAtapiCdID && iface.Major == 1 && iface.Minor == 0 {
				foundAtapi = true
			}
		}
	}
	if !foundAtapi {
		t.Fatalf("Capabilities missing fes.media.atapi-cd: %+v", tCaps)
	}

	// 2. LoadCore with empty CD drive -> Eject mailbox sentinel and unit 3 empty status.
	st, apiErr := target.LoadCore(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if apiErr != nil || st.State != protocol.StateActive || st.CorePackage == nil {
		t.Fatalf("LoadCore failed: st=%+v err=%+v", st, apiErr)
	}
	u3, ok := protocol.MediaUnit(st.CorePackage, protocol.AtapiCdUnit)
	if !ok || u3.Interface.ID != cg.FesComputerInterfaceMediaAtapiCdID || u3.State != protocol.MediaUnitEmpty || u3.CanSave() || u3.MaxBytes != uint32(protocol.AtapiCdMaxBytes) {
		t.Fatalf("unexpected unit 3 status: ok=%t unit=%+v", ok, u3)
	}
	if len(mockPort.atapiCd.controls) == 0 || mockPort.atapiCd.controls[0] != cg.FesComputerDiskControlEject || mockPort.atapiCd.committed {
		t.Fatalf("expected initial Eject mailbox call for empty CD, got %+v", mockPort.atapiCd)
	}

	bind3 := protocol.MediaUnitBinding{
		PackageID:  st.CorePackage.PackageID,
		Generation: st.CorePackage.Generation,
		Target:     "de25-nano",
		TargetID:   "tgt-de25",
		Unit:       protocol.AtapiCdUnit,
	}

	// 3. Reject non-2048-aligned ISO size -> HTTP 400 (CodeBadRequest).
	if _, apiErr := target.InsertMedia(ctx, 1024, bytes.NewReader(make([]byte, 1024)), bind3); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected CodeBadRequest for unaligned ISO, got %+v", apiErr)
	}

	// 4. Insert valid 4-sector ISO -> HTTP 200 ready, host status magic + media present.
	iso := make([]byte, 4*int(protocol.AtapiCdSectorBytes))
	for lba := 0; lba < 4; lba++ {
		iso[lba*int(protocol.AtapiCdSectorBytes)] = 0x44
		iso[lba*int(protocol.AtapiCdSectorBytes)+1] = byte(lba)
	}
	st, apiErr = target.InsertMedia(ctx, int64(len(iso)), bytes.NewReader(iso), bind3)
	if apiErr != nil {
		t.Fatalf("InsertMedia unit 3 failed: %+v", apiErr)
	}
	u3, ok = protocol.MediaUnit(st.CorePackage, protocol.AtapiCdUnit)
	if !ok || u3.State != protocol.MediaUnitReady || !mockPort.atapiCd.committed {
		t.Fatalf("expected ready ATAPI CD unit 3 after insert: unit=%+v cd=%+v", u3, mockPort.atapiCd)
	}

	cdBase := uint32(cg.FesComputerAtapiCdWindowOffset)
	readCD64 := func(off uint32) uint64 {
		return atomic.LoadUint64((*uint64)(unsafe.Pointer(&winMem.buf[cdBase+off])))
	}
	writeCD64 := func(off uint32, v uint64) {
		atomic.StoreUint64((*uint64)(unsafe.Pointer(&winMem.buf[cdBase+off])), v)
	}
	sendCD := func(seq uint32, cdb [12]byte) uint64 {
		writeCD64(cg.FesPc386AtapiCdRequestOffset+8, binary.LittleEndian.Uint64(cdb[:8]))
		writeCD64(cg.FesPc386AtapiCdRequestOffset+16, uint64(binary.LittleEndian.Uint32(cdb[8:12])))
		writeCD64(cg.FesPc386AtapiCdRequestOffset, uint64(seq)|(uint64(2048)<<32))
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			w0 := readCD64(cg.FesPc386AtapiCdFinalOffset)
			if uint32(w0) == seq {
				return w0
			}
			time.Sleep(200 * time.Microsecond)
		}
		t.Fatalf("timed out waiting for ATAPI CD seq=%d", seq)
		return 0
	}

	// 5. Guest sends TUR (unit attention), READ(10) LBA 1, then locks tray.
	fw0 := sendCD(1, [12]byte{})
	if uint32((fw0>>32)&0xff) != cg.FesPc386AtapiCdStatusCheck || ((fw0>>40)&0x0f) != 0x06 {
		t.Fatalf("expected UNIT ATTENTION on first guest packet, got fw0=0x%x", fw0)
	}
	fw0 = sendCD(2, [12]byte{0x28, 0, 0, 0, 0, 1, 0, 0, 1})
	if uint32((fw0>>32)&0xff) != cg.FesPc386AtapiCdStatusGood {
		t.Fatalf("READ(10) failed fw0=0x%x", fw0)
	}
	ringOff := int(cg.FesPc386AtapiCdRingOffset)
	if winMem.buf[ringOff] != 0x44 || winMem.buf[ringOff+1] != 0x01 {
		t.Fatalf("unexpected ring data after READ(10): %x %x", winMem.buf[ringOff], winMem.buf[ringOff+1])
	}
	fw0 = sendCD(3, [12]byte{0x1e, 0, 0, 0, 1})
	if uint32((fw0>>32)&0xff) != cg.FesPc386AtapiCdStatusGood {
		t.Fatalf("PREVENT lock failed fw0=0x%x", fw0)
	}

	// 6. Guest-locked EjectMedia & InsertMedia both fail with CodeBusy (409).
	if _, apiErr := target.EjectMedia(ctx, bind3); apiErr == nil || apiErr.Code != protocol.CodeBusy || apiErr.Message != protocol.CDTrayLockedMessage {
		t.Fatalf("expected CodeBusy on locked eject, got %+v", apiErr)
	}
	if _, apiErr := target.InsertMedia(ctx, int64(len(iso)), bytes.NewReader(iso), bind3); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected CodeBusy on locked insert, got %+v", apiErr)
	}

	// 7. Unlock tray -> EjectMedia succeeds with unit 3 empty, then clean stop releases HPS window.
	fw0 = sendCD(4, [12]byte{0x1e, 0, 0, 0, 0})
	if uint32((fw0>>32)&0xff) != cg.FesPc386AtapiCdStatusGood {
		t.Fatalf("PREVENT unlock failed fw0=0x%x", fw0)
	}
	st, apiErr = target.EjectMedia(ctx, bind3)
	if apiErr != nil {
		t.Fatalf("EjectMedia after unlock failed: %+v", apiErr)
	}
	u3, ok = protocol.MediaUnit(st.CorePackage, protocol.AtapiCdUnit)
	if !ok || u3.State != protocol.MediaUnitEmpty || mockPort.atapiCd.committed {
		t.Fatalf("expected empty ATAPI CD after eject: unit=%+v cd=%+v", u3, mockPort.atapiCd)
	}

	stStop, apiErr := target.Stop(ctx)
	if apiErr != nil || stStop.State != protocol.StateIdle {
		t.Fatalf("stop failed: st=%+v err=%+v", stStop, apiErr)
	}
	if winIO.regs[cg.FesDe25HpsWindowStatusOffset]&cg.FesDe25HpsWindowStatusGranted != 0 {
		t.Fatal("expected HPS window released after stop")
	}
}

// saveMemoryCore answers fes.fabric.de25-save-memory from the core's side.
type saveMemoryCore struct {
	win      []byte
	memory   []byte
	sequence uint32
	restored uint32
}

func (c *saveMemoryCore) put(offset, value uint32) {
	beat := c.win[cg.FesDe25SaveMemoryWindowOffset+offset:]
	clear(beat[8:16])
	binary.LittleEndian.PutUint64(beat, uint64(value)<<32|uint64(cg.FesDe25SaveMemoryMagic))
}

func (c *saveMemoryCore) get(offset uint32) uint32 {
	beat := binary.LittleEndian.Uint64(c.win[cg.FesDe25SaveMemoryWindowOffset+offset:])
	if uint32(beat) != cg.FesDe25SaveMemoryMagic {
		return 0
	}
	return uint32(beat >> 32)
}

// poll runs whenever the host looks at a control record.
func (c *saveMemoryCore) poll(offset uint64) {
	switch uint32(offset) - cg.FesDe25SaveMemoryWindowOffset {
	case cg.FesDe25SaveMemoryOfferOffset:
		c.put(cg.FesDe25SaveMemoryOfferOffset, uint32(len(c.memory)))
	case cg.FesDe25SaveMemoryReadyOffset:
		if c.restored = c.get(cg.FesDe25SaveMemoryRestoreOffset); c.restored == 0 {
			return
		}
		if c.restored == cg.FesDe25SaveMemoryRestoreImage {
			copy(c.memory, c.win[cg.FesDe25SaveMemoryWindowOffset+cg.FesDe25SaveMemoryRestoreImageOffset:])
		}
		c.put(cg.FesDe25SaveMemoryReadyOffset, c.restored)
	}
}

func (c *saveMemoryCore) write(at int, value byte) {
	c.memory[at] = value
	c.sequence++
	offset := cg.FesDe25SaveMemoryEvenImageOffset
	if c.sequence&1 != 0 {
		offset = cg.FesDe25SaveMemoryOddImageOffset
	}
	copy(c.win[cg.FesDe25SaveMemoryWindowOffset+offset:], c.memory)
	c.put(cg.FesDe25SaveMemoryHeadOffset, c.sequence)
}

// A machine with a CD drive and save memory, as the Amiga CD32: each library
// game and disc keeps its own image.
func TestDE25SaveMemoryPerGameAndDisc(t *testing.T) {
	ctx := context.Background()
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader
	store, _ := newLibraryTestStore(t, r, r.f.files.files)
	r.f.s.state.store = store

	spec, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
	spec.Interfaces = append(slices.Clone(spec.Interfaces),
		runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfaceMediaAtapiCdID, Major: 1, Minor: 0, Required: true},
		runtimeadmission.DE25StandardInterface{ID: protocol.SaveMemoryInterfaceID, Major: 1, Minor: 0, Required: true})
	req, files, _, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	pkg := files[req.Path]

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	port := newStandardMockPort(r.f.cpu.computerCPU, minor, caps|cg.FesComputerCapabilityMediaAtapiCd, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	port.dataTag = uint16(cg.FesComputerPc386MachineTag)
	port.dataMajor = computer.Pc386MachineLayout.Major
	port.dataMinor = computer.Pc386MachineLayout.Minor
	r.f.cpu.port = port
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: port}

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesDe25AtaPagedWindowOffset)+int(cg.FesDe25AtaPagedWindowBytes))}
	core := &saveMemoryCore{win: winMem.buf}
	winMem.onSlice = func(offset, length uint64) {
		if length == 16 {
			core.poll(offset)
		}
	}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := r.f.s.SetHPSWindowOpener(func(_ context.Context, gen uint64, _ uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen})
	}); err != nil {
		t.Fatal(err)
	}
	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	if err := r.f.s.AttachPreferences(&ProgramPreferences{}); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}
	disc := func(fill byte) string {
		image := bytes.Repeat([]byte{fill}, 4*int(protocol.AtapiCdSectorBytes))
		sha := sha256HexBytes(image)
		if _, err := target.StageDiskImage(ctx, sha, int64(len(image)), bytes.NewReader(image)); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	one, two := disc(1), disc(2)
	launch := func(game, sha string) *protocol.APIError {
		core.memory, core.sequence, core.restored = bytes.Repeat([]byte{0xff}, 1024), 0, 0
		_, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(pkg)), bytes.NewReader(pkg), req.PackageID,
			protocol.LibraryMachineBinding{GameID: game, CD: &protocol.StagedCD{SHA256: sha, Size: 4 * int64(protocol.AtapiCdSectorBytes)}})
		return apiErr
	}
	record := func(game, sha string) protocol.MediaRecord {
		rec, err := store.InspectMediaRecord(ctx, protocol.MediaRecordIdentity{CoreID: "fes.pc386", GameID: game, BaseMediaID: sha})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	run := func(game, sha string, restored uint32, play func()) {
		t.Helper()
		if apiErr := launch(game, sha); apiErr != nil {
			t.Fatalf("launch %s: %+v", game, apiErr)
		}
		if core.restored != restored {
			t.Fatalf("%s: restore %d, want %d", game, core.restored, restored)
		}
		if play != nil {
			play()
		}
		if _, apiErr := target.Stop(ctx); apiErr != nil {
			t.Fatalf("stop %s: %+v", game, apiErr)
		}
	}

	blank, image := cg.FesDe25SaveMemoryRestoreBlank, cg.FesDe25SaveMemoryRestoreImage
	run("oscar", one, blank, nil)
	if rec := record("oscar", one); rec.State != protocol.MediaRecordAbsent {
		t.Fatalf("a game that never saved has a record: %+v", rec)
	}
	run("oscar", one, blank, func() { core.write(3, 0x41) })
	run("oscar", one, image, func() {
		if core.memory[3] != 0x41 || core.memory[4] != 0xff {
			t.Fatalf("restored % x", core.memory[:8])
		}
		core.write(4, 0x42)
		core.write(5, 0x43)
	})
	kept := record("oscar", one).Revision
	run("oscar", one, image, func() {
		if !bytes.Equal(core.memory[3:6], []byte{0x41, 0x42, 0x43}) {
			t.Fatalf("restored % x", core.memory[:8])
		}
	})
	if got := record("oscar", one).Revision; got != kept {
		t.Fatalf("an unchanged image was stored again: %s, was %s", got, kept)
	}
	run("oscar", two, blank, nil)
	run("diggers", one, blank, nil)
	// A save that ends just before the machine is held counts too.
	run("diggers", one, blank, func() {
		port.onHold = func() { port.onHold = nil; core.write(9, 0x55) }
	})
	run("diggers", one, image, func() {
		if core.memory[9] != 0x55 {
			t.Fatalf("restored % x", core.memory[:16])
		}
	})
	// A record of another size stops the launch and stays.
	id := protocol.MediaRecordIdentity{CoreID: "fes.pc386", GameID: "other", BaseMediaID: one}
	revision, err := store.SaveMediaRecord(ctx, id, packagestore.LayoutSaveMemory, protocol.MediaRecordAbsent, make([]byte, 2048))
	if err != nil {
		t.Fatal(err)
	}
	if apiErr := launch("other", one); apiErr == nil || record("other", one).Revision != revision {
		t.Fatalf("a record of another size: %+v", apiErr)
	}
}
