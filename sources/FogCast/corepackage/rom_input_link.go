package corepackage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"

	"github.com/fes-system/fes/sources/fpga/expansion"
)

// admitROMParts admits video parts, and an optional CPU part, against a
// ROM-linked video shell and returns their ascending role selections.
func admitROMParts(inspection Inspection, payload []byte, parts []expansion.Asset) ([]expansion.PartSelection, error) {
	shell, err := PartsShell(inspection, payload)
	if err != nil || !romLinkedPartsLayout(shell.Layout) {
		return nil, errors.New("ROM parts require a sealed video shell")
	}
	if err := expansion.AdmitParts(shell, parts); err != nil {
		return nil, err
	}
	var selections []expansion.PartSelection
	for _, asset := range orderedROMParts(parts) {
		selections = append(selections, expansion.PartSelection{Role: partRole(asset), PartID: asset.ID})
	}
	return selections, nil
}

// validateROMPartsDestinations keeps every ROM lane of a video parts shell
// outside its sockets, whether or not parts are linked this time.
func validateROMPartsDestinations(ctx context.Context, inspection Inspection, base []byte, m expansion.ROMMap) error {
	if shell, err := PartsShell(inspection, base); err == nil && romLinkedPartsLayout(shell.Layout) {
		return expansion.ValidatePartsROMDestinations(ctx, shell.Layout, m)
	}
	return nil
}

// linkROMParts composes the parts, then links source through the sealed map.
// The composition describes the retained pre-ROM overlay.
func linkROMParts(ctx context.Context, inspection Inspection, pkg, base []byte, assets []expansion.Asset, m expansion.ROMMap, source []byte) (*PartsBundle, []byte, error) {
	shell, err := PartsShell(inspection, base)
	if err != nil {
		return nil, nil, err
	}
	parts := orderedROMParts(assets)
	final, overlay, programmed, err := expansion.ComposePartsROM(ctx, shell, parts, m, source)
	if err != nil {
		return nil, nil, err
	}
	final.PayloadSHA256, final.PayloadSize = romDigest(overlay), int64(len(overlay))
	final.ID, err = expansion.PartsCompositionID(final.PackageID, final.Layout, final.Parts, final.PayloadSHA256)
	if err != nil {
		return nil, nil, err
	}
	return &PartsBundle{Package: pkg, Assets: parts, Composition: final, Payload: overlay}, programmed, nil
}

func orderedROMParts(parts []expansion.Asset) []expansion.Asset {
	ordered := append([]expansion.Asset(nil), parts...)
	sort.Slice(ordered, func(i, j int) bool { return partRole(ordered[i]) < partRole(ordered[j]) })
	return ordered
}

func writeROMInputReceipt(in ROMInput, receipt romInputReceipt) (canonicalStream, error) {
	encoded, err := json.Marshal(receipt)
	if err != nil {
		return canonicalStream{}, err
	}
	members := []canonicalMember{{"rom-link.json", encoded}, {"package.tar", in.Package}, {"rom.bin", in.ROM}}
	if in.InitialMedia != nil {
		members = append(members, canonicalMember{"initial-media.st", in.InitialMedia.Bytes})
	}
	if in.Expansion != nil {
		var asset bytes.Buffer
		if err = in.Expansion.Write(&asset); err != nil {
			return canonicalStream{}, err
		}
		members = append(members, canonicalMember{"expansion.tar", asset.Bytes()})
	}
	cards, err := slotAssetMembers(in.SlotExpansions)
	if err != nil {
		return canonicalStream{}, err
	}
	parts, err := romPartMembers(in.Parts)
	if err != nil {
		return canonicalStream{}, err
	}
	out, err := newCanonicalStream(append(append(members, cards...), parts...), MaxROMInputSize)
	if err != nil {
		return canonicalStream{}, errors.New("ROM input exceeds size limit")
	}
	return out, nil
}

// romPartMembers encodes ROM-linked parts in ascending role order.
func romPartMembers(parts []expansion.Asset) ([]canonicalMember, error) {
	var members []canonicalMember
	for _, asset := range orderedROMParts(parts) {
		var encoded bytes.Buffer
		if err := asset.Write(&encoded); err != nil {
			return nil, err
		}
		members = append(members, canonicalMember{"part-" + partRole(asset) + ".tar", encoded.Bytes()})
	}
	return members, nil
}

// hasROMParts reports whether the next member starts the ROM parts list.
func (r *canonicalReader) hasROMParts() bool {
	return r.peek() == "part-video.tar" || r.peek() == "part-expansion.tar"
}

// readROMParts reads the ascending part-<role>.tar members whose manifests
// carry that role.
func (r *canonicalReader) readROMParts() ([]expansion.Asset, error) {
	var parts []expansion.Asset
	for _, role := range []string{expansion.PartRoleExpansion, expansion.PartRoleVideo} {
		if r.peek() != "part-"+role+".tar" {
			continue
		}
		encoded, err := r.read("part-"+role+".tar", expansion.MaxArchiveBytes)
		if err != nil {
			return nil, err
		}
		asset, err := expansion.ReadAsset(bytes.NewReader(encoded))
		if err != nil || partRole(asset) != role {
			return nil, errors.New("ROM part role differs from member")
		}
		parts = append(parts, asset)
	}
	return parts, nil
}

// readROMInput validates closed framing and the source receipt. Slot link
// evidence is returned for comparison after the receiver relinks.
func readROMInput(data []byte) (ROMInput, romInputReceipt, error) {
	p, err := readPreparedROMInput(context.Background(), data)
	return p.input, p.receipt, err
}

func readPreparedROMInput(ctx context.Context, data []byte) (preparedROMInput, error) {
	if len(data) > MaxROMInputSize || !IsROMInput(data) {
		return preparedROMInput{}, errors.New("invalid ROM input transport")
	}
	reader := &canonicalReader{data: data}
	receiptBytes, err := reader.read("rom-link.json", 4096)
	if err != nil {
		return preparedROMInput{}, err
	}
	pkg, err := reader.read("package.tar", MaxArchiveSize)
	if err != nil {
		return preparedROMInput{}, err
	}
	// Bounded by the largest source; ValidFor then binds it to the package's own.
	rom, err := reader.read("rom.bin", MaxUploadedFirmwareSize)
	if err != nil {
		return preparedROMInput{}, err
	}
	in := ROMInput{Package: pkg, ROM: rom}
	var sent romInputReceipt
	decoder := json.NewDecoder(bytes.NewReader(receiptBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&sent); err != nil {
		return preparedROMInput{}, errors.New("ROM input receipt is invalid")
	}
	if reader.peek() == "initial-media.st" {
		disk, err := reader.read("initial-media.st", AtariStGeometryMaxBytes)
		if err != nil {
			return preparedROMInput{}, err
		}
		if sent.InitialMedia == nil || sent.InitialMedia.Size != int64(len(disk)) {
			return preparedROMInput{}, errors.New("initial disk member requires its exact receipt")
		}
		in.InitialMedia = &InitialMedia{GameID: sent.InitialMedia.GameID, BaseMediaID: sent.InitialMedia.BaseMediaID, Unit: sent.InitialMedia.Unit, Bytes: disk}
	} else if sent.InitialMedia != nil {
		return preparedROMInput{}, errors.New("initial disk receipt requires its source member")
	}
	if reader.peek() == "expansion.tar" {
		encoded, err := reader.read("expansion.tar", expansion.MaxArchiveBytes)
		if err != nil {
			return preparedROMInput{}, err
		}
		asset, err := expansion.ReadAsset(bytes.NewReader(encoded))
		if err != nil {
			return preparedROMInput{}, err
		}
		in.Expansion = &asset
	} else if reader.hasROMParts() {
		in.Parts, err = reader.readROMParts()
		if err != nil {
			return preparedROMInput{}, err
		}
	} else if !reader.done() {
		in.SlotExpansions, err = reader.readSlotAssets()
		if err != nil {
			return preparedROMInput{}, err
		}
	}
	if err := reader.finish(); err != nil {
		return preparedROMInput{}, errors.New("ROM input must end with exactly two zero blocks")
	}
	prepared, err := prepareROMInput(ctx, in)
	if err != nil {
		return preparedROMInput{}, err
	}
	expected := prepared.receipt
	if len(in.SlotExpansions) != 0 || len(in.Parts) != 0 {
		if ((len(in.Parts) == 0 && sent.Composition == nil) || (len(in.Parts) != 0 && sent.PartsComposition == nil)) || sent.ProgrammedSHA256 == "" || sent.ProgrammedSize < 1 {
			return preparedROMInput{}, errors.New("slot ROM input requires link evidence")
		}
		expected.Composition, expected.PartsComposition, expected.ProgrammedSHA256, expected.ProgrammedSize = sent.Composition, sent.PartsComposition, sent.ProgrammedSHA256, sent.ProgrammedSize
	}
	canonical, err := json.Marshal(expected)
	if err != nil {
		return preparedROMInput{}, err
	}
	if !bytes.Equal(receiptBytes, canonical) {
		return preparedROMInput{}, errors.New("ROM input receipt differs from components")
	}
	prepared.receipt = expected
	return prepared, nil
}

type romLinkResult struct {
	inspection Inspection
	identity   ROMLinkIdentity
	programmed []byte
	// firmware is the source of a Nano upload package, which has no
	// programmed bytes of its own: the runtime programs the package payload.
	firmware []byte
	bundle   *CompositionBundle
	slots    *SlotCompositionBundle
	parts    *PartsBundle
	receipt  romInputReceipt
}

// linkROMInput derives every programmed byte from the sealed map. A
// multi-socket shell always links through ComposeSlotsROM, which also rejects
// ROM destinations inside any socket. Receipt link evidence, when present,
// must equal this independent result.
func linkROMInput(ctx context.Context, in ROMInput, sent romInputReceipt) (romLinkResult, error) {
	prepared, err := prepareROMInput(ctx, in)
	if err != nil {
		return romLinkResult{}, err
	}
	return linkPreparedROMInput(ctx, prepared, sent)
}

func linkPreparedROMInput(ctx context.Context, prepared preparedROMInput, sent romInputReceipt) (romLinkResult, error) {
	if err := ctx.Err(); err != nil {
		return romLinkResult{}, err
	}
	in, inspection, base, receipt := prepared.input, prepared.inspection, prepared.base, prepared.receipt
	// Derive link evidence independently before comparing the sender's receipt.
	receipt.Composition, receipt.PartsComposition = nil, nil
	receipt.ProgrammedSHA256, receipt.ProgrammedSize = "", 0
	if d := inspection.Descriptor; FirmwareUpload(d) {
		if sent.Composition != nil || sent.PartsComposition != nil || sent.ProgrammedSHA256 != "" || sent.ProgrammedSize != 0 {
			return romLinkResult{}, errors.New("firmware upload carries no link evidence")
		}
		return romLinkResult{inspection: inspection, firmware: in.ROM, receipt: receipt,
			identity: ROMLinkIdentity{ROMID: receipt.ROMID, Role: d.ROM.Role, MapSHA256: receipt.MapSHA256,
				SourceSHA256: receipt.SourceSHA256, SourceSize: receipt.SourceSize,
				ProgrammedSHA256: d.Payload.SHA256, ProgrammedSize: d.Payload.Size}}, nil
	}
	m := *prepared.romMap
	var err error
	if err := validateROMPartsDestinations(ctx, inspection, base, m); err != nil {
		return romLinkResult{}, err
	}
	result := romLinkResult{inspection: inspection}
	slotShell, slotErr := slotCompositionShell(inspection, base)
	switch {
	case len(in.Parts) != 0:
		parts, programmed, err := linkROMParts(ctx, inspection, in.Package, base, in.Parts, m, in.ROM)
		if err != nil {
			return romLinkResult{}, err
		}
		result.programmed = programmed
		result.parts = parts
		final := parts.Composition
		receipt.PartsComposition = &final
		receipt.ProgrammedSHA256, receipt.ProgrammedSize = romDigest(programmed), int64(len(programmed))
	case slotErr == nil:
		composition, overlay, programmed, linkErr := expansion.ComposeSlotsROM(ctx, slotShell, in.SlotExpansions, m, in.ROM)
		if linkErr != nil {
			return romLinkResult{}, linkErr
		}
		result.programmed = programmed
		if len(in.SlotExpansions) != 0 {
			result.slots = &SlotCompositionBundle{Package: in.Package, Assets: sortedSlotAssets(in.SlotExpansions), Composition: composition, Payload: overlay}
			receipt.Composition = &composition
			receipt.ProgrammedSHA256, receipt.ProgrammedSize = romDigest(programmed), int64(len(programmed))
		}
	case len(in.SlotExpansions) != 0:
		return romLinkResult{}, slotErr
	case in.Expansion == nil:
		result.programmed, err = expansion.LinkROM(ctx, base, m, in.ROM)
		if err != nil {
			return romLinkResult{}, err
		}
	default:
		shell, shellErr := compositionShell(inspection, base)
		if shellErr != nil {
			return romLinkResult{}, shellErr
		}
		identity, overlay, programmed, linkErr := expansion.ComposeROM(ctx, shell, *in.Expansion, m, in.ROM)
		if linkErr != nil {
			return romLinkResult{}, linkErr
		}
		result.programmed = programmed
		result.bundle = &CompositionBundle{Package: in.Package, Asset: *in.Expansion, Composition: identity, Payload: overlay}
	}
	if sent.Composition != nil || sent.PartsComposition != nil || sent.ProgrammedSHA256 != "" || sent.ProgrammedSize != 0 {
		if !reflect.DeepEqual(sent.Composition, receipt.Composition) || !reflect.DeepEqual(sent.PartsComposition, receipt.PartsComposition) ||
			sent.ProgrammedSHA256 != receipt.ProgrammedSHA256 || sent.ProgrammedSize != receipt.ProgrammedSize {
			return romLinkResult{}, errors.New("slot ROM link evidence differs from the independent link")
		}
	}
	result.receipt = receipt
	result.identity = ROMLinkIdentity{ROMID: receipt.ROMID, Role: inspection.Descriptor.ROM.Role, MapSHA256: receipt.MapSHA256, SourceSHA256: receipt.SourceSHA256, SourceSize: receipt.SourceSize, ProgrammedSHA256: romDigest(result.programmed), ProgrammedSize: int64(len(result.programmed))}
	return result, nil
}
