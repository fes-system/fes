package corepackage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/corepackage/internal/generated"
)

// A format-6 ROM-load slot is filled while execution is held. The sealed
// package remains intact. No writable disk identity or linked RBF is involved.
type romLoadReceipt struct {
	PackageID string `json:"package_id"`
	MediaID   string `json:"media_id"`
	Size      int64  `json:"size"`
}

func romLoadReceiptBytes(insp Inspection, n int64, digest string) ([]byte, error) {
	d := insp.Descriptor
	if d.Format != 6 || !SupportedCoreV2ABI(d.ABI) || d.Media == nil ||
		n < int64(generated.FesCoreMediaMinBytes) || n > int64(generated.FesCoreMediaMaxBytes) {
		return nil, errors.New("ROM load requires a format-6 fes.core package and bounded media")
	}
	for _, iface := range d.Interfaces {
		if iface.ID != generated.FesCoreInterfaceStorageRomLoadID || !iface.Required || iface.Major != 1 || iface.Minor != 0 {
			continue
		}
		for _, slot := range d.Media.Slots {
			if slot.TargetIndex == 0 && slot.Transport == "rom-load" && slot.Kind == "cartridge" &&
				!slot.HotSwap && !slot.Writable && n >= slot.MinBytes && n <= slot.MaxBytes {
				return json.Marshal(romLoadReceipt{insp.PackageID, digest, n})
			}
		}
	}
	return nil, errors.New("package does not admit this read-only unit-0 cartridge")
}

// ROMLoadStream sends the installed package and the exact selected medium in
// one launch. The target checks the receipt against its own package inspection.
func ROMLoadStream(insp Inspection, pkg, media []byte, mediaID string) (int64, io.Reader, error) {
	receipt, err := romLoadReceiptBytes(insp, int64(len(media)), mediaID)
	if err != nil {
		return 0, nil, err
	}
	if len(pkg) == 0 || len(pkg) > MaxArchiveSize || !hex64RE.MatchString(insp.PackageID) || mediaID != romDigest(media) {
		return 0, nil, errors.New("invalid ROM load source")
	}
	s, err := newCanonicalStream([]canonicalMember{
		{"rom-load.json", receipt}, {"package.tar", pkg}, {"unit0.rom", media},
	}, MaxROMInputSize)
	if err != nil {
		return 0, nil, err
	}
	return s.size, s.reader(), nil
}

// IsROMLoadInput identifies the transport. The receiver still verifies every member.
func IsROMLoadInput(data []byte) bool {
	return (&canonicalReader{data: data}).peek() == "rom-load.json"
}

type romLoadInput struct {
	receipt, pkg, media []byte
}

func readROMLoadInput(data []byte) (romLoadInput, error) {
	if len(data) > MaxROMInputSize {
		return romLoadInput{}, errors.New("oversized ROM load")
	}
	r := canonicalReader{data: data}
	receipt, err := r.read("rom-load.json", 4096)
	if err != nil {
		return romLoadInput{}, err
	}
	pkg, err := r.read("package.tar", MaxArchiveSize)
	if err != nil {
		return romLoadInput{}, err
	}
	media, err := r.read("unit0.rom", int64(generated.FesCoreMediaMaxBytes))
	if err != nil {
		return romLoadInput{}, err
	}
	return romLoadInput{receipt, pkg, media}, r.finish()
}

func (in romLoadInput) verify(insp Inspection, digest string) error {
	expected, err := romLoadReceiptBytes(insp, int64(len(in.media)), digest)
	if err != nil {
		return err
	}
	if !bytes.Equal(in.receipt, expected) {
		return errors.New("ROM load receipt does not match package and media")
	}
	return nil
}

// RetainROMLoadInput gives the embedded target independent, validated bytes.
func RetainROMLoadInput(ctx context.Context, data []byte) (*Archive, []byte, error) {
	in, err := readROMLoadInput(data)
	if err != nil {
		return nil, nil, err
	}
	archive, err := RetainArchive(ctx, int64(len(in.pkg)), bytes.NewReader(in.pkg))
	if err != nil {
		return nil, nil, err
	}
	if err = in.verify(archive.Inspection(), romDigest(in.media)); err != nil {
		return nil, nil, err
	}
	return archive, bytes.Clone(in.media), nil
}

// StageROMLoadInput stages the original package as usual. The second spool is
// the read-only snapshot for one local load. Close it after that call, even on
// failure. The runtime has consumed and verified it before releasing execution.
func StageROMLoadInput(ctx context.Context, root string, data []byte) (Staged, *SpooledInput, error) {
	in, err := readROMLoadInput(data)
	if err != nil {
		return Staged{}, nil, err
	}
	staged, err := StageBytes(ctx, root, in.pkg)
	if err != nil {
		return Staged{}, nil, err
	}
	digest := romDigest(in.media)
	if err = in.verify(Inspection{PackageID: staged.PackageID, Descriptor: staged.Descriptor}, digest); err != nil {
		return Staged{}, nil, errors.Join(err, staged.Cleanup())
	}
	n := int64(len(in.media))
	rom, err := SpoolInput(ctx, root, n, int64(generated.FesCoreMediaMaxBytes), bytes.NewReader(in.media))
	if err != nil {
		return Staged{}, nil, errors.Join(err, staged.Cleanup())
	}
	staged.InitialMedia = &StagedInitialMedia{
		InterfaceID: generated.FesCoreInterfaceStorageRomLoadID, BaseMediaID: digest,
		Path: filepath.Join(rom.root, rom.name), Size: n,
	}
	return staged, rom, nil
}
