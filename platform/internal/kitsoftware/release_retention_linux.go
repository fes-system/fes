package kitsoftware

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
)

const (
	// retainedSelections counts distinct accepted selections, newest first,
	// including the current and previous ones. An operator or a test job can
	// return to any of them without installing it again.
	retainedSelections = 5
	// retainedInstalls protects a release that was installed but not yet
	// activated.
	retainedInstalls = 3
	// retentionBusyDelay spaces idle probes while someone is playing.
	retentionBusyDelay = 30 * time.Second
)

// ReleaseRetention removes installed releases that nothing can return to. It
// belongs to the supervisor loop: Step must run under the lock that serializes
// installs and activations.
type ReleaseRetention struct {
	Repository Repository
	Store      *software.Store
	Catalogs   *CatalogTransitions
	Factory    string
	Active     func() string
	// Idle reports that no core session is running. Deleting a release writes
	// to the same card a running core may stream from.
	Idle func(context.Context) bool
	Now  func() time.Time

	// settled is set once nothing more can go at generation. Only a new
	// selection makes another release removable.
	settled    bool
	generation uint64
	retryAt    time.Time
	// helpers are the releases that retained catalog snapshots need, read at
	// the first step and after each new selection. A record written in between
	// names Factory. Reading the journal for every removal would be slow on a
	// kit with a long one.
	helpers           map[string]bool
	helpersGeneration uint64
}

// Step removes at most one release, so a long backlog never holds the
// supervisor loop. A failure is reported once and waits for the next selection
// or supervisor start.
func (r *ReleaseRetention) Step(ctx context.Context) error {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	state, err := r.Repository.Read()
	if err != nil {
		return err
	}
	if state.Pending != nil || state.Unreleased != nil || (r.settled && r.generation == state.Generation) || now().Before(r.retryAt) {
		return nil
	}
	if !r.Idle(ctx) {
		r.retryAt = now().Add(retentionBusyDelay)
		return nil
	}
	victim, err := r.victim(ctx, state)
	if err == nil && victim != "" {
		if err = r.Store.Remove(ctx, victim); err == nil {
			log.Printf("software release retention: removed %s", victim)
			return nil
		}
		err = fmt.Errorf("remove %s: %w", victim, err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.settled, r.generation = true, state.Generation
	return err
}

// victim returns the oldest installed release that nothing needs, or "".
func (r *ReleaseRetention) victim(ctx context.Context, state State) (string, error) {
	installed, err := r.Store.Installed(ctx)
	if err != nil {
		return "", err
	}
	keep := recentSelections(state)
	keep[r.Factory] = true
	keep[r.Active()] = true
	for i := 0; i < len(installed) && i < retainedInstalls; i++ {
		keep[installed[i]] = true
	}
	if err := r.loadHelpers(state.Generation); err != nil {
		return "", err
	}
	for _, id := range slices.Backward(installed) {
		if !keep[id] && !r.helpers[id] {
			return id, nil
		}
	}
	return "", nil
}

// loadHelpers finds the factory releases that wrote the retained catalog
// snapshots. Reading or restoring a snapshot runs that release, which may
// belong to an earlier image.
func (r *ReleaseRetention) loadHelpers(generation uint64) error {
	if r.Catalogs == nil || (r.helpers != nil && r.helpersGeneration == generation) {
		return nil
	}
	records, err := r.Catalogs.records()
	if err != nil {
		return err
	}
	r.helpers, r.helpersGeneration = map[string]bool{}, generation
	for _, record := range records {
		r.helpers[record.Helper] = true
	}
	return nil
}

// recentSelections returns the current and previous selections and the newest
// other accepted ones, retainedSelections in all. The receipt ledger bounds how
// far back that reaches: a kit that alternated between two releases for
// retainedGenerations activations has no use for one it left before that.
func recentSelections(state State) map[string]bool {
	keep := map[string]bool{state.Selected: true}
	if state.Previous != "" {
		keep[state.Previous] = true
	}
	var accepted []Receipt
	for _, receipt := range state.Receipts {
		if receipt.Result == "accepted" {
			accepted = append(accepted, receipt)
		}
	}
	// Each accepted operation ends its generation, so generations are distinct.
	slices.SortFunc(accepted, func(a, b Receipt) int {
		if a.Generation > b.Generation {
			return -1
		}
		return 1
	})
	for _, receipt := range accepted {
		if len(keep) >= retainedSelections {
			break
		}
		keep[receipt.Candidate] = true
	}
	return keep
}
