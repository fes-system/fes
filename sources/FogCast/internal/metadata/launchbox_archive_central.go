package metadata

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
)

func validLaunchBoxArchiveEnvelope(source io.ReaderAt, sourceSize int64) (int64, int64, uint64, bool) {
	const (
		localFileHeaderBytes       = 4
		endOfCentralDirectoryBytes = 22
		maximumCommentBytes        = 1<<16 - 1
	)
	if source == nil || sourceSize < endOfCentralDirectoryBytes {
		return 0, 0, 0, false
	}

	var localHeader [localFileHeaderBytes]byte
	if _, err := source.ReadAt(localHeader[:], 0); err != nil || !bytes.Equal(localHeader[:], []byte{'P', 'K', 3, 4}) {
		return 0, 0, 0, false
	}

	windowStart := sourceSize - int64(endOfCentralDirectoryBytes+maximumCommentBytes)
	if windowStart < 0 {
		windowStart = 0
	}
	window := make([]byte, int(sourceSize-windowStart))
	if _, err := source.ReadAt(window, windowStart); err != nil {
		return 0, 0, 0, false
	}
	for offset := len(window) - endOfCentralDirectoryBytes; offset >= 0; offset-- {
		if !bytes.Equal(window[offset:offset+4], []byte{'P', 'K', 5, 6}) {
			continue
		}
		commentLength := int64(binary.LittleEndian.Uint16(window[offset+20 : offset+22]))
		if commentLength != 0 || windowStart+int64(offset)+endOfCentralDirectoryBytes+commentLength != sourceSize {
			continue
		}
		eocdOffset := windowStart + int64(offset)
		centralDirectoryStart, centralDirectoryEnd, declaredMembers, ok := launchBoxArchiveCentralDirectoryStart(source, sourceSize, eocdOffset)
		if ok {
			return centralDirectoryStart, centralDirectoryEnd, declaredMembers, true
		}
	}
	return 0, 0, 0, false
}

func launchBoxArchiveCentralDirectoryStart(source io.ReaderAt, sourceSize, eocdOffset int64) (int64, int64, uint64, bool) {
	if source == nil || eocdOffset < 0 || eocdOffset+22 > sourceSize {
		return 0, 0, 0, false
	}
	var eocd [22]byte
	if _, err := source.ReadAt(eocd[:], eocdOffset); err != nil || !bytes.Equal(eocd[:4], []byte{'P', 'K', 5, 6}) {
		return 0, 0, 0, false
	}
	if binary.LittleEndian.Uint16(eocd[4:6]) != 0 || binary.LittleEndian.Uint16(eocd[6:8]) != 0 ||
		binary.LittleEndian.Uint16(eocd[20:22]) != 0 {
		return launchBoxArchiveZIP64CentralDirectoryStart(source, sourceSize, eocdOffset)
	}
	entriesThisDisk := binary.LittleEndian.Uint16(eocd[8:10])
	entriesTotal := binary.LittleEndian.Uint16(eocd[10:12])
	if entriesThisDisk != entriesTotal {
		return 0, 0, 0, false
	}
	directorySize := uint64(binary.LittleEndian.Uint32(eocd[12:16]))
	directoryStart := uint64(binary.LittleEndian.Uint32(eocd[16:20]))
	if directorySize == uint64(^uint32(0)) || directoryStart == uint64(^uint32(0)) ||
		binary.LittleEndian.Uint16(eocd[8:10]) == ^uint16(0) || binary.LittleEndian.Uint16(eocd[10:12]) == ^uint16(0) {
		return launchBoxArchiveZIP64CentralDirectoryStart(source, sourceSize, eocdOffset)
	}
	if directoryStart > uint64(sourceSize) || directorySize > uint64(sourceSize)-directoryStart || directoryStart+directorySize != uint64(eocdOffset) {
		return 0, 0, 0, false
	}
	return int64(directoryStart), eocdOffset, uint64(entriesTotal), true
}

func launchBoxArchiveZIP64CentralDirectoryStart(source io.ReaderAt, sourceSize, eocdOffset int64) (int64, int64, uint64, bool) {
	const (
		locatorBytes = 20
		endBytes     = 56
	)
	if eocdOffset < locatorBytes {
		return 0, 0, 0, false
	}
	var locator [locatorBytes]byte
	if _, err := source.ReadAt(locator[:], eocdOffset-locatorBytes); err != nil || !bytes.Equal(locator[:4], []byte{'P', 'K', 6, 7}) ||
		binary.LittleEndian.Uint32(locator[4:8]) != 0 || binary.LittleEndian.Uint32(locator[16:20]) != 1 {
		return 0, 0, 0, false
	}
	zip64Offset := binary.LittleEndian.Uint64(locator[8:16])
	if zip64Offset > uint64(sourceSize) || zip64Offset > uint64(^uint64(0)>>1) || uint64(sourceSize)-zip64Offset < 12 {
		return 0, 0, 0, false
	}
	var zip64 [endBytes]byte
	if _, err := source.ReadAt(zip64[:], int64(zip64Offset)); err != nil || !bytes.Equal(zip64[:4], []byte{'P', 'K', 6, 6}) {
		return 0, 0, 0, false
	}
	recordSize := binary.LittleEndian.Uint64(zip64[4:12])
	if recordSize < 44 || recordSize > uint64(sourceSize)-zip64Offset-12 || zip64Offset+12+recordSize != uint64(eocdOffset-locatorBytes) {
		return 0, 0, 0, false
	}
	if binary.LittleEndian.Uint32(zip64[16:20]) != 0 || binary.LittleEndian.Uint32(zip64[20:24]) != 0 {
		return 0, 0, 0, false
	}
	entriesThisDisk := binary.LittleEndian.Uint64(zip64[24:32])
	entriesTotal := binary.LittleEndian.Uint64(zip64[32:40])
	if entriesThisDisk != entriesTotal {
		return 0, 0, 0, false
	}
	directorySize := binary.LittleEndian.Uint64(zip64[40:48])
	directoryStart := binary.LittleEndian.Uint64(zip64[48:56])
	if directoryStart > uint64(sourceSize) || directorySize > uint64(sourceSize)-directoryStart || directoryStart+directorySize != zip64Offset {
		return 0, 0, 0, false
	}
	return int64(directoryStart), int64(zip64Offset), entriesTotal, true
}

type launchBoxArchiveCentralEntry struct {
	name              string
	flags             uint16
	method            uint16
	crc               uint32
	compressedSize    uint64
	uncompressedSize  uint64
	localHeaderOffset uint64
	zip64Sizes        bool
}

func launchBoxArchiveCentralDirectoryEntries(source io.ReaderAt, start, end int64, declaredMembers uint64) ([]launchBoxArchiveCentralEntry, bool) {
	const fixedHeaderBytes = 46
	if source == nil || start < 0 || end < start || declaredMembers == 0 || declaredMembers > launchBoxArchiveMaxMembers {
		return nil, false
	}
	entries := make([]launchBoxArchiveCentralEntry, int(declaredMembers))
	position := start
	var header [fixedHeaderBytes]byte
	for index := uint64(0); index < declaredMembers; index++ {
		if end-position < fixedHeaderBytes {
			return nil, false
		}
		if _, err := source.ReadAt(header[:], position); err != nil || !bytes.Equal(header[:4], []byte{'P', 'K', 1, 2}) {
			return nil, false
		}
		nameLength := uint64(binary.LittleEndian.Uint16(header[28:30]))
		extraLength := uint64(binary.LittleEndian.Uint16(header[30:32]))
		commentLength := uint64(binary.LittleEndian.Uint16(header[32:34]))
		recordBytes := uint64(fixedHeaderBytes) + nameLength + extraLength + commentLength
		if recordBytes > uint64(end-position) {
			return nil, false
		}
		if nameLength+extraLength+commentLength > uint64(^uint(0)>>1) {
			return nil, false
		}
		body := make([]byte, int(nameLength+extraLength+commentLength))
		if _, err := source.ReadAt(body, position+fixedHeaderBytes); err != nil {
			return nil, false
		}
		entry, ok := parseLaunchBoxArchiveCentralEntry(header[:], body)
		if !ok {
			return nil, false
		}
		entries[index] = entry
		position += int64(recordBytes)
	}
	if position != end {
		return nil, false
	}
	return entries, true
}

func parseLaunchBoxArchiveCentralEntry(header, body []byte) (launchBoxArchiveCentralEntry, bool) {
	const (
		fixedHeaderBytes = 46
		zip64ExtraID     = 0x0001
	)
	if len(header) != fixedHeaderBytes || len(body) < int(binary.LittleEndian.Uint16(header[28:30]))+
		int(binary.LittleEndian.Uint16(header[30:32]))+int(binary.LittleEndian.Uint16(header[32:34])) {
		return launchBoxArchiveCentralEntry{}, false
	}
	nameLength := int(binary.LittleEndian.Uint16(header[28:30]))
	extraLength := int(binary.LittleEndian.Uint16(header[30:32]))
	commentLength := int(binary.LittleEndian.Uint16(header[32:34]))
	if len(body) != nameLength+extraLength+commentLength {
		return launchBoxArchiveCentralEntry{}, false
	}
	entry := launchBoxArchiveCentralEntry{
		name:              string(body[:nameLength]),
		flags:             binary.LittleEndian.Uint16(header[8:10]),
		method:            binary.LittleEndian.Uint16(header[10:12]),
		crc:               binary.LittleEndian.Uint32(header[16:20]),
		compressedSize:    uint64(binary.LittleEndian.Uint32(header[20:24])),
		uncompressedSize:  uint64(binary.LittleEndian.Uint32(header[24:28])),
		localHeaderOffset: uint64(binary.LittleEndian.Uint32(header[42:46])),
	}
	diskNumber := uint32(binary.LittleEndian.Uint16(header[34:36]))
	needUncompressed, needCompressed := entry.uncompressedSize == uint64(^uint32(0)), entry.compressedSize == uint64(^uint32(0))
	needOffset, needDiskNumber := entry.localHeaderOffset == uint64(^uint32(0)), diskNumber == uint32(^uint16(0))
	entry.zip64Sizes = needUncompressed || needCompressed
	if needUncompressed || needCompressed || needOffset || needDiskNumber {
		extra := body[nameLength : nameLength+extraLength]
		found := false
		resolvedUncompressed, resolvedCompressed := !needUncompressed, !needCompressed
		resolvedOffset, resolvedDiskNumber := !needOffset, !needDiskNumber
		for len(extra) >= 4 {
			fieldID := binary.LittleEndian.Uint16(extra[:2])
			fieldLength := int(binary.LittleEndian.Uint16(extra[2:4]))
			extra = extra[4:]
			if fieldLength > len(extra) {
				return launchBoxArchiveCentralEntry{}, false
			}
			field := extra[:fieldLength]
			extra = extra[fieldLength:]
			if fieldID != zip64ExtraID {
				continue
			}
			if found {
				return launchBoxArchiveCentralEntry{}, false
			}
			found = true
			read := 0
			readUint64 := func() (uint64, bool) {
				if len(field)-read < 8 {
					return 0, false
				}
				value := binary.LittleEndian.Uint64(field[read : read+8])
				read += 8
				return value, true
			}
			if needUncompressed {
				value, ok := readUint64()
				if !ok {
					return launchBoxArchiveCentralEntry{}, false
				}
				entry.uncompressedSize = value
				resolvedUncompressed = true
			}
			if needCompressed {
				value, ok := readUint64()
				if !ok {
					return launchBoxArchiveCentralEntry{}, false
				}
				entry.compressedSize = value
				resolvedCompressed = true
			}
			if needOffset {
				value, ok := readUint64()
				if !ok {
					return launchBoxArchiveCentralEntry{}, false
				}
				entry.localHeaderOffset = value
				resolvedOffset = true
			}
			if needDiskNumber {
				if len(field)-read < 4 {
					return launchBoxArchiveCentralEntry{}, false
				}
				diskNumber = binary.LittleEndian.Uint32(field[read : read+4])
				read += 4
				resolvedDiskNumber = true
			}
		}
		if !found || !resolvedUncompressed || !resolvedCompressed || !resolvedOffset || !resolvedDiskNumber {
			return launchBoxArchiveCentralEntry{}, false
		}
	}
	if diskNumber != 0 {
		return launchBoxArchiveCentralEntry{}, false
	}
	return entry, true
}

func validLaunchBoxArchiveCentralEntry(entry launchBoxArchiveCentralEntry, member *zip.File) bool {
	return member != nil && entry.name == member.Name && entry.flags == member.Flags && entry.method == member.Method &&
		entry.crc == member.CRC32 && entry.compressedSize == member.CompressedSize64 && entry.uncompressedSize == member.UncompressedSize64
}
