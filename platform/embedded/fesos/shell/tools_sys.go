// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"io"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"
)

func (s *Session) cmdFSCheck(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.FSCheck
	if ops == nil {
		fmt.Fprintln(stderr, "fsck: filesystem checker unavailable")
		return 1
	}
	if len(args) > 0 {
		switch args[0] {
		case "status":
			return s.cmdFSCheckStatus(ctx, ops, args[1:], stdout, stderr)
		case "log":
			return s.cmdFSCheckLog(ctx, ops, args[1:], stdout, stderr)
		case "schedule":
			return s.cmdFSCheckSchedule(ctx, ops, args[1:], stdout, stderr)
		case "cancel":
			return s.cmdFSCheckCancel(ctx, ops, args[1:], stdout, stderr)
		}
	}
	if ops.CheckFAT == nil && ops.CheckExt4 == nil {
		fmt.Fprintln(stderr, "fsck: filesystem checker unavailable")
		return 1
	}
	fix := false
	target := "all"
	targetSet := false
	for _, a := range args {
		switch a {
		case "-y", "--fix":
			fix = true
		case "fat", "ext4", "all":
			if targetSet {
				fmt.Fprintln(stderr, "usage: fsck [-y|--fix] [fat|ext4|all] | status | log | schedule [fat|all] [--return fesos|linux] [--reboot] | cancel")
				return 1
			}
			target = a
			targetSet = true
		default:
			fmt.Fprintln(stderr, "usage: fsck [-y|--fix] [fat|ext4|all] | status | log | schedule [fat|all] [--return fesos|linux] [--reboot] | cancel")
			return 1
		}
	}

	overallOK := true
	if target == "all" || target == "fat" {
		if ops.CheckFAT == nil {
			if target == "fat" {
				fmt.Fprintln(stderr, "fsck: FAT32 checker unavailable")
				return 1
			}
		} else {
			rep, err := ops.CheckFAT(ctx, fix)
			if err != nil {
				fmt.Fprintf(stderr, "fsck fat: %v\n", err)
				overallOK = false
			} else {
				status := "CLEAN"
				if !rep.Clean {
					status = "ISSUES"
					overallOK = false
				}
				fmt.Fprintf(stdout, "FAT32 (/): %s  label=%q clusters=%d free=%d used=%d bad=%d\n",
					status, rep.Label, rep.TotalClusters, rep.FreeClusters, rep.UsedClusters, rep.BadClusters)
				fmt.Fprintf(stdout, "  dirs=%d files=%d dirty=%t->%t fat_copies=%d fat_mismatch=%d orphan=%d xlinked=%d broken=%d invalid=%d\n",
					rep.DirsChecked, rep.FilesChecked, rep.DirtyBefore, rep.DirtyAfter,
					rep.FATCopies, rep.FATCopyMismatches, rep.OrphanClusters, rep.CrossLinkedClusters, rep.BrokenChains, rep.InvalidEntries)
				if rep.FSInfoValid {
					fmt.Fprintf(stdout, "  fsinfo=valid mismatch=%t repaired=%t\n", rep.FSInfoMismatch, rep.FSInfoRepaired)
				}
				for _, issue := range rep.Issues {
					fmt.Fprintf(stdout, "  issue: %s\n", issue)
				}
				for _, repair := range rep.Repairs {
					fmt.Fprintf(stdout, "  repaired: %s\n", repair)
				}
			}
		}
	}

	if target == "all" || target == "ext4" {
		if ops.CheckExt4 == nil {
			if target == "ext4" {
				fmt.Fprintln(stderr, "fsck: ext4 checker unavailable")
				return 1
			}
		} else {
			if fix {
				fmt.Fprintln(stdout, "ext4 (/fesdata3): read-only verify in FesOS (use 'boot next linux' for e2fsck repair)")
			}
			rep, err := ops.CheckExt4(ctx)
			if err != nil {
				fmt.Fprintf(stderr, "fsck ext4: %v\n", err)
				overallOK = false
			} else {
				status := "CLEAN"
				if !rep.Clean {
					status = "ISSUES"
					overallOK = false
				}
				fmt.Fprintf(stdout, "ext4 (/fesdata3): %s  label=%q uuid=%s block_size=%d groups=%d\n",
					status, rep.Label, rep.UUID, rep.BlockSize, rep.GroupCount)
				fmt.Fprintf(stdout, "  blocks=%d free=%d inodes=%d free_inodes=%d clean_state=%t errors=%t recover=%t sb_csum=%t gd_csum_errs=%d root_ok=%t\n",
					rep.TotalBlocks, rep.FreeBlocks, rep.TotalInodes, rep.FreeInodes,
					rep.CleanState, rep.HasErrorsFlag, rep.NeedsJournalRecovery, rep.SuperblockCsumOK, rep.GroupDescCsumErrors, rep.RootInodeOK)
				for _, issue := range rep.Issues {
					fmt.Fprintf(stdout, "  issue: %s\n", issue)
				}
			}
		}
	}

	if overallOK {
		return 0
	}
	return 1
}

func (s *Session) cmdFSCheckStatus(ctx context.Context, ops *FSCheckOps, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: fsck status")
		return 1
	}
	if ops.ScheduleStatus == nil {
		fmt.Fprintln(stderr, "fsck status: offline boot repair status unavailable")
		return 1
	}
	st, err := ops.ScheduleStatus(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "fsck status: %v\n", err)
		return 1
	}
	switch {
	case st.Pending && st.PendingError != "":
		fmt.Fprintf(stdout, "pending: invalid (%s)\n", st.PendingError)
	case st.Pending:
		fmt.Fprintf(stdout, "pending: yes (target=%s return=%s)\n", st.PendingTarget, st.PendingReturn)
	default:
		fmt.Fprintln(stdout, "pending: none")
	}
	if !st.HasLastLog {
		fmt.Fprintln(stdout, "last_log: none")
		return 0
	}
	fmt.Fprintln(stdout, "last_log: /FES/FSCK.LOG")
	for _, line := range strings.Split(strings.TrimSpace(st.LastLog), "\n") {
		if line != "" {
			fmt.Fprintf(stdout, "  %s\n", line)
		}
	}
	return 0
}

func (s *Session) cmdFSCheckLog(ctx context.Context, ops *FSCheckOps, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: fsck log")
		return 1
	}
	if ops.ScheduleStatus == nil {
		fmt.Fprintln(stderr, "fsck log: offline boot repair log unavailable")
		return 1
	}
	st, err := ops.ScheduleStatus(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "fsck log: %v\n", err)
		return 1
	}
	if !st.HasLastLog {
		fmt.Fprintln(stdout, "no offline repair log found at /FES/FSCK.LOG")
		return 0
	}
	out := st.LastLog
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	_, _ = io.WriteString(stdout, out)
	return 0
}

func (s *Session) cmdFSCheckSchedule(ctx context.Context, ops *FSCheckOps, args []string, stdout, stderr io.Writer) int {
	if ops.Schedule == nil {
		fmt.Fprintln(stderr, "fsck schedule: offline boot repair unavailable")
		return 1
	}
	target := "fat"
	targetSet := false
	returnOS := "fesos"
	rebootNow := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "fat", "all":
			if targetSet {
				fmt.Fprintln(stderr, "usage: fsck schedule [fat|all] [--return fesos|linux] [--reboot]")
				return 1
			}
			target = args[i]
			targetSet = true
		case "--return":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: fsck schedule [fat|all] [--return fesos|linux] [--reboot]")
				return 1
			}
			i++
			if args[i] != "fesos" && args[i] != "linux" {
				fmt.Fprintf(stderr, "fsck schedule: invalid --return %q (expected fesos or linux)\n", args[i])
				return 1
			}
			returnOS = args[i]
		case "--reboot":
			rebootNow = true
		default:
			fmt.Fprintln(stderr, "usage: fsck schedule [fat|all] [--return fesos|linux] [--reboot]")
			return 1
		}
	}
	st, err := ops.Schedule(ctx, target, returnOS, rebootNow)
	if err != nil {
		fmt.Fprintf(stderr, "fsck schedule: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "scheduled offline repair: target=%s return=%s\n", st.PendingTarget, st.PendingReturn)
	if rebootNow {
		fmt.Fprintln(stdout, "rebooting into offline repair...")
	} else {
		fmt.Fprintln(stdout, "run 'reboot' to execute repair on next boot (or 'fsck cancel' to clear)")
	}
	return 0
}

func (s *Session) cmdFSCheckCancel(ctx context.Context, ops *FSCheckOps, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: fsck cancel")
		return 1
	}
	if ops.CancelSchedule == nil {
		fmt.Fprintln(stderr, "fsck cancel: offline boot repair unavailable")
		return 1
	}
	cleared, err := ops.CancelSchedule(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "fsck cancel: %v\n", err)
		return 1
	}
	if cleared {
		fmt.Fprintln(stdout, "cancelled pending offline repair (/FES/FSCK.REQ removed)")
	} else {
		fmt.Fprintln(stdout, "no pending offline repair request")
	}
	return 0
}

func (s *Session) cmdSync(ctx context.Context, stdout, stderr io.Writer) int {
	if s.cfg.Tools.FSCheck != nil && s.cfg.Tools.FSCheck.Sync != nil {
		if err := s.cfg.Tools.FSCheck.Sync(ctx); err != nil {
			fmt.Fprintf(stderr, "sync: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "synced")
		return 0
	}
	if s.cfg.FS == nil {
		fmt.Fprintln(stderr, "sync: storage unavailable")
		return 1
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "sync: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "synced")
	return 0
}

func (s *Session) cmdScreenshot(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if s.cfg.Tools.CaptureScreen == nil {
		fmt.Fprintln(stderr, "screenshot: framebuffer capture unavailable")
		return 1
	}
	rawMode := false
	target := "/FES/SCREEN.PNG"
	targetSet := false
	for _, a := range args {
		switch {
		case a == "--raw":
			rawMode = true
		case a == "-":
			if targetSet {
				fmt.Fprintln(stderr, "usage: screenshot [--raw] [-|path]")
				return 1
			}
			target = "-"
			targetSet = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "screenshot: unknown flag %q\n", a)
			return 1
		default:
			if targetSet {
				fmt.Fprintln(stderr, "usage: screenshot [--raw] [-|path]")
				return 1
			}
			target = a
			targetSet = true
		}
	}

	if target == "-" && s.interactive && !rawMode {
		fmt.Fprintln(stderr, "screenshot: refusing to write binary PNG to interactive terminal (use a file path or --raw)")
		return 1
	}
	if target != "-" && !s.requireFS(stderr) {
		return 1
	}
	if target != "-" && !s.requireWritable(stderr) {
		return 1
	}

	img, source, err := s.cfg.Tools.CaptureScreen(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "screenshot: %v\n", err)
		return 1
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		fmt.Fprintf(stderr, "screenshot: encode png: %v\n", err)
		return 1
	}
	if target == "-" {
		if _, err := stdout.Write(buf.Bytes()); err != nil {
			fmt.Fprintf(stderr, "screenshot: write stdout: %v\n", err)
			return 1
		}
		return 0
	}

	disp, rel, err := ResolvePath(s.cwd, target)
	if err != nil {
		fmt.Fprintf(stderr, "screenshot: %s: %v\n", target, err)
		return 1
	}
	if dir := path.Dir(rel); dir != "." && dir != "" {
		if err := s.cfg.FS.MkdirAll(ctx, dir); err != nil {
			fmt.Fprintf(stderr, "screenshot: mkdir %s: %v\n", dir, err)
			return 1
		}
	}
	if err := s.cfg.FS.ReplaceFile(ctx, rel, buf.Bytes()); err != nil {
		fmt.Fprintf(stderr, "screenshot: write %s: %v\n", disp, err)
		return 1
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "screenshot: flush: %v\n", err)
		return 1
	}
	b := img.Bounds()
	fmt.Fprintf(stdout, "saved %s (%dx%d, %d bytes, source=%s)\n", disp, b.Dx(), b.Dy(), buf.Len(), source)
	return 0
}

func (s *Session) cmdPing(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.NetDiag
	if ops == nil || ops.Ping == nil {
		fmt.Fprintln(stderr, "ping: network ping unavailable")
		return 1
	}
	count := 4
	timeout := 2 * time.Second
	host := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-c":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: ping [-c count] [-W timeout_ms] <host|ip>")
				return 1
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 || n > 20 {
				fmt.Fprintln(stderr, "ping: count must be between 1 and 20")
				return 1
			}
			count = n
		case "-W":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: ping [-c count] [-W timeout_ms] <host|ip>")
				return 1
			}
			i++
			ms, err := strconv.Atoi(args[i])
			if err != nil || ms < 100 || ms > 10000 {
				fmt.Fprintln(stderr, "ping: timeout_ms must be between 100 and 10000")
				return 1
			}
			timeout = time.Duration(ms) * time.Millisecond
		default:
			if strings.HasPrefix(args[i], "-") || host != "" {
				fmt.Fprintln(stderr, "usage: ping [-c count] [-W timeout_ms] <host|ip>")
				return 1
			}
			host = args[i]
		}
	}
	if host == "" {
		fmt.Fprintln(stderr, "usage: ping [-c count] [-W timeout_ms] <host|ip>")
		return 1
	}

	var target netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		if !addr.Is4() {
			fmt.Fprintf(stderr, "ping: only IPv4 is supported (%s)\n", host)
			return 1
		}
		target = addr
	} else {
		if ops.ResolveA == nil {
			fmt.Fprintf(stderr, "ping: DNS resolution unavailable for %s\n", host)
			return 1
		}
		addrs, err := ops.ResolveA(ctx, host, "")
		if err != nil || len(addrs) == 0 {
			fmt.Fprintf(stderr, "ping: resolve %s: %v\n", host, err)
			return 1
		}
		target = addrs[0]
	}

	fmt.Fprintf(stdout, "PING %s (%s)\n", host, target)
	id := uint16(time.Now().UnixNano() & 0xffff)
	var received int
	var minRTT, maxRTT, sumRTT time.Duration
	for seq := 1; seq <= count; seq++ {
		if err := ctx.Err(); err != nil {
			break
		}
		res, err := ops.Ping(ctx, target, id, uint16(seq), timeout)
		if err != nil {
			fmt.Fprintf(stdout, "seq=%d timeout/error: %v\n", seq, err)
		} else {
			received++
			if received == 1 || res.RTT < minRTT {
				minRTT = res.RTT
			}
			if res.RTT > maxRTT {
				maxRTT = res.RTT
			}
			sumRTT += res.RTT
			fmt.Fprintf(stdout, "%d bytes from %s: seq=%d ttl=%d time=%.2f ms\n",
				res.Bytes, res.Target, res.Seq, res.TTL, float64(res.RTT.Microseconds())/1000.0)
		}
		if seq < count {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
	}
	fmt.Fprintf(stdout, "--- %s ping statistics ---\n%d transmitted, %d received\n", host, count, received)
	if received > 0 {
		avg := sumRTT / time.Duration(received)
		fmt.Fprintf(stdout, "rtt min/avg/max = %.2f/%.2f/%.2f ms\n",
			float64(minRTT.Microseconds())/1000.0,
			float64(avg.Microseconds())/1000.0,
			float64(maxRTT.Microseconds())/1000.0)
		return 0
	}
	return 1
}

func (s *Session) cmdDNS(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.NetDiag
	if ops == nil || ops.ResolveA == nil {
		fmt.Fprintln(stderr, "dns: resolver unavailable")
		return 1
	}
	host := ""
	server := ""
	for _, a := range args {
		if strings.HasPrefix(a, "@") {
			server = strings.TrimPrefix(a, "@")
		} else if host == "" {
			host = a
		} else {
			fmt.Fprintln(stderr, "usage: dns <host> [@server]")
			return 1
		}
	}
	if host == "" {
		fmt.Fprintln(stderr, "usage: dns <host> [@server]")
		return 1
	}
	start := time.Now()
	addrs, err := ops.ResolveA(ctx, host, server)
	elapsed := time.Since(start)
	if err != nil {
		fmt.Fprintf(stderr, "dns: %s: %v\n", host, err)
		return 1
	}
	for _, a := range addrs {
		fmt.Fprintln(stdout, a)
	}
	fmt.Fprintf(stdout, "(%d record(s), %.1f ms)\n", len(addrs), float64(elapsed.Microseconds())/1000.0)
	return 0
}

func (s *Session) cmdNTP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.NetDiag
	if ops == nil || (ops.NTPStatus == nil && ops.NTPSync == nil) {
		fmt.Fprintln(stderr, "ntp: SNTP unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if ops.NTPStatus == nil {
			fmt.Fprintln(stderr, "ntp: status unavailable")
			return 1
		}
		st, ok := ops.NTPStatus()
		if !ok {
			fmt.Fprintln(stdout, "ntp: not configured")
			return 0
		}
		printNTPStatus(stdout, st)
		return 0
	case "sync":
		if ops.NTPSync == nil {
			fmt.Fprintln(stderr, "ntp: manual sync unavailable")
			return 1
		}
		syncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		st, err := ops.NTPSync(syncCtx)
		if err != nil {
			fmt.Fprintf(stderr, "ntp sync: %v\n", err)
			return 1
		}
		printNTPStatus(stdout, st)
		return 0
	default:
		fmt.Fprintln(stderr, "usage: ntp [status|sync]")
		return 1
	}
}

func printNTPStatus(stdout io.Writer, st NTPStatus) {
	fmt.Fprintf(stdout, "%-12s %t\n", "Synced:", st.Synced)
	if !st.LastSync.IsZero() {
		fmt.Fprintf(stdout, "%-12s %s\n", "LastSync:", st.LastSync.UTC().Format(time.RFC3339))
	}
	if st.Server != "" {
		fmt.Fprintf(stdout, "%-12s %s\n", "Server:", st.Server)
	}
	if st.RTT > 0 {
		fmt.Fprintf(stdout, "%-12s %.2f ms\n", "RTT:", float64(st.RTT.Microseconds())/1000.0)
	}
	fmt.Fprintf(stdout, "%-12s %d (errors=%d)\n", "SyncCount:", st.SyncCount, st.ErrorCnt)
	if st.LastErr != "" {
		fmt.Fprintf(stdout, "%-12s %s\n", "LastErr:", st.LastErr)
	}
}

func (s *Session) cmdUSB(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	hw := s.cfg.Tools.Hardware
	if hw == nil {
		fmt.Fprintln(stderr, "usb: USB diagnostics unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "eject":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: usb [status|eject]")
			return 1
		}
		if hw.USBStorageEject == nil {
			fmt.Fprintln(stderr, "usb eject: USB storage unavailable")
			return 1
		}
		if err := hw.USBStorageEject(ctx); err != nil {
			fmt.Fprintf(stderr, "usb eject: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Ejected /usb0 (safe to remove)")
		return 0
	case "status":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: usb [status|eject]")
			return 1
		}
	default:
		fmt.Fprintln(stderr, "usage: usb [status|eject]")
		return 1
	}

	if hw.USBInfo == nil {
		fmt.Fprintln(stderr, "usb: USB diagnostics unavailable")
		return 1
	}
	st, ok := hw.USBInfo()
	if !ok {
		fmt.Fprintln(stdout, "usb: unavailable")
		return 0
	}
	fmt.Fprintf(stdout, "%-12s %s\n", "Mode:", st.Mode)
	fmt.Fprintf(stdout, "%-12s keyboards=%d mice=%d gamepads=%d\n", "Wired:", st.Keyboards, st.Mice, st.Gamepads)
	fmt.Fprintf(stdout, "%-12s polls=%d errors=%d\n", "Metrics:", st.Polls, st.Errors)
	if len(st.Devices) == 0 {
		fmt.Fprintln(stdout, "Devices:     (none enumerated)")
	} else {
		fmt.Fprintf(stdout, "%-5s %-9s %-5s %-6s %s\n", "Addr", "VID:PID", "Class", "Speed", "Name")
		for _, d := range st.Devices {
			fmt.Fprintf(stdout, "%-5d %04x:%04x 0x%02x  %-6s %s\n", d.Address, d.Vendor, d.Product, d.Class, d.Speed, d.Name)
		}
	}
	if hw.USBStorageStatus != nil {
		ds, ok := hw.USBStorageStatus()
		if ok {
			switch {
			case ds.Mounted:
				mode := "rw"
				if !ds.Writable {
					mode = "ro"
				}
				label := ds.Label
				if label == "" {
					label = "(unlabeled)"
				}
				fmt.Fprintf(stdout, "%-12s mounted (/usb0) label=%q %s/%s %s free=%s/%s addr=%d\n",
					"Storage:", label, ds.Vendor, ds.Product, mode,
					formatBytes(ds.FreeBytes), formatBytes(ds.TotalBytes), ds.Address)
			case ds.Ejected:
				fmt.Fprintln(stdout, "Storage:     ejected (safe to remove; re-plug to remount)")
			case ds.Present && ds.Error != "":
				fmt.Fprintf(stdout, "Storage:     error (addr=%d): %s\n", ds.Address, ds.Error)
			case ds.Present:
				fmt.Fprintf(stdout, "Storage:     mounting (addr=%d)...\n", ds.Address)
			default:
				fmt.Fprintln(stdout, "Storage:     no drive")
			}
		}
	}
	return 0
}

func (s *Session) cmdHDMI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	hw := s.cfg.Tools.Hardware
	if hw == nil || (hw.HDMIStatus == nil && hw.HDMIReinit == nil) {
		fmt.Fprintln(stderr, "hdmi: HDMI controller unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if hw.HDMIStatus == nil {
			fmt.Fprintln(stderr, "hdmi: status unavailable")
			return 1
		}
		st, ok := hw.HDMIStatus()
		if !ok {
			fmt.Fprintln(stdout, "hdmi: unavailable")
			return 0
		}
		printHDMIStatus(stdout, st)
		return 0
	case "reinit":
		if hw.HDMIReinit == nil {
			fmt.Fprintln(stderr, "hdmi: reinit unavailable")
			return 1
		}
		st, err := hw.HDMIReinit(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "hdmi reinit: %v\n", err)
			return 1
		}
		printHDMIStatus(stdout, st)
		return 0
	default:
		fmt.Fprintln(stderr, "usage: hdmi [status|reinit]")
		return 1
	}
}

func printHDMIStatus(stdout io.Writer, st HDMISummary) {
	fmt.Fprintf(stdout, "%-14s 0x%02x\n", "ChipRev:", st.ChipRev)
	fmt.Fprintf(stdout, "%-14s hpd=%t sense=%t pll=%t\n", "Link:", st.HPD, st.MonitorSense, st.PLLLocked)
	if st.Width > 0 && st.Height > 0 {
		fmt.Fprintf(stdout, "%-14s %dx%d (vic=%d)\n", "Mode:", st.Width, st.Height, st.VIC)
	} else {
		fmt.Fprintf(stdout, "%-14s vic=%d\n", "Mode:", st.VIC)
	}
	fmt.Fprintf(stdout, "%-14s %t\n", "Audio48k:", st.Audio48k)
	if st.EDIDPresent {
		fmt.Fprintf(stdout, "%-14s %s %s\n", "Monitor:", st.Manufacturer, st.MonitorName)
	} else {
		fmt.Fprintf(stdout, "%-14s (no EDID)\n", "Monitor:")
	}
}

func (s *Session) cmdBT(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	hw := s.cfg.Tools.Hardware
	if hw == nil || hw.BTStatus == nil {
		fmt.Fprintln(stderr, "bt: Bluetooth unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		st, ok := hw.BTStatus()
		if !ok {
			fmt.Fprintln(stdout, "bt: unavailable")
			return 0
		}
		fmt.Fprintf(stdout, "%-12s %t", "Dongle:", st.DongleConnected)
		if st.DongleName != "" {
			fmt.Fprintf(stdout, " (%s)", st.DongleName)
		}
		fmt.Fprintln(stdout)
		fmt.Fprintf(stdout, "%-12s %t", "Pairing:", st.PairingActive)
		if st.PairingActive && st.PairingRemain > 0 {
			fmt.Fprintf(stdout, " (%s left)", st.PairingRemain.Round(time.Second))
		}
		fmt.Fprintln(stdout)
		fmt.Fprintf(stdout, "%-12s %d\n", "Connected:", st.ConnectedCount)
		if len(st.Devices) == 0 {
			fmt.Fprintln(stdout, "Devices:     (none)")
			return 0
		}
		fmt.Fprintf(stdout, "%-18s %-10s %-5s %-6s %s\n", "Address", "State", "Slot", "Kind", "Name")
		for _, d := range st.Devices {
			state := "bonded"
			if d.Connected && d.Bonded {
				state = "conn+bond"
			} else if d.Connected {
				state = "connected"
			}
			slot := "-"
			if d.Slot >= 0 {
				slot = strconv.Itoa(d.Slot)
			}
			fmt.Fprintf(stdout, "%-18s %-10s %-5s %-6s %s\n", d.Address, state, slot, d.Kind, d.Name)
		}
		return 0
	case "pair":
		if hw.BTStartPairing == nil {
			fmt.Fprintln(stderr, "bt: pairing unavailable")
			return 1
		}
		dur := 30 * time.Second
		if len(args) > 1 {
			sec, err := strconv.Atoi(args[1])
			if err != nil || sec < 5 || sec > 180 {
				fmt.Fprintln(stderr, "bt pair: duration seconds must be between 5 and 180")
				return 1
			}
			dur = time.Duration(sec) * time.Second
		}
		if err := hw.BTStartPairing(dur); err != nil {
			fmt.Fprintf(stderr, "bt pair: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "pairing enabled for %s\n", dur)
		return 0
	case "stop":
		if hw.BTStopPairing == nil {
			fmt.Fprintln(stderr, "bt: stop pairing unavailable")
			return 1
		}
		if err := hw.BTStopPairing(); err != nil {
			fmt.Fprintf(stderr, "bt stop: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "pairing stopped")
		return 0
	case "forget":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: bt forget <mac>")
			return 1
		}
		if hw.BTForget == nil {
			fmt.Fprintln(stderr, "bt: forget unavailable")
			return 1
		}
		if err := hw.BTForget(ctx, args[1]); err != nil {
			fmt.Fprintf(stderr, "bt forget: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "forgot %s\n", args[1])
		return 0
	default:
		fmt.Fprintln(stderr, "usage: bt [status|pair [secs]|stop|forget <mac>]")
		return 1
	}
}

func (s *Session) cmdCore(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.Core
	if ops == nil || ops.Status == nil {
		fmt.Fprintln(stderr, "core: core service unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		st, ok := ops.Status()
		if !ok {
			fmt.Fprintln(stdout, "core: unavailable")
			return 0
		}
		fmt.Fprintf(stdout, "%-14s %s\n", "State:", st.State)
		if st.CoreID != "" {
			fmt.Fprintf(stdout, "%-14s %s\n", "CoreID:", st.CoreID)
		}
		if st.PackageID != "" {
			fmt.Fprintf(stdout, "%-14s %s\n", "PackageID:", st.PackageID)
		}
		if st.PRShellPkg != "" {
			fmt.Fprintf(stdout, "%-14s %s\n", "PRShell:", st.PRShellPkg)
		}
		fmt.Fprintf(stdout, "%-14s owner=%d gen=%d\n", "Session:", st.Owner, st.Generation)
		if st.ROMReceipt != "" {
			fmt.Fprintf(stdout, "%-14s %s\n", "ROMReceipt:", st.ROMReceipt)
		}
		if st.DiskBytes > 0 || st.DiskSHA256 != "" {
			fmt.Fprintf(stdout, "%-14s %d bytes sha256=%s\n", "Disk:", st.DiskBytes, st.DiskSHA256)
		}
		if st.TapeBytes > 0 || st.TapeSHA256 != "" {
			fmt.Fprintf(stdout, "%-14s %d bytes sha256=%s\n", "Tape:", st.TapeBytes, st.TapeSHA256)
		}
		if st.LastError != "" {
			fmt.Fprintf(stdout, "%-14s %s\n", "LastError:", st.LastError)
		}
		return 0
	case "media":
		st, ok := ops.Status()
		if !ok || len(st.MediaUnits) == 0 {
			fmt.Fprintln(stdout, "(no media units)")
			return 0
		}
		for _, m := range st.MediaUnits {
			fmt.Fprintf(stdout, "unit=%d name=%-12s format=%-8s inserted=%t dirty=%t\n",
				m.Unit, m.Name, m.Format, m.Inserted, m.Dirty)
		}
		return 0
	case "stop":
		if ops.Stop == nil {
			fmt.Fprintln(stderr, "core: stop unavailable")
			return 1
		}
		if err := ops.Stop(ctx); err != nil {
			fmt.Fprintf(stderr, "core stop: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "core stopped")
		return 0
	default:
		fmt.Fprintln(stderr, "usage: core [status|media|stop]")
		return 1
	}
}

// printSSHLogin says how to log in after a change. A change to SSH that is
// already on closes its open sessions a moment later.
func (s *Session) printSSHLogin(ctx context.Context, stdout io.Writer) {
	if s.cfg.Tools.SSH.Status == nil {
		return
	}
	st, err := s.cfg.Tools.SSH.Status(ctx)
	switch {
	case err != nil:
	case st.Running:
		fmt.Fprintf(stdout, "SSH is on: user %q, port %d\n", st.Username, st.Port)
	default:
		fmt.Fprintln(stdout, "SSH is not running: it needs a wired network and FesOS's hardware random numbers")
	}
}

func (s *Session) cmdSSH(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.SSH
	if ops == nil {
		fmt.Fprintln(stderr, "ssh: SSH configuration unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if ops.Status == nil {
			fmt.Fprintln(stderr, "ssh: status unavailable")
			return 1
		}
		st, err := ops.Status(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "ssh: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "%-14s %t\n", "Configured:", st.Configured)
		fmt.Fprintf(stdout, "%-14s %t\n", "Running:", st.Running)
		if st.ListenAddr != "" {
			fmt.Fprintf(stdout, "%-14s %s\n", "Listen:", st.ListenAddr)
		}
		if st.Configured {
			fmt.Fprintf(stdout, "%-14s %d\n", "Port:", st.Port)
			fmt.Fprintf(stdout, "%-14s %s\n", "Username:", st.Username)
			fmt.Fprintf(stdout, "%-14s %t\n", "PasswordSet:", st.HasPassword)
			fmt.Fprintf(stdout, "%-14s %d\n", "AuthKeys:", st.AuthorizedKeys)
		} else {
			fmt.Fprintln(stdout, "To turn SSH on, set a password: ssh password <new-password>")
		}
		return 0
	case "enable":
		if len(args) < 3 || len(args) > 4 {
			fmt.Fprintln(stderr, "usage: ssh enable <user> <password> [port]")
			return 1
		}
		if ops.Enable == nil {
			fmt.Fprintln(stderr, "ssh: enable unavailable")
			return 1
		}
		port := uint16(22)
		if len(args) == 4 {
			p, err := strconv.Atoi(args[3])
			if err != nil || p < 1 || p > 65535 {
				fmt.Fprintln(stderr, "ssh: port must be between 1 and 65535")
				return 1
			}
			port = uint16(p)
		}
		if err := ops.Enable(ctx, args[1], args[2], port); err != nil {
			fmt.Fprintf(stderr, "ssh enable: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "SSH login saved")
		s.printSSHLogin(ctx, stdout)
		return 0
	case "password":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: ssh password <new-password>")
			return 1
		}
		if ops.SetPassword == nil {
			fmt.Fprintln(stderr, "ssh: password update unavailable")
			return 1
		}
		if err := ops.SetPassword(ctx, args[1]); err != nil {
			fmt.Fprintf(stderr, "ssh password: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "SSH password saved")
		s.printSSHLogin(ctx, stdout)
		return 0
	case "port":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: ssh port <port>")
			return 1
		}
		if ops.SetPort == nil {
			fmt.Fprintln(stderr, "ssh: port update unavailable")
			return 1
		}
		p, err := strconv.Atoi(args[1])
		if err != nil || p < 1 || p > 65535 {
			fmt.Fprintln(stderr, "ssh: port must be between 1 and 65535")
			return 1
		}
		if err := ops.SetPort(ctx, uint16(p)); err != nil {
			fmt.Fprintf(stderr, "ssh port: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "SSH port saved")
		s.printSSHLogin(ctx, stdout)
		return 0
	case "disable":
		if ops.Disable == nil {
			fmt.Fprintln(stderr, "ssh: disable unavailable")
			return 1
		}
		if err := ops.Disable(ctx); err != nil {
			fmt.Fprintf(stderr, "ssh disable: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "SSH is off and its login is deleted")
		return 0
	default:
		fmt.Fprintln(stderr, "usage: ssh [status|enable <user> <password> [port]|password <pw>|port <p>|disable]")
		return 1
	}
}

func printDevModeStatus(stdout io.Writer, st DevModeStatus) {
	fmt.Fprintf(stdout, "%-14s %t\n", "Enabled:", st.Enabled)
	fmt.Fprintf(stdout, "%-14s %t\n", "Hold:", st.Hold)
}

func (s *Session) cmdDevMode(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.DevMode
	if ops == nil {
		fmt.Fprintln(stderr, "devmode: Developer Mode unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: devmode [status|on|off|hold on|hold off]")
			return 1
		}
		if ops.Get == nil {
			fmt.Fprintln(stderr, "devmode: status unavailable")
			return 1
		}
		st, err := ops.Get(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "devmode: %v\n", err)
			return 1
		}
		printDevModeStatus(stdout, st)
		return 0
	case "on":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: devmode on")
			return 1
		}
		if ops.Get == nil || ops.Set == nil {
			fmt.Fprintln(stderr, "devmode: update unavailable")
			return 1
		}
		cur, err := ops.Get(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "devmode: %v\n", err)
			return 1
		}
		st, err := ops.Set(ctx, true, cur.Hold)
		if err != nil {
			fmt.Fprintf(stderr, "devmode on: %v\n", err)
			return 1
		}
		printDevModeStatus(stdout, st)
		return 0
	case "off":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: devmode off")
			return 1
		}
		if ops.Set == nil {
			fmt.Fprintln(stderr, "devmode: update unavailable")
			return 1
		}
		st, err := ops.Set(ctx, false, false)
		if err != nil {
			fmt.Fprintf(stderr, "devmode off: %v\n", err)
			return 1
		}
		printDevModeStatus(stdout, st)
		return 0
	case "hold":
		if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
			fmt.Fprintln(stderr, "usage: devmode hold <on|off>")
			return 1
		}
		if ops.Get == nil || ops.Set == nil {
			fmt.Fprintln(stderr, "devmode: update unavailable")
			return 1
		}
		cur, err := ops.Get(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "devmode: %v\n", err)
			return 1
		}
		wantHold := args[1] == "on"
		if wantHold && !cur.Enabled {
			fmt.Fprintln(stderr, "devmode hold on: Developer Mode is disabled (run 'devmode on' first)")
			return 1
		}
		st, err := ops.Set(ctx, cur.Enabled, wantHold)
		if err != nil {
			fmt.Fprintf(stderr, "devmode hold: %v\n", err)
			return 1
		}
		printDevModeStatus(stdout, st)
		return 0
	default:
		fmt.Fprintln(stderr, "usage: devmode [status|on|off|hold on|hold off]")
		return 1
	}
}
