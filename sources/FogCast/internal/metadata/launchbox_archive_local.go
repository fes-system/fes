package metadata

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"sort"
)

type launchBoxArchiveLocalRecord struct {
	start     uint64
	end       uint64
	bodyStart uint64
}

func validLaunchBoxArchiveLocalRecords(source io.ReaderAt, sourceSize, centralDirectoryStart int64, entries []launchBoxArchiveCentralEntry, members []*zip.File) bool {
	if source == nil || sourceSize < 0 || centralDirectoryStart < 0 || centralDirectoryStart > sourceSize || len(entries) == 0 || len(entries) != len(members) {
		return false
	}
	ordered := make([]int, len(entries))
	for index := range ordered {
		ordered[index] = index
	}
	sort.Slice(ordered, func(left, right int) bool {
		leftOffset := entries[ordered[left]].localHeaderOffset
		rightOffset := entries[ordered[right]].localHeaderOffset
		if leftOffset == rightOffset {
			return ordered[left] < ordered[right]
		}
		return leftOffset < rightOffset
	})
	records := make([]launchBoxArchiveLocalRecord, len(entries))
	for orderIndex, index := range ordered {
		entry := entries[index]
		if !validLaunchBoxArchiveCentralEntry(entry, members[index]) {
			return false
		}
		recordBoundary := uint64(centralDirectoryStart)
		if orderIndex+1 < len(ordered) {
			recordBoundary = entries[ordered[orderIndex+1]].localHeaderOffset
		}
		record, ok := launchBoxArchiveLocalRecordAt(source, sourceSize, centralDirectoryStart, recordBoundary, entry, members[index])
		if !ok {
			return false
		}
		records[index] = record
	}
	sort.Slice(records, func(left, right int) bool {
		return records[left].start < records[right].start
	})
	if records[0].start != 0 {
		return false
	}
	for _, record := range records {
		if launchBoxArchiveContainsLocalHeader(source, sourceSize, record.bodyStart, record.end) {
			return false
		}
	}
	for index := 1; index < len(records); index++ {
		if records[index].start < records[index-1].end {
			return false
		}
		if launchBoxArchiveContainsLocalHeader(source, sourceSize, records[index-1].end, records[index].start) {
			return false
		}
	}
	return !launchBoxArchiveContainsLocalHeader(source, sourceSize, records[len(records)-1].end, uint64(centralDirectoryStart))
}

func launchBoxArchiveContainsLocalHeader(source io.ReaderAt, sourceSize int64, start, end uint64) bool {
	const (
		scanChunkBytes        = 64 << 10
		localHeaderFixedBytes = 30
	)
	if source == nil || sourceSize < 0 || start >= end || end > uint64(sourceSize) || end > uint64(^uint64(0)>>1) {
		return false
	}
	buffer := make([]byte, scanChunkBytes+3)
	for offset := start; offset < end; offset += scanChunkBytes - 3 {
		readBytes := uint64(scanChunkBytes + 3)
		if remaining := end - offset; remaining < readBytes {
			readBytes = remaining
		}
		if readBytes < 4 {
			break
		}
		if _, err := source.ReadAt(buffer[:int(readBytes)], int64(offset)); err != nil {
			return true
		}
		for index := bytes.Index(buffer[:int(readBytes)], []byte{'P', 'K', 3, 4}); index >= 0; {
			candidate := offset + uint64(index)
			if candidate >= end {
				break
			}
			if candidate > uint64(^uint64(0)>>1)-localHeaderFixedBytes || candidate+localHeaderFixedBytes > uint64(sourceSize) {
				return true
			}
			var header [localHeaderFixedBytes]byte
			if _, err := source.ReadAt(header[:], int64(candidate)); err != nil {
				return true
			}
			nameLength := uint64(binary.LittleEndian.Uint16(header[26:28]))
			nameStart, ok := checkedLaunchBoxArchiveAdd(candidate, localHeaderFixedBytes)
			if !ok {
				return true
			}
			nameEnd, ok := checkedLaunchBoxArchiveAdd(nameStart, nameLength)
			if !ok || nameEnd > uint64(sourceSize) {
				return true
			}
			name := make([]byte, int(nameLength))
			if _, err := source.ReadAt(name, int64(nameStart)); err != nil {
				return true
			}
			if validLaunchBoxArchiveMemberName(string(name)) {
				return true
			}
			next := index + 1
			if next >= int(readBytes) {
				break
			}
			nextIndex := bytes.Index(buffer[next:int(readBytes)], []byte{'P', 'K', 3, 4})
			if nextIndex < 0 {
				break
			}
			index = next + nextIndex
		}
	}
	return false
}

func launchBoxArchiveLocalRecordAt(source io.ReaderAt, sourceSize, centralDirectoryStart int64, recordBoundary uint64, entry launchBoxArchiveCentralEntry, member *zip.File) (launchBoxArchiveLocalRecord, bool) {
	const localHeaderFixedBytes = 30
	if source == nil || member == nil || sourceSize < 0 || centralDirectoryStart < 0 || centralDirectoryStart > sourceSize ||
		entry.localHeaderOffset > uint64(^uint64(0)>>1) {
		return launchBoxArchiveLocalRecord{}, false
	}
	start := entry.localHeaderOffset
	centralLimit := uint64(centralDirectoryStart)
	sourceLimit := uint64(sourceSize)
	if recordBoundary > centralLimit || recordBoundary > sourceLimit || recordBoundary <= start ||
		start >= centralLimit || uint64(localHeaderFixedBytes) > centralLimit-start || uint64(localHeaderFixedBytes) > sourceLimit-start {
		return launchBoxArchiveLocalRecord{}, false
	}

	var header [localHeaderFixedBytes]byte
	if _, err := source.ReadAt(header[:], int64(start)); err != nil || !bytes.Equal(header[:4], []byte{'P', 'K', 3, 4}) {
		return launchBoxArchiveLocalRecord{}, false
	}
	nameLength := uint64(binary.LittleEndian.Uint16(header[26:28]))
	extraLength := uint64(binary.LittleEndian.Uint16(header[28:30]))
	bodyOffset, ok := checkedLaunchBoxArchiveAdd(start, uint64(localHeaderFixedBytes))
	if !ok {
		return launchBoxArchiveLocalRecord{}, false
	}
	bodyOffset, ok = checkedLaunchBoxArchiveAdd(bodyOffset, nameLength)
	if !ok {
		return launchBoxArchiveLocalRecord{}, false
	}
	bodyOffset, ok = checkedLaunchBoxArchiveAdd(bodyOffset, extraLength)
	if !ok || bodyOffset > centralLimit || bodyOffset > sourceLimit {
		return launchBoxArchiveLocalRecord{}, false
	}
	name := make([]byte, int(nameLength))
	if _, err := source.ReadAt(name, int64(start+uint64(localHeaderFixedBytes))); err != nil || !bytes.Equal(name, []byte(entry.name)) {
		return launchBoxArchiveLocalRecord{}, false
	}
	extra := make([]byte, int(extraLength))
	if _, err := source.ReadAt(extra, int64(start+uint64(localHeaderFixedBytes)+nameLength)); err != nil {
		return launchBoxArchiveLocalRecord{}, false
	}
	localFlags := binary.LittleEndian.Uint16(header[6:8])
	localMethod := binary.LittleEndian.Uint16(header[8:10])
	if localFlags != entry.flags || localMethod != entry.method {
		return launchBoxArchiveLocalRecord{}, false
	}
	localCompressed, localExpanded, ok := resolveLaunchBoxArchiveLocalSizes(extra, binary.LittleEndian.Uint32(header[18:22]), binary.LittleEndian.Uint32(header[22:26]))
	if !ok {
		return launchBoxArchiveLocalRecord{}, false
	}
	localCRC := binary.LittleEndian.Uint32(header[14:18])
	if localFlags&8 == 0 {
		if localCompressed != entry.compressedSize || localExpanded != entry.uncompressedSize || localCRC != entry.crc {
			return launchBoxArchiveLocalRecord{}, false
		}
	} else if !((localCompressed == 0 && localExpanded == 0 && localCRC == 0) ||
		(localCompressed == entry.compressedSize && localExpanded == entry.uncompressedSize && localCRC == entry.crc)) {
		return launchBoxArchiveLocalRecord{}, false
	}

	dataEnd, ok := checkedLaunchBoxArchiveAdd(bodyOffset, entry.compressedSize)
	if !ok || dataEnd > centralLimit || dataEnd > sourceLimit {
		return launchBoxArchiveLocalRecord{}, false
	}
	end := dataEnd
	if localFlags&8 != 0 {
		descriptorBytes, ok := launchBoxArchiveDataDescriptorBytesAtBoundary(source, sourceSize, centralDirectoryStart, dataEnd, recordBoundary, entry)
		if !ok {
			return launchBoxArchiveLocalRecord{}, false
		}
		end, ok = checkedLaunchBoxArchiveAdd(dataEnd, descriptorBytes)
		if !ok || end > centralLimit || end > sourceLimit {
			return launchBoxArchiveLocalRecord{}, false
		}
	}
	if end != recordBoundary {
		return launchBoxArchiveLocalRecord{}, false
	}
	memberBodyOffset, err := member.DataOffset()
	if err != nil || memberBodyOffset < 0 || uint64(memberBodyOffset) != bodyOffset {
		return launchBoxArchiveLocalRecord{}, false
	}
	return launchBoxArchiveLocalRecord{start: start, end: end, bodyStart: bodyOffset}, true
}

func resolveLaunchBoxArchiveLocalSizes(extra []byte, compressedRaw, expandedRaw uint32) (uint64, uint64, bool) {
	compressed, expanded := uint64(compressedRaw), uint64(expandedRaw)
	needCompressed, needExpanded := compressedRaw == ^uint32(0), expandedRaw == ^uint32(0)
	if !needCompressed && !needExpanded {
		return compressed, expanded, true
	}
	for len(extra) >= 4 {
		fieldID := binary.LittleEndian.Uint16(extra[:2])
		fieldLength := int(binary.LittleEndian.Uint16(extra[2:4]))
		extra = extra[4:]
		if fieldLength > len(extra) {
			return 0, 0, false
		}
		field := extra[:fieldLength]
		extra = extra[fieldLength:]
		if fieldID != 0x0001 {
			continue
		}
		read := 0
		if needExpanded {
			if len(field)-read < 8 {
				return 0, 0, false
			}
			expanded = binary.LittleEndian.Uint64(field[read : read+8])
			read += 8
		}
		if needCompressed {
			if len(field)-read < 8 {
				return 0, 0, false
			}
			compressed = binary.LittleEndian.Uint64(field[read : read+8])
			read += 8
		}
		return compressed, expanded, true
	}
	return 0, 0, false
}

func launchBoxArchiveDataDescriptorBytes(source io.ReaderAt, sourceSize, centralDirectoryStart int64, dataEnd uint64, entry launchBoxArchiveCentralEntry) (uint64, bool) {
	if centralDirectoryStart < 0 {
		return 0, false
	}
	return launchBoxArchiveDataDescriptorBytesAtBoundary(source, sourceSize, centralDirectoryStart, dataEnd, uint64(centralDirectoryStart), entry)
}

func launchBoxArchiveDataDescriptorBytesAtBoundary(source io.ReaderAt, sourceSize, centralDirectoryStart int64, dataEnd, recordBoundary uint64, entry launchBoxArchiveCentralEntry) (uint64, bool) {
	if source == nil || sourceSize < 0 || centralDirectoryStart < 0 || centralDirectoryStart > sourceSize || dataEnd > uint64(centralDirectoryStart) || dataEnd > uint64(sourceSize) {
		return 0, false
	}
	const (
		crcBytes          = 4
		size32Bytes       = 4
		size64Bytes       = 8
		signatureBytes    = 4
		descriptor32Bytes = crcBytes + size32Bytes + size32Bytes
		descriptor64Bytes = crcBytes + size64Bytes + size64Bytes
		signature         = uint32(0x08074b50)
	)
	payloadBytes := uint64(descriptor32Bytes)
	if entry.zip64Sizes {
		payloadBytes = descriptor64Bytes
	}
	if recordBoundary > uint64(centralDirectoryStart) || recordBoundary > uint64(sourceSize) || recordBoundary <= dataEnd {
		return 0, false
	}
	if dataEnd > uint64(^uint64(0)>>1) || recordBoundary-dataEnd < payloadBytes {
		return 0, false
	}
	availableBytes := recordBoundary - dataEnd
	if availableBytes != payloadBytes && availableBytes != payloadBytes+signatureBytes {
		return 0, false
	}
	if payloadBytes > uint64(^uint(0)>>1) {
		return 0, false
	}
	descriptorMatchesEntry := func(payload []byte) bool {
		if binary.LittleEndian.Uint32(payload[:crcBytes]) != entry.crc {
			return false
		}
		var compressed, expanded uint64
		if entry.zip64Sizes {
			compressed = binary.LittleEndian.Uint64(payload[crcBytes : crcBytes+size64Bytes])
			expanded = binary.LittleEndian.Uint64(payload[crcBytes+size64Bytes : crcBytes+size64Bytes+size64Bytes])
		} else {
			compressed = uint64(binary.LittleEndian.Uint32(payload[crcBytes : crcBytes+size32Bytes]))
			expanded = uint64(binary.LittleEndian.Uint32(payload[crcBytes+size32Bytes : crcBytes+size32Bytes+size32Bytes]))
		}
		return compressed == entry.compressedSize && expanded == entry.uncompressedSize
	}

	if availableBytes == payloadBytes {
		payload := make([]byte, int(payloadBytes))
		if _, err := source.ReadAt(payload, int64(dataEnd)); err != nil || !descriptorMatchesEntry(payload) {
			return 0, false
		}
		return payloadBytes, true
	}
	var prefix [signatureBytes]byte
	if _, err := source.ReadAt(prefix[:], int64(dataEnd)); err != nil || binary.LittleEndian.Uint32(prefix[:]) != signature {
		return 0, false
	}
	readOffset, ok := checkedLaunchBoxArchiveAdd(dataEnd, signatureBytes)
	if !ok || readOffset > uint64(^uint64(0)>>1) {
		return 0, false
	}
	payload := make([]byte, int(payloadBytes))
	if _, err := source.ReadAt(payload, int64(readOffset)); err != nil {
		return 0, false
	}
	if descriptorMatchesEntry(payload) {
		return payloadBytes + signatureBytes, true
	}
	return 0, false
}
