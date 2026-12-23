// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
)

func TestWriteAgentProvisioningFreshCardAndGuards(t *testing.T) {
	const valid = `{"target_id":"12345678-2222-4333-8444-555555555555","token":"0123456789abcdef0123456789abcdef","port":8182}`
	l := lease()
	mapFS := fstest.MapFS{}
	fsys := &creatableBondsFS{
		trackedFS: &trackedFS{base: mapFS, lease: l},
		files:     mapFS,
		dirs:      map[string]bool{},
	}
	s, err := New(fsys, l)
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"not-json", `{"target_id":"x","token":"y"}`, `{"target_id":"x","port":8182}`} {
		if err := s.WriteAgentProvisioning(context.Background(), []byte(bad)); !errors.Is(err, ErrInvalidAgentProvisioning) {
			t.Fatalf("expected ErrInvalidAgentProvisioning for %q, got %v", bad, err)
		}
	}
	if err := s.WriteAgentProvisioning(context.Background(), []byte(valid)); err != nil {
		t.Fatalf("WriteAgentProvisioning on fresh card failed: %v", err)
	}
	created := mapFS[AgentProvisioningPath]
	if created == nil || string(created.Data) != valid {
		t.Fatalf("stored AGENT.JSN mismatch: %+v", created)
	}
	if !fsys.dirs["FES"] {
		t.Fatal("expected FES directory to be created")
	}

	// Read-only filesystem refuses cleanly.
	lRO := lease()
	roStore, err := New(&trackedFS{base: fstest.MapFS{}, lease: lRO}, lRO)
	if err != nil {
		t.Fatal(err)
	}
	if err := roStore.WriteAgentProvisioning(context.Background(), []byte(valid)); !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	// Quiesced store refuses.
	if err := s.Quiesce(); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteAgentProvisioning(context.Background(), []byte(valid)); !errors.Is(err, ErrState) {
		t.Fatalf("expected ErrState on quiesced store, got %v", err)
	}
}
