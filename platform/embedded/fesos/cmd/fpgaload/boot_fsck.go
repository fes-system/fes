//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/fesos/bootconfig"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/sdhci"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
)

func runEarlyBootFSCheck(writableVol *storagepolicy.Volume, ext4Vol *ext4.Volume, lease *sdcontrol.Session) {
	if writableVol == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	var checkExt4 func(context.Context) (bootconfig.FSCheckExt4Summary, error)
	if ext4Vol != nil {
		checkExt4 = func(cCtx context.Context) (bootconfig.FSCheckExt4Summary, error) {
			rep, err := ext4Vol.Check(cCtx)
			if err != nil {
				return bootconfig.FSCheckExt4Summary{}, err
			}
			return bootconfig.FSCheckExt4Summary{
				Label:                rep.Label,
				UUID:                 rep.UUID,
				BlockSize:            rep.BlockSize,
				TotalBlocks:          rep.TotalBlocks,
				FreeBlocks:           rep.FreeBlocks,
				TotalInodes:          rep.TotalInodes,
				FreeInodes:           rep.FreeInodes,
				GroupCount:           rep.GroupCount,
				CleanState:           rep.CleanState,
				HasErrorsFlag:        rep.HasErrorsFlag,
				NeedsJournalRecovery: rep.NeedsJournalRecovery,
				SuperblockCsumOK:     rep.SuperblockCsumOK,
				GroupDescCsumErrors:  rep.GroupDescCsumErrors,
				RootInodeOK:          rep.RootInodeOK,
				Issues:               rep.Issues,
				Clean:                rep.Clean,
			}, nil
		}
	}

	checkFAT := func(cCtx context.Context) (bootconfig.FSCheckFATSummary, error) {
		fmt.Println("FES_NATIVE_BOOT_FSCK_START mode=offline")
		rep, err := writableVol.Volume.Check(cCtx, fat.CheckOptions{Fix: true})
		if err != nil {
			return bootconfig.FSCheckFATSummary{}, err
		}
		return bootconfig.FSCheckFATSummary{
			Label:               rep.Label,
			TotalClusters:       rep.TotalClusters,
			FreeClusters:        rep.FreeClusters,
			UsedClusters:        rep.UsedClusters,
			BadClusters:         rep.BadClusters,
			DirtyBefore:         rep.DirtyBefore,
			DirtyAfter:          rep.DirtyAfter,
			FATCopies:           rep.FATCopies,
			FATCopyMismatches:   rep.FATCopyMismatches,
			FSInfoValid:         rep.FSInfoValid,
			FSInfoMismatch:      rep.FSInfoMismatch,
			FSInfoRepaired:      rep.FSInfoRepaired,
			FilesChecked:        rep.FilesChecked,
			DirsChecked:         rep.DirsChecked,
			CrossLinkedClusters: rep.CrossLinkedClusters,
			OrphanClusters:      rep.OrphanClusters,
			BrokenChains:        rep.BrokenChains,
			InvalidEntries:      rep.InvalidEntries,
			Issues:              rep.Issues,
			Repairs:             rep.Repairs,
			Clean:               rep.Clean,
		}, nil
	}

	out := bootconfig.RunPendingFSCheck(ctx, writableVol, writableVol.Flush, checkFAT, checkExt4)
	if !out.Ran {
		return
	}
	if out.Err != nil {
		fmt.Printf("FES_NATIVE_BOOT_FSCK_WARN err=%v\n", out.Err)
	}
	clean := out.FATClean && (!out.Ext4Checked || out.Ext4Clean) && out.Err == nil
	fmt.Printf("FES_NATIVE_BOOT_FSCK_DONE clean=%t orphans=%d repairs=%d issues=%d target=%s return=%s\n",
		clean, out.Orphans, out.Repairs, out.Issues, out.Request.Target, out.Request.Return)
	if out.RebootToLinux {
		if usbErr := closeProgramUSB(); usbErr != nil {
			fmt.Printf("FES_NATIVE_BOOT_FSCK_WARN usb=%v\n", usbErr)
		}
		if lease != nil {
			if qErr := lease.Quiesce(); qErr != nil && !errors.Is(qErr, sdhci.ErrQuiesced) {
				fmt.Printf("FES_NATIVE_BOOT_FSCK_WARN quiesce=%v\n", qErr)
			}
		}
		fmt.Println("FES_NATIVE_BOOT_FSCK_REBOOT target=linux")
		if resetErr := de25nano.Reset(); resetErr != nil {
			panic(resetErr)
		}
	}
}
