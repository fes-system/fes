// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestStorageCommand(t *testing.T) {
	st := StorageSummary{
		Available:       true,
		Action:          "expand",
		CanExpand:       true,
		PartitionIndex:  3,
		CurrentBytes:    4 << 30,
		TargetBytes:     32 << 30,
		ExpandableBytes: 28 << 30,
		DiskBytes:       32 << 30,
		DiskTotalBytes:  4 << 30,
		DiskFreeBytes:   2 << 30,
		CleanupAvail:    true,
		UnusedObjects:   3,
		UnusedBytes:     1024 * 1024,
	}
	var expandErr error
	s := NewSession(Config{
		FS: newMemFS(true),
		Tools: Tools{
			Storage: &StorageOps{
				Status: func(context.Context) (StorageSummary, error) { return st, nil },
				Expand: func(context.Context) (StorageExpandResult, error) {
					if expandErr != nil {
						return StorageExpandResult{}, expandErr
					}
					st.Action = "none"
					st.CanExpand = false
					st.CurrentBytes = st.TargetBytes
					st.ExpandableBytes = 0
					st.DiskTotalBytes = 32 << 30
					st.DiskFreeBytes = 30 << 30
					return StorageExpandResult{Action: "expand", Storage: st}, nil
				},
				Cleanup: func(context.Context) (StorageCleanupResult, error) {
					deleted := st.UnusedObjects
					delBytes := st.UnusedBytes
					st.UnusedObjects = 0
					st.UnusedBytes = 0
					return StorageCleanupResult{DeletedObjects: deleted, DeletedBytes: delBytes, Storage: st}, nil
				},
			},
		},
	})
	run := func(cmd string) (string, string, int) {
		var out, errBuf bytes.Buffer
		rc := s.Exec(context.Background(), cmd, nil, &out, &errBuf)
		return out.String(), errBuf.String(), rc
	}

	out, errOut, rc := run("storage status")
	if rc != 0 || errOut != "" || !strings.Contains(out, "FESDATA3:    available") || !strings.Contains(out, "CanExpand:   true") || !strings.Contains(out, "3 object(s)") {
		t.Fatalf("storage status: rc=%d out=%q err=%q", rc, out, errOut)
	}
	out, errOut, rc = run("storage cleanup")
	if rc != 0 || errOut != "" || !strings.Contains(out, "removed 3 unused staged file(s)") {
		t.Fatalf("storage cleanup: rc=%d out=%q err=%q", rc, out, errOut)
	}
	out, errOut, rc = run("storage expand")
	if rc != 0 || errOut != "" || !strings.Contains(out, "expanded FESDATA3 (action=expand)") || !strings.Contains(out, "CanExpand:   false") {
		t.Fatalf("storage expand: rc=%d out=%q err=%q", rc, out, errOut)
	}
	expandErr = errors.New("nothing to expand")
	if _, errOut, rc := run("storage expand"); rc == 0 || !strings.Contains(errOut, "nothing to expand") {
		t.Fatalf("expected expand error, got rc=%d err=%q", rc, errOut)
	}
	if _, errOut, rc := run("storage bogus"); rc == 0 || !strings.Contains(errOut, "usage: storage") {
		t.Fatalf("expected usage error, got rc=%d err=%q", rc, errOut)
	}

	// Cleanup unavailable reports cleanly.
	s2 := NewSession(Config{
		FS: newMemFS(true),
		Tools: Tools{
			Storage: &StorageOps{
				Status: func(context.Context) (StorageSummary, error) { return StorageSummary{}, nil },
			},
		},
	})
	var out2, err2 bytes.Buffer
	if rc := s2.Exec(context.Background(), "storage cleanup", nil, &out2, &err2); rc == 0 || !strings.Contains(err2.String(), "unavailable") {
		t.Fatalf("expected cleanup unavailable, got rc=%d err=%q", rc, err2.String())
	}
}
