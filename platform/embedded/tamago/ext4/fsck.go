// SPDX-License-Identifier: GPL-3.0-or-later

package ext4

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
)

const (
	ext4CheckMaxIssues = 32
	ext4ValidFS        = uint16(0x0001)
	ext4SModeDir       = uint16(0x4000)
)

// CheckReport summarizes a read-only ext4 consistency verification.
type CheckReport struct {
	Label                string
	UUID                 string
	BlockSize            uint32
	TotalBlocks          uint64
	FreeBlocks           uint64
	TotalInodes          uint32
	FreeInodes           uint32
	GroupCount           uint32
	CleanState           bool
	HasErrorsFlag        bool
	NeedsJournalRecovery bool
	MetadataCsumEnabled  bool
	SuperblockCsumOK     bool
	GroupDescCsumErrors  uint32
	RootInodeOK          bool
	Issues               []string
	Clean                bool
}

func (r *CheckReport) addIssue(msg string) {
	if len(r.Issues) < ext4CheckMaxIssues {
		r.Issues = append(r.Issues, msg)
	}
}

// Check performs a non-mutating integrity verification of the mounted ext4
// superblock, block group descriptor checksums and free-space totals, journal
// recovery flag, and root directory inode.
func (v *Volume) Check(ctx context.Context) (CheckReport, error) {
	if ctx == nil {
		return CheckReport{}, context.Canceled
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	var rep CheckReport
	rep.Label = v.info.Label
	rep.UUID = formatUUID(v.info.UUID)
	rep.BlockSize = v.info.BlockSize
	rep.TotalBlocks = v.info.BlockCount
	rep.GroupCount = v.groupCount
	rep.MetadataCsumEnabled = v.csumEnabled
	rep.SuperblockCsumOK = true

	sb := make([]byte, superblockSize)
	if err := v.readDeviceBytes(superblockOffset, sb); err != nil {
		return rep, err
	}
	magic := binary.LittleEndian.Uint16(sb[0x38:0x3A])
	if magic != ext4SuperMagic {
		rep.addIssue(fmt.Sprintf("bad superblock magic %#04x", magic))
		return rep, nil
	}

	sState := binary.LittleEndian.Uint16(sb[0x3A:0x3C])
	rep.CleanState = sState&ext4ValidFS != 0
	rep.HasErrorsFlag = sState&ext4ErrorFS != 0
	if !rep.CleanState {
		rep.addIssue(fmt.Sprintf("superblock not marked cleanly unmounted (s_state=%#04x)", sState))
	}
	if rep.HasErrorsFlag {
		rep.addIssue(fmt.Sprintf("superblock error flag is set (s_state=%#04x)", sState))
	}

	incompat := binary.LittleEndian.Uint32(sb[0x60:0x64])
	rep.NeedsJournalRecovery = incompat&incompatRecover != 0
	if rep.NeedsJournalRecovery {
		rep.addIssue("journal recovery required (INCOMPAT_RECOVER is set)")
	}

	if v.csumEnabled {
		got := binary.LittleEndian.Uint32(sb[0x3FC:0x400])
		want := superblockChecksum(sb)
		rep.SuperblockCsumOK = got == want
		if !rep.SuperblockCsumOK {
			rep.addIssue(fmt.Sprintf("superblock checksum mismatch (got %#08x want %#08x)", got, want))
		}
	}

	sbFreeBlocks := uint64(binary.LittleEndian.Uint32(sb[0x0C:0x10]))
	if incompat&incompat64Bit != 0 {
		sbFreeBlocks |= uint64(binary.LittleEndian.Uint32(sb[0x158:0x15C])) << 32
	}
	sbFreeInodes := binary.LittleEndian.Uint32(sb[0x10:0x14])
	sbTotalInodes := binary.LittleEndian.Uint32(sb[0x00:0x04])
	rep.TotalInodes = sbTotalInodes
	rep.FreeBlocks = sbFreeBlocks
	rep.FreeInodes = sbFreeInodes

	var sumFreeBlocks uint64
	var sumFreeInodes uint64
	for g := uint32(0); g < v.groupCount; g++ {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		desc, err := v.readGroupDescLocked(g)
		if err != nil {
			rep.addIssue(fmt.Sprintf("group %d read descriptor: %v", g, err))
			continue
		}
		if v.csumEnabled {
			stored := binary.LittleEndian.Uint16(desc[0x1E:0x20])
			tmp := make([]byte, len(desc))
			copy(tmp, desc)
			binary.LittleEndian.PutUint16(tmp[0x1E:0x20], 0)
			var gbuf [4]byte
			binary.LittleEndian.PutUint32(gbuf[:], g)
			c := crc32cRaw(v.csumSeed, gbuf[:])
			c = crc32cRaw(c, tmp[:v.descSize])
			if stored != uint16(c) {
				rep.GroupDescCsumErrors++
				rep.addIssue(fmt.Sprintf("group %d descriptor checksum mismatch", g))
			}
		}
		fb := uint64(binary.LittleEndian.Uint16(desc[0x0C:0x0E]))
		fi := uint64(binary.LittleEndian.Uint16(desc[0x0E:0x10]))
		if v.descSize >= 64 {
			fb |= uint64(binary.LittleEndian.Uint16(desc[0x2C:0x2E])) << 16
			fi |= uint64(binary.LittleEndian.Uint16(desc[0x2E:0x30])) << 16
		}
		sumFreeBlocks += fb
		sumFreeInodes += fi
		if g&63 == 63 {
			runtime.Gosched()
		}
	}

	if v.groupCount > 0 {
		if sumFreeBlocks != sbFreeBlocks {
			rep.addIssue(fmt.Sprintf("free block count mismatch (superblock=%d groups=%d)", sbFreeBlocks, sumFreeBlocks))
		}
		if sumFreeInodes != uint64(sbFreeInodes) {
			rep.addIssue(fmt.Sprintf("free inode count mismatch (superblock=%d groups=%d)", sbFreeInodes, sumFreeInodes))
		}
	}

	rootMeta, err := v.readInode(2)
	if err != nil {
		rep.addIssue(fmt.Sprintf("root inode read failed: %v", err))
	} else if rootMeta.mode&0xF000 != ext4SModeDir {
		rep.addIssue(fmt.Sprintf("root inode is not a directory (mode=%#o)", rootMeta.mode))
	} else {
		rep.RootInodeOK = true
	}

	rep.Clean = rep.CleanState &&
		!rep.HasErrorsFlag &&
		!rep.NeedsJournalRecovery &&
		rep.SuperblockCsumOK &&
		rep.GroupDescCsumErrors == 0 &&
		rep.RootInodeOK &&
		len(rep.Issues) == 0

	return rep, nil
}

func formatUUID(u [16]byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		u[0], u[1], u[2], u[3],
		u[4], u[5],
		u[6], u[7],
		u[8], u[9],
		u[10], u[11], u[12], u[13], u[14], u[15],
	)
	return b.String()
}
