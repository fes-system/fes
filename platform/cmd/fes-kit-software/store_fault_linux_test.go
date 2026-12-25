//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestStoreFaultsNeedThreeDamagedStartsInARow(t *testing.T) {
	damaged := fmt.Errorf("persistent software state blocked: %w", &fs.PathError{Op: "open", Path: "releases", Err: unix.EBADMSG})
	f := &storeFaults{}
	for range storeFaultLimit - 1 {
		if err := f.note(damaged); err != damaged || f.damage() != nil {
			t.Fatalf("after %d: %v, %v", f.count, err, f.damage())
		}
	}
	f.note(errors.New("software store identity changed"))
	if f.count != 0 {
		t.Fatal("another failure must start the count again")
	}
	for range storeFaultLimit {
		f.note(damaged)
	}
	if err := f.damage(); err == nil || !strings.Contains(err.Error(), "factory software") || !strings.Contains(err.Error(), "releases") {
		t.Fatalf("damage = %v", err)
	}
	f.note(errors.New("factory start failed"))
	if f.damage() == nil {
		t.Fatal("the decision must hold until the next start of the kit")
	}
}

func TestStoreDamagedNeverCoversAFailedCheck(t *testing.T) {
	helper := func(code int) error {
		return fmt.Errorf("kit data prepare: %w", exec.CommandContext(context.Background(), "sh", "-c", fmt.Sprintf("exit %d", code)).Run())
	}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"none", nil, false},
		{"directory checksum", &fs.PathError{Op: "readdir", Path: "x", Err: unix.EBADMSG}, true},
		{"broken structure", unix.EUCLEAN, true},
		{"read error", unix.EIO, true},
		{"helper: damaged", helper(5), true},
		{"helper: absent", helper(3), false},
		{"helper: update pending", helper(4), false},
		{"helper: other failure", helper(1), false},
		{"wrong content hash", errors.New("payload digest mismatch"), false},
		{"wrong owner", &fs.PathError{Op: "open", Path: "x", Err: unix.EACCES}, false},
		{"partition full", unix.ENOSPC, false},
	} {
		if got := storeDamaged(tc.err); got != tc.want {
			t.Errorf("%s: storeDamaged(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}
