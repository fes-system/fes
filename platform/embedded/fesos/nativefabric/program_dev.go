// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/atapicd"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

const maxDevAtapiCdRAMBytes = 32 << 20

func buildCorePackageStatus(s *ProgramService, v ProgramServiceStatus) *protocol.CorePackageStatus {
	if s == nil || s.state == nil {
		return nil
	}
	p := s.state
	p.viewMu.Lock()
	devMode := p.devMode
	devPersistent := p.devPersistent
	desc := p.activeDesc
	romLink := p.activeROMLink
	mediaUnits := p.mediaUnits
	if p.atapiCdServer != nil {
		mediaUnits[protocol.AtapiCdUnit].mounted = p.atapiCdServer.HasDisc()
	}
	scanoutReady := p.scanoutDMAReady || p.sessionDisplayBackendOpen != nil || p.cpuHdmiBackendOpen != nil
	p.viewMu.Unlock()

	ifaces := activeProtocolInterfaces(desc, s.Capabilities(ProgramSession{p, v.Generation}), scanoutReady)
	gamepad := false
	for _, c := range ifaces {
		if (c.ID == "fes.gamepad" || c.ID == "fes.gamepad.ports" || c.ID == cg.FesCoreInterfaceInputGamepadID) && c.Major == 1 && c.Minor == 0 {
			gamepad = true
			break
		}
	}

	id := v.Identity
	abi := protocol.RuntimeContract{ID: id.ABI, Major: id.Major, Minor: id.Minor}
	hasGeom := hasProtocolInterface(ifaces, protocol.AtariStFloppyGeometryInterface().ID)
	hasAtaPaged := hasProtocolInterface(ifaces, runtimeadmission.DE25AtaPagedInterfaceID)
	floppies := protocol.PcDisks
	if hasProtocolInterface(ifaces, protocol.PcFloppyAdfInterfaceID) {
		floppies = protocol.AdfDisks
	}

	var units []protocol.MediaUnitStatus
	if id.ABI == runtimeadmission.DE25CoreV2ABIID && desc.Format == 6 && desc.Media != nil {
		for _, slot := range desc.Media.Slots {
			if slot.TargetIndex < 0 || slot.TargetIndex >= int64(cg.FesCoreMediaUnitCount) {
				continue
			}
			var iface protocol.RuntimeContract
			chunk := protocol.CoreMediaChunkBytes
			switch slot.Transport {
			case "rom-load":
				iface = protocol.StorageRomLoadInterface()
			case "removable":
				iface = protocol.StorageRemovableInterface()
			case "block":
				iface = protocol.StorageBlockInterface()
				chunk = protocol.AtaDiskChunkBytes
			default:
				continue
			}
			u := uint8(slot.TargetIndex)
			state := protocol.MediaUnitEmpty
			if int(u) < len(mediaUnits) && mediaUnits[u].mounted {
				state = protocol.MediaUnitReady
			}
			units = append(units, protocol.MediaUnitStatus{
				Unit:       u,
				Interface:  iface,
				MinBytes:   uint32(slot.MinBytes),
				MaxBytes:   uint32(slot.MaxBytes),
				ChunkBytes: chunk,
				State:      state,
			})
		}
	} else {
		for _, c := range ifaces {
			units = append(units, buildMediaUnitStatuses(c, abi, hasGeom, hasAtaPaged, floppies, mediaUnits)...)
		}
	}
	sort.Slice(units, func(i, j int) bool { return units[i].Unit < units[j].Unit })
	// Deduplicate any shared unit slot (keeping first sorted entry).
	if len(units) > 1 {
		dedup := units[:0]
		for i, u := range units {
			if i > 0 && units[i-1].Unit == u.Unit {
				continue
			}
			dedup = append(dedup, u)
		}
		units = dedup
	}

	var romLinkCopy *corepackage.ROMLinkIdentity
	if romLink != nil {
		cp := *romLink
		romLinkCopy = &cp
	}

	cps := &protocol.CorePackageStatus{
		ROMLink:            romLinkCopy,
		CartridgeLoaded:    protocol.CartridgeSystem(id.CoreID) != "" && mediaUnits[0].mounted,
		MediaUnits:         units,
		CoreID:             id.CoreID,
		PackageID:          id.PackageID,
		ProgrammingProfile: id.ProgrammingProfile,
		ImageSHA256:        id.ProgrammedSHA256,
		Generation:         v.Generation,
		ABI:                abi,
		BuildID:            id.BuildID,
		ActiveInterfaces:   ifaces,
		Gamepad:            gamepad,
	}
	if id.ABI == runtimeadmission.DE25MisterShellABIID && hasProtocolInterface(ifaces, protocol.MediaStreamInterface().ID) {
		maxBytes := uint32(protocol.MaxMediaStreamBytes + protocol.MaxMisterBootOverheadBytes)
		if id.CoreID == protocol.MisterPsxCore || id.CoreID == protocol.MisterMegaCDCore {
			maxBytes = uint32(protocol.PceCDMaxBytes)
		}
		if id.CoreID == protocol.MisterNeoGeoCore {
			maxBytes = mistershell.NeoGeoMaximumBytes
		}
		cps.MediaStream = &protocol.MediaStreamCapability{
			Interface:  protocol.MediaStreamInterface(),
			MinBytes:   1,
			MaxBytes:   maxBytes,
			ChunkBytes: 512,
		}
	}
	if devMode {
		cps.PersistenceMode = "volatile"
		if devPersistent && (protocol.PersistentMediaStatusValid(cps) || hasPongPersistence(desc)) {
			cps.PersistenceMode = "persistent"
		}
	}
	return cps
}

func buildPRShellCorePackageStatus(desc corepackage.Descriptor, pkgID string, gen uint64) *protocol.CorePackageStatus {
	hasCapture := prshell.DescriptorHasRawCapture(desc)
	ifaces := make([]protocol.RuntimeInterface, 0, len(desc.Interfaces))
	gamepad := false
	for _, it := range desc.Interfaces {
		if it.ID == "fes.video.session-display" && !hasCapture {
			continue
		}
		ifaces = append(ifaces, protocol.RuntimeInterface{
			ID:    it.ID,
			Major: uint16(it.Major),
			Minor: uint16(it.Minor),
		})
		if (it.ID == "fes.gamepad" || it.ID == "fes.gamepad.ports" || it.ID == cg.FesCoreInterfaceInputGamepadID) && it.Major == 1 && it.Minor == 0 {
			gamepad = true
		}
	}
	profile := desc.Target.ProgrammingProfile
	if profile == "" {
		profile = "de25-hdmi-pr-shell-v1"
	}
	return &protocol.CorePackageStatus{
		CoreID:             desc.Core.ID,
		PackageID:          pkgID,
		ProgrammingProfile: profile,
		Generation:         gen,
		ABI:                protocol.RuntimeContract{ID: desc.ABI.ID, Major: uint16(desc.ABI.Major), Minor: uint16(desc.ABI.Minor)},
		BuildID:            desc.Build.ID,
		ActiveInterfaces:   ifaces,
		Gamepad:            gamepad,
		PersistenceMode:    "volatile",
	}
}

func (s *ProgramService) prShellPackageStatus() (*protocol.CorePackageStatus, bool) {
	if s == nil || s.state == nil {
		return nil, false
	}
	p := s.state
	p.viewMu.Lock()
	if !p.prShellActive || !p.prShellRunning {
		p.viewMu.Unlock()
		return nil, false
	}
	desc, pkgID, gen, disk := p.prShellDesc, p.prShellPackageID, p.prShellGen, p.prShellAtaState
	p.viewMu.Unlock()
	cps := buildPRShellCorePackageStatus(desc, pkgID, gen)
	var states [cg.FesCoreMediaUnitCount]programMediaUnitState
	states[protocol.AtaDiskUnit] = disk
	hasAtaPaged := hasProtocolInterface(cps.ActiveInterfaces, runtimeadmission.DE25AtaPagedInterfaceID)
	for _, iface := range cps.ActiveInterfaces {
		if iface.ID == cg.FesComputerInterfaceMediaAtaDiskID {
			cps.MediaUnits = append(cps.MediaUnits, buildMediaUnitStatuses(iface, cps.ABI, false, hasAtaPaged, protocol.PcDisks, states)...)
		}
	}
	if disk.persistent && protocol.PersistentMediaStatusValid(cps) {
		cps.PersistenceMode = "persistent"
	}
	return cps, true
}

func hasPongPersistence(desc corepackage.Descriptor) bool {
	return descriptorDeclaresInterface(desc, "fes.persistence.words") &&
		descriptorDeclaresInterface(desc, "fes.pong.progress")
}

func hasProtocolInterface(ifaces []protocol.RuntimeInterface, id string) bool {
	for _, c := range ifaces {
		if c.ID == id {
			return true
		}
	}
	return false
}

func activeProtocolInterfaces(desc corepackage.Descriptor, capMask uint32, scanoutReady bool) []protocol.RuntimeInterface {
	byID := make(map[string]protocol.RuntimeInterface)
	for _, iface := range desc.Interfaces {
		if iface.ID == "" || iface.Major < 1 {
			continue
		}
		if !scanoutReady {
			switch iface.ID {
			case cg.FesComputerInterfaceVideoSessionDisplayID, "fes.fabric.video.display-plane", runtimeadmission.DE25ScanoutInterfaceID:
				continue
			}
		}
		byID[iface.ID] = protocol.RuntimeInterface{
			ID:    iface.ID,
			Major: uint16(iface.Major),
			Minor: uint16(iface.Minor),
		}
	}
	if len(byID) == 0 && capMask != 0 {
		if capMask&cg.FesComputerCapabilityVideoFixed720p60 != 0 {
			byID[cg.FesComputerInterfaceVideoFixed720p60ID] = protocol.RuntimeInterface{ID: cg.FesComputerInterfaceVideoFixed720p60ID, Major: 1}
		}
		if capMask&cg.FesComputerCapabilityGamepadPorts != 0 {
			byID[cg.FesComputerInterfaceGamepadPortsID] = protocol.RuntimeInterface{ID: cg.FesComputerInterfaceGamepadPortsID, Major: 1}
		}
		if capMask&cg.FesComputerCapabilityMediaZx81Tape != 0 {
			byID[cg.FesComputerInterfaceMediaZx81TapeID] = protocol.RuntimeInterface{ID: cg.FesComputerInterfaceMediaZx81TapeID, Major: 1}
		}
		if capMask&cg.FesComputerCapabilityMediaSpectrumTape != 0 {
			byID[cg.FesComputerInterfaceMediaSpectrumTapeID] = protocol.RuntimeInterface{ID: cg.FesComputerInterfaceMediaSpectrumTapeID, Major: 1}
		}
	}
	out := make([]protocol.RuntimeInterface, 0, len(byID))
	for _, v := range byID {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func persistentMediaStatus(st programMediaUnitState) *protocol.MediaDataStatus {
	if !st.mounted || !st.persistent || st.writeProtected || !protocol.ValidMediaGameID(st.gameID) {
		return nil
	}
	baseID := st.baseSHA256
	if protocol.ValidateDigest(baseID) != nil {
		return nil
	}
	rev := st.revision
	if !protocol.ValidCoreDataRevision(rev) {
		rev = protocol.MediaRecordAbsent
	}
	return &protocol.MediaDataStatus{
		Mode:        "persistent",
		GameID:      st.gameID,
		BaseMediaID: baseID,
		Revision:    rev,
	}
}

func buildMediaUnitStatuses(
	iface protocol.RuntimeInterface,
	abi protocol.RuntimeContract,
	hasSTGeom, hasAtaPaged bool, floppies protocol.FloppyDisks,
	states [cg.FesCoreMediaUnitCount]programMediaUnitState,
) []protocol.MediaUnitStatus {
	unitState := func(u uint8) string {
		if u < uint8(len(states)) && states[u].mounted {
			return protocol.MediaUnitReady
		}
		return protocol.MediaUnitEmpty
	}
	falseVal := false
	contract := protocol.RuntimeContract(iface)
	switch iface.ID {
	case cg.FesComputerInterfaceMediaZx81TapeID:
		return []protocol.MediaUnitStatus{{
			Unit:       protocol.Zx81TapeUnit,
			Interface:  contract,
			MinBytes:   uint32(protocol.Zx81TapeMinBytes),
			MaxBytes:   cg.FesDe25ComputerZx81TapeMaxBytes,
			ChunkBytes: protocol.ComputerMediaChunkBytes,
			State:      unitState(protocol.Zx81TapeUnit),
		}}
	case cg.FesComputerInterfaceMediaSpectrumTapeID:
		return []protocol.MediaUnitStatus{{
			Unit:       protocol.SpectrumTapeUnit,
			Interface:  contract,
			MinBytes:   uint32(protocol.SpectrumTapeMinBytes),
			MaxBytes:   uint32(protocol.SpectrumTapeMaxBytes),
			ChunkBytes: protocol.ComputerMediaChunkBytes,
			State:      unitState(protocol.SpectrumTapeUnit),
		}}
	case cg.FesComputerInterfaceMediaSpectrumDiskID:
		return []protocol.MediaUnitStatus{{
			Unit:       protocol.SpectrumDiskUnit,
			Interface:  contract,
			MinBytes:   uint32(protocol.SpectrumDiskMinBytes),
			MaxBytes:   uint32(protocol.SpectrumDiskMaxBytes),
			ChunkBytes: protocol.ComputerMediaChunkBytes,
			State:      unitState(protocol.SpectrumDiskUnit),
		}}
	case cg.FesComputerInterfaceMediaC64DiskID:
		return []protocol.MediaUnitStatus{{
			Unit:        protocol.C64DiskUnit,
			Interface:   contract,
			MinBytes:    uint32(protocol.C64DiskBytes),
			MaxBytes:    uint32(protocol.C64DiskBytes),
			ChunkBytes:  protocol.ComputerMediaChunkBytes,
			State:       unitState(protocol.C64DiskUnit),
			Persistence: persistentMediaStatus(states[protocol.C64DiskUnit]),
		}}
	case cg.FesComputerInterfaceMediaC64TapeID:
		if abi.Minor < uint16(cg.FesComputerExtendedAbiMinor) {
			return nil
		}
		saveable := false
		return []protocol.MediaUnitStatus{{
			Unit: protocol.C64TapeUnit, Interface: contract, Saveable: &saveable,
			MinBytes: uint32(protocol.C64TapeMinBytes), MaxBytes: uint32(protocol.C64TapeMaxBytes),
			ChunkBytes: protocol.ComputerMediaChunkBytes, State: unitState(protocol.C64TapeUnit),
		}}
	case cg.FesComputerInterfaceMediaAtariStFloppyID:
		minB, maxB := uint32(protocol.AtariStFloppyBytes), uint32(protocol.AtariStFloppyBytes)
		if hasSTGeom {
			minB = uint32(protocol.AtariStFloppyGeometryMinBytes)
			maxB = uint32(protocol.AtariStFloppyGeometryMaxBytes)
		}
		return []protocol.MediaUnitStatus{{
			Unit:        protocol.AtariStFloppyUnit,
			Interface:   contract,
			MinBytes:    minB,
			MaxBytes:    maxB,
			ChunkBytes:  protocol.ComputerMediaChunkBytes,
			State:       unitState(protocol.AtariStFloppyUnit),
			Persistence: persistentMediaStatus(states[protocol.AtariStFloppyUnit]),
		}}
	case cg.FesComputerInterfaceMediaPcxtFloppyID:
		if abi.Minor < uint16(cg.FesComputerExtendedAbiMinor) {
			return nil
		}
		return []protocol.MediaUnitStatus{{
			Unit:        protocol.PcxtFloppyUnit,
			Interface:   contract,
			MinBytes:    uint32(protocol.PcxtFloppyBytes),
			MaxBytes:    uint32(protocol.PcxtFloppyBytes),
			ChunkBytes:  protocol.ComputerMediaChunkBytes,
			State:       unitState(protocol.PcxtFloppyUnit),
			Persistence: persistentMediaStatus(states[protocol.PcxtFloppyUnit]),
		}}
	case cg.FesComputerInterfaceMediaAtaDiskID:
		if abi.Minor < uint16(cg.FesComputerExtendedAbiMinor) {
			return nil
		}
		maxB := uint32(protocol.AtaDiskMaxBytes)
		if hasAtaPaged {
			maxB = uint32(protocol.AtaDiskPagedMaxBytes)
		}
		st := states[protocol.AtaDiskUnit]
		var persistence *protocol.MediaDataStatus
		if st.mounted && st.persistent {
			rev := st.revision
			if !protocol.ValidCoreDataRevision(rev) {
				rev = st.sha256
			}
			if !protocol.ValidCoreDataRevision(rev) {
				rev = "absent"
			}
			baseID := st.baseSHA256
			if protocol.ValidateDigest(baseID) != nil {
				baseID = rev
			}
			gameID := st.gameID
			if !protocol.ValidMediaGameID(gameID) {
				gameID = "ata-disk"
			}
			if protocol.ValidateDigest(baseID) == nil {
				persistence = &protocol.MediaDataStatus{
					Mode:        "persistent",
					GameID:      gameID,
					BaseMediaID: baseID,
					Revision:    rev,
				}
			}
		}
		return []protocol.MediaUnitStatus{{
			Unit:        protocol.AtaDiskUnit,
			Interface:   contract,
			MinBytes:    uint32(protocol.AtaDiskMinBytes),
			MaxBytes:    maxB,
			ChunkBytes:  protocol.AtaDiskChunkBytes,
			State:       unitState(protocol.AtaDiskUnit),
			Saveable:    &falseVal,
			Persistence: persistence,
		}}
	case cg.FesComputerInterfaceMediaPcFloppyID:
		if abi.Minor < uint16(cg.FesComputerExtendedAbiMinor) {
			return nil
		}
		minB, maxB := protocol.PcFloppyLimits(floppies)
		return []protocol.MediaUnitStatus{
			{
				Unit:        protocol.PcFloppyUnitA,
				Interface:   contract,
				MinBytes:    uint32(minB),
				MaxBytes:    uint32(maxB),
				ChunkBytes:  protocol.ComputerMediaChunkBytes,
				State:       unitState(protocol.PcFloppyUnitA),
				Saveable:    &falseVal,
				Persistence: persistentMediaStatus(states[protocol.PcFloppyUnitA]),
			},
			{
				Unit:        protocol.PcFloppyUnitB,
				Interface:   contract,
				MinBytes:    uint32(minB),
				MaxBytes:    uint32(maxB),
				ChunkBytes:  protocol.ComputerMediaChunkBytes,
				State:       unitState(protocol.PcFloppyUnitB),
				Saveable:    &falseVal,
				Persistence: persistentMediaStatus(states[protocol.PcFloppyUnitB]),
			},
		}
	case cg.FesComputerInterfaceMediaAtapiCdID:
		if abi.Minor < uint16(cg.FesComputerExtendedAbiMinor) {
			return nil
		}
		return []protocol.MediaUnitStatus{{
			Unit:       protocol.AtapiCdUnit,
			Interface:  contract,
			MinBytes:   uint32(protocol.AtapiCdMinBytes),
			MaxBytes:   uint32(protocol.AtapiCdMaxBytes),
			ChunkBytes: protocol.AtapiCdSectorBytes,
			State:      unitState(protocol.AtapiCdUnit),
			Saveable:   &falseVal,
		}}
	default:
		return nil
	}
}

// DE25TargetCapabilities returns the target capabilities advertised by bare-metal
// DE25 FesOS. hasPRShell indicates whether the persistent HDMI+PR shell is enabled.
func DE25TargetCapabilities(hasPRShell bool) protocol.TargetCapabilities {
	seen := map[string]protocol.RuntimeInterface{
		cg.FesComputerInterfaceVideoFixed720p60ID:     {ID: cg.FesComputerInterfaceVideoFixed720p60ID, Major: 1},
		cg.FesComputerInterfaceKeyboardHidID:          {ID: cg.FesComputerInterfaceKeyboardHidID, Major: 1},
		cg.FesComputerInterfaceGamepadPortsID:         {ID: cg.FesComputerInterfaceGamepadPortsID, Major: 1},
		cg.FesComputerInterfaceAudioPcmS16Stereo48kID: {ID: cg.FesComputerInterfaceAudioPcmS16Stereo48kID, Major: 1},
		cg.FesComputerInterfaceVideoSessionDisplayID:  {ID: cg.FesComputerInterfaceVideoSessionDisplayID, Major: 1},
		"fes.fabric.video.display-plane":              {ID: "fes.fabric.video.display-plane", Major: 1},
		runtimeadmission.DE25ScanoutInterfaceID:       {ID: runtimeadmission.DE25ScanoutInterfaceID, Major: 1, Minor: 3},
		runtimeadmission.PC386NativeCaptureID:         {ID: runtimeadmission.PC386NativeCaptureID, Major: 1},
		runtimeadmission.DE25NativeCaptureID:          {ID: runtimeadmission.DE25NativeCaptureID, Major: 1},
	}
	for _, iface := range runtimeadmission.DE25MachineInterfaces() {
		seen[iface.ID] = protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor}
	}
	seen[cg.FesComputerInterfaceKeyboardEventsID] = protocol.RuntimeInterface{ID: cg.FesComputerInterfaceKeyboardEventsID, Major: 1}
	for _, core := range runtimeadmission.DE25StandardCores() {
		for _, iface := range core.Interfaces {
			seen[iface.ID] = protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor}
		}
	}
	ifaces := make([]protocol.RuntimeInterface, 0, len(seen))
	for _, iface := range seen {
		ifaces = append(ifaces, iface)
	}
	sort.Slice(ifaces, func(i, j int) bool { return ifaces[i].ID < ifaces[j].ID })
	profiles := []string{
		runtimeadmission.DE25CoreV2Profile,
		runtimeadmission.DE25LinuxComputerProfile,
		runtimeadmission.DE25LinuxMenuProfile,
		runtimeadmission.DE25MisterShellProfile,
	}
	if hasPRShell {
		profiles = append(profiles, "de25-hdmi-pr-shell-v1")
	}
	sort.Strings(profiles)
	misterIfaces := make([]protocol.RuntimeInterface, 0, len(runtimeadmission.DE25MisterShellInterfaces()))
	for _, iface := range runtimeadmission.DE25MisterShellInterfaces() {
		misterIfaces = append(misterIfaces, protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor})
	}
	sort.Slice(misterIfaces, func(i, j int) bool { return misterIfaces[i].ID < misterIfaces[j].ID })
	coreV2Ifaces := make([]protocol.RuntimeInterface, 0, len(runtimeadmission.DE25CoreV2Interfaces()))
	for _, iface := range runtimeadmission.DE25CoreV2Interfaces() {
		coreV2Ifaces = append(coreV2Ifaces, protocol.RuntimeInterface{ID: iface.ID, Major: iface.Major, Minor: iface.Minor})
	}
	sort.Slice(coreV2Ifaces, func(i, j int) bool { return coreV2Ifaces[i].ID < coreV2Ifaces[j].ID })
	abis := []protocol.RuntimeABI{
		{
			ID:         cg.FesComputerABIID,
			Major:      uint16(cg.FesComputerABIMajor),
			Minor:      uint16(cg.FesComputerExtendedAbiMinor),
			Interfaces: ifaces,
		},
		{
			ID:         runtimeadmission.DE25CoreV2ABIID,
			Major:      runtimeadmission.DE25CoreV2ABIMajor,
			Minor:      runtimeadmission.DE25CoreV2ABIMinor,
			Interfaces: coreV2Ifaces,
		},
		{
			ID:         runtimeadmission.DE25MisterShellABIID,
			Major:      runtimeadmission.DE25MisterShellABIMajor,
			Minor:      runtimeadmission.DE25MisterShellMaxMinor,
			Interfaces: misterIfaces,
		},
	}
	sort.Slice(abis, func(i, j int) bool { return abis[i].ID < abis[j].ID })
	return protocol.TargetCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: profiles,
		MediaExtension:      true,
		ABIs:                abis,
	}
}

// DE25RuntimeCapabilities returns the Catalog v2 compatibility capabilities
// corresponding to DE25TargetCapabilities.
func DE25RuntimeCapabilities(hasPRShell bool) corecatalog.RuntimeCapabilities {
	live := DE25TargetCapabilities(hasPRShell)
	abis := make([]corecatalog.RuntimeABI, 0, len(live.ABIs))
	for _, abi := range live.ABIs {
		ifaces := make([]corecatalog.InterfaceContract, 0, len(abi.Interfaces))
		for _, iface := range abi.Interfaces {
			ifaces = append(ifaces, corecatalog.InterfaceContract{
				ID:    iface.ID,
				Major: int64(iface.Major),
				Minor: int64(iface.Minor),
			})
		}
		abis = append(abis, corecatalog.RuntimeABI{
			ID:         abi.ID,
			Major:      int64(abi.Major),
			Minor:      int64(abi.Minor),
			Interfaces: ifaces,
		})
	}
	return corecatalog.RuntimeCapabilities{
		Platform:            live.Platform,
		ProgrammingProfiles: live.ProgrammingProfiles,
		ABIs:                abis,
	}
}

func (t programTarget) Capabilities(ctx context.Context) (protocol.TargetCapabilities, *protocol.APIError) {
	if ctx != nil && ctx.Err() != nil {
		return protocol.TargetCapabilities{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: ctx.Err().Error()}
	}
	v, ok := t.observe()
	if !ok || v.Owner != t.owner {
		return protocol.TargetCapabilities{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "target runtime is unavailable"}
	}
	t.service.state.viewMu.Lock()
	hasPRShell := t.service.state.prShellSession != nil
	t.service.state.viewMu.Unlock()
	return DE25TargetCapabilities(hasPRShell), nil
}

func (t programTarget) InspectCore(ctx context.Context, size int64, r io.Reader) (protocol.CoreInspection, *protocol.APIError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if t.service != nil {
		releaseBulk := t.service.BeginBulkTransfer()
		defer releaseBulk()
	}
	archive, err := corepackage.RetainArchive(ctx, size, r)
	if err != nil {
		return protocol.CoreInspection{}, &protocol.APIError{
			Code:    protocol.CodeInvalidArchive,
			Message: err.Error(),
			Phase:   "compatibility",
		}
	}
	insp := archive.Inspection()
	out := protocol.CoreInspection{
		PackageID:  insp.PackageID,
		Descriptor: insp.Descriptor,
		Compatible: true,
	}
	compat, err := runtimeadmission.NewDE25Compatibility()
	if err != nil {
		return protocol.CoreInspection{}, &protocol.APIError{
			Code:    protocol.CodeUnavailable,
			Message: err.Error(),
			Phase:   "compatibility",
		}
	}
	if err := compat.CheckArchive(archive, insp.PackageID); err != nil {
		out.Compatible = false
		out.CompatibilityError = apiErrorFromAdmission(err)
	}
	return out, nil
}

func apiErrorFromAdmission(err error) *protocol.APIError {
	code := runtimeadmission.ErrorCode(err)
	var mapped protocol.ErrorCode
	switch code {
	case "invalid_package":
		mapped = protocol.CodeInvalidArchive
	case "core_mismatch":
		mapped = protocol.CodeDigestMismatch
	case "unsupported_target", "unsupported_programming_profile", "unsupported_abi", "unsupported_interface":
		mapped = protocol.CodeUnsupportedOperation
	default:
		mapped = protocol.CodeUnavailable
	}
	msg := err.Error()
	var admErr *runtimeadmission.Error
	if errors.As(err, &admErr) {
		msg = admErr.Reason
	}
	return &protocol.APIError{
		Code:    mapped,
		Message: msg,
		Phase:   "compatibility",
	}
}

func (t controllableProgramTarget) LoadCore(ctx context.Context, size int64, r io.Reader) (protocol.Status, *protocol.APIError) {
	return t.loadUploaded(ctx, size, r, "", false, LibraryLaunchOptions{Persistent: false})
}

func (t controllableProgramTarget) LoadLibraryCore(ctx context.Context, size int64, r io.Reader, packageID string) (protocol.Status, *protocol.APIError) {
	return t.loadUploaded(ctx, size, r, packageID, true, LibraryLaunchOptions{Persistent: true})
}

func apiBusyOrLockError(err error) *protocol.APIError {
	if errors.Is(err, ErrProgramBusy) {
		return &protocol.APIError{Code: protocol.CodeBusy, Message: "another native operation is active"}
	}
	return &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
}

func (t controllableProgramTarget) loadUploaded(
	ctx context.Context,
	size int64,
	r io.Reader,
	expectedPkgID string,
	library bool,
	opts LibraryLaunchOptions,
	resolveMachine ...func(desc corepackage.Descriptor, opts *LibraryLaunchOptions) *protocol.APIError,
) (protocol.Status, *protocol.APIError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	if t.backend.hasPendingLaunch() || t.backend.inputFault != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "native target is busy or input faulted"}
	}
	v := t.service.Status()
	if v.Owner != t.owner || v.State != ProgramReady {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "target is not idle"}
	}

	uploaded, err := packagestore.ParseUploadedCore(ctx, size, r)
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeInvalidArchive, Message: err.Error(), Phase: "admission"}
	}
	insp := uploaded.Archive.Inspection()
	if expectedPkgID != "" && insp.PackageID != expectedPkgID {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "uploaded package identity differs from X-FogCast-Package-ID", Phase: "admission"}
	}
	compat, err := runtimeadmission.NewDE25Compatibility()
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "compatibility"}
	}
	if err := compat.CheckArchive(uploaded.Archive, insp.PackageID); err != nil {
		return t.Status(), apiErrorFromAdmission(err)
	}
	switch insp.Descriptor.Target.ProgrammingProfile {
	case runtimeadmission.DE25CoreV2Profile:
		if err := runtimeadmission.CheckDE25CoreV2Contract(insp.Descriptor); err != nil {
			return t.Status(), apiErrorFromAdmission(err)
		}
	case runtimeadmission.DE25MisterShellProfile:
		if err := runtimeadmission.CheckDE25MisterShellContract(insp.Descriptor); err != nil {
			return t.Status(), apiErrorFromAdmission(err)
		}
	default:
		if err := runtimeadmission.CheckDE25StandardComputerContract(insp.Descriptor); err != nil {
			return t.Status(), apiErrorFromAdmission(err)
		}
	}

	if len(resolveMachine) > 0 && resolveMachine[0] != nil {
		if apiErr := resolveMachine[0](insp.Descriptor, &opts); apiErr != nil {
			return t.Status(), apiErr
		}
	}
	opts.Persistent = library && (opts.Persistent || len(uploaded.Tape) > 0 || len(uploaded.Disk) > 0)
	err = t.backend.withInputPaused(ctx, func() error {
		session, launchErr := t.service.LaunchUploadedWithOptions(ctx, v.Generation, uploaded, opts)
		if launchErr != nil {
			return launchErr
		}
		t.backend.session = session
		t.backend.romLink = nil
		if uploaded.Linked != nil && uploaded.Linked.Receipt().ROMLink != nil {
			link := uploaded.Linked.Receipt().ROMLink
			t.backend.romLink = &hostclient.SessionROMLink{
				ROMID:        link.ROMID,
				Role:         link.Role,
				SourceSHA256: link.SourceSHA256,
				SourceSize:   link.SourceSize,
			}
		}
		// Dev uploads have no catalog game slug; dotted Core.ID values fail
		// protocol.ValidateGameID in Tenfoot's StopExpectedStamped check.
		t.backend.play = programPlay{
			ID:         fmt.Sprintf("nano-%016x-%d", v.Owner, session.Generation()),
			Game:       "",
			Target:     "de25-nano",
			TargetID:   fmt.Sprintf("%016x", v.Owner),
			PackageID:  insp.PackageID,
			Generation: session.Generation(),
		}
		return nil
	})
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) InsertMedia(ctx context.Context, size int64, r io.Reader, binding protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError) {
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.MediaUnitIdentityError()
	}
	if !binding.AcceptsSize(st, size) {
		return st, protocol.MediaUnitRequestError()
	}
	unit, _ := protocol.MediaUnit(st.CorePackage, binding.Unit)
	if unit.Interface.ID == cg.FesComputerInterfaceMediaPcFloppyID {
		if disks := protocol.LiveFloppyDisks(st.CorePackage, unit); !protocol.PcFloppyDriveReads(binding.Unit, size, disks) {
			return st, protocol.PcFloppySizeError(binding.Unit, size, disks)
		}
	}
	if unit.Interface.ID == cg.FesComputerInterfaceMediaAtapiCdID {
		if !protocol.AdmitAtapiCdSize(size) {
			return st, protocol.CdImageRequestError()
		}
		if size > maxDevAtapiCdRAMBytes {
			return st, &protocol.APIError{
				Code:    protocol.CodeCacheFull,
				Message: fmt.Sprintf("development CD upload %d bytes exceeds %d MiB RAM limit", size, maxDevAtapiCdRAMBytes>>20),
				Phase:   "request",
			}
		}
	}
	data, err := readExactMedia(ctx, size, r)
	if err != nil {
		return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	format := mediaFormatForInterface(unit.Interface.ID, data)
	if err := t.backend.withInputPaused(ctx, func() error {
		switch unit.Interface.ID {
		case cg.FesComputerInterfaceMediaPcFloppyID:
			return t.service.SwapPCFloppy(ctx, t.backend.session, binding.Unit, data, true)
		case cg.FesComputerInterfaceMediaAtapiCdID:
			disc, discErr := atapicd.FromBytes(data)
			if discErr != nil {
				return discErr
			}
			return t.service.SwapATAPICD(ctx, t.backend.session, disc, sha256HexBytes(data), len(data))
		default:
			return t.service.SwapMedia(ctx, t.backend.session, binding.Unit, format, data)
		}
	}); err != nil {
		if errors.Is(err, atapicd.ErrTrayLocked) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: protocol.CDTrayLockedMessage, Phase: "activation"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) EjectMedia(ctx context.Context, binding protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError) {
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.MediaUnitIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.EjectMedia(ctx, t.backend.session, binding.Unit)
	}); err != nil {
		if errors.Is(err, atapicd.ErrTrayLocked) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: protocol.CDTrayLockedMessage, Phase: "activation"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) ReplaceLiveMedia(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	data, apiErr := protocol.ReadDevelopmentMedia(size, r)
	if apiErr != nil {
		return st, apiErr
	}
	format := ""
	if st.CorePackage != nil && hasProtocolInterface(st.CorePackage.ActiveInterfaces, cg.FesComputerInterfaceMediaSpectrumTapeID) {
		format = packagestore.SpectrumTapeFormat
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.SwapMedia(ctx, t.backend.session, 0, format, data)
	}); err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) ClearLiveMedia(ctx context.Context, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.EjectMedia(ctx, t.backend.session, 0)
	}); err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) LoadDevelopmentMedia(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	if !binding.Valid() || (binding.GameID != "" && !binding.Stream) || size < 1 {
		return t.Status(), protocol.DevelopmentMediaRequestError()
	}
	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if (binding.GameID != "" || binding.Extension != "") && !protocol.MisterShellActive(st.CorePackage) {
		return st, protocol.DevelopmentMediaRequestError()
	}
	if !binding.AcceptsSize(st, size) {
		return st, protocol.DevelopmentMediaRequestError()
	}

	coreID := st.CorePackage.CoreID
	if binding.Stream && coreID == protocol.MisterPsxCore {
		return t.loadStreamedOpticalDisc(ctx, size, r, binding, true)
	}
	if binding.Stream && coreID == protocol.MisterNeoGeoCore {
		return t.loadStreamedNeoGeo(ctx, size, r, binding)
	}
	if binding.Stream && coreID == protocol.MisterN64Core {
		return t.loadStreamedN64(ctx, size, r, binding)
	}
	if binding.Stream && coreID == protocol.MisterFesPCECore &&
		(binding.Extension == "pcd" || binding.Extension == "iso" || binding.Staged || size > maxDevAtapiCdRAMBytes) {
		return t.loadStreamedPceCdDisc(ctx, size, r, binding)
	}
	if binding.Stream && coreID == protocol.MisterMegaCDCore {
		if binding.Extension == "32x" {
			return t.loadStreamed32XCartridge(ctx, size, r, binding)
		}
		if strings.HasPrefix(binding.GameID, string(protocol.MegaCDPlatform)+"-") || binding.Staged || size > maxDevAtapiCdRAMBytes {
			return t.loadStreamedOpticalDisc(ctx, size, r, binding, false)
		}
	}

	if size > maxDevAtapiCdRAMBytes {
		return st, &protocol.APIError{
			Code:    protocol.CodeCacheFull,
			Message: fmt.Sprintf("development media upload %d bytes exceeds %d MiB RAM limit", size, maxDevAtapiCdRAMBytes>>20),
			Phase:   "request",
		}
	}
	data, err := readExactMedia(ctx, size, r)
	if err != nil {
		return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	// Verify the binding before pausing input or touching status or FileIO.
	var cartridge mistershell.Cartridge
	var arcade bool
	if binding.Stream && mistershell.IsArcadeStream(data) {
		if _, err := mistershell.PlanArcadeLoad(data); err != nil {
			return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		if binding.GameID != "" && sha256HexBytes(data) != binding.BaseMediaID {
			return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "arcade stream does not match the supplied base media digest", Phase: "request"}
		}
		arcade = true
	} else if binding.Stream {
		cartridge, err = mistershell.ParseCartridge(data)
		if err != nil {
			return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		if binding.GameID != "" && sha256HexBytes(cartridge.Game()) != binding.BaseMediaID {
			return st, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "cartridge does not match the supplied base media digest", Phase: "request"}
		}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st = t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if !binding.AcceptsSize(st, size) {
		return st, protocol.DevelopmentMediaRequestError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		if !binding.Stream {
			return t.service.LoadMisterShellMedia(ctx, t.backend.session, data)
		}
		if arcade {
			return t.service.loadMisterArcade(ctx, t.backend.session, data, binding)
		}
		return t.service.loadMisterShellMedia(ctx, t.backend.session, cartridge, binding)
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) loadStreamedOpticalDisc(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding, psx bool) (protocol.Status, *protocol.APIError) {
	if binding.GameID == "" || binding.BaseMediaID == "" {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "optical disc launch requires a bound library game", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return t.Status(), storeErr
	}
	var ra io.ReaderAt
	var closer io.Closer
	var err error
	if binding.Staged {
		ra, closer, err = store.OpenStagedDiscImage(ctx, binding.BaseMediaID, size)
	} else {
		ra, closer, err = store.StageTempDiscStream(ctx, size, r)
	}
	unlock()
	if err != nil {
		if binding.Staged {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game disc is not staged on the kit", Phase: "admission"}
		}
		return t.Status(), apiErrorFromStore(err, protocol.DiskImageStorageFullMessage)
	}
	magic := mistershell.MegaCdDiscMagic
	biosBytes := mistershell.MegaCdBiosBytes
	var boot *mistershell.RawCDBoot
	if psx {
		magic = mistershell.PsxDiscMagic
		biosBytes = mistershell.PsxBiosBytes
	} else {
		p := t.service.state
		p.viewMu.Lock()
		desc := p.activeDesc
		p.viewMu.Unlock()
		boot = mistershell.MegaCdBoot(desc)
	}
	bios, disc, err := mistershell.OpenRawCD(ctx, magic, biosBytes, ra, closer, size, binding.BaseMediaID, boot)
	if err != nil {
		if binding.Staged && errors.Is(err, computer.ErrArgument) {
			if st, unl, sErr := t.lockLibraryStore(); sErr == nil {
				_ = st.RemoveStagedDiskImage(ctx, binding.BaseMediaID)
				unl()
			}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	tracks := disc.Tracks()
	validTracks := len(tracks) > 0 && tracks[0].Data && (psx || tracks[0].Start == 0)
	if !validTracks {
		_ = disc.Close()
		msg := "Sega CD requires a Mode 1 boot track at LBA zero"
		if psx {
			msg = "PSX requires a raw disc with a data track first"
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: msg, Phase: "request"}
	}
	cleanup := func() { _ = disc.Close() }
	if err := t.backend.lockOperation(ctx); err != nil {
		cleanup()
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		cleanup()
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		if psx {
			return t.service.loadMisterPsxDisc(ctx, t.backend.session, bios, disc, binding, cleanup)
		}
		return t.service.loadMisterMegaCdDisc(ctx, t.backend.session, bios, disc, binding, cleanup)
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) loadStreamedPceCdDisc(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if binding.GameID == "" || binding.BaseMediaID == "" {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "PC Engine CD launch requires a bound library game", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return t.Status(), storeErr
	}
	var ra io.ReaderAt
	var closer io.Closer
	var err error
	if binding.Staged {
		ra, closer, err = store.OpenStagedDiscImage(ctx, binding.BaseMediaID, size)
	} else {
		ra, closer, err = store.StageTempDiscStream(ctx, size, r)
	}
	unlock()
	if err != nil {
		if binding.Staged {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game disc is not staged on the kit", Phase: "admission"}
		}
		return t.Status(), apiErrorFromStore(err, protocol.DiskImageStorageFullMessage)
	}
	var bios []byte
	var disc *mistershell.PceCd
	if strings.EqualFold(binding.Extension, "iso") {
		bios, disc, err = mistershell.OpenPceCdIso(ctx, ra, closer, size, binding.BaseMediaID)
	} else {
		bios, disc, err = mistershell.OpenPceCdRaw(ctx, ra, closer, size, binding.BaseMediaID)
	}
	if err != nil {
		if binding.Staged && errors.Is(err, computer.ErrArgument) {
			if st, unl, sErr := t.lockLibraryStore(); sErr == nil {
				_ = st.RemoveStagedDiskImage(ctx, binding.BaseMediaID)
				unl()
			}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	cleanup := func() { _ = disc.Close() }
	if err := t.backend.lockOperation(ctx); err != nil {
		cleanup()
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		cleanup()
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.loadMisterPceCdDisc(ctx, t.backend.session, bios, disc, binding, cleanup)
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) loadStreamedN64(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if size <= 0 || size > mistershell.N64MaximumBytes {
		return t.Status(), &protocol.APIError{
			Code:    protocol.CodeCacheFull,
			Message: fmt.Sprintf("N64 upload %d bytes exceeds %d MiB limit", size, mistershell.N64MaximumBytes>>20),
			Phase:   "request",
		}
	}
	data, err := readExactMedia(ctx, size, r)
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	cartridge, err := mistershell.ParseCartridge(data)
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	if binding.GameID != "" && sha256HexBytes(cartridge.Game()) != binding.BaseMediaID {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "N64 cartridge does not match the supplied base media digest", Phase: "request"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if !binding.AcceptsSize(st, size) {
		return st, protocol.DevelopmentMediaRequestError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.loadMisterN64(ctx, t.backend.session, cartridge, binding)
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

// The DE25 has 256 MiB of Go RAM including the image and runtime. Leave
// room for display capture, network buffers and the return to MENU even when
// the cartridge meets the separate container and FPGA SDRAM limits.
func cartridgeFitsHeap(inUse uint64, size int64) bool {
	const budget = 160 << 20
	return size > 0 && size <= budget && inUse <= budget-uint64(size)
}

func (t controllableProgramTarget) loadStreamedNeoGeo(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if size <= 0 || size > mistershell.NeoGeoMaximumBytes {
		return t.Status(), &protocol.APIError{
			Code:    protocol.CodeCacheFull,
			Message: fmt.Sprintf("Neo Geo upload %d bytes exceeds %d MiB limit", size, mistershell.NeoGeoMaximumBytes>>20),
			Phase:   "request",
		}
	}
	if !t.backend.cartridgeUpload.TryLock() {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "cartridge upload in progress", Phase: "request"}
	}
	defer t.backend.cartridgeUpload.Unlock()
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	if !cartridgeFitsHeap(mem.HeapInuse, size) {
		return t.Status(), &protocol.APIError{Code: protocol.CodeCacheFull, Message: "insufficient RAM to stage cartridge", Phase: "request"}
	}
	defer runtime.GC()
	return t.deliverNeoGeo(ctx, size, r, binding)
}

func (t controllableProgramTarget) deliverNeoGeo(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	data := make([]byte, size)
	_, err := io.ReadFull(r, data)
	if err == nil {
		var extra [1]byte
		if _, tail := io.ReadFull(r, extra[:]); tail != io.EOF {
			err = errors.New("Neo Geo payload exceeds declared length")
		} else {
			err = ctx.Err()
		}
	}

	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	if binding.GameID != "" && sha256HexBytes(data) != binding.BaseMediaID {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Neo Geo container does not match the supplied base media digest", Phase: "request"}
	}
	if _, err := mistershell.NeoGeoPlan(data, mistershell.NeoGeoSdramChipBytes*2); err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if !binding.AcceptsSize(st, size) {
		return st, protocol.DevelopmentMediaRequestError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.loadMisterNeoGeo(ctx, t.backend.session, data, binding)
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) loadStreamed32XCartridge(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if binding.GameID == "" || binding.BaseMediaID == "" || size > mistershell.Sega32XStreamBytes {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "32X requires a bound cartridge and its firmware slot", Phase: "request"}
	}
	p := t.service.state
	p.viewMu.Lock()
	desc := p.activeDesc
	p.viewMu.Unlock()
	if !mistershell.Is32XCartridgeDescriptor(desc) {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "32X requires a bound cartridge and its firmware slot", Phase: "request"}
	}
	data, err := readExactMedia(ctx, size, r)
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	if _, _, err := mistershell.Validate32XCartridge(data, binding.BaseMediaID); err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	st := t.Status()
	if !binding.Matches(st) {
		return st, protocol.DevelopmentMediaIdentityError()
	}
	if err := t.backend.withInputPaused(ctx, func() error {
		return t.service.loadMister32XCartridge(ctx, t.backend.session, data, binding)
	}); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "request"}
		}
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "activation"}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, binding protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	if t.service == nil {
		return protocol.CpuHdmiStatus{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	return t.service.CpuHdmi(ctx, req, binding)
}

func (t controllableProgramTarget) RebootDevelopment(context.Context) (protocol.Status, *protocol.APIError) {
	v, observed := t.observe()
	if !observed || v.Owner != t.owner {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native boot ownership unavailable"}
	}
	return t.Status(), nil
}

func readExactMedia(ctx context.Context, size int64, r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return nil, err
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if int64(len(data)) != size {
		return nil, errors.New("media payload length differs from declared Content-Length")
	}
	return data, nil
}

func mediaFormatForInterface(ifaceID string, data []byte) string {
	switch ifaceID {
	case cg.FesComputerInterfaceMediaZx81TapeID:
		return ""
	case cg.FesComputerInterfaceMediaSpectrumTapeID:
		if len(data) >= 4 && bytes.Equal(data[:4], []byte("PZXT")) {
			return packagestore.SpectrumFullTapeFormat
		}
		return packagestore.SpectrumTapeFormat
	case cg.FesComputerInterfaceMediaSpectrumDiskID:
		return packagestore.SpectrumDiskFormat
	case cg.FesComputerInterfaceMediaC64DiskID:
		return packagestore.C64DiskFormat
	case cg.FesComputerInterfaceMediaC64TapeID:
		return packagestore.C64TapeFormat
	case cg.FesComputerInterfaceMediaAtariStFloppyID:
		return packagestore.AtariStFloppyFormat
	case cg.FesComputerInterfaceMediaPcxtFloppyID:
		return packagestore.PcxtFloppyFormat
	case cg.FesComputerInterfaceMediaPcFloppyID:
		return packagestore.PcFloppyFormat
	default:
		return ifaceID
	}
}
