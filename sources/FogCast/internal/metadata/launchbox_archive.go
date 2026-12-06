package metadata

import (
	"archive/zip"
	"errors"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	launchBoxArchiveMaxCompressedBytes  uint64 = 256 << 20
	launchBoxArchiveMaxMembers                 = 8
	launchBoxArchiveMaxExpandedBytes    uint64 = 1 << 30
	launchBoxArchiveMaxMemberBytes      uint64 = 768 << 20
	launchBoxArchiveMaxCompressionRatio uint64 = 32
	launchBoxArchiveMaxMemberNameBytes         = 64
	launchBoxArchiveMaxMemberNameRunes         = 64
)

// launchBoxArchive is the admitted central directory plus the only streaming
// seam needed by the XML reader. No member stream is opened while the archive
// is being admitted.
type launchBoxArchive struct {
	members map[string]*zip.File
}

// openLaunchBoxArchive parses and admits a LaunchBox snapshot's central
// directory. It validates every entry before returning an object that can open
// a member stream.
func openLaunchBoxArchive(source io.ReaderAt, sourceSize int64) (*launchBoxArchive, error) {
	if source == nil || sourceSize < 0 || uint64(sourceSize) > launchBoxArchiveMaxCompressedBytes {
		return nil, launchBoxArchiveInvalid()
	}
	centralDirectoryStart, centralDirectoryEnd, declaredMembers, ok := validLaunchBoxArchiveEnvelope(source, sourceSize)
	if !ok || declaredMembers == 0 || declaredMembers > launchBoxArchiveMaxMembers {
		return nil, launchBoxArchiveInvalid()
	}
	centralEntries, ok := launchBoxArchiveCentralDirectoryEntries(source, centralDirectoryStart, centralDirectoryEnd, declaredMembers)
	if !ok {
		return nil, launchBoxArchiveInvalid()
	}

	reader, err := zip.NewReader(source, sourceSize)
	if err != nil || len(reader.File) != int(declaredMembers) {
		return nil, launchBoxArchiveInvalid()
	}
	if !validLaunchBoxArchiveLocalRecords(source, sourceSize, centralDirectoryStart, centralEntries, reader.File) {
		return nil, launchBoxArchiveInvalid()
	}

	seen := make(map[string]struct{}, len(reader.File))
	members := make(map[string]*zip.File, 2)
	var compressedTotal, expandedTotal uint64
	for _, member := range reader.File {
		if member == nil || !validLaunchBoxArchiveMemberName(member.Name) {
			return nil, launchBoxArchiveInvalid()
		}
		if _, exists := seen[member.Name]; exists {
			return nil, launchBoxArchiveInvalid()
		}
		seen[member.Name] = struct{}{}
		if member.Flags&1 != 0 { // general-purpose bit 0: encrypted
			return nil, launchBoxArchiveInvalid()
		}
		switch member.Method {
		case zip.Store, zip.Deflate:
		default:
			return nil, launchBoxArchiveInvalid()
		}
		mode := member.FileInfo().Mode()
		// ModeType includes ModeSymlink. Keep the explicit symlink check as a
		// defense against callers or future archive/zip mode interpretation
		// changes: every non-regular type is rejected before any Open call.
		if mode&os.ModeType != 0 || mode&os.ModeSymlink != 0 || !mode.IsRegular() {
			return nil, launchBoxArchiveInvalid()
		}

		compressed, expanded := member.CompressedSize64, member.UncompressedSize64
		if !validLaunchBoxArchiveMemberSizes(compressed, expanded) {
			return nil, launchBoxArchiveInvalid()
		}
		var ok bool
		compressedTotal, ok = checkedLaunchBoxArchiveAdd(compressedTotal, compressed)
		if !ok || compressedTotal > launchBoxArchiveMaxCompressedBytes {
			return nil, launchBoxArchiveInvalid()
		}
		expandedTotal, ok = checkedLaunchBoxArchiveAdd(expandedTotal, expanded)
		if !ok || expandedTotal > launchBoxArchiveMaxExpandedBytes {
			return nil, launchBoxArchiveInvalid()
		}
		if validLaunchBoxArchiveRequiredMemberName(member.Name) {
			members[member.Name] = member
		}
	}

	if _, ok := members["Metadata.xml"]; !ok {
		return nil, launchBoxArchiveInvalid()
	}
	if _, ok := members["Platforms.xml"]; !ok {
		return nil, launchBoxArchiveInvalid()
	}
	if !validLaunchBoxArchiveRatio(expandedTotal, compressedTotal) {
		return nil, launchBoxArchiveInvalid()
	}
	return &launchBoxArchive{members: members}, nil
}

// OpenMember is the intentionally narrow archive-to-parser seam. Admission is
// complete before this method can be called; CRC, decompression, and truncation
// errors are returned by the standard library while the caller consumes the
// stream.
func (a *launchBoxArchive) OpenMember(name string) (io.ReadCloser, error) {
	if a == nil || !validLaunchBoxArchiveRequiredMemberName(name) {
		return nil, launchBoxArchiveInvalid()
	}
	member, ok := a.members[name]
	if !ok {
		return nil, launchBoxArchiveInvalid()
	}
	stream, err := member.Open()
	if err != nil {
		return nil, launchBoxArchiveInvalid()
	}
	return &launchBoxArchiveMemberReader{stream: stream, checksum: crc32.NewIEEE(), expectedCRC: member.CRC32}, nil
}

type launchBoxArchiveMemberReader struct {
	stream      io.ReadCloser
	checksum    hash.Hash32
	expectedCRC uint32
}

func (r *launchBoxArchiveMemberReader) Read(dst []byte) (int, error) {
	n, err := r.stream.Read(dst)
	if n > 0 {
		_, _ = r.checksum.Write(dst[:n])
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return n, launchBoxArchiveInvalid()
	}
	if errors.Is(err, io.EOF) && r.checksum.Sum32() != r.expectedCRC {
		return n, launchBoxArchiveInvalid()
	}
	return n, err
}

func (r *launchBoxArchiveMemberReader) Close() error {
	if err := r.stream.Close(); err != nil {
		return launchBoxArchiveInvalid()
	}
	return nil
}

func validLaunchBoxArchiveMemberName(name string) bool {
	if name == "" || !utf8.ValidString(name) ||
		len(name) > launchBoxArchiveMaxMemberNameBytes ||
		utf8.RuneCountInString(name) > launchBoxArchiveMaxMemberNameRunes ||
		filepath.IsAbs(name) || strings.ContainsAny(name, `/\\`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	switch name {
	case "Metadata.xml", "Platforms.xml", "Mame.xml", "Files.xml":
		return true
	default:
		return false
	}
}

func validLaunchBoxArchiveRequiredMemberName(name string) bool {
	switch name {
	case "Metadata.xml", "Platforms.xml":
		return true
	default:
		return false
	}
}

func validLaunchBoxArchiveMemberSizes(compressed, expanded uint64) bool {
	if compressed > launchBoxArchiveMaxCompressedBytes || expanded > launchBoxArchiveMaxMemberBytes {
		return false
	}
	return validLaunchBoxArchiveRatio(expanded, compressed)
}

// validLaunchBoxArchiveRatio implements expanded <= 32*compressed without
// multiplying. It therefore remains correct at uint64 boundaries and accepts
// the exact inclusive boundary.
func validLaunchBoxArchiveRatio(expanded, compressed uint64) bool {
	if expanded == 0 {
		return true
	}
	if compressed == 0 {
		return false
	}
	quotient, remainder := expanded/compressed, expanded%compressed
	return quotient < launchBoxArchiveMaxCompressionRatio ||
		quotient == launchBoxArchiveMaxCompressionRatio && remainder == 0
}

func checkedLaunchBoxArchiveAdd(left, right uint64) (uint64, bool) {
	if right > ^uint64(0)-left {
		return 0, false
	}
	return left + right, true
}

func launchBoxArchiveInvalid() error {
	return newOpError(ErrInvalidResponse, errors.New("LaunchBox archive admission failed"))
}
