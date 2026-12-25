package fogcast

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

const meshInventoryWindow = time.Second

const meshInventoryInterval = 10 * time.Second

// MeshNode is one discovered node advertisement. It is not a lease and it
// does not make a title Ready.
type MeshNode struct {
	NodeID       string                 `json:"node_id"`
	TargetID     string                 `json:"target_id"`
	Mesh         string                 `json:"mesh,omitempty"`
	Cap          string                 `json:"cap,omitempty"`
	Capabilities discovery.Capabilities `json:"capabilities"`
	Address      string                 `json:"address,omitempty"`
	TTLSeconds   *int                   `json:"ttl_seconds,omitempty"`
	// AddressConflict is true when advertisements for this node id named
	// more than one address in the browse window. Address is then empty.
	AddressConflict bool `json:"address_conflict,omitempty"`
}

// SilenceReleasesLease reports whether dropping this row frees a kit lease.
func (MeshNode) SilenceReleasesLease() bool { return false }

type TargetConnection struct {
	State           string `json:"state"`
	Message         string `json:"message,omitempty"`
	Address         string `json:"address,omitempty"`
	TargetID        string `json:"target_id,omitempty"`
	BootID          string `json:"boot_id,omitempty"`
	Owner           string `json:"owner,omitempty"`
	LeaseGeneration string `json:"lease_generation,omitempty"`
	LeaseOwned      bool   `json:"lease_owned,omitempty"`
	// leaseSeen is true after this host has read kit ownership for the
	// connection. The fields are not a wire format. leaseOwned is the
	// observed session grant. leaseGeneration is that observation's
	// generation, empty when the kit did not publish one.
	leaseSeen       bool
	leaseOwned      bool
	leaseGeneration string
	// persistentMediaBound comes from this connection admission's existing
	// Status observation and selects only the Stop deadline.
	persistentMediaBound bool
}

type targetConnectionState struct {
	connection     TargetConnection
	nextLookup     time.Time
	lookupFailures uint
}

func (s *Service) TargetConnection() TargetConnection {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	c := s.connection
	if c.State == "" {
		c.State = "disconnected"
	}
	return c
}

// TargetConnectionForName returns only the connection cached for the named
// configured target. A target without an observation reports its own
// configured address and identity as disconnected.
func (s *Service) TargetConnectionForName(name string) TargetConnection {
	name = strings.TrimSpace(name)
	if name == "" {
		return s.TargetConnection()
	}
	s.targetMu.RLock()
	target := targetByName(s.targets, name)
	current := s.sessionTargetNameLocked()
	s.connectionMu.Lock()
	state := s.targetConnections[name]
	connection := state.connection
	if name == current && targetConnectionMatchesTarget(s.connection, target) {
		connection = s.connection
	}
	if target.Name == "" || !target.Enabled || !targetConnectionMatchesTarget(connection, target) {
		connection = connectionForTarget(target)
	}
	s.connectionMu.Unlock()
	s.targetMu.RUnlock()
	if connection.State == "" {
		connection.State = "disconnected"
	}
	if connection.Address == "" {
		connection.Address = target.Address
	}
	if connection.TargetID == "" {
		connection.TargetID = target.TargetID
	}
	return connection
}

func connectionForTarget(target TargetConfig) TargetConnection {
	return TargetConnection{State: "disconnected", Address: target.Address, TargetID: target.TargetID}
}

func targetConnectionMatchesTarget(connection TargetConnection, target TargetConfig) bool {
	if target.Name == "" {
		return false
	}
	if target.TargetID != "" {
		return connection.TargetID == target.TargetID
	}
	return connection.Address == target.Address
}

func (s *Service) cancelTargetLookup() {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	if s.lookupCancel != nil {
		s.lookupCancel()
	}
}

// refreshTargetConnection runs under the existing lifecycle admission. It never
// claims ownership or retries a hardware mutation.
func (s *Service) refreshTargetConnection(ctx context.Context) (protocol.Health, error) {
	health, _, _, _, err := s.refreshTargetConnectionWithStatus(ctx, true)
	return health, err
}

func (s *Service) refreshTargetConnectionWithBackoff(ctx context.Context, respectBackoff bool) (protocol.Health, error) {
	health, _, _, _, err := s.refreshTargetConnectionWithStatus(ctx, respectBackoff)
	return health, err
}

func (s *Service) refreshTargetConnectionWithStatus(ctx context.Context, respectBackoff bool) (result protocol.Health, observedTarget string, observedStatus protocol.Status, haveStatus bool, resultErr error) {
	s.targetMu.Lock()
	defer s.targetMu.Unlock()
	currentName := s.sessionTargetNameLocked()
	name := SessionTargetFromContext(ctx)
	scoped := name != ""
	if name == "" {
		name = currentName
	}
	selected := targetByName(s.targets, name)
	var client serviceClient
	var ok bool
	if !scoped {
		client, ok = s.selectedClientLocked()
	} else {
		client, ok = s.targetClientLocked(name)
	}
	concrete, realClient := client.(*targetclient.Client)
	if !ok {
		connection := connectionForTarget(selected)
		connection.Message = "Enable and configure a target address."
		if name == "" {
			s.publishConnection(connection)
		} else {
			s.publishTargetConnection(name, connection, name == currentName)
		}
		return protocol.Health{}, "", protocol.Status{}, false, errors.New("target unavailable")
	}
	// Test adapters and legacy application integrations keep their original surface.
	if !realClient {
		health, err := client.Health(ctx)
		return health, "", protocol.Status{}, false, err
	}
	current := name == currentName
	s.connectionMu.Lock()
	state, cached := s.targetConnections[name]
	if !cached && current {
		state = targetConnectionState{connection: s.connection, nextLookup: s.nextLookup, lookupFailures: s.lookupFailures}
	}
	if !targetConnectionMatchesTarget(state.connection, selected) {
		state = targetConnectionState{connection: connectionForTarget(selected)}
	}
	previous := state.connection
	if previous.State == "" {
		previous = connectionForTarget(selected)
	}
	if respectBackoff && time.Now().Before(state.nextLookup) && previous.State == "disconnected" {
		s.connectionMu.Unlock()
		return protocol.Health{}, "", protocol.Status{}, false, &targetObservationError{"admission_backoff", errors.New("target lookup backoff")}
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	s.lookupCancel = cancel
	state.connection = previous
	// Readers use the last completed observation while a same-identity active
	// connection is refreshed. Probe progress is not a session transition.
	if previous.State != "active" {
		state.connection.State = "connecting"
	}
	if s.targetConnections == nil {
		s.targetConnections = make(map[string]targetConnectionState)
	}
	s.targetConnections[name] = state
	if current {
		s.connection = state.connection
	}
	s.connectionMu.Unlock()
	defer cancel()
	// An interrupted observer did not establish that the target disconnected.
	// Keep a newly observed reboot or lease loss in connecting state, however:
	// the previous active connection no longer describes that session.
	boundaryObserved := false
	canceled := func() error {
		if err := ctx.Err(); err != nil {
			if !boundaryObserved {
				s.publishTargetConnection(name, previous, current)
			}
			return err
		}
		return nil
	}
	failConnection := func(err error) (protocol.Health, string, protocol.Status, bool, error) {
		h, e := s.connectionFailedForTarget(name, previous, err, current)
		return h, "", protocol.Status{}, false, e
	}
	health, address, err := s.probeTarget(lookupCtx, concrete, selected)
	if err != nil {
		if err := canceled(); err != nil {
			return protocol.Health{}, "", protocol.Status{}, false, err
		}
		return failConnection(&targetObservationError{"admission_health", err})
	}
	// A successful authenticated reply has already established a reboot even
	// if the observer's deadline expired as the reply was read. Invalidate the
	// old authority before allowing cancellation to end this observation.
	reboot := previous.BootID != "" && previous.BootID != health.BootID
	if reboot {
		boundaryObserved = true
		connection := previous
		connection.State = "connecting"
		s.publishTargetConnection(name, connection, current)
		s.invalidateTargetSession(concrete)
		s.resetTargetInputsOutsideTargetMu(name)
	}
	if err := lookupCtx.Err(); err != nil {
		if err := canceled(); err != nil {
			return protocol.Health{}, "", protocol.Status{}, false, err
		}
		return failConnection(&targetObservationError{"admission_health", err})
	}
	// Authenticated explicit address may bind an existing agent identity once.
	if selected.TargetID == "" && discovery.ValidID(health.TargetID) && s.configPath != "" {
		targets := append([]TargetConfig(nil), s.targets...)
		for i := range targets {
			if targets[i].Name == selected.Name {
				targets[i].TargetID = health.TargetID
			}
		}
		s.libraryMu.RLock()
		err := writeCanonicalConfig(s.configPath, s.roots, targets, s.selectedTarget)
		s.libraryMu.RUnlock()
		if err != nil {
			return failConnection(errors.New("Cannot save the target identity in private settings."))
		}
		s.targets = targets
		selected.TargetID = health.TargetID
	}
	// Address-only older agents need not expose the discovery/lease extensions.
	if selected.TargetID == "" {
		status, err := concrete.Status(lookupCtx)
		if err != nil {
			if err := canceled(); err != nil {
				return protocol.Health{}, "", protocol.Status{}, false, err
			}
			return failConnection(&targetObservationError{"admission_status", errors.New("Target status could not be reconciled.")})
		}
		base, _ := url.Parse(address)
		hadGrant, err := concrete.HasKitGrantContext(lookupCtx)
		if err != nil {
			if err := canceled(); err != nil {
				return protocol.Health{}, "", protocol.Status{}, false, err
			}
			return failConnection(&targetObservationError{"admission_ownership", err})
		}
		// Old peers may omit the lease extension. Its absence does not disable
		// explicit-address health/status inspection.
		ownership, ownershipErr := concrete.AdoptEndpoint(lookupCtx, base, false)
		if ownershipErr == nil && hadGrant && !ownership.Owned {
			boundaryObserved = true
			connection := previous
			connection.State = "connecting"
			s.publishTargetConnection(name, connection, current)
			s.invalidateTargetSession(concrete)
			s.resetTargetInputsOutsideTargetMu(name)
			if lookupCtx.Err() == nil {
				ownership, ownershipErr = concrete.AdoptEndpoint(lookupCtx, base, false)
				if ownershipErr != nil {
					if err := canceled(); err != nil {
						return protocol.Health{}, "", protocol.Status{}, false, err
					}
					return failConnection(&targetObservationError{"admission_ownership", ownershipErr})
				}
				// The earlier status belonged to the session whose grant was
				// just invalidated. Observe again before publishing connection.
				status, err = concrete.Status(lookupCtx)
				if err != nil {
					if err := canceled(); err != nil {
						return protocol.Health{}, "", protocol.Status{}, false, err
					}
					return failConnection(&targetObservationError{"admission_status", errors.New("Target status could not be reconciled.")})
				}
			}
		}
		if err := canceled(); err != nil {
			return protocol.Health{}, "", protocol.Status{}, false, err
		}
		if err := lookupCtx.Err(); err != nil {
			return failConnection(&targetObservationError{"admission_ownership", err})
		}
		connection := connectionFromStatus(health, status, ownership, address, "")
		s.publishTargetConnected(name, connection, current)
		return health, name, status, true, nil
	}
	base, _ := url.Parse(address)
	var hadGrant bool
	if !reboot {
		hadGrant, err = concrete.HasKitGrantContext(lookupCtx)
		if err != nil {
			if err := canceled(); err != nil {
				return protocol.Health{}, "", protocol.Status{}, false, err
			}
			return failConnection(&targetObservationError{"admission_ownership", err})
		}
	}
	ownership, err := concrete.AdoptEndpoint(lookupCtx, base, reboot)
	if err != nil {
		if err := canceled(); err != nil {
			return protocol.Health{}, "", protocol.Status{}, false, err
		}
		return failConnection(&targetObservationError{"admission_ownership", errors.New("Target ownership could not be reconciled.")})
	}
	// Agent restarts preserve the kernel boot_id. A grant seen in the last
	// snapshot or acquired since then disappearing
	// is a session boundary: discard cached play before reading agent status.
	// A new generation acquired by this host since the last observation is
	// still our session. Only loss of our grant is a session boundary.
	leaseChanged := (previous.leaseOwned || hadGrant) && !ownership.Owned
	if !reboot && leaseChanged {
		boundaryObserved = true
		connection := previous
		connection.State = "connecting"
		s.publishTargetConnection(name, connection, current)
		s.invalidateTargetSession(concrete)
		s.resetTargetInputsOutsideTargetMu(name)
		// Invalidation discards the stale grant, but also marks the lease lost.
		// Reconcile once more after that reset so readiness includes a clean
		// lease state from which an explicit launch can claim immediately.
		ownership, err = concrete.AdoptEndpoint(lookupCtx, base, false)
		if err != nil {
			if err := canceled(); err != nil {
				return protocol.Health{}, "", protocol.Status{}, false, err
			}
			return failConnection(&targetObservationError{"admission_ownership", errors.New("Target ownership could not be reconciled.")})
		}
	} else if !reboot && previous.Address != address {
		s.resetTargetInputsOutsideTargetMu(name)
	}
	status, err := concrete.Status(lookupCtx)
	if err != nil {
		if err := canceled(); err != nil {
			return protocol.Health{}, "", protocol.Status{}, false, err
		}
		return failConnection(&targetObservationError{"admission_status", errors.New("Target status could not be reconciled.")})
	}
	connection := connectionFromStatus(health, status, ownership, address, selected.TargetID)
	if current {
		s.executionMu.Lock()
		s.selectedTargetReconciled = status.State == protocol.StateIdle
		s.selectedTargetRepairAllowed = false
		s.executionMu.Unlock()
	}
	s.publishTargetConnected(name, connection, current)
	return health, name, status, true, nil
}
