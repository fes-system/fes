package corepackage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"github.com/fes-system/fes/sources/fpga/expansion"
)

// MaxROMInputSize bounds the package, source ROM, one optional single-socket
// expansion or up to MaxSlotCards slot cards, one initial ST disk, and framing.
const MaxROMInputSize = MaxArchiveSize + MaxSlotCards*expansion.MaxArchiveBytes + MaxUploadedFirmwareSize + 16384 + AtariStGeometryMaxBytes + 512

// ROMInput transports source bytes only. The target derives all programmed bytes
// using the map sealed inside Package; callers cannot supply a map or bitstream.
type ROMInput struct {
	InitialMedia *InitialMedia
	Package      []byte
	ROM          []byte
	Expansion    *expansion.Asset
	// SlotExpansions are cards for a multi-socket shell, at most one per
	// physical slot. They exclude the single-socket Expansion.
	SlotExpansions []expansion.Asset
	// Parts carries the ST raster video and optional cartridge, excluding both CPU-only forms.
	Parts []expansion.Asset
}

// ROMLinkIdentity binds an exact source ROM, its declared role and sealed map
// to target-linked bytes. Role may be absent in identities from older targets.
type ROMLinkIdentity struct {
	ROMID            string `json:"rom_id"`
	Role             string `json:"role,omitempty"`
	MapSHA256        string `json:"map_sha256"`
	SourceSHA256     string `json:"source_sha256"`
	SourceSize       int64  `json:"source_size"`
	ProgrammedSHA256 string `json:"programmed_sha256"`
	ProgrammedSize   int64  `json:"programmed_size"`
}

// ValidFor checks identity syntax and its binding to sealed ROM metadata.
func (r ROMLinkIdentity) ValidFor(d Descriptor) bool {
	return r.validWithin(d, maxROMSource(d))
}

// ValidUploadFor is ValidFor for a source the runtime uploads at launch, which
// the upload endpoint bounds instead of the linker. A caller that holds only
// the identity (no sealed interfaces) uses it for a firmware load.
func (r ROMLinkIdentity) ValidUploadFor(d Descriptor) bool {
	return r.validWithin(d, MaxUploadedFirmwareSize)
}

func (r ROMLinkIdentity) validWithin(d Descriptor, maxSource int64) bool {
	return d.Format == 3 && d.ROM != nil && identifier(r.ROMID, "rom.id") == nil && r.ROMID == d.ROM.ID && (r.Role == "" || r.Role == d.ROM.Role) && r.MapSHA256 == d.ROM.SHA256 &&
		hex64RE.MatchString(r.MapSHA256) && hex64RE.MatchString(r.SourceSHA256) && hex64RE.MatchString(r.ProgrammedSHA256) &&
		r.SourceSize == d.ROM.SourceSize && r.SourceSize >= 1024 && r.SourceSize <= maxSource && r.SourceSize%1024 == 0 &&
		r.ProgrammedSize > 0 && r.ProgrammedSize <= MaxPayloadSize &&
		(!nanoROM(d) || r.Role == "firmware" && r.ProgrammedSHA256 == d.Payload.SHA256 && r.ProgrammedSize == d.Payload.Size)
}

// romInputReceipt binds the transported sources. With slot cards it also
// carries the sender's link evidence: the v2 composition tuple and the
// programmed digest, which the receiver compares after relinking.
type romInputReceipt struct {
	InitialMedia     *initialMediaReceipt        `json:"initial_media,omitempty"`
	Format           int                         `json:"format"`
	PackageID        string                      `json:"package_id"`
	ROMID            string                      `json:"rom_id"`
	MapSHA256        string                      `json:"map_sha256"`
	SourceSHA256     string                      `json:"source_sha256"`
	SourceSize       int64                       `json:"source_size"`
	ExpansionID      string                      `json:"expansion_id,omitempty"`
	SlotExpansions   []expansion.SlotExpansion   `json:"slot_expansions,omitempty"`
	Composition      *expansion.SlotComposition  `json:"composition,omitempty"`
	Parts            []expansion.PartSelection   `json:"parts,omitempty"`
	PartsComposition *expansion.PartsComposition `json:"parts_composition,omitempty"`
	ProgrammedSHA256 string                      `json:"programmed_sha256,omitempty"`
	ProgrammedSize   int64                       `json:"programmed_size,omitempty"`
}

func romDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Validation results and borrowed archive members belong to one operation.
// Source bytes stay immutable until that operation completes.
type preparedROMInput struct {
	input         ROMInput
	inspection    Inspection
	base, mapping []byte
	receipt       romInputReceipt
	romMap        *expansion.ROMMap
}

func inspectROMInput(in ROMInput) (Inspection, []byte, []byte, romInputReceipt, error) {
	p, err := prepareROMInput(context.Background(), in)
	return p.inspection, p.base, p.mapping, p.receipt, err
}

func romLinkedPartsLayout(layout string) bool {
	switch layout {
	case expansion.AtariStVideoLayout, expansion.ColecoNativeVideoLayout, expansion.ColecoVideoLayout:
		return true
	default:
		return false
	}
}

func prepareROMInput(ctx context.Context, in ROMInput) (preparedROMInput, error) {
	if ctx == nil {
		return preparedROMInput{}, errors.New("missing ROM input context")
	}
	if err := ctx.Err(); err != nil {
		return preparedROMInput{}, err
	}
	manifest, payload, mapping, err := readArchiveMembers(in.Package, false)
	if err != nil {
		return preparedROMInput{}, err
	}
	d, parsed, err := decodeWithROMMapContext(ctx, manifest, payload, mapping)
	if err != nil {
		return preparedROMInput{}, err
	}
	if d.Format != 3 || d.ROM == nil || int64(len(in.ROM)) != d.ROM.SourceSize {
		return preparedROMInput{}, errors.New("ROM input requires format 3 and exact source size")
	}
	if nanoROM(d) {
		// A held ROM has no launch transport here. An uploaded one travels as
		// its source: nothing is linked and no Cyclone V part can join it.
		if !FirmwareUpload(d) {
			return preparedROMInput{}, errors.New("Nano held-ROM delivery requires retained sources, not bitstream ROM staging")
		}
		if err := firmwareUploadMachine(d); err != nil {
			return preparedROMInput{}, err
		}
		if in.Expansion != nil || len(in.SlotExpansions) != 0 || len(in.Parts) != 0 {
			return preparedROMInput{}, errors.New("firmware upload cannot compose Cyclone V expansions or parts")
		}
	}
	inspection := Inspection{PackageID: packageIdentity(manifest, payload, mapping), Descriptor: d}
	receipt := romInputReceipt{Format: 1, PackageID: inspection.PackageID, ROMID: d.ROM.ID, MapSHA256: d.ROM.SHA256, SourceSHA256: romDigest(in.ROM), SourceSize: int64(len(in.ROM))}
	receipt.InitialMedia, err = inspectInitialMedia(d, in.InitialMedia)
	if err != nil {
		return preparedROMInput{}, err
	}
	if (in.Expansion != nil && len(in.SlotExpansions) != 0) || (len(in.Parts) != 0 && (in.Expansion != nil || len(in.SlotExpansions) != 0)) {
		return preparedROMInput{}, errors.New("ROM input carries either one expansion or slot cards")
	}
	if in.Expansion != nil {
		shell, err := compositionShell(inspection, payload)
		if err != nil {
			return preparedROMInput{}, err
		}
		if err = expansion.Admit(shell, *in.Expansion); err != nil {
			return preparedROMInput{}, err
		}
		receipt.ExpansionID = in.Expansion.ID
	}
	if len(in.Parts) != 0 {
		receipt.Parts, err = admitROMParts(inspection, payload, in.Parts)
		if err != nil {
			return preparedROMInput{}, err
		}
	}
	if len(in.SlotExpansions) != 0 {
		if len(in.SlotExpansions) > MaxSlotCards {
			return preparedROMInput{}, errors.New("too many slot cards")
		}
		shell, err := slotCompositionShell(inspection, payload)
		if err != nil {
			return preparedROMInput{}, err
		}
		if err = expansion.AdmitSlots(shell, in.SlotExpansions); err != nil {
			return preparedROMInput{}, err
		}
		receipt.SlotExpansions = slotExpansions(in.SlotExpansions)
	}
	return preparedROMInput{input: in, inspection: inspection, base: payload, mapping: mapping, receipt: receipt, romMap: parsed}, nil
}

// IsROMInput recognizes the first transport member; it does not validate input.
func IsROMInput(data []byte) bool {
	if len(data) < 512 {
		return false
	}
	name := data[:100]
	if end := bytes.IndexByte(name, 0); end >= 0 {
		name = name[:end]
	}
	return string(name) == "rom-link.json"
}

// WriteROMInput validates source bindings and emits a canonical archive of
// the sources. Slot cards are linked here as well, and the receipt carries
// that closed evidence for the receiver's independent relink.
func WriteROMInput(in ROMInput) ([]byte, error) {
	return WriteROMInputContext(context.Background(), in)
}

func WriteROMInputContext(ctx context.Context, in ROMInput) ([]byte, error) {
	transport, err := PrepareROMInput(ctx, in)
	if err != nil {
		return nil, err
	}
	return transport.Bytes(), nil
}

// ROMTransport is a closed ROM input and, for slot cards, the v2 composition
// the sender linked. The receiver relinks and must reproduce it exactly. The
// envelope is read from its sources in place, which stay immutable while it
// is in use.
type ROMTransport struct {
	stream           canonicalStream
	SlotComposition  *expansion.SlotComposition
	PartsComposition *expansion.PartsComposition
}

// Size is the envelope's exact length.
func (t ROMTransport) Size() int64 { return t.stream.size }

// Reader returns a new reader over the whole envelope.
func (t ROMTransport) Reader() io.Reader { return t.stream.reader() }

// Bytes copies the whole envelope.
func (t ROMTransport) Bytes() []byte { return t.stream.bytes() }

func PrepareROMInput(ctx context.Context, in ROMInput) (ROMTransport, error) {
	prepared, err := prepareROMInput(ctx, in)
	if err != nil {
		return ROMTransport{}, err
	}
	receipt := prepared.receipt
	if len(in.SlotExpansions) != 0 || len(in.Parts) != 0 {
		linked, err := linkPreparedROMInput(ctx, prepared, romInputReceipt{})
		if err != nil {
			return ROMTransport{}, err
		}
		receipt = linked.receipt
	}
	stream, err := writeROMInputReceipt(in, receipt)
	if err != nil {
		return ROMTransport{}, err
	}
	return ROMTransport{stream: stream, SlotComposition: receipt.Composition, PartsComposition: receipt.PartsComposition}, nil
}
