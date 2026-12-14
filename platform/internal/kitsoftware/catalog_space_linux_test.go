package kitsoftware

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
)

const mib = int64(1 << 20)

// fakeDisk models a small data partition: every directory in the catalog
// journal occupies perTransition bytes of capacity, which is how a real
// 170 MB snapshot fills a 5.8 GB FESDATA3.
func fakeDisk(m *CatalogTransitions, capacity, perTransition int64) func(string) (uint64, error) {
	return func(string) (uint64, error) {
		entries, err := os.ReadDir(m.root)
		if err != nil {
			return 0, err
		}
		used := int64(len(entries)) * perTransition
		if used >= capacity {
			return 0, nil
		}
		return uint64(capacity - used), nil
	}
}

func writeStaleTransitions(t *testing.T, m *CatalogTransitions, count int) {
	t.Helper()
	for i := 1; i <= count; i++ {
		writeRetentionRecord(t, m, uint64(i), retentionID(i), retentionID(900), 21, "")
	}
}

func TestCatalogApplyOnFullPartitionPrunesStaleTransitionsThenCheckpoints(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 14)
	// 14 transitions fill the partition below the checkpoint's need.
	f.manager.freeBytes = fakeDisk(f.manager, 300*mib, 20*mib)
	f.set(21, "live catalog")
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Apply on a full partition: %v", err)
	}
	if got := transitionIDs(t, f.manager); len(got) > catalogTransitionRetention+1 {
		t.Fatalf("stale transitions were not pruned: %d remain", len(got))
	}
	if _, err := os.Stat(f.manager.snapshot(op.ID)); err != nil {
		t.Fatalf("checkpoint was not written: %v", err)
	}
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Recover after pruning: %v", err)
	}
}

func TestCatalogPreflightDoesNotPruneWhenSpaceIsSufficient(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 6)
	removed := 0
	f.manager.removeAll = func(path string) error { removed++; return os.RemoveAll(path) }
	f.set(21, "live catalog")
	if err := f.manager.ensureCheckpointSpace(); err != nil {
		t.Fatal(err)
	}
	if removed != 0 || len(transitionIDs(t, f.manager)) != 6 {
		t.Fatalf("pre-flight pruned although space was sufficient (removed %d)", removed)
	}
}

func TestCatalogApplyInsufficientSpaceFailsBeforeCheckpointAndSlotState(t *testing.T) {
	f := newCatalogFixture(t)
	f.set(21, "live catalog")
	op := f.operation("a", testCandidateID)
	before, err := f.repo.Read()
	if err != nil {
		t.Fatal(err)
	}
	// Room for the journal record only: never enough for a checkpoint copy.
	f.manager.freeBytes = func(string) (uint64, error) { return uint64(2 * mib), nil }
	err = f.manager.Apply(context.Background(), op, op.Previous)
	if !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("Apply error = %v, want ErrInsufficientSpace", err)
	}
	if !strings.Contains(err.Error(), "insufficient space") || !strings.Contains(err.Error(), "catalog checkpoint") {
		t.Fatalf("unclear failure reason: %v", err)
	}
	for _, call := range f.helperCalls {
		if strings.HasSuffix(call, ":checkpoint") || strings.HasSuffix(call, ":restore") {
			t.Fatalf("helper mutated storage after the pre-flight failed: %v", f.helperCalls)
		}
	}
	if string(f.live()) != "live catalog" || f.restores != 0 {
		t.Fatal("live catalog changed by a refused activation")
	}
	after, err := f.repo.Read()
	if err != nil {
		t.Fatal(err)
	}
	if after.Selected != before.Selected || after.Previous != before.Previous {
		t.Fatalf("slots changed: selected %s->%s previous %s->%s", before.Selected, after.Selected, before.Previous, after.Previous)
	}
	// The preparing record is durable, so the engine's recovery path works and
	// restores nothing.
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Recover after refused activation: %v", err)
	}
	if f.restores != 0 || string(f.live()) != "live catalog" {
		t.Fatal("recovery of a refused activation changed the catalog")
	}
}

func TestCatalogApplyRefusedForSpaceStillAppliesRetention(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 10)
	// Never enough room, even after pruning.
	f.manager.freeBytes = func(string) (uint64, error) { return uint64(2 * mib), nil }
	f.set(21, "live catalog")
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("Apply error = %v, want ErrInsufficientSpace", err)
	}
	if got := transitionIDs(t, f.manager); len(got) > catalogTransitionRetention+1 {
		t.Fatalf("failed activation left %d transitions", len(got))
	}
}

func TestCatalogFailedApplyPrunesStaleTransitions(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 8)
	f.set(21, "live catalog")
	f.failCheckpoint = true
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); err == nil {
		t.Fatal("injected checkpoint failure did not fail Apply")
	}
	got := transitionIDs(t, f.manager)
	if len(got) > catalogTransitionRetention {
		t.Fatalf("failed Apply left %d transitions: %v", len(got), got)
	}
	if !got[op.ID] {
		t.Fatal("failed operation's own journal record was pruned")
	}
}

func TestCatalogFailedRecoverPrunesStaleTransitions(t *testing.T) {
	f := newCatalogFixture(t)
	f.set(21, "live catalog")
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 8; i++ {
		writeRetentionRecord(t, f.manager, uint64(100+i), retentionID(i), retentionID(900), 21, "")
	}
	f.recovering(op)
	// An invalid recovery target fails Recover before any restore.
	if err := f.manager.Recover(context.Background(), op, "not-an-id"); err == nil {
		t.Fatal("Recover accepted an invalid target")
	}
	if got := transitionIDs(t, f.manager); len(got) > catalogTransitionRetention+1 {
		t.Fatalf("failed Recover left %d transitions", len(got))
	}
	if !transitionIDs(t, f.manager)[op.ID] {
		t.Fatal("pending operation's snapshot was pruned by a failed Recover")
	}
}

func TestCatalogFullPartitionNeverPrunesRollbackSnapshots(t *testing.T) {
	f := newCatalogFixture(t)
	other := retentionID(900)
	f.set(21, "live catalog")
	op := f.operation("b", testCandidateID)
	// The selection is the factory. Its newest, highest-schema pre-transition
	// snapshot is rollback evidence, and a kept record's Target stays too.
	// Plain stale ones are fair game.
	writeRetentionRecordFor(t, f.manager, 1, retentionID(1), testFactoryID, retentionID(91), 21, "")
	writeRetentionRecordFor(t, f.manager, 2, retentionID(2), testFactoryID, retentionID(92), 22, retentionID(3))
	for i := 3; i <= 8; i++ {
		writeRetentionRecord(t, f.manager, uint64(i), retentionID(i), other, 20+i, "")
	}
	// Capacity fits only four transitions with room for a checkpoint. Even the
	// protected set is too big, so Apply must fail, yet keep what rollback needs.
	f.manager.freeBytes = fakeDisk(f.manager, 300*mib, 50*mib)
	err := f.manager.Apply(context.Background(), op, op.Previous)
	if !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("Apply error = %v, want ErrInsufficientSpace", err)
	}
	got := transitionIDs(t, f.manager)
	for _, id := range []int{2, 3, 7, 8} {
		if !got[retentionID(id)] {
			t.Errorf("rollback or newest snapshot %d was pruned on a full partition", id)
		}
	}
	for _, id := range []int{1, 4, 5, 6} {
		if got[retentionID(id)] {
			t.Errorf("stale snapshot %d survived pruning", id)
		}
	}
	if !got[op.ID] {
		t.Error("the pending operation's own record was pruned")
	}
}

func enospc() error { return &os.PathError{Op: "write", Path: "journal", Err: syscall.ENOSPC} }

func TestCatalogJournalRecordPrunesAndRetriesOnENOSPC(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 8)
	f.set(21, "live catalog")
	fails := 1
	f.manager.beforeJournalWrite = func() error {
		if fails > 0 {
			fails--
			return enospc()
		}
		return nil
	}
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Apply after one ENOSPC on the journal write: %v", err)
	}
	if got := transitionIDs(t, f.manager); !got[op.ID] || len(got) > catalogTransitionRetention+1 {
		t.Fatalf("journal write was not retried after pruning: %v", got)
	}
}

func TestCatalogJournalRecordWithAnyRoomIsWrittenSoRecoveryWorks(t *testing.T) {
	f := newCatalogFixture(t)
	f.set(21, "live catalog")
	op := f.operation("a", testCandidateID)
	// Less than any old fixed threshold, but the record itself fits.
	f.manager.freeBytes = func(string) (uint64, error) { return 4096, nil }
	if err := f.manager.Apply(context.Background(), op, op.Previous); !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("Apply error = %v, want ErrInsufficientSpace", err)
	}
	if _, err := f.manager.read(op.ID); err != nil {
		t.Fatalf("preparing record missing, recovery would block: %v", err)
	}
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Recover after refused activation: %v", err)
	}
}

func TestCatalogRecoverAfterJournalWriteRefusedRestoresNothing(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 4)
	f.set(21, "live catalog")
	f.manager.beforeJournalWrite = func() error { return enospc() }
	op := f.operation("a", testCandidateID)
	before, err := f.repo.Read()
	if err != nil {
		t.Fatal(err)
	}
	err = f.manager.Apply(context.Background(), op, op.Previous)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Apply error = %v, want ENOSPC", err)
	}
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Recover must restart the prior software without a journal: %v", err)
	}
	if len(f.helperCalls) != 0 || string(f.live()) != "live catalog" || f.restores != 0 {
		t.Fatalf("catalog was touched: calls %v", f.helperCalls)
	}
	after, err := f.repo.Read()
	if err != nil {
		t.Fatal(err)
	}
	if after.Selected != before.Selected || after.Previous != before.Previous {
		t.Fatal("slots changed")
	}
}

func TestCatalogRecoverStillRequiresJournalWhenApplyDidNotRefuseIt(t *testing.T) {
	f := newCatalogFixture(t)
	f.set(21, "live catalog")
	op := f.operation("a", testCandidateID)
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err == nil {
		t.Fatal("Recover accepted an operation with no journal that Apply never refused")
	}
}

func TestCatalogRecoveryRestoreReclaimsSpaceButIsNeverRefused(t *testing.T) {
	f := newCatalogFixture(t)
	f.set(21, "original catalog")
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); err != nil {
		t.Fatal(err)
	}
	f.set(21, "catalog written by the failed candidate")
	for i := 1; i <= 8; i++ {
		writeRetentionRecord(t, f.manager, uint64(100+i), retentionID(i), retentionID(900), 21, "")
	}
	// Far too little room, but a restore is attempted anyway after pruning.
	f.manager.freeBytes = func(string) (uint64, error) { return 4096, nil }
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("recovery refused for space: %v", err)
	}
	if f.restores != 1 || string(f.live()) != "original catalog" {
		t.Fatalf("catalog not restored: restores=%d live=%q", f.restores, f.live())
	}
	if got := transitionIDs(t, f.manager); len(got) > catalogTransitionRetention+1 {
		t.Fatalf("restore did not reclaim stale transitions: %d remain", len(got))
	}
}

func TestCatalogJournalWriteFailureLeavesNoUnpublishedDirectory(t *testing.T) {
	f := newCatalogFixture(t)
	writeStaleTransitions(t, f.manager, 8)
	f.set(21, "live catalog")
	// Fails after the operation directory exists, like a real ENOSPC in
	// CreateTemp, Write or Sync.
	f.manager.beforeJournalWrite = func() error { return enospc() }
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Apply error = %v, want ENOSPC", err)
	}
	if _, err := os.Lstat(f.manager.opRoot(op.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unpublished operation directory left behind: %v", err)
	}
	records, err := f.manager.records()
	if err != nil {
		t.Fatalf("journal unreadable after a failed journal write: %v", err)
	}
	if len(records) > catalogTransitionRetention {
		t.Fatalf("retry could not prune with the journal intact: %d records", len(records))
	}
}
