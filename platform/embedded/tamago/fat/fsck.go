// SPDX-License-Identifier: GPL-3.0-or-later

package fat

import (
	"context"
	"encoding/binary"
	"fmt"
	"io/fs"
	"runtime"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
)

const (
	fat32CleanShutdownMask = uint32(0x08000000)
	fat32EntryMask         = uint32(0x0fffffff)
	fat32BadCluster        = uint32(0x0ffffff7)
	fat32EOCMin            = uint32(0x0ffffff8)
	fatCheckMaxIssues      = 32
	fatCheckMaxDepth       = 64
	fatCheckScanSectors    = 16
)

// CheckOptions controls whether Volume.Check performs safe in-place repairs.
type CheckOptions struct {
	// Fix applies safe repairs (reclaim orphan clusters only when no cross-link
	// or broken-chain ambiguity was found, sync secondary FAT copies from FAT0,
	// clear the dirty bit when structurally clean, and refresh FSInfo hints).
	Fix bool
}

// CheckReport summarizes a FAT32 filesystem consistency check and any repairs.
type CheckReport struct {
	Label               string
	TotalClusters       uint64
	FreeClusters        uint64
	UsedClusters        uint64
	BadClusters         uint64
	DirtyBefore         bool
	DirtyAfter          bool
	FATCopies           int
	FATCopyMismatches   uint64
	FSInfoValid         bool
	FSInfoMismatch      bool
	FSInfoRepaired      bool
	FilesChecked        uint64
	DirsChecked         uint64
	CrossLinkedClusters uint64
	OrphanClusters      uint64
	BrokenChains        uint64
	InvalidEntries      uint64
	Issues              []string
	Repairs             []string
	Clean               bool
}

func (r *CheckReport) addIssue(msg string) {
	if len(r.Issues) < fatCheckMaxIssues {
		r.Issues = append(r.Issues, msg)
	}
}

func (r *CheckReport) addRepair(msg string) {
	if len(r.Repairs) < fatCheckMaxIssues {
		r.Repairs = append(r.Repairs, msg)
	}
}

func bitGet(bm []byte, idx uint64) bool {
	return (bm[idx>>3] & (1 << (idx & 7))) != 0
}

func bitSet(bm []byte, idx uint64) {
	bm[idx>>3] |= 1 << (idx & 7)
}

// Check scans the FAT32 tables, directory tree, cluster chains, and FSInfo
// sector. When opts.Fix is true, it performs safe repairs only:
//   - refuses orphan reclamation if any cross-linked cluster or broken chain
//     was observed (fail-closed)
//   - syncs mismatched secondary FAT copies from FAT0
//   - clears the dirty bit when no unresolved structural errors remain
//   - refreshes FSInfo free/next cluster hints when the FSInfo sector is valid
func (v *Volume) Check(ctx context.Context, opts CheckOptions) (CheckReport, error) {
	if ctx == nil {
		return CheckReport{}, fs.ErrInvalid
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.mutationErr != nil {
		return CheckReport{}, v.mutationErr
	}
	if err := ctx.Err(); err != nil {
		return CheckReport{}, err
	}

	totalEntries := v.clusterCount + 2
	bmBytes := (totalEntries + 7) / 8
	allocated := make([]byte, bmBytes)
	visited := make([]byte, bmBytes)

	report := CheckReport{
		Label:         v.bpbLabel,
		TotalClusters: v.clusterCount,
		FATCopies:     len(v.fatCopies),
	}

	totalFATSectors := (totalEntries + 127) / 128
	buf := make([]byte, min(totalFATSectors, fatCheckScanSectors)*block.SectorSize)
	var mirrorBuf []byte
	if len(v.fatCopies) > 1 {
		mirrorBuf = make([]byte, min(totalFATSectors, fatCheckScanSectors)*block.SectorSize)
	}

	// Pass 1: Scan FAT0, build allocation bitmap, detect dirty bit, and compare secondary FAT copies.
	for sector := uint64(0); sector < totalFATSectors; {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		run := min(totalFATSectors-sector, fatCheckScanSectors)
		chunk := buf[:run*block.SectorSize]
		if err := v.device.ReadSectors(v.fatStart+sector, chunk); err != nil {
			return report, err
		}
		if sector == 0 {
			fat1 := binary.LittleEndian.Uint32(chunk[4:]) & fat32EntryMask
			report.DirtyBefore = fat1&fat32CleanShutdownMask == 0
			report.DirtyAfter = report.DirtyBefore
		}
		entries := run * 128
		for i := uint64(0); i < entries; i++ {
			c := sector*128 + i
			if c < 2 || c >= totalEntries {
				continue
			}
			val := binary.LittleEndian.Uint32(chunk[i*4:]) & fat32EntryMask
			switch val {
			case 0:
				report.FreeClusters++
			case fat32BadCluster:
				report.BadClusters++
			default:
				report.UsedClusters++
				bitSet(allocated, c)
			}
		}
		for copyIdx := 1; copyIdx < len(v.fatCopies); copyIdx++ {
			mchunk := mirrorBuf[:run*block.SectorSize]
			if err := v.device.ReadSectors(v.fatCopies[copyIdx]+sector, mchunk); err != nil {
				return report, err
			}
			for s := uint64(0); s < run; s++ {
				off := s * block.SectorSize
				if !equalBytes(chunk[off:off+block.SectorSize], mchunk[off:off+block.SectorSize]) {
					report.FATCopyMismatches++
				}
			}
		}
		sector += run
		runtime.Gosched()
	}

	if report.DirtyBefore {
		report.addIssue("volume dirty bit is set")
	}
	if report.FATCopyMismatches > 0 {
		report.addIssue(fmt.Sprintf("%d secondary FAT sector mismatch(es)", report.FATCopyMismatches))
	}

	// Pass 2: Iteratively walk directory tree and trace every cluster chain.
	type dirTask struct {
		path    string
		cluster uint32
		depth   int
	}
	stack := []dirTask{{path: "/", cluster: v.root, depth: 0}}
	clusterBytes := uint64(v.sectorsPerCluster) * block.SectorSize

	traceChain := func(label string, start uint32, isDir bool, fileSize uint32) ([]uint32, bool) {
		if start == 0 {
			if isDir {
				report.BrokenChains++
				report.addIssue(fmt.Sprintf("%s: directory has zero start cluster", label))
				return nil, false
			}
			if fileSize > 0 {
				report.BrokenChains++
				report.addIssue(fmt.Sprintf("%s: zero start cluster with size %d", label, fileSize))
				return nil, false
			}
			return nil, true
		}
		if uint64(start) < 2 || uint64(start) >= totalEntries {
			report.BrokenChains++
			report.addIssue(fmt.Sprintf("%s: invalid start cluster %d", label, start))
			return nil, false
		}
		var out []uint32
		cur := start
		maxSteps := int(min(v.clusterCount+1, uint64(1<<20)))
		for step := 0; step < maxSteps; step++ {
			if err := ctx.Err(); err != nil {
				return out, false
			}
			if uint64(cur) < 2 || uint64(cur) >= totalEntries {
				report.BrokenChains++
				report.addIssue(fmt.Sprintf("%s: chain links to invalid cluster %d", label, cur))
				return out, false
			}
			if bitGet(visited, uint64(cur)) {
				report.CrossLinkedClusters++
				report.addIssue(fmt.Sprintf("%s: cross-linked cluster %d", label, cur))
				return out, false
			}
			bitSet(visited, uint64(cur))
			if !bitGet(allocated, uint64(cur)) {
				report.BrokenChains++
				report.addIssue(fmt.Sprintf("%s: cluster %d marked free in FAT", label, cur))
				return out, false
			}
			out = append(out, cur)
			next, err := v.readFATEntryLocked(cur)
			if err != nil {
				report.BrokenChains++
				report.addIssue(fmt.Sprintf("%s: read FAT entry %d: %v", label, cur, err))
				return out, false
			}
			if next >= fat32EOCMin {
				if !isDir {
					capBytes := uint64(len(out)) * clusterBytes
					if uint64(fileSize) > capBytes {
						report.BrokenChains++
						report.addIssue(fmt.Sprintf("%s: size %d exceeds chain capacity %d", label, fileSize, capBytes))
						return out, false
					}
				}
				return out, true
			}
			if next == 0 || next == fat32BadCluster {
				report.BrokenChains++
				report.addIssue(fmt.Sprintf("%s: chain ends abnormally at cluster %d (next=%#x)", label, cur, next))
				return out, false
			}
			cur = next
		}
		report.BrokenChains++
		report.addIssue(fmt.Sprintf("%s: cluster chain exceeded bound (possible loop)", label))
		return out, false
	}

	spc := int(v.sectorsPerCluster)
	dirBuf := make([]byte, block.SectorSize)

	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		task := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		report.DirsChecked++

		chain, ok := traceChain(task.path, task.cluster, true, 0)
		if !ok || len(chain) == 0 {
			continue
		}
		if task.depth >= fatCheckMaxDepth {
			report.InvalidEntries++
			report.addIssue(fmt.Sprintf("%s: directory depth exceeded %d", task.path, fatCheckMaxDepth))
			continue
		}

		done := false
		for _, c := range chain {
			baseLBA := v.clusterSector(c)
			for s := 0; s < spc; s++ {
				if err := v.device.ReadSectors(baseLBA+uint64(s), dirBuf); err != nil {
					return report, err
				}
				for off := 0; off+32 <= len(dirBuf); off += 32 {
					raw := dirBuf[off : off+32]
					first := raw[0]
					if first == 0x00 {
						done = true
						break
					}
					if first == 0xe5 {
						continue
					}
					attr := raw[11]
					if attr == 0x0f {
						// Long filename slot.
						continue
					}
					if attr&0x08 != 0 {
						// Volume label entry.
						if task.cluster == v.root {
							if lbl := strings.TrimSpace(string(raw[0:11])); lbl != "" && lbl != "NO NAME" {
								report.Label = lbl
							}
						}
						continue
					}
					name := shortName(raw)
					if name == "." || name == ".." {
						continue
					}
					if name == "" {
						report.InvalidEntries++
						report.addIssue(fmt.Sprintf("%s: empty short directory entry name", task.path))
						continue
					}
					startCluster := uint32(binary.LittleEndian.Uint16(raw[20:22]))<<16 | uint32(binary.LittleEndian.Uint16(raw[26:28]))
					size := binary.LittleEndian.Uint32(raw[28:32])
					childPath := task.path
					if !strings.HasSuffix(childPath, "/") {
						childPath += "/"
					}
					childPath += name
					if attr&0x10 != 0 {
						stack = append(stack, dirTask{path: childPath, cluster: startCluster, depth: task.depth + 1})
					} else {
						report.FilesChecked++
						traceChain(childPath, startCluster, false, size)
					}
				}
				if done {
					break
				}
			}
			if done {
				break
			}
			runtime.Gosched()
		}
	}

	// Pass 3: Count orphan (allocated but unreachable) clusters.
	var firstFreeHint uint32 = 0xffffffff
	for c := uint64(2); c < totalEntries; c++ {
		if bitGet(allocated, c) && !bitGet(visited, c) {
			report.OrphanClusters++
		} else if !bitGet(allocated, c) && firstFreeHint == 0xffffffff {
			firstFreeHint = uint32(c)
		}
	}
	if report.OrphanClusters > 0 {
		report.addIssue(fmt.Sprintf("%d orphan (lost) cluster(s) found", report.OrphanClusters))
	}

	// Pass 4: Validate FSInfo sector hints.
	var fsInfoSec []byte
	if v.fsInfo != 0 {
		fsInfoSec = make([]byte, block.SectorSize)
		if err := v.device.ReadSectors(v.fsInfo, fsInfoSec); err != nil {
			return report, err
		}
		if binary.LittleEndian.Uint32(fsInfoSec) == 0x41615252 &&
			binary.LittleEndian.Uint32(fsInfoSec[484:]) == 0x61417272 &&
			binary.LittleEndian.Uint32(fsInfoSec[508:]) == 0xaa550000 {
			report.FSInfoValid = true
			freeHint := binary.LittleEndian.Uint32(fsInfoSec[488:])
			if freeHint != 0xffffffff && uint64(freeHint) != report.FreeClusters {
				report.FSInfoMismatch = true
				report.addIssue(fmt.Sprintf("FSInfo free hint %d != actual %d", freeHint, report.FreeClusters))
			}
		} else {
			report.addIssue("FSInfo sector signature invalid")
		}
	}

	structuralErrors := report.CrossLinkedClusters > 0 || report.BrokenChains > 0 || report.InvalidEntries > 0

	// Optional safe repairs.
	if opts.Fix {
		mutated := false
		reclaimOrphans := report.OrphanClusters > 0 && report.CrossLinkedClusters == 0 && report.BrokenChains == 0
		if report.OrphanClusters > 0 && !reclaimOrphans {
			report.addIssue("refused to reclaim orphan clusters because cross-links or broken chains were detected")
		}
		clearDirty := report.DirtyBefore && !structuralErrors && (report.OrphanClusters == 0 || reclaimOrphans)
		syncMirrors := report.FATCopyMismatches > 0 || reclaimOrphans || clearDirty

		if reclaimOrphans || clearDirty || syncMirrors {
			reclaimed := uint64(0)
			for sector := uint64(0); sector < totalFATSectors; {
				if err := ctx.Err(); err != nil {
					return report, err
				}
				run := min(totalFATSectors-sector, fatCheckScanSectors)
				chunk := buf[:run*block.SectorSize]
				if err := v.device.ReadSectors(v.fatStart+sector, chunk); err != nil {
					return report, err
				}
				fat0Modified := false
				if clearDirty && sector == 0 {
					orig := binary.LittleEndian.Uint32(chunk[4:])
					binary.LittleEndian.PutUint32(chunk[4:], orig|fat32CleanShutdownMask)
					fat0Modified = true
					report.DirtyAfter = false
					report.addRepair("cleared volume dirty bit")
				}
				if reclaimOrphans {
					entries := run * 128
					for i := uint64(0); i < entries; i++ {
						c := sector*128 + i
						if c < 2 || c >= totalEntries {
							continue
						}
						if bitGet(allocated, c) && !bitGet(visited, c) {
							orig := binary.LittleEndian.Uint32(chunk[i*4:])
							binary.LittleEndian.PutUint32(chunk[i*4:], orig&^fat32EntryMask)
							fat0Modified = true
							reclaimed++
							if uint32(c) < firstFreeHint {
								firstFreeHint = uint32(c)
							}
						}
					}
				}
				if fat0Modified {
					if err := v.device.WriteSectors(v.fatStart+sector, chunk); err != nil {
						return report, err
					}
					mutated = true
				}
				for copyIdx := 1; copyIdx < len(v.fatCopies); copyIdx++ {
					needWrite := fat0Modified
					if !needWrite && report.FATCopyMismatches > 0 {
						mchunk := mirrorBuf[:run*block.SectorSize]
						if err := v.device.ReadSectors(v.fatCopies[copyIdx]+sector, mchunk); err != nil {
							return report, err
						}
						needWrite = !equalBytes(chunk, mchunk)
					}
					if needWrite {
						if err := v.device.WriteSectors(v.fatCopies[copyIdx]+sector, chunk); err != nil {
							return report, err
						}
						mutated = true
					}
				}
				sector += run
				runtime.Gosched()
			}
			if reclaimed > 0 {
				report.FreeClusters += reclaimed
				report.UsedClusters -= reclaimed
				report.addRepair(fmt.Sprintf("reclaimed %d orphan cluster(s)", reclaimed))
			}
			if report.FATCopyMismatches > 0 {
				report.addRepair(fmt.Sprintf("synced secondary FAT copies (%d sector mismatch(es))", report.FATCopyMismatches))
			}
		}

		if report.FSInfoValid && (report.FSInfoMismatch || mutated) {
			actualFree := uint32(min(report.FreeClusters, 0xfffffffe))
			binary.LittleEndian.PutUint32(fsInfoSec[488:], actualFree)
			binary.LittleEndian.PutUint32(fsInfoSec[492:], firstFreeHint)
			if err := v.device.WriteSectors(v.fsInfo, fsInfoSec); err != nil {
				return report, err
			}
			report.FSInfoRepaired = true
			report.addRepair(fmt.Sprintf("updated FSInfo free hint to %d", actualFree))
			mutated = true
		}

		if mutated {
			if err := v.device.Flush(); err != nil {
				return report, err
			}
		}
		report.Clean = !structuralErrors && !report.DirtyAfter &&
			(report.OrphanClusters == 0 || reclaimOrphans) &&
			(report.FATCopyMismatches == 0 || syncMirrors)
		return report, nil
	}

	report.Clean = !structuralErrors && !report.DirtyBefore &&
		report.OrphanClusters == 0 && report.FATCopyMismatches == 0 && !report.FSInfoMismatch
	return report, nil
}

func (v *Volume) readFATEntryLocked(cluster uint32) (uint32, error) {
	sec := v.fatStart + uint64(cluster)/128
	off := (uint64(cluster) % 128) * 4
	var raw [block.SectorSize]byte
	if err := v.device.ReadSectors(sec, raw[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(raw[off:]) & fat32EntryMask, nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
