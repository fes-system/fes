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
	if r.Catalogs != nil {
		// A retained catalog snapshot is read and restored by the factory
		// release that wrote it, which may belong to an earlier image.
		records, err := r.Catalogs.records()
		if err != nil {
			return "", err
		}
		for _, record := range records {
			keep[record.Helper] = true
		}
	}
	for _, id := range slices.Backward(installed) {
		if !keep[id] {
			return id, nil
		}
	}
	return "", nil
}

// recentSelections returns the current and previous selections and the newest
// other accepted ones, retainedSelections in all.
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
