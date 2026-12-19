package chd

import "encoding/binary"

const (
	// SectorBytes is the size of a raw CD-ROM sector (without subcode).
	SectorBytes = 2352
	// SubcodeBytes is the size of CD-ROM R-W/P-W subcode per sector.
	SubcodeBytes = 96
	// FrameBytes is the CHD unit size for CD images (raw sector + subcode).
	FrameBytes = SectorBytes + SubcodeBytes
	// TrackPadding is MAME's CD_TRACK_PADDING alignment in frames.
	TrackPadding = 4
)

var (
	mode1Sync = [12]byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00}
	eccFLut   [256]byte
	eccBLut   [256]byte
	edcLut    [256]uint32
)

func init() {
	for i := range 256 {
		j := (i << 1) ^ (0x11D * (i >> 7))
		eccFLut[i] = byte(j)
		eccBLut[i^j] = byte(i)

		edc := uint32(i)
		for range 8 {
			if edc&1 != 0 {
				edc = (edc >> 1) ^ 0xD8018001
			} else {
				edc >>= 1
			}
		}
		edcLut[i] = edc
	}
}

func mode1EDC(data []byte) uint32 {
	var edc uint32
	for _, b := range data {
		edc = (edc >> 8) ^ edcLut[(edc^uint32(b))&0xFF]
	}
	return edc
}

func computeECCBlock(src []byte, majorCount, minorCount, majorMult, minorInc int, dst []byte) {
	size := majorCount * minorCount
	for major := range majorCount {
		index := (major>>1)*majorMult + (major & 1)
		var eccA, eccB byte
		for range minorCount {
			temp := src[index]
			index += minorInc
			if index >= size {
				index -= size
			}
			eccA ^= temp
			eccB ^= temp
			eccA = eccFLut[eccA]
		}
		eccA = eccBLut[eccFLut[eccA]^eccB]
		dst[major] = eccA
		dst[major+majorCount] = eccA ^ eccB
	}
}

// eccRestore restores the sync header and regenerates P/Q ECC bytes from bytes
// [12:2076] (preserving the sector header, mode, user data, and EDC). A Mode 2
// sector's ECC is computed with its 4 header bytes taken as zero, as MAME's
// ecc_source_byte does, so a PlayStation data track's Form 1 sectors restore.
func eccRestore(sec []byte) {
	copy(sec[0:12], mode1Sync[:])
	if sec[15] != 2 {
		computeECCBlock(sec[12:2076], 86, 24, 2, 86, sec[2076:2248])
		computeECCBlock(sec[12:2248], 52, 43, 86, 88, sec[2248:2352])
		return
	}
	var work [2236]byte
	copy(work[4:2064], sec[16:2076])
	computeECCBlock(work[0:2064], 86, 24, 2, 86, work[2064:2236])
	copy(sec[2076:2248], work[2064:2236])
	computeECCBlock(work[0:2236], 52, 43, 86, 88, sec[2248:2352])
}

func toBCD(v int) byte {
	return byte(((v / 10) << 4) | (v % 10))
}

// buildMode1Sector synthesizes a full 2352-byte Mode 1 raw sector from 2048
// bytes of user data and the 0-based disc LBA (adding the standard 150-frame
// lead-in offset for the MSF header).
func buildMode1Sector(dst, user2048 []byte, discLBA int64) {
	copy(dst[0:12], mode1Sync[:])
	absFrame := discLBA + 150
	m := int(absFrame / (60 * 75))
	s := int((absFrame / 75) % 60)
	f := int(absFrame % 75)
	dst[12] = toBCD(m)
	dst[13] = toBCD(s)
	dst[14] = toBCD(f)
	dst[15] = 0x01
	copy(dst[16:2064], user2048[:2048])
	binary.LittleEndian.PutUint32(dst[2064:2068], mode1EDC(dst[0:2064]))
	clear(dst[2068:2076])
	computeECCBlock(dst[12:2076], 86, 24, 2, 86, dst[2076:2248])
	computeECCBlock(dst[12:2248], 52, 43, 86, 88, dst[2248:2352])
}
