// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"fmt"
	"io"
)

func (s *Session) cmdStorage(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.Storage
	if ops == nil || ops.Status == nil {
		fmt.Fprintln(stderr, "storage: storage controller unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: storage [status|expand|cleanup]")
			return 1
		}
		st, err := ops.Status(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "storage status: %v\n", err)
			return 1
		}
		printStorageSummary(stdout, st)
		return 0
	case "expand":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: storage expand")
			return 1
		}
		if ops.Expand == nil {
			fmt.Fprintln(stderr, "storage expand: unavailable")
			return 1
		}
		res, err := ops.Expand(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "storage expand: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "expanded FESDATA3 (action=%s)\n", res.Action)
		printStorageSummary(stdout, res.Storage)
		return 0
	case "cleanup":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: storage cleanup")
			return 1
		}
		if ops.Cleanup == nil {
			fmt.Fprintln(stderr, "storage cleanup: unavailable")
			return 1
		}
		res, err := ops.Cleanup(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "storage cleanup: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "removed %d unused staged file(s) (%s)\n", res.DeletedObjects, formatBytes(uint64(max(res.DeletedBytes, 0))))
		fmt.Fprintf(stdout, "Filesystem:  total=%s free=%s\n", formatBytes(res.Storage.DiskTotalBytes), formatBytes(res.Storage.DiskFreeBytes))
		return 0
	default:
		fmt.Fprintln(stderr, "usage: storage [status|expand|cleanup]")
		return 1
	}
}

func printStorageSummary(w io.Writer, st StorageSummary) {
	if st.Available {
		fmt.Fprintln(w, "FESDATA3:    available")
	} else {
		fmt.Fprintln(w, "FESDATA3:    unavailable")
	}
	action := st.Action
	if action == "" {
		action = "none"
	}
	fmt.Fprintf(w, "Action:      %s\n", action)
	fmt.Fprintf(w, "CanExpand:   %t\n", st.CanExpand)
	if st.Reason != "" {
		fmt.Fprintf(w, "Reason:      %s\n", st.Reason)
	}
	if st.Available {
		fmt.Fprintf(w, "Partition:   p%d current=%s target=%s expandable=%s disk=%s\n",
			st.PartitionIndex,
			formatBytes(st.CurrentBytes),
			formatBytes(st.TargetBytes),
			formatBytes(st.ExpandableBytes),
			formatBytes(st.DiskBytes),
		)
	}
	fmt.Fprintf(w, "Filesystem:  total=%s free=%s\n", formatBytes(st.DiskTotalBytes), formatBytes(st.DiskFreeBytes))
	if st.CleanupAvail {
		fmt.Fprintf(w, "Temp files:  %d object(s), %s\n", st.UnusedObjects, formatBytes(uint64(max(st.UnusedBytes, 0))))
	} else {
		fmt.Fprintln(w, "Temp files:  unavailable")
	}
}
