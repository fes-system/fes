// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestCopyRecursiveAndGuards(t *testing.T) {
	fsys := newMemFS(true)
	ctx := context.Background()
	if err := fsys.MkdirAll(ctx, "src/sub/empty"); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "src/root.txt", []byte("root")); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "src/sub/deep.bin", []byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	if err := fsys.ReplaceFile(ctx, "plain.txt", []byte("hi")); err != nil {
		t.Fatal(err)
	}

	s := NewSession(Config{FS: fsys, MaxWriteBytes: 64})
	run := func(cmd string) (string, string, int) {
		var out, errBuf bytes.Buffer
		rc := s.Exec(ctx, cmd, nil, &out, &errBuf)
		return out.String(), errBuf.String(), rc
	}

	// Single file copy succeeds quietly.
	if out, errOut, rc := run("cp /plain.txt /plain2.txt"); rc != 0 || out != "" || errOut != "" {
		t.Fatalf("single cp: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if got, err := fsys.ReadFile("plain2.txt"); err != nil || string(got) != "hi" {
		t.Fatalf("plain2.txt = %q err=%v", got, err)
	}

	// Directory copy without -r fails.
	if _, errOut, rc := run("cp /src /dst"); rc == 0 || !strings.Contains(errOut, "use -r") {
		t.Fatalf("expected use -r error, got rc=%d err=%q", rc, errOut)
	}

	// Recursive copy preserves nested files and empty dirs.
	if out, errOut, rc := run("cp -r /src /dst"); rc != 0 || !strings.Contains(out, "copied 2 file(s), 3 dir(s)") {
		t.Fatalf("cp -r: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if got, err := fsys.ReadFile("dst/sub/deep.bin"); err != nil || string(got) != "0123456789" {
		t.Fatalf("dst/sub/deep.bin = %q err=%v", got, err)
	}
	if info, err := fsys.Stat("dst/sub/empty"); err != nil || !info.IsDir() {
		t.Fatalf("expected empty dir preserved, got info=%v err=%v", info, err)
	}

	// Copy directory into existing directory nests basename.
	if err := fsys.MkdirAll(ctx, "bucket"); err != nil {
		t.Fatal(err)
	}
	if _, errOut, rc := run("cp -R /src /bucket"); rc != 0 {
		t.Fatalf("cp -R into existing dir: rc=%d err=%q", rc, errOut)
	}
	if got, err := fsys.ReadFile("bucket/src/root.txt"); err != nil || string(got) != "root" {
		t.Fatalf("bucket/src/root.txt = %q err=%v", got, err)
	}

	// Self / descendant copy rejected.
	if _, errOut, rc := run("cp -r /src /src/sub/loop"); rc == 0 || !strings.Contains(errOut, "into itself") {
		t.Fatalf("expected self copy error, got rc=%d err=%q", rc, errOut)
	}
	if _, errOut, rc := run("cp -r /src /src"); rc == 0 || !strings.Contains(errOut, "into itself") {
		t.Fatalf("expected same dir copy error, got rc=%d err=%q", rc, errOut)
	}

	// Directory onto existing file rejected.
	if _, errOut, rc := run("cp -r /src /plain.txt"); rc == 0 || !strings.Contains(errOut, "non-directory") {
		t.Fatalf("expected non-directory error, got rc=%d err=%q", rc, errOut)
	}

	// MaxWriteBytes enforced.
	if err := fsys.ReplaceFile(ctx, "src/big.bin", bytes.Repeat([]byte("x"), 100)); err != nil {
		t.Fatal(err)
	}
	if _, errOut, rc := run("cp -r /src /dst2"); rc == 0 || !strings.Contains(errOut, ErrTooLarge.Error()) {
		t.Fatalf("expected ErrTooLarge, got rc=%d err=%q", rc, errOut)
	}
}
