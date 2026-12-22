// SPDX-License-Identifier: GPL-3.0-or-later

package bootconfig

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"
)

type memFS struct {
	files   map[string][]byte
	flushes int
}

func newMemFS() *memFS { return &memFS{files: map[string][]byte{}} }

func (m *memFS) Open(name string) (fs.File, error) {
	data, ok := m.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &memFile{name: name, r: bytes.NewReader(data), size: int64(len(data))}, nil
}

func (m *memFS) CreateFile(_ context.Context, name string, data []byte) error {
	cp := make([]byte, len(data))
	copy(cp, data)
	m.files[name] = cp
	return nil
}

func (m *memFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	return m.CreateFile(context.Background(), name, data)
}

func (m *memFS) MkdirAll(context.Context, string) error { return nil }

func (m *memFS) RemoveFile(_ context.Context, name string) error {
	if _, ok := m.files[name]; !ok {
		return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
	}
	delete(m.files, name)
	return nil
}

type memFile struct {
	name string
	r    *bytes.Reader
	size int64
}

func (f *memFile) Stat() (fs.FileInfo, error) { return memInfo{name: f.name, size: f.size}, nil }
func (f *memFile) Read(p []byte) (int, error) { return f.r.Read(p) }
func (f *memFile) Close() error               { return nil }

type memInfo struct {
	name string
	size int64
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) Mode() fs.FileMode  { return 0o644 }
func (i memInfo) ModTime() time.Time { return time.Time{} }
func (i memInfo) IsDir() bool        { return false }
func (i memInfo) Sys() any           { return nil }

func TestFSCheckRequestRoundTripAndValidation(t *testing.T) {
	req := FSCheckRequest{Target: FSCheckTargetAll, Return: OSLinux}
	raw, err := EncodeFSCheckRequest(req)
	if err != nil {
		t.Fatalf("EncodeFSCheckRequest: %v", err)
	}
	got, err := ParseFSCheckRequest(raw)
	if err != nil {
		t.Fatalf("ParseFSCheckRequest: %v", err)
	}
	if got != req {
		t.Fatalf("round-trip mismatch: got %+v want %+v", got, req)
	}

	bad := []string{
		"",
		"format=2\ntarget=fat\nreturn=fesos\n",
		"format=1\ntarget=ext4\nreturn=fesos\n",
		"format=1\ntarget=fat\nreturn=dos\n",
		"format=1\ntarget=fat\ntarget=all\nreturn=fesos\n",
		"format=1\ntarget=fat\nreturn=fesos\nextra=1\n",
		"format=1\ntarget=fat\n",
		"format=1\nnotkv\n",
		"format=1\ntarget=fat\nreturn=fesos\n\x00",
		strings.Repeat("a", FSCheckReqMaxBytes+1),
	}
	for _, tc := range bad {
		if _, err := ParseFSCheckRequest([]byte(tc)); !errors.Is(err, ErrInvalidFSCheckReq) {
			t.Fatalf("expected ErrInvalidFSCheckReq for %q, got %v", tc, err)
		}
	}
}

func TestFSCheckLoadSaveClearAndLogTruncation(t *testing.T) {
	m := newMemFS()
	ctx := context.Background()

	if _, present, err := LoadFSCheckRequest(m); present || err != nil {
		t.Fatalf("expected absent request, got present=%t err=%v", present, err)
	}
	req := FSCheckRequest{Target: FSCheckTargetFAT, Return: OSFesOS}
	if err := SaveFSCheckRequest(ctx, m, req); err != nil {
		t.Fatalf("SaveFSCheckRequest: %v", err)
	}
	got, present, err := LoadFSCheckRequest(m)
	if !present || err != nil || got != req {
		t.Fatalf("LoadFSCheckRequest: got=%+v present=%t err=%v", got, present, err)
	}
	cleared, err := ClearFSCheckRequest(ctx, m)
	if !cleared || err != nil {
		t.Fatalf("ClearFSCheckRequest: cleared=%t err=%v", cleared, err)
	}
	if cleared, err := ClearFSCheckRequest(ctx, m); cleared || err != nil {
		t.Fatalf("second ClearFSCheckRequest: cleared=%t err=%v", cleared, err)
	}

	if _, present, err := LoadFSCheckLog(m); present || err != nil {
		t.Fatalf("expected absent log, got present=%t err=%v", present, err)
	}
	big := strings.Repeat("ok\r\n", FSCheckLogMaxBytes)
	if err := SaveFSCheckLog(ctx, m, big); err != nil {
		t.Fatalf("SaveFSCheckLog: %v", err)
	}
	logText, present, err := LoadFSCheckLog(m)
	if !present || err != nil {
		t.Fatalf("LoadFSCheckLog: present=%t err=%v", present, err)
	}
	if len(logText) != FSCheckLogMaxBytes || strings.Contains(logText, "\r") || !strings.HasSuffix(logText, "\n") {
		t.Fatalf("unexpected bounded log len=%d suffix=%q", len(logText), logText[len(logText)-2:])
	}
}

func TestRunPendingFSCheckNoOpAndRepairAndCorrupt(t *testing.T) {
	ctx := context.Background()

	// 1. No request: complete no-op.
	m := newMemFS()
	called := false
	out := RunPendingFSCheck(ctx, m, func() error { m.flushes++; return nil }, func(context.Context) (FSCheckFATSummary, error) {
		called = true
		return FSCheckFATSummary{}, nil
	}, nil)
	if out.Ran || called || m.flushes != 0 {
		t.Fatalf("expected no-op, got out=%+v called=%t flushes=%d", out, called, m.flushes)
	}

	// 2. Corrupt request: logs error, clears request, never reboots to linux.
	m.files[FSCheckReqPath] = []byte("garbage")
	out = RunPendingFSCheck(ctx, m, func() error { m.flushes++; return nil }, nil, nil)
	if !out.Ran || out.Err == nil || out.RebootToLinux {
		t.Fatalf("unexpected corrupt outcome: %+v", out)
	}
	if _, present, _ := LoadFSCheckRequest(m); present {
		t.Fatalf("corrupt request must be cleared")
	}
	if logText, present, _ := LoadFSCheckLog(m); !present || !strings.Contains(logText, "result=ERROR") {
		t.Fatalf("expected ERROR log, got present=%t %q", present, logText)
	}

	// 3. Valid target=all, return=linux with default=fesos sets next=linux and clears request.
	m = newMemFS()
	_ = Save(ctx, m, Config{Default: OSFesOS})
	_ = SaveFSCheckRequest(ctx, m, FSCheckRequest{Target: FSCheckTargetAll, Return: OSLinux})
	out = RunPendingFSCheck(ctx, m, func() error { m.flushes++; return nil },
		func(context.Context) (FSCheckFATSummary, error) {
			return FSCheckFATSummary{
				Label:          "FESBOOT",
				OrphanClusters: 512,
				Repairs:        []string{"reclaimed 512 orphan cluster(s)"},
				Clean:          true,
			}, nil
		},
		func(context.Context) (FSCheckExt4Summary, error) {
			return FSCheckExt4Summary{Label: "FESDATA3", CleanState: true, SuperblockCsumOK: true, RootInodeOK: true, Clean: true}, nil
		},
	)
	if !out.Ran || !out.FATClean || !out.Ext4Checked || !out.Ext4Clean || !out.RebootToLinux || out.Orphans != 512 || out.Repairs != 1 || out.Err != nil {
		t.Fatalf("unexpected repair outcome: %+v", out)
	}
	if _, present, _ := LoadFSCheckRequest(m); present {
		t.Fatalf("request must be cleared after run")
	}
	cfg, _, _ := Load(m)
	if cfg.Next != OSLinux || cfg.Default != OSFesOS {
		t.Fatalf("expected next=linux default=fesos, got %+v", cfg)
	}
	logText, present, _ := LoadFSCheckLog(m)
	if !present || !strings.Contains(logText, "result=CLEAN") || !strings.Contains(logText, "reclaimed 512 orphan cluster(s)") || !strings.Contains(logText, "ext4 (/fesdata3): CLEAN") {
		t.Fatalf("unexpected log: present=%t %q", present, logText)
	}

	// 4. Valid target=fat, return=linux with default=linux clears next=fesos instead of pinning next=linux.
	m = newMemFS()
	_ = Save(ctx, m, Config{Default: OSLinux, Next: OSFesOS})
	_ = SaveFSCheckRequest(ctx, m, FSCheckRequest{Target: FSCheckTargetFAT, Return: OSLinux})
	out = RunPendingFSCheck(ctx, m, func() error { m.flushes++; return nil },
		func(context.Context) (FSCheckFATSummary, error) {
			return FSCheckFATSummary{Clean: true}, nil
		}, nil)
	if !out.RebootToLinux || out.Err != nil {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	cfg, _, _ = Load(m)
	if cfg.Default != OSLinux || cfg.Next != "" {
		t.Fatalf("expected default=linux next='', got %+v", cfg)
	}

	// 5. Checker timeout still persists log, clears request, and updates return OS via live cleanup context.
	m = newMemFS()
	_ = Save(ctx, m, Config{Default: OSFesOS})
	_ = SaveFSCheckRequest(ctx, m, FSCheckRequest{Target: FSCheckTargetFAT, Return: OSLinux})
	expiredCtx, cancel := context.WithCancel(context.Background())
	out = RunPendingFSCheck(expiredCtx, m, func() error { m.flushes++; return nil },
		func(context.Context) (FSCheckFATSummary, error) {
			cancel()
			return FSCheckFATSummary{}, context.DeadlineExceeded
		}, nil)
	if !out.Ran || !errors.Is(out.Err, context.DeadlineExceeded) || !out.RebootToLinux {
		t.Fatalf("unexpected timeout outcome: %+v", out)
	}
	if _, present, _ := LoadFSCheckRequest(m); present {
		t.Fatalf("timed-out request must still be cleared")
	}
	if logText, present, _ := LoadFSCheckLog(m); !present || !strings.Contains(logText, "result=ERROR") {
		t.Fatalf("expected ERROR log after timeout, got present=%t %q", present, logText)
	}
	cfg, _, _ = Load(m)
	if cfg.Next != OSLinux {
		t.Fatalf("expected next=linux persisted after timeout, got %+v", cfg)
	}

	// 6. Flush failure must suppress RebootToLinux when return selection may not be persisted.
	m = newMemFS()
	_ = Save(ctx, m, Config{Default: OSFesOS})
	_ = SaveFSCheckRequest(ctx, m, FSCheckRequest{Target: FSCheckTargetFAT, Return: OSLinux})
	out = RunPendingFSCheck(ctx, m, func() error { return errors.New("flush failed") },
		func(context.Context) (FSCheckFATSummary, error) {
			return FSCheckFATSummary{Clean: true}, nil
		}, nil)
	if out.RebootToLinux || out.Err == nil {
		t.Fatalf("expected RebootToLinux=false on flush error, got %+v", out)
	}
}
