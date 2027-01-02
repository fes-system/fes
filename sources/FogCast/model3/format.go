package model3

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	Magic         = "FESM3R1\x00"
	Version       = uint32(1)
	HeaderSize    = 4096
	MaxRegions    = 16
	MaxImageBytes = 256 << 20

	InputModeVF3                uint32 = 0
	InputModeBass               uint32 = 1
	InputModeBassUpright        uint32 = 2
	InputModeSoccer             uint32 = 3
	InputModeVehicleShift4      uint32 = 4
	InputModeVehicleShiftUpDown uint32 = 5
	InputModeAnalogGun          uint32 = 6
	InputModeAnalogGunStd       uint32 = 7
	InputModeHarley             uint32 = 8
	InputModeTwinStick          uint32 = 9
	InputModeSki                uint32 = 10
	InputModeMagTruck           uint32 = 11
	InputModeAnalogJoystick     uint32 = 12

	Stepping10 uint32 = 0
	Stepping15 uint32 = 1
	Stepping20 uint32 = 2
	Stepping21 uint32 = 3

	BankBFixedCromOffset    uint32 = 0x00800000
	BankBFixedCromSize      uint32 = 8 << 20
	BankBVromOffset         uint32 = 0x04000000
	BankBVromSize           uint32 = 32 << 20
	BankBVromHiOffset       uint32 = 0x20000000
	BankBVromMaxSize        uint32 = 64 << 20
	BankBSoundPrgOffset      uint32 = 0x06200000
	BankBSoundPrgSize        uint32 = 512 << 10
	BankBDsb2PrgOffset       uint32 = 0x06280000
	BankBDsb2PrgSize         uint32 = 128 << 10
	BankBDsb2MpegOffset      uint32 = 0x22000000
	BankBDsb1MpegSize        uint32 = 8 << 20
	BankBDsb2MpegBankSize    uint32 = 16 << 20
	BankBDsb2MpegMaxSize     uint32 = 32 << 20
	BankBSoundSamplesOffset  uint32 = 0x07000000
	BankBSoundSamplesMirror uint32 = 0x07800000
	BankBSoundSamplesSize   uint32 = 8 << 20
	BankBSoundSamplesMaxSize uint32 = 16 << 20
	BankBBankedCromOffset   uint32 = 0x08000000
	BankBBankedCromMirror   uint32 = 0x0C000000
	BankBBankedCromSize     uint32 = 64 << 20
	BankBBankedCromMaxSize  uint32 = 128 << 20

	DefaultSysB1 uint32 = 0x000000FF
	DefaultAdcLo uint32 = 0x80808080
	DefaultAdcHi uint32 = 0x80808080

	VF3InitSysP1                uint32 = 0xFFFFFFFF
	VS2InitSysP1                uint32 = 0xFFFFFFFF
	BassInitSysP1               uint32 = 0x01FFCFFF
	BassUprightInitSysP1        uint32 = 0x01FFFFFF
	BassInitAdcLo               uint32 = 0x00008080
	VehicleShift4InitSysP1      uint32 = 0xFFFFAFFF
	VehicleShiftUpDownInitSysP1 uint32 = 0xFFFFFFFF
	VehicleInitAdcLo            uint32 = 0x00000080
	AnalogGunInitSysP1          uint32 = 0xFFFFFFFF
	AnalogGunInitAdcLo          uint32 = DefaultAdcLo
	StdStep2InitSysP1           uint32 = 0x7FFFFFFF // in_dsw=0x7F for AM2 Step 2.x sets (avoids Ocean Hunter interlace artifact; non-AM2 SDK sets use VF3InitSysP1 so DSW bit 7 does not disable PPC HID0[ICE]/MSR[IR])

	headerRegionsOffset = 64
	regionDescBytes     = 16
)

// Region describes one contiguous payload section inside a FESM3R1 stream
// and its destination in DE25 LPDDR4 Bank B.
type Region struct {
	BankBOffset  uint32
	ByteLen      uint32
	MirrorOffset uint32
	Flags        uint32
}

// Header is the decoded 4096-byte FESM3R1 stream header.
type Header struct {
	Version       uint32
	InputMode     uint32
	Stepping      uint32
	EncryptionKey uint32
	InitSysP1     uint32
	InitSysB1     uint32
	InitAdcLo     uint32
	InitAdcHi     uint32
	Regions       []Region
}

// PayloadSize returns the sum of all region lengths in bytes.
func (h Header) PayloadSize() int64 {
	var total int64
	for _, r := range h.Regions {
		total += int64(r.ByteLen)
	}
	return total
}

// EncodeHeader serializes and validates a 4096-byte FESM3R1 header.
func EncodeHeader(h Header) ([]byte, error) {
	if h.Version == 0 {
		h.Version = Version
	}
	if err := validateHeader(h); err != nil {
		return nil, err
	}
	buf := make([]byte, HeaderSize)
	copy(buf[:len(Magic)], Magic)
	binary.LittleEndian.PutUint32(buf[8:12], h.Version)
	binary.LittleEndian.PutUint32(buf[12:16], h.InputMode)
	binary.LittleEndian.PutUint32(buf[16:20], h.InitSysP1)
	binary.LittleEndian.PutUint32(buf[20:24], h.InitSysB1)
	binary.LittleEndian.PutUint32(buf[24:28], h.InitAdcLo)
	binary.LittleEndian.PutUint32(buf[28:32], h.InitAdcHi)
	binary.LittleEndian.PutUint32(buf[32:36], uint32(len(h.Regions)))
	binary.LittleEndian.PutUint32(buf[36:40], h.Stepping)
	binary.LittleEndian.PutUint32(buf[40:44], h.EncryptionKey)
	for i, r := range h.Regions {
		off := headerRegionsOffset + i*regionDescBytes
		binary.LittleEndian.PutUint32(buf[off:off+4], r.BankBOffset)
		binary.LittleEndian.PutUint32(buf[off+4:off+8], r.ByteLen)
		binary.LittleEndian.PutUint32(buf[off+8:off+12], r.MirrorOffset)
		binary.LittleEndian.PutUint32(buf[off+12:off+16], r.Flags)
	}
	return buf, nil
}

// ParseHeader decodes and strictly validates a 4096-byte FESM3R1 header.
func ParseHeader(data []byte) (Header, error) {
	if len(data) < HeaderSize {
		return Header{}, errors.New("model3 header is truncated")
	}
	if !bytes.Equal(data[:len(Magic)], []byte(Magic)) {
		return Header{}, errors.New("model3 header has invalid magic")
	}
	count := binary.LittleEndian.Uint32(data[32:36])
	if count == 0 || count > MaxRegions {
		return Header{}, fmt.Errorf("model3 header region count %d out of range 1..%d", count, MaxRegions)
	}
	for i := headerRegionsOffset + int(count)*regionDescBytes; i < HeaderSize; i++ {
		if data[i] != 0 {
			return Header{}, errors.New("model3 header has non-zero padding")
		}
	}
	for i := 44; i < headerRegionsOffset; i++ {
		if data[i] != 0 {
			return Header{}, errors.New("model3 header has non-zero reserved bytes")
		}
	}
	h := Header{
		Version:       binary.LittleEndian.Uint32(data[8:12]),
		InputMode:     binary.LittleEndian.Uint32(data[12:16]),
		Stepping:      binary.LittleEndian.Uint32(data[36:40]),
		EncryptionKey: binary.LittleEndian.Uint32(data[40:44]),
		InitSysP1:     binary.LittleEndian.Uint32(data[16:20]),
		InitSysB1:     binary.LittleEndian.Uint32(data[20:24]),
		InitAdcLo:     binary.LittleEndian.Uint32(data[24:28]),
		InitAdcHi:     binary.LittleEndian.Uint32(data[28:32]),
		Regions:       make([]Region, count),
	}
	for i := range h.Regions {
		off := headerRegionsOffset + i*regionDescBytes
		h.Regions[i] = Region{
			BankBOffset:  binary.LittleEndian.Uint32(data[off : off+4]),
			ByteLen:      binary.LittleEndian.Uint32(data[off+4 : off+8]),
			MirrorOffset: binary.LittleEndian.Uint32(data[off+8 : off+12]),
			Flags:        binary.LittleEndian.Uint32(data[off+12 : off+16]),
		}
	}
	if err := validateHeader(h); err != nil {
		return Header{}, err
	}
	return h, nil
}

type span struct{ start, end uint64 }

func validateHeader(h Header) error {
	if h.Version != Version {
		return fmt.Errorf("unsupported model3 stream version %d", h.Version)
	}
	if h.InputMode > InputModeAnalogJoystick {
		return fmt.Errorf("unsupported model3 input mode %d", h.InputMode)
	}
	if h.Stepping != Stepping10 && h.Stepping != Stepping15 && h.Stepping != Stepping20 && h.Stepping != Stepping21 {
		return fmt.Errorf("unsupported model3 stepping %d", h.Stepping)
	}
	if len(h.Regions) == 0 || len(h.Regions) > MaxRegions {
		return fmt.Errorf("model3 region count %d out of range 1..%d", len(h.Regions), MaxRegions)
	}
	var used []span
	var totalPayload int64
	addSpan := func(base, size uint32) error {
		if base%4 != 0 {
			return fmt.Errorf("model3 Bank B offset 0x%08x is not 4-byte aligned", base)
		}
		end := uint64(base) + uint64(size)
		inLow := end <= MaxImageBytes
		inHi := base >= BankBVromHiOffset && end <= uint64(BankBVromHiOffset)+uint64(BankBVromSize)
		inDsb2Mpeg := base >= BankBDsb2MpegOffset && end <= uint64(BankBDsb2MpegOffset)+uint64(BankBDsb2MpegMaxSize)
		if !inLow && !inHi && !inDsb2Mpeg {
			return fmt.Errorf("model3 region [0x%08x..0x%08x) exceeds Bank B, upper VROM, or DSB2 MPEG window", base, end)
		}
		for _, s := range used {
			if uint64(base) < s.end && s.start < end {
				return fmt.Errorf("model3 Bank B regions overlap at 0x%08x", base)
			}
		}
		used = append(used, span{uint64(base), end})
		return nil
	}
	for i, r := range h.Regions {
		if r.Flags != 0 {
			return fmt.Errorf("model3 region %d has non-zero flags 0x%x", i, r.Flags)
		}
		if r.ByteLen == 0 || r.ByteLen%4 != 0 {
			return fmt.Errorf("model3 region %d length %d must be positive and 4-byte aligned", i, r.ByteLen)
		}
		if err := addSpan(r.BankBOffset, r.ByteLen); err != nil {
			return err
		}
		if r.MirrorOffset != 0 {
			if err := addSpan(r.MirrorOffset, r.ByteLen); err != nil {
				return err
			}
		}
		totalPayload += int64(r.ByteLen)
	}
	if HeaderSize+totalPayload > MaxImageBytes {
		return fmt.Errorf("model3 stream size %d exceeds %d", HeaderSize+totalPayload, MaxImageBytes)
	}
	return nil
}
