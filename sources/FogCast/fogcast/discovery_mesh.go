package fogcast

import (
	"context"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

// MeshNodes returns the last collected advertisement inventory. The slice is
// a copy. An empty inventory is not a lease release.
func (s *Service) MeshNodes() []MeshNode {
	s.meshMu.Lock()
	defer s.meshMu.Unlock()
	if len(s.meshNodes) == 0 {
		return []MeshNode{}
	}
	return append([]MeshNode(nil), s.meshNodes...)
}

// ObserveMesh browses node advertisements and replaces the inventory with
// that window. A browse error keeps the previous rows and marks them
// retained until the next successful browse; placement does not dial a
// retained row's address (see discoveredPlacementOrigin). Replacing the rows,
// including with an empty set when an advertisement goes quiet or omits ttl,
// does not release a kit lease and does not change the Phase 0 target bind.
func (s *Service) ObserveMesh(ctx context.Context) ([]MeshNode, error) {
	s.meshMu.Lock()
	collect := s.collectNodes
	s.meshMu.Unlock()
	if collect == nil {
		collect = discovery.Collect
	}
	observed, err := collect(ctx)
	if err != nil {
		s.meshMu.Lock()
		s.meshNodesRetained = true
		s.meshMu.Unlock()
		return s.MeshNodes(), err
	}
	nodes := make([]MeshNode, 0, len(observed))
	for _, n := range observed {
		nodes = append(nodes, meshNodeFrom(n))
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].NodeID < nodes[j].NodeID })
	s.meshMu.Lock()
	s.meshNodes = nodes
	s.meshNodesRetained = false
	s.meshMu.Unlock()
	return s.MeshNodes(), nil
}

func meshNodeFrom(n discovery.ObservedNode) MeshNode {
	node := MeshNode{
		NodeID:          n.NodeID,
		TargetID:        n.TargetID,
		Mesh:            n.Mesh,
		Cap:             n.Cap,
		Capabilities:    n.Capabilities,
		Address:         n.Address,
		AddressConflict: n.AddressConflict,
	}
	if n.TTLSeconds != nil {
		seconds := *n.TTLSeconds
		node.TTLSeconds = &seconds
	}
	return node
}

// kitLeaseForeign reports a kit lease held by another session. The same
// shell's retained grant is not busy.
func (s *Service) kitLeaseForeign() bool {
	return s.TargetConnection().State == "busy"
}

// launchUsesForeignKit reports an FPGA launch that would use the kit whose
// cached connection is held by another session. A different named target does
// not use the selected connection.
func (s *Service) launchUsesForeignKit(pinned launchSnapshot) bool {
	if !s.kitLeaseForeign() {
		return false
	}
	return s.launchObservesSelectedConnection(pinned)
}

// launchObservesSelectedConnection reports whether this launch executes
// on the kit the cached target connection describes. An explicit launch
// to another target does not.
func (s *Service) launchObservesSelectedConnection(pinned launchSnapshot) bool {
	if s == nil {
		return false
	}
	conn := s.TargetConnection()
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	name := pinned.name
	if !pinned.frozen {
		name = strings.TrimSpace(pinned.requested)
		if name == "" {
			name = strings.TrimSpace(s.selectedTarget)
		}
	}
	cfg := targetByName(s.targets, name)
	if conn.TargetID != "" && cfg.TargetID != "" {
		return conn.TargetID == cfg.TargetID
	}
	if conn.Address != "" && cfg.Address != "" {
		return conn.Address == cfg.Address
	}
	if pinned.frozen {
		if pinned.explicit {
			return name == pinned.selectedName
		}
		// Implicit launch pinned the selected kit. An empty id still means
		// this connection, including when selectedTarget has since moved.
		return true
	}
	return name == strings.TrimSpace(s.selectedTarget)
}

func connectionFromStatus(health protocol.Health, status protocol.Status, ownership targetclient.KitOwnership, address, id string) TargetConnection {
	connection := TargetConnection{
		State: "ready", Address: address, TargetID: id, BootID: health.BootID, LeaseGeneration: ownership.Generation, LeaseOwned: ownership.Owned,
		leaseSeen: true, leaseOwned: ownership.Owned, leaseGeneration: ownership.Generation,
		persistentMediaBound: protocol.PersistentMediaBound(status.CorePackage),
	}
	if err := protocol.CheckAPIVersion(health.APIVersion); err != nil {
		connection.State = "version_mismatch"
		connection.Message = err.Error()
		return connection
	}
	switch {
	case ownership.State == "blocked" || ownership.State == "revoking" || ownership.State == "recovery-required" || status.Recovery != "" || status.LastError != nil:
		connection.State = "recovery-required"
		connection.Message = "Target cleanup or recovery needs attention."
	case ownership.State == "maintenance":
		connection.State = "busy"
		connection.Owner = ownership.Owner
		connection.Message = "The kit is reserved for software maintenance."
	case ownership.State == "held" && !ownership.Owned:
		connection.State = "busy"
		connection.Owner = ownership.Owner
		connection.Message = "The kit is held by another session."
	case status.State == protocol.StateActive:
		connection.State = "active"
	case status.State != protocol.StateIdle || !health.Ready:
		connection.State = "connecting"
	}
	return connection
}
