// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"regexp"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	maxCoreDataBytes = 4096
	maxGameDataBytes = 4096

	pongLayoutID        = "fes.pong.progress"
	pc386MachineLayout  = cg.FesComputerInterfacePc386MachineID
	pcxtMachineLayout   = cg.FesComputerInterfacePcxtMachineID
	machineModelLayout  = cg.FesComputerInterfaceMachineModelID
	pongMagic           = "FESDATA1"
	gameMagic           = "FESGAME1"
	coreDataAbsentRev   = "absent"
	pc386MachineWordLen = int(cg.FesComputerPc386MachineWordCount)
	pcxtMachineWordLen  = int(cg.FesComputerPcxtMachineWordCount)
	machineModelWordLen = int(cg.FesComputerMachineModelWordCount)
)

var validCoreDataIDRE = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,95}$`)

// ValidCoreDataID reports whether id matches the canonical C++ ID predicate.
func ValidCoreDataID(id string) bool {
	return validCoreDataIDRE.MatchString(id)
}

// CoreDataNamespace returns the lowercase SHA-256 namespace directory for a core.
func CoreDataNamespace(coreID string) string {
	sum := sha256.Sum256([]byte(coreID))
	return hex.EncodeToString(sum[:])
}

// GameDataNamespace returns the lowercase SHA-256 namespace directory for a library game.
func GameDataNamespace(coreID, gameID string) string {
	sum := sha256.Sum256([]byte("fes-core-game-data-v1\x00" + coreID + "\x00" + gameID))
	return hex.EncodeToString(sum[:])
}

// PongCoreDataRecord describes a canonical FESDATA1 Pong persistence record.
type PongCoreDataRecord struct {
	CoreID      string
	PaddleSpeed protocol.PaddleSpeed
	BestRally   uint16
	Revision    string
}

// GameCoreDataRecord describes a canonical FESGAME1 machine record.
type GameCoreDataRecord struct {
	CoreID   string
	GameID   string
	LayoutID string
	Words    []uint16
	Revision string
}

// ValidPcxtMachineWords checks a fes.pcxt.machine 1.0 word slice against pcxt_machine.hpp.
func ValidPcxtMachineWords(w []uint16) bool {
	return len(w) == pcxtMachineWordLen &&
		uint32(w[cg.FesComputerPcxtVideoCardIndex]) <= cg.FesComputerPcxtVideoCardMax &&
		uint32(w[cg.FesComputerPcxtMonoTintIndex]) <= cg.FesComputerPcxtMonoTintMax &&
		w[cg.FesComputerPcxtReserved0Index] == 0 &&
		w[cg.FesComputerPcxtReserved1Index] == 0
}

// PcxtMachineDefaults returns the default fes.pcxt.machine 1.0 settings words.
func PcxtMachineDefaults() []uint16 {
	return make([]uint16, pcxtMachineWordLen)
}

// SettingsFromPcxtWords extracts PcxtMachineSettings from words 0..1.
func SettingsFromPcxtWords(w []uint16) protocol.PcxtMachineSettings {
	if len(w) < 2 {
		return protocol.PcxtMachineSettings{}
	}
	return protocol.PcxtMachineSettings{
		VideoCard: w[cg.FesComputerPcxtVideoCardIndex],
		MonoTint:  w[cg.FesComputerPcxtMonoTintIndex],
	}
}

// ApplyPcxtSettingsWords merges updated settings words into existing words (preserving tail words).
func ApplyPcxtSettingsWords(existing []uint16, s protocol.PcxtMachineSettings) ([]uint16, error) {
	if !s.Valid() {
		return nil, fmt.Errorf("%w: invalid pcxt machine settings", ErrCorruptData)
	}
	out := PcxtMachineDefaults()
	if len(existing) == pcxtMachineWordLen {
		copy(out, existing)
	}
	out[cg.FesComputerPcxtVideoCardIndex] = s.VideoCard
	out[cg.FesComputerPcxtMonoTintIndex] = s.MonoTint
	if !ValidPcxtMachineWords(out) {
		return nil, fmt.Errorf("%w: invalid pcxt machine record", ErrCorruptData)
	}
	return out, nil
}

// ValidMachineModelWords checks a fes.machine.model 1.0 word slice against machine_model.hpp.
func ValidMachineModelWords(w []uint16) bool {
	return len(w) == machineModelWordLen &&
		uint32(w[cg.FesComputerMachineModelModelIndex]) <= cg.FesComputerMachineModelModelMax &&
		uint32(w[cg.FesComputerMachineModelMemoryIndex]) <= cg.FesComputerMachineModelMemoryMax &&
		w[cg.FesComputerMachineModelReserved0Index] == 0 &&
		w[cg.FesComputerMachineModelReserved1Index] == 0
}

// MachineModelDefaults returns the default fes.machine.model 1.0 settings words.
func MachineModelDefaults() []uint16 {
	return make([]uint16, machineModelWordLen)
}

// SettingsFromMachineModelWords extracts the settings of a fes.machine.model record.
func SettingsFromMachineModelWords(w []uint16) protocol.MachineModelSettings {
	if len(w) < 2 {
		return protocol.MachineModelSettings{}
	}
	return protocol.MachineModelSettings{
		Model:  w[cg.FesComputerMachineModelModelIndex],
		Memory: w[cg.FesComputerMachineModelMemoryIndex],
	}
}

// MachineModelWords is the fes.machine.model record of valid settings.
func MachineModelWords(s protocol.MachineModelSettings) ([]uint16, error) {
	if !s.Valid() {
		return nil, fmt.Errorf("%w: invalid machine model settings", ErrCorruptData)
	}
	words := MachineModelDefaults()
	words[cg.FesComputerMachineModelModelIndex] = s.Model
	words[cg.FesComputerMachineModelMemoryIndex] = s.Memory
	return words, nil
}

// ValidPc386MachineWords checks a fes.pc386.machine 1.0 word slice against pc386_machine.hpp.
func ValidPc386MachineWords(w []uint16) bool {
	if len(w) != pc386MachineWordLen {
		return false
	}
	preset := uint32(w[cg.FesComputerPc386PresetIndex])
	frequency := uint32(w[cg.FesComputerPc386FrequencyIndex])
	irq := uint32(w[cg.FesComputerPc386SbIrqIndex])
	if preset >= cg.FesComputerPc386PresetCount ||
		uint32(w[cg.FesComputerPc386CodeProfileIndex]) > cg.FesComputerPc386CodeProfileQueue16 ||
		uint32(w[cg.FesComputerPc386TurboIndex]) > cg.FesComputerPc386TurboMax ||
		uint32(w[cg.FesComputerPc386GameportIndex]) > cg.FesComputerPc386GameportMax ||
		uint32(w[cg.FesComputerPc386SbDmaIndex]) != cg.FesComputerPc386SbDma {
		return false
	}
	if frequency != 0 && (preset == cg.FesComputerPc386PresetMaxPerformance ||
		frequency < cg.FesComputerPc386FrequencyMin || frequency > cg.FesComputerPc386FrequencyMax) {
		return false
	}
	base := uint32(w[cg.FesComputerPc386SbBaseIndex])
	return (base == cg.FesComputerPc386SbBase220 || base == cg.FesComputerPc386SbBase240) &&
		irq < 16 && ((cg.FesComputerPc386SbIrqMask>>irq)&1) != 0
}

// Pc386MachineDefaults returns the default fes.pc386.machine 1.0 settings + CMOS words.
func Pc386MachineDefaults() []uint16 {
	words := make([]uint16, pc386MachineWordLen)
	words[cg.FesComputerPc386SbBaseIndex] = uint16(cg.FesComputerPc386SbBase220)
	words[cg.FesComputerPc386SbIrqIndex] = uint16(cg.FesComputerPc386SbIrqDefault)
	words[cg.FesComputerPc386SbDmaIndex] = uint16(cg.FesComputerPc386SbDma)
	return words
}

// SettingsFromPc386Words extracts MachineSettings from words 0..7.
func SettingsFromPc386Words(w []uint16) protocol.MachineSettings {
	if len(w) < 7 {
		return protocol.DefaultMachineSettings()
	}
	var gameport uint16
	if len(w) >= 8 {
		gameport = w[cg.FesComputerPc386GameportIndex]
	}
	return protocol.MachineSettings{
		Preset:      w[cg.FesComputerPc386PresetIndex],
		Frequency:   w[cg.FesComputerPc386FrequencyIndex],
		CodeProfile: w[cg.FesComputerPc386CodeProfileIndex],
		Turbo:       w[cg.FesComputerPc386TurboIndex],
		SBBase:      w[cg.FesComputerPc386SbBaseIndex],
		SBIRQ:       w[cg.FesComputerPc386SbIrqIndex],
		SBDMA:       w[cg.FesComputerPc386SbDmaIndex],
		Gameport:    gameport,
	}
}

// ApplyPc386SettingsWords merges updated settings words into existing words (preserving CMOS words 8..71).
func ApplyPc386SettingsWords(existing []uint16, s protocol.MachineSettings) ([]uint16, error) {
	if !s.Valid() {
		return nil, fmt.Errorf("%w: invalid pc386 machine settings", ErrCorruptData)
	}
	out := Pc386MachineDefaults()
	if len(existing) == pc386MachineWordLen {
		copy(out, existing)
	}
	out[cg.FesComputerPc386PresetIndex] = s.Preset
	out[cg.FesComputerPc386FrequencyIndex] = s.Frequency
	out[cg.FesComputerPc386CodeProfileIndex] = s.CodeProfile
	out[cg.FesComputerPc386TurboIndex] = s.Turbo
	out[cg.FesComputerPc386SbBaseIndex] = s.SBBase
	out[cg.FesComputerPc386SbIrqIndex] = s.SBIRQ
	out[cg.FesComputerPc386SbDmaIndex] = s.SBDMA
	out[cg.FesComputerPc386GameportIndex] = s.Gameport
	if !ValidPc386MachineWords(out) {
		return nil, fmt.Errorf("%w: invalid pc386 machine record", ErrCorruptData)
	}
	return out, nil
}

// EncodePongCoreData encodes a canonical FESDATA1 envelope matching core_data.cpp.
func EncodePongCoreData(coreID string, paddleSpeed protocol.PaddleSpeed, bestRally uint16) ([]byte, error) {
	if !ValidCoreDataID(coreID) {
		return nil, fmt.Errorf("%w: invalid core-data identity", ErrCorruptData)
	}
	if !paddleSpeed.Valid() {
		return nil, fmt.Errorf("%w: invalid paddle-speed value", ErrCorruptData)
	}
	out := make([]byte, 0, 80+len(pongLayoutID)+4)
	out = append(out, pongMagic...)
	coreSum := sha256.Sum256([]byte(coreID))
	out = append(out, coreSum[:]...)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(pongLayoutID)))
	out = binary.LittleEndian.AppendUint16(out, 1)
	out = binary.LittleEndian.AppendUint16(out, 0)
	out = binary.LittleEndian.AppendUint16(out, 2)
	out = append(out, pongLayoutID...)
	out = binary.LittleEndian.AppendUint16(out, uint16(paddleSpeed))
	out = binary.LittleEndian.AppendUint16(out, bestRally)
	checksum := sha256.Sum256(out)
	out = append(out, checksum[:]...)
	return out, nil
}

// DecodePongCoreData decodes and verifies a canonical FESDATA1 envelope.
func DecodePongCoreData(raw []byte, coreID string) (PongCoreDataRecord, error) {
	if !ValidCoreDataID(coreID) {
		return PongCoreDataRecord{}, fmt.Errorf("%w: invalid core-data identity", ErrCorruptData)
	}
	if len(raw) < 82 || len(raw) > maxCoreDataBytes || string(raw[:8]) != pongMagic {
		return PongCoreDataRecord{}, fmt.Errorf("%w: invalid core-data envelope", ErrCorruptData)
	}
	length := int(binary.LittleEndian.Uint16(raw[40:42]))
	count := int(binary.LittleEndian.Uint16(raw[46:48]))
	if length == 0 || length > 96 || count == 0 || count > 256 || len(raw) != 80+length+count*2 {
		return PongCoreDataRecord{}, fmt.Errorf("%w: invalid core-data size or count", ErrCorruptData)
	}
	checksum := sha256.Sum256(raw[:len(raw)-32])
	if !bytes.Equal(checksum[:], raw[len(raw)-32:]) {
		return PongCoreDataRecord{}, fmt.Errorf("%w: core-data checksum mismatch", ErrCorruptData)
	}
	wantCore := sha256.Sum256([]byte(coreID))
	if !bytes.Equal(wantCore[:], raw[8:40]) {
		return PongCoreDataRecord{}, fmt.Errorf("%w: core-data identity mismatch", ErrIncompatibleData)
	}
	layout := string(raw[48 : 48+length])
	if !ValidCoreDataID(layout) {
		return PongCoreDataRecord{}, fmt.Errorf("%w: invalid core-data layout identity", ErrCorruptData)
	}
	major := binary.LittleEndian.Uint16(raw[42:44])
	minor := binary.LittleEndian.Uint16(raw[44:46])
	if layout != pongLayoutID || major != 1 || minor != 0 || count != 2 {
		return PongCoreDataRecord{}, fmt.Errorf("%w: core-data layout mismatch", ErrIncompatibleData)
	}
	speed := protocol.PaddleSpeed(binary.LittleEndian.Uint16(raw[48+length:]))
	rally := binary.LittleEndian.Uint16(raw[50+length:])
	if !speed.Valid() {
		return PongCoreDataRecord{}, fmt.Errorf("%w: invalid paddle-speed value", ErrCorruptData)
	}
	return PongCoreDataRecord{
		CoreID:      coreID,
		PaddleSpeed: speed,
		BestRally:   rally,
		Revision:    sha256Hex(raw),
	}, nil
}

// EncodeGameCoreData encodes a canonical FESGAME1 envelope matching core_data.cpp.
func EncodeGameCoreData(coreID, gameID, layoutID string, words []uint16) ([]byte, error) {
	if !ValidCoreDataID(coreID) || !protocol.ValidMediaGameID(gameID) {
		return nil, fmt.Errorf("%w: invalid core-data identity", ErrCorruptData)
	}
	if !machineRecordLayout(layoutID) {
		return nil, fmt.Errorf("%w: unsupported core-data layout", ErrIncompatibleData)
	}
	if !validMachineRecordWords(layoutID, words) {
		return nil, fmt.Errorf("%w: invalid machine record", ErrCorruptData)
	}
	out := make([]byte, 0, 112+len(layoutID)+len(words)*2)
	out = append(out, gameMagic...)
	coreSum := sha256.Sum256([]byte(coreID))
	gameSum := sha256.Sum256([]byte(gameID))
	out = append(out, coreSum[:]...)
	out = append(out, gameSum[:]...)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(layoutID)))
	out = binary.LittleEndian.AppendUint16(out, 1)
	out = binary.LittleEndian.AppendUint16(out, 0)
	out = binary.LittleEndian.AppendUint16(out, uint16(len(words)))
	out = append(out, layoutID...)
	for _, w := range words {
		out = binary.LittleEndian.AppendUint16(out, w)
	}
	checksum := sha256.Sum256(out)
	out = append(out, checksum[:]...)
	return out, nil
}

// DecodeGameCoreData decodes and verifies a canonical FESGAME1 envelope.
func DecodeGameCoreData(raw []byte, coreID, gameID, wantLayoutID string) (GameCoreDataRecord, error) {
	if !ValidCoreDataID(coreID) || !protocol.ValidMediaGameID(gameID) {
		return GameCoreDataRecord{}, fmt.Errorf("%w: invalid core-data identity", ErrCorruptData)
	}
	if len(raw) < 113 || len(raw) > maxGameDataBytes || string(raw[:8]) != gameMagic {
		return GameCoreDataRecord{}, fmt.Errorf("%w: invalid core-data envelope", ErrCorruptData)
	}
	length := int(binary.LittleEndian.Uint16(raw[72:74]))
	count := int(binary.LittleEndian.Uint16(raw[78:80]))
	if length == 0 || length > 96 || count == 0 || count > 256 || len(raw) != 112+length+count*2 {
		return GameCoreDataRecord{}, fmt.Errorf("%w: invalid core-data size or count", ErrCorruptData)
	}
	checksum := sha256.Sum256(raw[:len(raw)-32])
	if !bytes.Equal(checksum[:], raw[len(raw)-32:]) {
		return GameCoreDataRecord{}, fmt.Errorf("%w: core-data checksum mismatch", ErrCorruptData)
	}
	wantCore := sha256.Sum256([]byte(coreID))
	wantGame := sha256.Sum256([]byte(gameID))
	if !bytes.Equal(wantCore[:], raw[8:40]) || !bytes.Equal(wantGame[:], raw[40:72]) {
		return GameCoreDataRecord{}, fmt.Errorf("%w: core-data identity mismatch", ErrIncompatibleData)
	}
	layout := string(raw[80 : 80+length])
	if !ValidCoreDataID(layout) {
		return GameCoreDataRecord{}, fmt.Errorf("%w: invalid core-data layout identity", ErrCorruptData)
	}
	expectedCount := len(defaultMachineRecordWords(layout))
	major := binary.LittleEndian.Uint16(raw[74:76])
	minor := binary.LittleEndian.Uint16(raw[76:78])
	if !machineRecordLayout(layout) || major != 1 || minor != 0 || count != expectedCount {
		return GameCoreDataRecord{}, fmt.Errorf("%w: core-data layout mismatch", ErrIncompatibleData)
	}
	if wantLayoutID != "" && layout != wantLayoutID {
		return GameCoreDataRecord{}, fmt.Errorf("%w: core-data layout mismatch", ErrIncompatibleData)
	}
	words := make([]uint16, count)
	for i := range words {
		words[i] = binary.LittleEndian.Uint16(raw[80+length+2*i:])
	}
	if !validMachineRecordWords(layout, words) {
		return GameCoreDataRecord{}, fmt.Errorf("%w: invalid machine record", ErrCorruptData)
	}
	return GameCoreDataRecord{
		CoreID:   coreID,
		GameID:   gameID,
		LayoutID: layout,
		Words:    words,
		Revision: sha256Hex(raw),
	}, nil
}

func machineRecordLayout(layoutID string) bool {
	return layoutID == pc386MachineLayout || layoutID == pcxtMachineLayout || layoutID == machineModelLayout
}

func validMachineRecordWords(layoutID string, words []uint16) bool {
	if layoutID == pcxtMachineLayout {
		return ValidPcxtMachineWords(words)
	}
	if layoutID == machineModelLayout {
		return ValidMachineModelWords(words)
	}
	return ValidPc386MachineWords(words)
}

func defaultMachineRecordWords(layoutID string) []uint16 {
	if layoutID == pcxtMachineLayout {
		return PcxtMachineDefaults()
	}
	if layoutID == machineModelLayout {
		return MachineModelDefaults()
	}
	return Pc386MachineDefaults()
}

// ReadCoreData reads a Pong core-data record (or defaults with Revision="absent") without creating directories.
func (s *Store) ReadCoreData(ctx context.Context, coreID string) (PongCoreDataRecord, error) {
	if !ValidCoreDataID(coreID) {
		return PongCoreDataRecord{}, fmt.Errorf("%w: invalid core-data identity", ErrCorruptData)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return PongCoreDataRecord{}, err
	}
	defer func() { _ = s.observe() }()
	path := s.activeCoreDataRootLocked() + "/" + CoreDataNamespace(coreID) + "/record.bin"
	raw, present, invalidRegular, err := s.readRecordFileLocked(ctx, path, maxCoreDataBytes)
	if invalidRegular {
		return PongCoreDataRecord{}, ErrCorruptData
	}
	if err != nil {
		return PongCoreDataRecord{}, err
	}
	if !present {
		return PongCoreDataRecord{
			CoreID:      coreID,
			PaddleSpeed: protocol.PaddleNormal,
			BestRally:   0,
			Revision:    coreDataAbsentRev,
		}, nil
	}
	return DecodePongCoreData(raw, coreID)
}

// WriteCoreData atomically updates a Pong core-data record with compare-and-swap on expectedRev.
func (s *Store) WriteCoreData(ctx context.Context, coreID, expectedRev string, paddleSpeed protocol.PaddleSpeed, bestRally uint16) (PongCoreDataRecord, error) {
	if !ValidCoreDataID(coreID) || !protocol.ValidCoreDataRevision(expectedRev) || !paddleSpeed.Valid() {
		return PongCoreDataRecord{}, ErrState
	}
	encoded, err := EncodePongCoreData(coreID, paddleSpeed, bestRally)
	if err != nil {
		return PongCoreDataRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return PongCoreDataRecord{}, err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return PongCoreDataRecord{}, err
	}
	dir := s.activeCoreDataRootLocked() + "/" + CoreDataNamespace(coreID)
	filePath := dir + "/record.bin"
	raw, present, invalidRegular, readErr := s.readRecordFileLocked(ctx, filePath, maxCoreDataBytes)
	if invalidRegular {
		return PongCoreDataRecord{}, ErrCorruptData
	}
	if readErr != nil {
		return PongCoreDataRecord{}, readErr
	}
	currentRev := coreDataAbsentRev
	if present {
		decoded, decErr := DecodePongCoreData(raw, coreID)
		if decErr != nil {
			return PongCoreDataRecord{}, decErr
		}
		currentRev = decoded.Revision
	}
	if currentRev != expectedRev {
		return PongCoreDataRecord{}, ErrStaleRevision
	}
	if err := s.atomicReplaceLocked(ctx, w, dir, filePath, encoded); err != nil {
		return PongCoreDataRecord{}, err
	}
	return PongCoreDataRecord{
		CoreID:      coreID,
		PaddleSpeed: paddleSpeed,
		BestRally:   bestRally,
		Revision:    sha256Hex(encoded),
	}, nil
}

// ReadGameCoreData reads a per-game machine record (or defaults with Revision="absent") without creating directories.
func (s *Store) ReadGameCoreData(ctx context.Context, coreID, gameID, wantLayoutID string) (GameCoreDataRecord, error) {
	if !ValidCoreDataID(coreID) || !protocol.ValidMediaGameID(gameID) || !machineRecordLayout(wantLayoutID) {
		return GameCoreDataRecord{}, fmt.Errorf("%w: invalid core-data root or identity", ErrCorruptData)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return GameCoreDataRecord{}, err
	}
	defer func() { _ = s.observe() }()
	path := s.activeCoreDataRootLocked() + "/games/" + GameDataNamespace(coreID, gameID) + "/record.bin"
	raw, present, invalidRegular, err := s.readRecordFileLocked(ctx, path, maxGameDataBytes)
	if invalidRegular {
		return GameCoreDataRecord{}, ErrCorruptData
	}
	if err != nil {
		return GameCoreDataRecord{}, err
	}
	if !present {
		return GameCoreDataRecord{
			CoreID:   coreID,
			GameID:   gameID,
			LayoutID: wantLayoutID,
			Words:    defaultMachineRecordWords(wantLayoutID),
			Revision: coreDataAbsentRev,
		}, nil
	}
	return DecodeGameCoreData(raw, coreID, gameID, wantLayoutID)
}

// WriteGameCoreData atomically updates a per-game machine record with compare-and-swap on expectedRev.
func (s *Store) WriteGameCoreData(ctx context.Context, coreID, gameID, layoutID, expectedRev string, words []uint16) (GameCoreDataRecord, error) {
	if !ValidCoreDataID(coreID) || !protocol.ValidMediaGameID(gameID) ||
		!machineRecordLayout(layoutID) ||
		!protocol.ValidCoreDataRevision(expectedRev) {
		return GameCoreDataRecord{}, ErrState
	}
	encoded, err := EncodeGameCoreData(coreID, gameID, layoutID, words)
	if err != nil {
		return GameCoreDataRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return GameCoreDataRecord{}, err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return GameCoreDataRecord{}, err
	}
	dir := s.activeCoreDataRootLocked() + "/games/" + GameDataNamespace(coreID, gameID)
	filePath := dir + "/record.bin"
	raw, present, invalidRegular, readErr := s.readRecordFileLocked(ctx, filePath, maxGameDataBytes)
	if invalidRegular {
		return GameCoreDataRecord{}, ErrCorruptData
	}
	if readErr != nil {
		return GameCoreDataRecord{}, readErr
	}
	currentRev := coreDataAbsentRev
	if present {
		decoded, decErr := DecodeGameCoreData(raw, coreID, gameID, layoutID)
		if decErr != nil {
			return GameCoreDataRecord{}, decErr
		}
		currentRev = decoded.Revision
	}
	if currentRev != expectedRev {
		return GameCoreDataRecord{}, ErrStaleRevision
	}
	if err := s.atomicReplaceLocked(ctx, w, dir, filePath, encoded); err != nil {
		return GameCoreDataRecord{}, err
	}
	outWords := make([]uint16, len(words))
	copy(outWords, words)
	return GameCoreDataRecord{
		CoreID:   coreID,
		GameID:   gameID,
		LayoutID: layoutID,
		Words:    outWords,
		Revision: sha256Hex(encoded),
	}, nil
}

// ATADeltaStoreKey returns a FAT/ext4-safe directory key inside savesRoot for a persistent ATA disk.
func ATADeltaStoreKey(coreID, gameID, baseMediaID string) string {
	id := protocol.MediaRecordIdentity{
		CoreID:      coreID,
		GameID:      gameID,
		BaseMediaID: baseMediaID,
		Unit:        0,
	}
	ns := MediaDataNamespace(id)
	return "ATA_" + ns[:16]
}
