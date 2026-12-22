// SPDX-License-Identifier: GPL-3.0-or-later

package bootconfig

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// FSCheckFATSummary carries FAT32 check/repair counters without coupling bootconfig to package fat.
type FSCheckFATSummary struct {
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

// FSCheckExt4Summary carries read-only ext4 check counters without coupling bootconfig to package ext4.
type FSCheckExt4Summary struct {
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
	SuperblockCsumOK     bool
	GroupDescCsumErrors  uint32
	RootInodeOK          bool
	Issues               []string
	Clean                bool
}

// FSCheckOutcome reports the result of an early-boot offline repair check.
type FSCheckOutcome struct {
	Ran           bool
	Request       FSCheckRequest
	FATClean      bool
	Ext4Checked   bool
	Ext4Clean     bool
	Orphans       uint64
	Repairs       int
	Issues        int
	RebootToLinux bool
	LogText       string
	Err           error
}

// RunPendingFSCheck inspects FES/FSCK.REQ and, when present, executes the
// requested offline storage repair before any services or cores start.
// Missing requests are a read-only no-op. Present requests (even corrupt ones
// or failing checks) are always cleared to prevent boot loops.
func RunPendingFSCheck(
	ctx context.Context,
	fsys TrialFS,
	flush func() error,
	checkFAT func(context.Context) (FSCheckFATSummary, error),
	checkExt4 func(context.Context) (FSCheckExt4Summary, error),
) FSCheckOutcome {
	if ctx == nil || fsys == nil {
		return FSCheckOutcome{}
	}
	req, present, loadErr := LoadFSCheckRequest(fsys)
	if !present {
		return FSCheckOutcome{Ran: false}
	}
	out := FSCheckOutcome{
		Ran:     true,
		Request: req,
	}
	// Always use a fresh bounded cleanup context so log persistence, clearing the
	// one-shot request, and return-target updates still succeed if the checker
	// context timed out or was cancelled.
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cleanupCancel()

	if loadErr != nil {
		out.Err = loadErr
		out.Issues = 1
		out.LogText = fmt.Sprintf(
			"FES offline boot storage repair\nresult=ERROR\nissue: invalid %s: %v\nrequest_cleared=true\n",
			FSCheckReqPath, loadErr,
		)
		_ = SaveFSCheckLog(cleanupCtx, fsys, out.LogText)
		_, _ = ClearFSCheckRequest(cleanupCtx, fsys)
		if flush != nil {
			_ = flush()
		}
		return out
	}

	var b strings.Builder
	var runErrs []error

	var fatRep FSCheckFATSummary
	var fatErr error
	if checkFAT == nil {
		fatErr = errors.New("FAT32 checker unavailable")
	} else {
		fatRep, fatErr = checkFAT(ctx)
	}
	if fatErr != nil {
		runErrs = append(runErrs, fmt.Errorf("fat: %w", fatErr))
		out.Issues++
	} else {
		out.FATClean = fatRep.Clean
		out.Orphans = fatRep.OrphanClusters
		out.Repairs += len(fatRep.Repairs)
		out.Issues += len(fatRep.Issues)
	}

	var ext4Rep FSCheckExt4Summary
	var ext4Err error
	if req.Target == FSCheckTargetAll && checkExt4 != nil {
		out.Ext4Checked = true
		ext4Rep, ext4Err = checkExt4(ctx)
		if ext4Err != nil {
			runErrs = append(runErrs, fmt.Errorf("ext4: %w", ext4Err))
			out.Issues++
		} else {
			out.Ext4Clean = ext4Rep.Clean
			out.Issues += len(ext4Rep.Issues)
		}
	}

	overall := "CLEAN"
	if len(runErrs) > 0 {
		overall = "ERROR"
		out.Err = errors.Join(runErrs...)
	} else if !out.FATClean || (out.Ext4Checked && !out.Ext4Clean) {
		overall = "ISSUES"
	}

	fmt.Fprintf(&b, "FES offline boot storage repair\n")
	fmt.Fprintf(&b, "target=%s\nreturn=%s\nresult=%s\n", req.Target, req.Return, overall)

	if fatErr != nil {
		fmt.Fprintf(&b, "FAT32 (/): ERROR %v\n", fatErr)
	} else {
		fatStatus := "CLEAN"
		if !fatRep.Clean {
			fatStatus = "ISSUES"
		}
		fmt.Fprintf(&b, "FAT32 (/): %s label=%q clusters=%d free=%d used=%d bad=%d\n",
			fatStatus, fatRep.Label, fatRep.TotalClusters, fatRep.FreeClusters, fatRep.UsedClusters, fatRep.BadClusters)
		fmt.Fprintf(&b, "  dirs=%d files=%d dirty=%t->%t fat_copies=%d fat_mismatch=%d orphan=%d xlinked=%d broken=%d invalid=%d\n",
			fatRep.DirsChecked, fatRep.FilesChecked, fatRep.DirtyBefore, fatRep.DirtyAfter,
			fatRep.FATCopies, fatRep.FATCopyMismatches, fatRep.OrphanClusters, fatRep.CrossLinkedClusters,
			fatRep.BrokenChains, fatRep.InvalidEntries)
		if fatRep.FSInfoValid {
			fmt.Fprintf(&b, "  fsinfo=valid mismatch=%t repaired=%t\n", fatRep.FSInfoMismatch, fatRep.FSInfoRepaired)
		}
		for _, r := range fatRep.Repairs {
			fmt.Fprintf(&b, "  repaired: %s\n", r)
		}
		for _, iss := range fatRep.Issues {
			fmt.Fprintf(&b, "  issue: %s\n", iss)
		}
	}

	if req.Target == FSCheckTargetAll {
		if checkExt4 == nil {
			fmt.Fprintf(&b, "ext4 (/fesdata3): unavailable (partition not mounted)\n")
		} else if ext4Err != nil {
			fmt.Fprintf(&b, "ext4 (/fesdata3): ERROR %v\n", ext4Err)
		} else {
			ext4Status := "CLEAN"
			if !ext4Rep.Clean {
				ext4Status = "ISSUES"
			}
			fmt.Fprintf(&b, "ext4 (/fesdata3): %s (read-only verify in FesOS) label=%q uuid=%s block_size=%d groups=%d\n",
				ext4Status, ext4Rep.Label, ext4Rep.UUID, ext4Rep.BlockSize, ext4Rep.GroupCount)
			fmt.Fprintf(&b, "  blocks=%d free=%d inodes=%d free_inodes=%d clean_state=%t errors=%t recover=%t sb_csum=%t gd_csum_errs=%d root_ok=%t\n",
				ext4Rep.TotalBlocks, ext4Rep.FreeBlocks, ext4Rep.TotalInodes, ext4Rep.FreeInodes,
				ext4Rep.CleanState, ext4Rep.HasErrorsFlag, ext4Rep.NeedsJournalRecovery,
				ext4Rep.SuperblockCsumOK, ext4Rep.GroupDescCsumErrors, ext4Rep.RootInodeOK)
			for _, iss := range ext4Rep.Issues {
				fmt.Fprintf(&b, "  issue: %s\n", iss)
			}
		}
	}

	out.LogText = b.String()
	saveErr := SaveFSCheckLog(cleanupCtx, fsys, out.LogText)
	if _, clearErr := ClearFSCheckRequest(cleanupCtx, fsys); clearErr != nil && out.Err == nil {
		out.Err = fmt.Errorf("clear %s: %w", FSCheckReqPath, clearErr)
	}
	if saveErr != nil && out.Err == nil {
		out.Err = fmt.Errorf("save %s: %w", FSCheckLogPath, saveErr)
	}

	wantRebootToLinux := false
	if req.Return == OSLinux {
		var selectErr error
		cfg, src, cfgErr := Load(fsys)
		if cfgErr == nil && src == "file" && cfg.Default == OSLinux {
			_, selectErr = ClearNextIfTarget(cleanupCtx, fsys, OSFesOS)
		} else {
			_, selectErr = SelectOS(cleanupCtx, fsys, OSLinux, false)
		}
		if selectErr != nil {
			if out.Err == nil {
				out.Err = selectErr
			}
		} else {
			wantRebootToLinux = true
		}
	}

	flushErr := error(nil)
	if flush != nil {
		flushErr = flush()
		if flushErr != nil && out.Err == nil {
			out.Err = flushErr
		}
	}
	if wantRebootToLinux && flushErr == nil {
		out.RebootToLinux = true
	}
	return out
}
