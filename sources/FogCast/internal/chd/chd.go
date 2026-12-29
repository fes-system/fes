package chd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	// HeaderV5Bytes is the size of a CHD v5 file header.
	HeaderV5Bytes = 124
	// MaxHunkBytes bounds the hunk buffer allocated for any CD CHD.
	MaxHunkBytes = 1 << 20
	metaMaxCount = 256
	hunkCacheCap = 4
)

// TrackType identifies the CD-ROM track data format stored in a CHD.
type TrackType int

const (
	TrackUnknown TrackType = iota
	TrackMode1
	TrackMode1Raw
	TrackMode2
	TrackMode2Form1
	TrackMode2Form2
	TrackMode2FormMix
	TrackMode2Raw
	TrackAudio
)

// Track describes a CHT2/CHTR CD or CHGD GD-ROM track. On a GD-ROM, Frames
// includes Pad: the next track starts Frames LBAs later, but only Frames-Pad
// sectors belong to this track. CHD alignment is separate from both.
type Track struct {
	Number       int
	Type         TrackType
	SubType      string
	Frames       int64
	Pad          int64
	Pregap       int64
	Postgap      int64
	PregapInFile bool
	CHDStart     int64 // First padded CHD frame of this track.
	PaddedFrames int64 // Frames rounded up to TrackPadding.
}

// cacheEntry is a decoded hunk, or one being decoded until done closes.
type cacheEntry struct {
	hunk int
	done chan struct{}
	data []byte
	err  error
}

// CD provides random-access sector reading over a standalone CD or GD-ROM CHD.
type CD struct {
	r            io.ReaderAt
	fileSize     int64
	logicalBytes uint64
	hunkBytes    uint32
	framesPerHk  int
	codecs       [4]uint32
	compressed   bool
	entries      []mapEntry
	tracks       []Track

	decoders chan struct{} // One slot per hunk decoded at a time.

	mu    sync.Mutex
	cache []*cacheEntry // Oldest first.
}

// OpenCD validates a standalone CHD v5 CD image, parses its metadata and hunk
// map, and returns a reader ready to serve sectors. maxFrames limits the
// total logical CD frames when greater than zero.
func OpenCD(r io.ReaderAt, fileSize int64, maxFrames int64) (*CD, error) {
	return openDisc(r, fileSize, maxFrames, false)
}

// OpenGD opens a standalone v5 GD-ROM CHD with CHGD metadata. The caller
// validates the Dreamcast density areas. maxFrames includes CHD alignment.
func OpenGD(r io.ReaderAt, fileSize, maxFrames int64) (*CD, error) {
	return openDisc(r, fileSize, maxFrames, true)
}

func openDisc(r io.ReaderAt, fileSize, maxFrames int64, gd bool) (*CD, error) {
	if r == nil {
		return nil, errors.New("chd: nil reader")
	}
	if fileSize < HeaderV5Bytes {
		return nil, errors.New("chd: file is smaller than a v5 header")
	}
	var hdr [HeaderV5Bytes]byte
	if _, err := r.ReadAt(hdr[:], 0); err != nil {
		return nil, fmt.Errorf("chd: read header: %w", err)
	}
	if string(hdr[0:8]) != "MComprHD" ||
		binary.BigEndian.Uint32(hdr[8:12]) != HeaderV5Bytes ||
		binary.BigEndian.Uint32(hdr[12:16]) != 5 ||
		binary.BigEndian.Uint32(hdr[60:64]) != FrameBytes {
		return nil, errors.New("chd: expected a standalone version 5 CD CHD")
	}
	var noParent [20]byte
	if [20]byte(hdr[104:124]) != noParent {
		return nil, errors.New("chd: parent-dependent CHDs are unsupported")
	}
	var codecs [4]uint32
	compressed := false
	for i := range 4 {
		codecs[i] = binary.BigEndian.Uint32(hdr[16+i*4 : 20+i*4])
		if codecs[i] != codecNone {
			compressed = true
			if !isSupportedCodec(codecs[i]) {
				return nil, fmt.Errorf("chd: unsupported codec %q", codecString(codecs[i]))
			}
		}
	}
	logicalBytes := binary.BigEndian.Uint64(hdr[32:40])
	mapOffset := binary.BigEndian.Uint64(hdr[40:48])
	metaOffset := binary.BigEndian.Uint64(hdr[48:56])
	hunkBytes := binary.BigEndian.Uint32(hdr[56:60])

	if logicalBytes == 0 || logicalBytes%FrameBytes != 0 ||
		hunkBytes == 0 || hunkBytes%FrameBytes != 0 || hunkBytes > MaxHunkBytes {
		return nil, errors.New("chd: invalid CD disc geometry")
	}
	if mapOffset < HeaderV5Bytes {
		return nil, errors.New("chd: missing or invalid hunk map offset")
	}
	totalFrames := logicalBytes / FrameBytes
	if maxFrames > 0 && totalFrames > uint64(maxFrames) {
		return nil, fmt.Errorf("chd: disc length %d frames exceeds limit %d", totalFrames, maxFrames)
	}

	tracks, err := readCDMetadata(r, fileSize, metaOffset, int64(totalFrames), gd)
	if err != nil {
		return nil, err
	}
	totalHunks := int((logicalBytes-1)/uint64(hunkBytes) + 1)
	var entries []mapEntry
	if compressed {
		entries, err = parseCompressedMap(r, mapOffset, fileSize, totalHunks, hunkBytes)
	} else {
		entries, err = parseUncompressedMap(r, mapOffset, fileSize, totalHunks, hunkBytes)
	}
	if err != nil {
		return nil, err
	}
	return &CD{
		r:            r,
		fileSize:     fileSize,
		logicalBytes: logicalBytes,
		hunkBytes:    hunkBytes,
		framesPerHk:  int(hunkBytes / FrameBytes),
		codecs:       codecs,
		compressed:   compressed,
		entries:      entries,
		tracks:       tracks,
		// One CPU core stays free for the menu and the running core.
		decoders: make(chan struct{}, max(1, runtime.GOMAXPROCS(0)-1)),
	}, nil
}

// Tracks returns a copy of the parsed CD track table.
func (cd *CD) Tracks() []Track {
	out := make([]Track, len(cd.tracks))
	copy(out, cd.tracks)
	return out
}

func parseTrackType(s string) (TrackType, error) {
	switch s {
	case "MODE1":
		return TrackMode1, nil
	case "MODE1_RAW":
		return TrackMode1Raw, nil
	case "MODE2":
		return TrackMode2, nil
	case "MODE2_FORM1":
		return TrackMode2Form1, nil
	case "MODE2_FORM2":
		return TrackMode2Form2, nil
	case "MODE2_FORM_MIX":
		return TrackMode2FormMix, nil
	case "MODE2_RAW":
		return TrackMode2Raw, nil
	case "AUDIO":
		return TrackAudio, nil
	default:
		return TrackUnknown, fmt.Errorf("chd: unsupported track type %q", s)
	}
}

func parseTrackMeta(payload []byte, tag string) (Track, error) {
	text := strings.TrimSpace(string(bytes.TrimRight(payload, "\x00")))
	fields := make(map[string]string)
	for _, tok := range strings.Fields(text) {
		k, v, ok := strings.Cut(tok, ":")
		if !ok {
			return Track{}, fmt.Errorf("chd: malformed track metadata token %q", tok)
		}
		if _, exists := fields[k]; exists {
			return Track{}, fmt.Errorf("chd: duplicate track metadata field %q", k)
		}
		fields[k] = v
	}
	num, err := strconv.Atoi(fields["TRACK"])
	if err != nil || num <= 0 || num > 99 {
		return Track{}, fmt.Errorf("chd: invalid track number %q", fields["TRACK"])
	}
	tt, err := parseTrackType(fields["TYPE"])
	if err != nil {
		return Track{}, err
	}
	frames, err := strconv.ParseInt(fields["FRAMES"], 10, 64)
	if err != nil || frames <= 0 {
		return Track{}, fmt.Errorf("chd: invalid frame count %q", fields["FRAMES"])
	}
	t := Track{
		Number:  num,
		Type:    tt,
		SubType: fields["SUBTYPE"],
		Frames:  frames,
	}
	switch tag {
	case "CHGD":
		if (tt != TrackMode1Raw && tt != TrackAudio) || t.SubType != "NONE" ||
			fields["PREGAP"] != "0" || fields["POSTGAP"] != "0" || fields["PGSUB"] != "NONE" {
			return Track{}, fmt.Errorf("chd: unsupported GD-ROM track %d format or gap", num)
		}
		pad, err := strconv.ParseInt(fields["PAD"], 10, 64)
		if err != nil || pad < 0 || pad >= frames {
			return Track{}, fmt.Errorf("chd: invalid GD-ROM padding %q", fields["PAD"])
		}
		t.Pad = pad
	case "CHT2":
		if raw := fields["PREGAP"]; raw != "" {
			pg, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || pg < 0 || pg > frames {
				return Track{}, fmt.Errorf("chd: invalid pregap %q", raw)
			}
			t.Pregap = pg
		}
		if raw := fields["POSTGAP"]; raw != "" {
			pg, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || pg < 0 {
				return Track{}, fmt.Errorf("chd: invalid postgap %q", raw)
			}
			t.Postgap = pg
		}
		t.PregapInFile = strings.HasPrefix(fields["PGTYPE"], "V")
	}
	return t, nil
}

func readCDMetadata(r io.ReaderAt, fileSize int64, metaOffset uint64, totalFrames int64, gd bool) ([]Track, error) {
	if metaOffset == 0 {
		return nil, errors.New("chd: missing CD track metadata")
	}
	visited := make(map[uint64]bool)
	var tracks, v1Tracks []Track
	off := metaOffset
	for off != 0 {
		if len(visited) >= metaMaxCount || visited[off] {
			return nil, errors.New("chd: metadata chain loop or limit exceeded")
		}
		visited[off] = true
		if off > uint64(fileSize) || 16 > uint64(fileSize)-off {
			return nil, errors.New("chd: truncated metadata header")
		}
		var mhdr [16]byte
		if _, err := r.ReadAt(mhdr[:], int64(off)); err != nil {
			return nil, fmt.Errorf("chd: read metadata header: %w", err)
		}
		tag := string(mhdr[0:4])
		length := uint64(mhdr[5])<<16 | uint64(mhdr[6])<<8 | uint64(mhdr[7])
		next := binary.BigEndian.Uint64(mhdr[8:16])
		if length > 4096 || off+16 > uint64(fileSize) || length > uint64(fileSize)-(off+16) {
			return nil, errors.New("chd: invalid or truncated metadata entry")
		}
		// The older CHGT tag has different audio byte order. Never mix
		// GD-ROM and ordinary CD tables or guess a layout from the filename.
		switch tag {
		case "CHGT", "CHCD":
			return nil, fmt.Errorf("chd: legacy %s track metadata is unsupported", tag)
		case "CHT2", "CHTR", "CHGD":
			if (tag == "CHGD") != gd {
				return nil, fmt.Errorf("chd: unexpected %s track metadata for this disc type", tag)
			}
			body := make([]byte, length)
			if _, err := r.ReadAt(body, int64(off+16)); err != nil {
				return nil, fmt.Errorf("chd: read metadata body: %w", err)
			}
			track, err := parseTrackMeta(body, tag)
			if err != nil {
				return nil, err
			}
			if tag == "CHTR" {
				v1Tracks = append(v1Tracks, track)
			} else {
				tracks = append(tracks, track)
			}
		}
		off = next
	}
	if len(tracks) == 0 {
		tracks = v1Tracks
	}
	if len(tracks) == 0 {
		return nil, errors.New("chd: no CD track metadata found")
	}
	var chdPos int64
	for i := range tracks {
		if tracks[i].Number != i+1 {
			return nil, fmt.Errorf("chd: track numbers out of sequence at %d", tracks[i].Number)
		}
		// Bound the untrusted count before rounding. totalFrames is the
		// header's byte length divided by FrameBytes, so alignment fits.
		t := &tracks[i]
		if t.Frames > totalFrames-chdPos {
			return nil, errors.New("chd: track metadata extends past logical disc size")
		}
		t.CHDStart = chdPos
		t.PaddedFrames = (t.Frames + TrackPadding - 1) &^ (TrackPadding - 1)
		chdPos += t.PaddedFrames
	}
	if chdPos > totalFrames || (gd && chdPos != totalFrames) {
		return nil, errors.New("chd: track alignment does not match logical disc size")
	}
	return tracks, nil
}

// readHunk returns one decoded hunk, and starts decoding the ahead hunks that
// a sequential reader wants next.
func (cd *CD) readHunk(hunk, ahead int) ([]byte, error) {
	if hunk < 0 || hunk >= len(cd.entries) {
		return nil, fmt.Errorf("chd: hunk %d out of range", hunk)
	}
	cd.mu.Lock()
	wanted := cd.hunkLocked(hunk)
	for next := hunk + 1; next <= hunk+ahead && next < len(cd.entries); next++ {
		cd.hunkLocked(next)
	}
	// The hunk just read is the oldest of its read-ahead, so this many
	// entries always hold every hunk still being decoded for this reader.
	if keep := hunkCacheCap + ahead; len(cd.cache) > keep {
		cd.cache = slices.Delete(cd.cache, 0, len(cd.cache)-keep)
	}
	cd.mu.Unlock()
	<-wanted.done
	return wanted.data, wanted.err
}

// hunkLocked returns the hunk's cache entry as the newest one, and starts
// decoding it if it is not there.
func (cd *CD) hunkLocked(hunk int) *cacheEntry {
	if i := slices.IndexFunc(cd.cache, func(c *cacheEntry) bool { return c.hunk == hunk }); i >= 0 {
		c := cd.cache[i]
		cd.cache = append(slices.Delete(cd.cache, i, i+1), c)
		return c
	}
	c := &cacheEntry{hunk: hunk, done: make(chan struct{})}
	cd.cache = append(cd.cache, c)
	go func() {
		defer close(c.done)
		cd.decoders <- struct{}{}
		defer func() { <-cd.decoders }()
		c.data, c.err = cd.decodeHunkIndex(hunk)
	}()
	return c
}

func (cd *CD) decodeHunkIndex(hunk int) ([]byte, error) {
	e := cd.entries[hunk]
	for e.compType == compTypeSelf {
		// The map only admits a reference to an earlier hunk.
		hunk = int(e.offset)
		e = cd.entries[hunk]
	}
	dst := make([]byte, cd.hunkBytes)
	if e.compType == compTypeNone {
		if !cd.compressed && e.offset == 0 {
			return dst, nil
		}
		if _, err := cd.r.ReadAt(dst, int64(e.offset)); err != nil {
			return nil, fmt.Errorf("chd: read raw hunk %d: %w", hunk, err)
		}
		if cd.compressed {
			if got := crc16CCITT(dst); got != e.crc16 {
				return nil, fmt.Errorf("chd: hunk %d CRC mismatch (got 0x%04x, want 0x%04x)", hunk, got, e.crc16)
			}
		}
		return dst, nil
	}
	src := make([]byte, e.compLen)
	if _, err := cd.r.ReadAt(src, int64(e.offset)); err != nil {
		return nil, fmt.Errorf("chd: read compressed hunk %d: %w", hunk, err)
	}
	if err := decodeHunk(dst, src, cd.codecs[e.compType], int(cd.hunkBytes)); err != nil {
		return nil, fmt.Errorf("chd: hunk %d: %w", hunk, err)
	}
	if got := crc16CCITT(dst); got != e.crc16 {
		return nil, fmt.Errorf("chd: hunk %d CRC mismatch (got 0x%04x, want 0x%04x)", hunk, got, e.crc16)
	}
	return dst, nil
}

// ReadSector writes the 2352-byte raw CD sector for track index trackIdx at
// 0-based trackFrame into dst. discLBA is the 0-based linear disc LBA used
// when synthesizing headers for 2048-byte MODE1 tracks. AUDIO sectors are
// byte-swapped from CHD's big-endian storage to little-endian CD-DA PCM.
func (cd *CD) ReadSector(dst []byte, trackIdx int, trackFrame, discLBA int64) error {
	return cd.readSector(dst, trackIdx, trackFrame, discLBA, 0)
}

func (cd *CD) readSector(dst []byte, trackIdx int, trackFrame, discLBA int64, ahead int) error {
	if len(dst) < SectorBytes {
		return errors.New("chd: destination buffer smaller than 2352 bytes")
	}
	t := cd.tracks[trackIdx]
	if trackFrame < 0 || trackFrame >= t.Frames-t.Pad {
		return fmt.Errorf("chd: track %d frame %d out of range", t.Number, trackFrame)
	}
	chdFrame := t.CHDStart + trackFrame
	hunk := int(chdFrame / int64(cd.framesPerHk))
	inHunk := int(chdFrame%int64(cd.framesPerHk)) * FrameBytes
	data, err := cd.readHunk(hunk, ahead)
	if err != nil {
		return err
	}
	src := data[inHunk : inHunk+SectorBytes]
	switch t.Type {
	case TrackAudio:
		for i := 0; i < SectorBytes; i += 2 {
			dst[i] = src[i+1]
			dst[i+1] = src[i]
		}
	case TrackMode1:
		buildMode1Sector(dst, src[:2048], discLBA)
	default:
		copy(dst[:SectorBytes], src)
	}
	return nil
}

// NewTrackReader returns an io.Reader streaming the 2352-byte raw sectors for
// track index trackIdx starting at frameOffset for frameCount frames, starting
// with linear disc LBA baseDiscLBA. It decodes ahead on the CD's decoders.
func (cd *CD) NewTrackReader(trackIdx int, frameOffset, frameCount, baseDiscLBA int64) io.Reader {
	return &trackReader{
		cd:          cd,
		trackIdx:    trackIdx,
		curFrame:    frameOffset,
		endFrame:    frameOffset + frameCount,
		baseDiscLBA: baseDiscLBA,
		frameOffset: frameOffset,
		ahead:       2 * cap(cd.decoders),
	}
}

type trackReader struct {
	cd          *CD
	trackIdx    int
	curFrame    int64
	endFrame    int64
	baseDiscLBA int64
	frameOffset int64
	ahead       int
	secBuf      [SectorBytes]byte
	secPos      int
	secLen      int
}

func (tr *trackReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for total < len(p) {
		if tr.secPos < tr.secLen {
			n := copy(p[total:], tr.secBuf[tr.secPos:tr.secLen])
			tr.secPos += n
			total += n
			continue
		}
		if tr.curFrame >= tr.endFrame {
			if total == 0 {
				return 0, io.EOF
			}
			return total, nil
		}
		discLBA := tr.baseDiscLBA + (tr.curFrame - tr.frameOffset)
		if err := tr.cd.readSector(tr.secBuf[:], tr.trackIdx, tr.curFrame, discLBA, tr.ahead); err != nil {
			if total > 0 {
				return total, nil
			}
			return 0, err
		}
		tr.curFrame++
		tr.secPos = 0
		tr.secLen = SectorBytes
	}
	return total, nil
}
