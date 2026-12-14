package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func retentionID(n int) string { return fmt.Sprintf("%064x", n) }

func writeRetentionRecord(t *testing.T, m *CatalogTransitions, sequence uint64, id, source string, schema int, target string) {
	writeRetentionRecordFor(t, m, sequence, id, source, testCandidateID, schema, target)
}

func writeRetentionRecordFor(t *testing.T, m *CatalogTransitions, sequence uint64, id, source, candidate string, schema int, target string) {
	t.Helper()
	root := m.opRoot(id)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	record := catalogRecord{
		Version: 1, Sequence: sequence,
		Request: Request{ID: id, Candidate: candidate}, Previous: testFactoryID,
		Source: source, HostRoot: m.hostRoot, Directories: m.identities,
		Helper: m.helper, Phase: "applied", Before: imageFor([]byte(fmt.Sprintf("catalog-%d", sequence)), schema), Target: target,
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "operation.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func transitionIDs(t *testing.T, m *CatalogTransitions) map[string]bool {
	t.Helper()
	records, err := m.records()
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]bool, len(records))
	for _, record := range records {
		ids[record.Request.ID] = true
	}
	return ids
}

func TestCatalogTransitionRetentionKeepsNewestThreeAndDeletesRest(t *testing.T) {
	f := newCatalogFixture(t)
	for i := 1; i <= 7; i++ {
		writeRetentionRecord(t, f.manager, uint64(i), retentionID(i), testFactoryID, i, "")
	}
	if err := f.manager.prune(); err != nil {
		t.Fatal(err)
	}
	got := transitionIDs(t, f.manager)
	if len(got) != catalogTransitionRetention {
		t.Fatalf("retained %d transitions, want %d: %v", len(got), catalogTransitionRetention, got)
	}
	for i := 1; i <= 7; i++ {
		want := i > 7-catalogTransitionRetention
		if got[retentionID(i)] != want {
			t.Errorf("sequence %d retained=%v, want %v", i, got[retentionID(i)], want)
		}
	}
	for i := 1; i <= 4; i++ {
		if _, err := os.Lstat(f.manager.opRoot(retentionID(i))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("pruned transition %d still exists in the journal: %v", i, err)
		}
	}
}

func TestCatalogTransitionRetentionKeepsActiveAndSelectionRecordsButDropsOldReceipt(t *testing.T) {
	f := newCatalogFixture(t)
	otherSource := retentionID(90)
	// This old receipt must not pin its 178 MB catalog snapshot.
	writeRetentionRecord(t, f.manager, 1, retentionID(1), otherSource, 10, "")
	// Source, rather than Candidate, is the bundle whose pre-transition
	// snapshot Apply can use when returning to the selected bundle. The older
	// schema-90 row remains recovery evidence; schema 40 is dominated, while
	// schema 70 is the newest observed proof for targets requiring schema 70.
	writeRetentionRecordFor(t, f.manager, 2, retentionID(2), testCandidateID, retentionID(91), 90, "")
	writeRetentionRecordFor(t, f.manager, 3, retentionID(3), testCandidateID, retentionID(92), 40, "")
	writeRetentionRecordFor(t, f.manager, 4, retentionID(4), testCandidateID, retentionID(93), 70, "")
	writeRetentionRecordFor(t, f.manager, 5, retentionID(5), testFactoryID, retentionID(94), 50, "")
	writeRetentionRecord(t, f.manager, 6, retentionID(6), otherSource, 60, retentionID(8))
	writeRetentionRecord(t, f.manager, 7, retentionID(7), otherSource, 70, "")
	writeRetentionRecord(t, f.manager, 8, retentionID(8), otherSource, 80, "")
	writeRetentionRecord(t, f.manager, 9, retentionID(9), otherSource, 90, "")
	writeRetentionRecord(t, f.manager, 10, retentionID(10), otherSource, 100, "")
	writeRetentionRecord(t, f.manager, 11, retentionID(11), otherSource, 110, "")
	if err := f.repo.Update(func(state *State) error {
		state.Selected = testCandidateID
		state.Previous = testFactoryID
		state.Receipts[retentionID(1)] = Receipt{Request: Request{ID: retentionID(1), Candidate: testCandidateID, Requester: "retention-test"}, Result: "accepted"}
		state.Pending = &Operation{Request: Request{ID: retentionID(6), Candidate: testCandidateID, Requester: "retention-test"}, Previous: state.Selected, Phase: "applying"}
		state.Generation = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.prune(); err != nil {
		t.Fatal(err)
	}
	got := transitionIDs(t, f.manager)
	for _, id := range []int{2, 4, 5, 6, 8, 9, 10, 11} {
		if !got[retentionID(id)] {
			t.Errorf("required transition %d was pruned", id)
		}
	}
	for _, id := range []int{1, 3, 7} {
		if got[retentionID(id)] {
			t.Errorf("unneeded transition %d was retained", id)
		}
	}
	t.Run("unreleased completion", func(t *testing.T) {
		g := newCatalogFixture(t)
		for i := 1; i <= 6; i++ {
			writeRetentionRecord(t, g.manager, uint64(i), retentionID(i), testFactoryID, i, "")
		}
		request := Request{ID: retentionID(1), Candidate: testCandidateID, Requester: "retention-test"}
		if err := g.repo.Update(func(state *State) error {
			state.Receipts[request.ID] = Receipt{Request: request, Result: "accepted"}
			state.Unreleased = &request
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.manager.prune(); err != nil {
			t.Fatal(err)
		}
		if !transitionIDs(t, g.manager)[request.ID] {
			t.Fatal("unreleased completion transition was pruned")
		}
	})
}

func TestCatalogTransitionPruneErrorDoesNotFailApplyOrBreakJournal(t *testing.T) {
	f := newCatalogFixture(t)
	for i := 1; i <= 4; i++ {
		writeRetentionRecord(t, f.manager, uint64(i), retentionID(i), testFactoryID, 21, "")
	}
	removeCalls := 0
	failFirstRemoval := true
	f.manager.removeAll = func(path string) error {
		removeCalls++
		if failFirstRemoval {
			failFirstRemoval = false
			return errors.New("injected remove failure")
		}
		return os.RemoveAll(path)
	}
	f.set(21, "before apply")
	op := f.operation("a", testCandidateID)
	if err := f.manager.Apply(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Apply failed after prune error: %v", err)
	}
	if removeCalls == 0 {
		t.Fatal("Apply did not exercise the injected prune failure")
	}
	records, err := f.manager.records()
	if err != nil {
		t.Fatalf("journal became unreadable after prune error: %v", err)
	}
	var maximum uint64
	for _, record := range records {
		if record.Sequence > maximum {
			maximum = record.Sequence
		}
	}
	if maximum != 5 {
		t.Fatalf("new transition sequence = %d, want 5", maximum)
	}
	f.recovering(op)
	if err := f.manager.Recover(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Recover failed after pruning: %v", err)
	}
	retired, err := os.ReadDir(filepath.Join(f.repo.root, "catalog-transition-retired"))
	if err != nil || len(retired) != 0 {
		t.Fatalf("retired transition retry left %d entries, err=%v", len(retired), err)
	}
	if err := complete(f.repo, op, "recovering", "recovered", "injected recovery"); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Update(func(state *State) error { state.Unreleased = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	second := f.operation("b", testCandidateID)
	if err := f.manager.Apply(context.Background(), second, second.Previous); err != nil {
		t.Fatalf("later Apply failed after pruning: %v", err)
	}
	records, err = f.manager.records()
	if err != nil {
		t.Fatalf("later journal read failed: %v", err)
	}
	maximum = 0
	for _, record := range records {
		if record.Sequence > maximum {
			maximum = record.Sequence
		}
	}
	if maximum != 6 {
		t.Fatalf("later transition sequence = %d, want 6", maximum)
	}
	if _, err := f.manager.records(); err != nil {
		t.Fatalf("records() failed after partial retirement: %v", err)
	}
}

func TestCatalogCrossSchemaRollbackRestoreAfterRetentionPruning(t *testing.T) {
	f := newCatalogFixture(t)
	f.set(28, "factory-schema-28")
	upgrade := f.operation("1", testCandidateID)
	if err := f.manager.Apply(context.Background(), upgrade, upgrade.Previous); err != nil {
		t.Fatalf("initial upgrade Apply: %v", err)
	}
	f.accepted(upgrade)

	// Add enough later transitions for another source so retention prunes all
	// unpinned older records, leaving only the pinned schema-28 snapshot.
	otherSource := retentionID(90)
	for i := 2; i <= catalogTransitionRetention+3; i++ {
		writeRetentionRecord(t, f.manager, uint64(i), retentionID(i), otherSource, 29, "")
	}
	if err := f.manager.prune(); err != nil {
		t.Fatalf("prune: %v", err)
	}
	got := transitionIDs(t, f.manager)
	if !got[upgrade.ID] {
		t.Fatalf("pinned rollback snapshot %s was pruned", upgrade.ID)
	}
	if got[retentionID(2)] {
		t.Fatalf("older unpinned transition %s was not pruned", retentionID(2))
	}

	// Candidate advances live catalog to schema 29, then rolls back to testFactoryID.
	f.set(29, "candidate-schema-29")
	rollback := f.operation("a", testFactoryID)
	if err := f.manager.Apply(context.Background(), rollback, rollback.Previous); err != nil {
		t.Fatalf("cross-schema rollback Apply after pruning: %v", err)
	}
	if f.restores != 1 {
		t.Fatalf("restores = %d, want 1", f.restores)
	}
	if f.schema != 28 || string(f.live()) != "factory-schema-28" {
		t.Fatalf("restored catalog = schema %d %q, want schema 28 %q", f.schema, string(f.live()), "factory-schema-28")
	}
	record, err := f.manager.read(rollback.ID)
	if err != nil {
		t.Fatal(err)
	}
	if record.Target != upgrade.ID || record.Phase != "applied" {
		t.Fatalf("rollback record = %+v, want Target=%s Phase=applied", record, upgrade.ID)
	}
}

func TestCatalogTransitionRetentionIsGenerationAware(t *testing.T) {
	f := newCatalogFixture(t)
	if err := f.repo.Update(func(state *State) error {
		state.Generation = 4
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Seq 1 has Generation 4; accepted() increments state.Generation to 5.
	f.set(28, "factory-gen4-schema-28")
	eligible := Request{ID: retentionID(1), Candidate: testCandidateID, Requester: "retention-test", Generation: 4}
	if err := Queue(f.repo, eligible); err != nil {
		t.Fatal(err)
	}
	s, err := f.repo.Read()
	if err != nil {
		t.Fatal(err)
	}
	op := *s.Pending
	if err := transition(f.repo, op, "queued", "applying", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Apply(context.Background(), op, op.Previous); err != nil {
		t.Fatalf("Apply eligible snapshot: %v", err)
	}
	f.accepted(op)

	// Seq 2 has a higher sequence for the same Source=testFactoryID, but
	// Request.Generation=9 > state.Generation (5), so Apply must skip it.
	root := f.manager.opRoot(retentionID(2))
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	ineligible := catalogRecord{
		Version: 1, Sequence: 2,
		Request:     Request{ID: retentionID(2), Candidate: retentionID(91), Requester: "retention-test", Generation: 9},
		Previous:    testFactoryID, Source: testFactoryID, HostRoot: f.manager.hostRoot,
		Directories: f.manager.identities, Helper: f.manager.helper, Phase: "applied",
		Before:      imageFor([]byte("factory-gen9-schema-28"), 28),
	}
	raw, err := json.Marshal(ineligible)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "operation.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}

	// Push both seq 1 and seq 2 outside the newest-N window.
	otherSource := retentionID(90)
	for i := 3; i <= catalogTransitionRetention+3; i++ {
		writeRetentionRecord(t, f.manager, uint64(i), retentionID(i), otherSource, 29, "")
	}
	if err := f.manager.prune(); err != nil {
		t.Fatalf("prune: %v", err)
	}
	got := transitionIDs(t, f.manager)
	if !got[retentionID(1)] {
		t.Fatalf("eligible generation-4 rollback record was shadowed and pruned")
	}

	// Now roll back at generation 5 from schema 29 and verify Apply restores from seq 1.
	f.set(29, "candidate-gen5-schema-29")
	rollback := f.operation("b", testFactoryID)
	if err := f.manager.Apply(context.Background(), rollback, rollback.Previous); err != nil {
		t.Fatalf("rollback Apply: %v", err)
	}
	if f.restores != 1 || f.schema != 28 || string(f.live()) != "factory-gen4-schema-28" {
		t.Fatalf("restores=%d schema=%d live=%q, want 1/28/%q", f.restores, f.schema, string(f.live()), "factory-gen4-schema-28")
	}
}
