// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type stubProgramStorageHandler struct {
	status hostclient.LibraryStorage
	err    error
	calls  int
}

func (s *stubProgramStorageHandler) StorageStatus(context.Context) (hostclient.LibraryStorage, error) {
	if s.err != nil {
		return hostclient.LibraryStorage{}, s.err
	}
	return s.status, nil
}

func (s *stubProgramStorageHandler) ExpandDataPartition(context.Context) (hostclient.DataPartitionExpandResult, error) {
	s.calls++
	if s.err != nil {
		return hostclient.DataPartitionExpandResult{}, s.err
	}
	if s.status.DataPartition == nil || !s.status.DataPartition.CanExpand {
		return hostclient.DataPartitionExpandResult{}, ext4.ErrNothingToExpand
	}
	next := s.status
	dp := *s.status.DataPartition
	action := dp.Action
	dp.CurrentBytes = dp.TargetBytes
	dp.ExpandableBytes = 0
	dp.CanExpand = false
	dp.Action = "none"
	dp.Reason = "data partition already fills disk"
	next.DataPartition = &dp
	next.DiskTotalBytes = int64(dp.TargetBytes)
	next.DiskFreeBytes = int64(dp.TargetBytes) - 1024
	s.status = next
	return hostclient.DataPartitionExpandResult{
		Action:  action,
		Storage: next,
	}, nil
}

func TestProgramBackendStorageStatusAndExpand(t *testing.T) {
	_, b, c := backendFixture(t)
	ctx := context.Background()

	// Without handler attached, routes return 404 unsupported.
	if _, err := c.LibraryStorage(ctx); err == nil {
		t.Fatal("expected LibraryStorage to fail when no handler is set")
	}

	h := &stubProgramStorageHandler{
		status: hostclient.LibraryStorage{
			DiskFreeBytes:  4 << 30,
			DiskTotalBytes: 8 << 30,
			DataPartition: &hostclient.DataPartitionStatus{
				Available:       true,
				Action:          "expand",
				CanExpand:       true,
				PartitionIndex:  3,
				CurrentBytes:    8 << 30,
				TargetBytes:     64 << 30,
				DiskBytes:       64 << 30,
				ExpandableBytes: 56 << 30,
			},
		},
	}
	b.SetStorageHandler(h)

	st, err := c.LibraryStorage(ctx)
	if err != nil {
		t.Fatalf("LibraryStorage: %v", err)
	}
	if st.DataPartition == nil || !st.DataPartition.CanExpand || st.DataPartition.Action != "expand" {
		t.Fatalf("unexpected storage status: %+v", st)
	}

	res, err := c.ExpandDataPartition(ctx)
	if err != nil {
		t.Fatalf("ExpandDataPartition: %v", err)
	}
	if res.Action != "expand" || res.Storage.DiskTotalBytes != 64<<30 || res.Storage.DataPartition == nil || res.Storage.DataPartition.CanExpand {
		t.Fatalf("unexpected expand result: %+v", res)
	}
	if h.calls != 1 {
		t.Fatalf("expand calls = %d, want 1", h.calls)
	}

	// Second expand returns conflict because partition already fills disk.
	if _, err := c.ExpandDataPartition(ctx); err == nil {
		t.Fatal("expected second ExpandDataPartition to fail with conflict")
	}

	// While a core is running, ProgramBackend refuses expand with NOT_READY.
	h.status.DataPartition.CanExpand = true
	h.status.DataPartition.Action = "expand"
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if _, err := c.ExpandDataPartition(ctx); err == nil {
		t.Fatal("expected ExpandDataPartition while running core to fail")
	}
	if _, err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

type stubUnusedMediaStorageHandler struct {
	*stubProgramStorageHandler
	cleanupCalls int
	cleanupErr   error
}

func (s *stubUnusedMediaStorageHandler) RemoveUnusedMedia(context.Context) (hostclient.UnusedMediaCleanup, error) {
	s.cleanupCalls++
	if s.cleanupErr != nil {
		return hostclient.UnusedMediaCleanup{}, s.cleanupErr
	}
	deletedCount := s.status.UnusedObjects
	deletedBytes := s.status.UnusedBytes
	s.status.UnusedObjects = 0
	s.status.UnusedBytes = 0
	return hostclient.UnusedMediaCleanup{
		DeletedObjects: deletedCount,
		DeletedBytes:   deletedBytes,
		Storage:        s.status,
	}, nil
}

func TestProgramBackendUnusedMediaCleanup(t *testing.T) {
	_, b, c := backendFixture(t)
	ctx := context.Background()

	// Handler without ProgramUnusedMediaCleaner returns 404 unsupported.
	base := &stubProgramStorageHandler{
		status: hostclient.LibraryStorage{UnusedObjects: 2, UnusedBytes: 4096},
	}
	b.SetStorageHandler(base)
	if _, err := c.RemoveUnusedMedia(ctx); err == nil {
		t.Fatal("expected RemoveUnusedMedia to fail when handler does not implement ProgramUnusedMediaCleaner")
	}

	h := &stubUnusedMediaStorageHandler{stubProgramStorageHandler: base}
	b.SetStorageHandler(h)

	res, err := c.RemoveUnusedMedia(ctx)
	if err != nil {
		t.Fatalf("RemoveUnusedMedia: %v", err)
	}
	if res.DeletedObjects != 2 || res.DeletedBytes != 4096 || res.Storage.UnusedObjects != 0 || res.Storage.UnusedBytes != 0 || h.cleanupCalls != 1 {
		t.Fatalf("unexpected cleanup result: %+v calls=%d", res, h.cleanupCalls)
	}

	// While a core is running, ProgramBackend refuses cleanup with NOT_READY.
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if _, err := c.RemoveUnusedMedia(ctx); err == nil {
		t.Fatal("expected RemoveUnusedMedia while running core to fail")
	}
	if _, err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

type stubContentPageProvider struct {
	info hostclient.ContentPage
}

func (s *stubContentPageProvider) ContentPageInfo() hostclient.ContentPage { return s.info }

func TestProgramBackendContentPage(t *testing.T) {
	_, b, c := backendFixture(t)
	ctx := context.Background()

	if _, err := c.ContentPage(ctx); err == nil {
		t.Fatal("expected ContentPage to fail with 404 when provider is unset")
	}

	b.SetContentPageProvider(&stubContentPageProvider{})
	if _, err := c.ContentPage(ctx); err == nil {
		t.Fatal("expected ContentPage to fail when port is 0")
	}

	b.SetContentPageProvider(&stubContentPageProvider{info: hostclient.ContentPage{Port: 8080, PIN: "654321"}})
	got, err := c.ContentPage(ctx)
	if err != nil {
		t.Fatalf("ContentPage: %v", err)
	}
	if got.Port != 8080 || got.PIN != "654321" {
		t.Fatalf("ContentPage = %+v, want {8080 654321}", got)
	}
}

func TestProgramServiceRunWithStorageIfMediaIdle(t *testing.T) {
	ctx := context.Background()
	f, _, _ := newSharedMenuFixture(t)
	f.r.f.loader.boot.cpu = &tapeCPU{
		CPUTransport: f.r.f.loader.boot.cpu.(CPUTransport),
		base:         f.r.f.cpu.computerCPU,
		files:        f.r.f.files,
	}
	req, _, _ := addROMProgram(t, f.r, 0, 8192)
	addGameTape(t, f.r.f, &req, make([]byte, 1025))

	sess, err := f.s.Launch(ctx, f.s.Status().Generation, req)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}

	if err := f.s.RunWithStorageIfMediaIdle(ctx, req.Tape.Path, func(context.Context) error {
		t.Fatal("callback must not run while active media is running")
		return nil
	}); !errors.Is(err, ErrMediaBusy) {
		t.Fatalf("RunWithStorageIfMediaIdle(active) = %v, want ErrMediaBusy", err)
	}

	otherRan := false
	if err := f.s.RunWithStorageIfMediaIdle(ctx, "fesdata3/games/zx81/other.p", func(context.Context) error {
		otherRan = true
		return nil
	}); err != nil || !otherRan {
		t.Fatalf("RunWithStorageIfMediaIdle(other) err=%v ran=%t", err, otherRan)
	}

	if _, err := f.s.Return(ctx, sess); err != nil {
		t.Fatalf("Return: %v", err)
	}

	idleRan := false
	if err := f.s.RunWithStorageIfMediaIdle(ctx, req.Tape.Path, func(context.Context) error {
		idleRan = true
		return nil
	}); err != nil || !idleRan {
		t.Fatalf("RunWithStorageIfMediaIdle(after return) err=%v ran=%t", err, idleRan)
	}
}
