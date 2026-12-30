// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	LayoutAtariStFloppy = "fes.atari-st-floppy.image"
	LayoutC64Disk       = "fes.c64-disk.image"
	LayoutPcxtFloppy    = "fes.pcxt-floppy.image"
	LayoutPc386Floppy   = "fes.pc386-floppy.image"
	LayoutZx81Tape      = "fes.zx81-tape.image"
	LayoutSaveMemory    = "fes.save-memory.image"
	LayoutPsxMemcard    = "mister.psx.memcard"
	LayoutMegaCdBram    = "mister.megacd.bram"

	magicAtariSt = "FESDISK1"
	magicC64     = "FESD6410"
	magicPcxt    = "FESPCXT1"
	magicPc386   = "FES386F1"
	magicZx81    = "FESTAPE1"
	magicSaveMem = "FESSAVM1"
	magicPsxCard = "FESPSMC1"
	magicMegaCd  = "FESMCBR1"

	psxMemcardBytes  = 128 << 10
	megaCdBramBytes  = 8 << 10

	maxMediaDataRecordBytes = 4 << 20
)

// MediaDataNamespace returns the lowercase SHA-256 directory name under mediaDataRoot.
func MediaDataNamespace(id protocol.MediaRecordIdentity) string {
	name := "fes-media-data-v1\x00" + id.CoreID + "\x00" + id.GameID + "\x00" + strconv.Itoa(int(id.Unit)) + "\x00" + id.BaseMediaID
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

// DecodedMediaRecord holds a verified canonical media record envelope and payload.
type DecodedMediaRecord struct {
	Identity protocol.MediaRecordIdentity
	LayoutID string
	Minor    uint16
	Payload  []byte
	Revision string
}

func checkLayoutCoreID(layoutID, coreID string) error {
	switch layoutID {
	case LayoutPsxMemcard:
		if coreID != protocol.MisterPsxCore {
			return fmt.Errorf("%w: PSX memory card identity mismatch", ErrIncompatibleData)
		}
	case LayoutMegaCdBram:
		if coreID != protocol.MisterMegaCDCore {
			return fmt.Errorf("%w: Sega CD backup identity mismatch", ErrIncompatibleData)
		}
	}
	return nil
}

func mediaEnvelopeSpec(layoutID string, payloadLen int) (magic string, minor uint16, err error) {
	switch layoutID {
	case LayoutZx81Tape:
		if !protocol.AdmitZx81TapeSize(int64(payloadLen)) {
			return "", 0, fmt.Errorf("%w: invalid ZX81 tape payload", ErrCorruptData)
		}
		return magicZx81, 0, nil
	case LayoutSaveMemory:
		if payloadLen < 1 || payloadLen > int(generated.FesDe25SaveMemoryMaxBytes) {
			return "", 0, fmt.Errorf("%w: invalid save memory payload", ErrCorruptData)
		}
		return magicSaveMem, 0, nil
	case LayoutC64Disk:
		if int64(payloadLen) != protocol.C64DiskBytes {
			return "", 0, fmt.Errorf("%w: invalid C64 disk size", ErrCorruptData)
		}
		return magicC64, 0, nil
	case LayoutPcxtFloppy:
		if int64(payloadLen) != protocol.PcxtFloppyBytes {
			return "", 0, fmt.Errorf("%w: invalid media-data payload size", ErrCorruptData)
		}
		return magicPcxt, 0, nil
	case LayoutPc386Floppy:
		if !protocol.AdmitPcFloppySize(int64(payloadLen)) {
			return "", 0, fmt.Errorf("%w: invalid media-data payload size", ErrCorruptData)
		}
		return magicPc386, 0, nil
	case LayoutPsxMemcard:
		if payloadLen != psxMemcardBytes {
			return "", 0, fmt.Errorf("%w: invalid PSX memory card size", ErrCorruptData)
		}
		return magicPsxCard, 0, nil
	case LayoutMegaCdBram:
		if payloadLen != megaCdBramBytes {
			return "", 0, fmt.Errorf("%w: invalid Mega-CD backup size", ErrCorruptData)
		}
		return magicMegaCd, 0, nil
	case LayoutAtariStFloppy:
		if !protocol.AdmitAtariStFloppySize(int64(payloadLen)) {
			return "", 0, fmt.Errorf("%w: invalid media-data payload size", ErrCorruptData)
		}
		if int64(payloadLen) != protocol.AtariStFloppyBytes {
			minor = 1
		}
		return magicAtariSt, minor, nil
	default:
		return "", 0, fmt.Errorf("%w: unsupported media-data layout", ErrIncompatibleData)
	}
}

// EncodeMediaDataRecord encodes a canonical media-data envelope matching media_data.cpp.
func EncodeMediaDataRecord(id protocol.MediaRecordIdentity, layoutID string, payload []byte) ([]byte, error) {
	if !id.Valid() {
		return nil, fmt.Errorf("%w: invalid media-data identity", ErrCorruptData)
	}
	baseDigest, err := hex.DecodeString(id.BaseMediaID)
	if err != nil || len(baseDigest) != 32 {
		return nil, fmt.Errorf("%w: invalid base media digest", ErrCorruptData)
	}
	magic, minor, err := mediaEnvelopeSpec(layoutID, len(payload))
	if err != nil {
		return nil, err
	}
	if err := checkLayoutCoreID(layoutID, id.CoreID); err != nil {
		return nil, err
	}
	out := make([]byte, 0, 148+len(layoutID)+len(payload))
	out = append(out, magic...)
	coreSum := sha256.Sum256([]byte(id.CoreID))
	gameSum := sha256.Sum256([]byte(id.GameID))
	out = append(out, coreSum[:]...)
	out = append(out, gameSum[:]...)
	out = append(out, baseDigest...)
	out = binary.LittleEndian.AppendUint16(out, uint16(id.Unit))
	out = binary.LittleEndian.AppendUint16(out, 1)
	out = binary.LittleEndian.AppendUint16(out, minor)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(layoutID)))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(payload)))
	out = append(out, layoutID...)
	out = append(out, payload...)
	checksum := sha256.Sum256(out)
	out = append(out, checksum[:]...)
	return out, nil
}

// DecodeMediaDataRecord decodes and verifies a canonical whole-image media-data envelope.
func DecodeMediaDataRecord(raw []byte, id protocol.MediaRecordIdentity) (DecodedMediaRecord, error) {
	if !id.Valid() {
		return DecodedMediaRecord{}, fmt.Errorf("%w: invalid media-data identity", ErrCorruptData)
	}
	if len(raw) < 148 || len(raw) > maxMediaDataRecordBytes {
		return DecodedMediaRecord{}, fmt.Errorf("%w: invalid media-data envelope or size", ErrCorruptData)
	}
	magic := string(raw[:8])
	var layoutID string
	switch magic {
	case magicZx81:
		layoutID = LayoutZx81Tape
	case magicSaveMem:
		layoutID = LayoutSaveMemory
	case magicC64:
		layoutID = LayoutC64Disk
	case magicPcxt:
		layoutID = LayoutPcxtFloppy
	case magicPc386:
		layoutID = LayoutPc386Floppy
	case magicAtariSt:
		layoutID = LayoutAtariStFloppy
	case magicPsxCard:
		layoutID = LayoutPsxMemcard
	case magicMegaCd:
		layoutID = LayoutMegaCdBram
	default:
		return DecodedMediaRecord{}, fmt.Errorf("%w: invalid media-data envelope or size", ErrCorruptData)
	}
	if err := checkLayoutCoreID(layoutID, id.CoreID); err != nil {
		return DecodedMediaRecord{}, err
	}
	checksum := sha256.Sum256(raw[:len(raw)-32])
	if !bytes.Equal(checksum[:], raw[len(raw)-32:]) {
		return DecodedMediaRecord{}, fmt.Errorf("%w: media-data checksum mismatch", ErrCorruptData)
	}
	wantCore := sha256.Sum256([]byte(id.CoreID))
	wantGame := sha256.Sum256([]byte(id.GameID))
	wantBase, err := hex.DecodeString(id.BaseMediaID)
	if err != nil || len(wantBase) != 32 {
		return DecodedMediaRecord{}, fmt.Errorf("%w: invalid media-data identity", ErrCorruptData)
	}
	unit := binary.LittleEndian.Uint16(raw[104:106])
	if !bytes.Equal(wantCore[:], raw[8:40]) || !bytes.Equal(wantGame[:], raw[40:72]) ||
		!bytes.Equal(wantBase, raw[72:104]) || unit != uint16(id.Unit) {
		return DecodedMediaRecord{}, fmt.Errorf("%w: media-data identity mismatch", ErrIncompatibleData)
	}
	major := binary.LittleEndian.Uint16(raw[106:108])
	minor := binary.LittleEndian.Uint16(raw[108:110])
	layoutLen := int(binary.LittleEndian.Uint16(raw[110:112]))
	payloadSize := int(binary.LittleEndian.Uint32(raw[112:116]))
	if major != 1 || layoutLen != len(layoutID) || len(raw) != 148+layoutLen+payloadSize ||
		string(raw[116:116+layoutLen]) != layoutID {
		return DecodedMediaRecord{}, fmt.Errorf("%w: media-data layout mismatch", ErrIncompatibleData)
	}
	_, wantMinor, specErr := mediaEnvelopeSpec(layoutID, payloadSize)
	if specErr != nil || minor != wantMinor {
		return DecodedMediaRecord{}, fmt.Errorf("%w: media-data layout mismatch", ErrIncompatibleData)
	}
	payload := make([]byte, payloadSize)
	copy(payload, raw[116+layoutLen:116+layoutLen+payloadSize])
	return DecodedMediaRecord{
		Identity: id,
		LayoutID: layoutID,
		Minor:    minor,
		Payload:  payload,
		Revision: sha256Hex(raw),
	}, nil
}

func (s *Store) mediaRecordPathsLocked(id protocol.MediaRecordIdentity) (dir, filePath string) {
	dir = s.activeMediaDataRootLocked() + "/" + MediaDataNamespace(id)
	return dir, dir + "/record.bin"
}

// InspectMediaRecord reports the record state for id without creating directories.
func (s *Store) InspectMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, error) {
	if !id.Valid() {
		return protocol.MediaRecord{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.MediaRecord{}, err
	}
	defer func() { _ = s.observe() }()
	_, filePath := s.mediaRecordPathsLocked(id)
	raw, present, invalidRegular, err := s.readRecordFileLocked(ctx, filePath, maxMediaDataRecordBytes)
	if !present {
		if err != nil {
			return protocol.MediaRecord{}, err
		}
		return protocol.MediaRecord{
			State:    protocol.MediaRecordAbsent,
			Revision: protocol.MediaRecordAbsent,
			Bytes:    0,
			Changed:  false,
		}, nil
	}
	if invalidRegular {
		emptySum := sha256Hex(nil)
		return protocol.MediaRecord{
			State:    protocol.MediaRecordCorrupt,
			Revision: emptySum,
			Bytes:    0,
			Changed:  false,
		}, nil
	}
	if err != nil && !errors.Is(err, ErrCorruptData) {
		return protocol.MediaRecord{}, err
	}
	rev := sha256Hex(raw)
	rec := protocol.MediaRecord{
		Revision: rev,
		Bytes:    int64(len(raw)),
	}
	decoded, decErr := DecodeMediaDataRecord(raw, id)
	if err == nil && decErr == nil {
		rec.State = protocol.MediaRecordPresent
		rec.Changed = sha256Hex(decoded.Payload) != id.BaseMediaID
	} else {
		rec.State = protocol.MediaRecordCorrupt
		rec.Changed = false
	}
	return rec, nil
}

// LoadMediaRecord reads an existing saved media record for id and verifies it matches wantLayout.
// An absent record returns (nil, "absent", false, nil) without creating directories.
func (s *Store) LoadMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity, wantLayout string) (payload []byte, revision string, present bool, err error) {
	if !id.Valid() || wantLayout == "" {
		return nil, "", false, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return nil, "", false, err
	}
	defer func() { _ = s.observe() }()
	_, filePath := s.mediaRecordPathsLocked(id)
	raw, exists, invalidRegular, readErr := s.readRecordFileLocked(ctx, filePath, maxMediaDataRecordBytes)
	if invalidRegular {
		return nil, "", true, ErrCorruptData
	}
	if readErr != nil {
		return nil, "", exists, readErr
	}
	if !exists {
		return nil, protocol.MediaRecordAbsent, false, nil
	}
	decoded, decErr := DecodeMediaDataRecord(raw, id)
	if decErr != nil {
		return nil, "", true, decErr
	}
	if decoded.LayoutID != wantLayout {
		return nil, "", true, fmt.Errorf("%w: unexpected media layout %q", ErrIncompatibleData, decoded.LayoutID)
	}
	return decoded.Payload, decoded.Revision, true, nil
}

// SaveMediaRecord atomically writes a canonical media-data record with CAS on expectedRev.
func (s *Store) SaveMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity, layoutID, expectedRev string, payload []byte) (string, error) {
	if !id.Valid() || !protocol.ValidCoreDataRevision(expectedRev) {
		return "", ErrState
	}
	encoded, err := EncodeMediaDataRecord(id, layoutID, payload)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return "", err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return "", err
	}
	dir, filePath := s.mediaRecordPathsLocked(id)
	raw, present, invalidRegular, readErr := s.readRecordFileLocked(ctx, filePath, maxMediaDataRecordBytes)
	if invalidRegular {
		return "", ErrCorruptData
	}
	if readErr != nil {
		return "", readErr
	}
	currentRev := protocol.MediaRecordAbsent
	if present {
		decoded, decErr := DecodeMediaDataRecord(raw, id)
		if decErr != nil {
			return "", decErr
		}
		if decoded.LayoutID != layoutID {
			return "", fmt.Errorf("%w: media-data layout mismatch", ErrIncompatibleData)
		}
		currentRev = decoded.Revision
	}
	if currentRev != expectedRev {
		return "", ErrStaleRevision
	}
	if err := s.atomicReplaceLocked(ctx, w, dir, filePath, encoded); err != nil {
		return "", err
	}
	return sha256Hex(encoded), nil
}

// ExportMediaRecord validates d.ExpectedRevision against the canonical record and returns its raw image payload.
func (s *Store) ExportMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) ([]byte, error) {
	if !d.Valid() {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return nil, err
	}
	defer func() { _ = s.observe() }()
	_, filePath := s.mediaRecordPathsLocked(d.MediaRecordIdentity)
	raw, present, invalidRegular, readErr := s.readRecordFileLocked(ctx, filePath, maxMediaDataRecordBytes)
	if invalidRegular {
		if sha256Hex(nil) != d.ExpectedRevision {
			return nil, ErrStaleRevision
		}
		return nil, ErrCorruptData
	}
	if readErr != nil {
		return nil, readErr
	}
	if !present || sha256Hex(raw) != d.ExpectedRevision {
		return nil, ErrStaleRevision
	}
	decoded, decErr := DecodeMediaDataRecord(raw, d.MediaRecordIdentity)
	if decErr != nil {
		return nil, decErr
	}
	return decoded.Payload, nil
}

// DiscardMediaRecord deletes the saved canonical record if its digest equals d.ExpectedRevision.
func (s *Store) DiscardMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, error) {
	if !d.Valid() {
		return protocol.MediaRecord{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.MediaRecord{}, err
	}
	w, err := s.removableLibraryFSLocked()
	if err != nil {
		return protocol.MediaRecord{}, err
	}
	dir, filePath := s.mediaRecordPathsLocked(d.MediaRecordIdentity)
	raw, present, invalidRegular, readErr := s.readRecordFileLocked(ctx, filePath, maxMediaDataRecordBytes)
	if !present {
		if readErr != nil {
			return protocol.MediaRecord{}, readErr
		}
		return protocol.MediaRecord{}, ErrStaleRevision
	}
	currentRev := sha256Hex(raw)
	if invalidRegular {
		currentRev = sha256Hex(nil)
	} else if readErr != nil && !errors.Is(readErr, ErrCorruptData) {
		return protocol.MediaRecord{}, readErr
	}
	if currentRev != d.ExpectedRevision {
		return protocol.MediaRecord{}, ErrStaleRevision
	}
	if err := s.atomicRemoveRecordLocked(w, dir, filePath); err != nil {
		return protocol.MediaRecord{}, err
	}
	return protocol.MediaRecord{
		State:    protocol.MediaRecordAbsent,
		Revision: protocol.MediaRecordAbsent,
		Bytes:    0,
		Changed:  false,
	}, nil
}
