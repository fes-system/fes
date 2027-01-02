package fogcast

import (
	"context"
	"errors"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

type healthFlight struct {
	done           chan struct{}
	health         protocol.Health
	err            error
	callerCanceled bool
}

func (s *Service) Health(parent context.Context) (protocol.Health, error) {
	if targetID, _ := parent.Value(pairedTargetContextKey{}).(string); targetID != "" {
		ctx, cancel := serviceTimeout(parent, s.requestTimeout)
		defer cancel()
		client, ok := s.pairedTargetClient(targetID)
		if !ok {
			return protocol.Health{}, errors.New("paired target unavailable")
		}
		return client.Health(ctx)
	}
	if err := parent.Err(); err != nil {
		return protocol.Health{}, err
	}
	key := SessionTargetFromContext(parent)
	for {
		s.healthFlightMu.Lock()
		if s.healthFlights == nil {
			s.healthFlights = make(map[string]*healthFlight)
		}
		if flight := s.healthFlights[key]; flight != nil {
			s.healthFlightMu.Unlock()
			select {
			case <-flight.done:
				if flight.callerCanceled && parent.Err() == nil {
					continue
				}
				return flight.health, flight.err
			case <-parent.Done():
				return protocol.Health{}, canonicalRemoteError(parent.Err(), protocol.CodeMiSTerUnavailable)
			}
		}
		flight := &healthFlight{done: make(chan struct{})}
		s.healthFlights[key] = flight
		s.healthFlightMu.Unlock()

		ctx, cancel := serviceTimeout(parent, s.requestTimeout)
		defer cancel()
		health, err := s.runHealth(ctx)
		s.healthFlightMu.Lock()
		if s.healthFlights[key] == flight {
			delete(s.healthFlights, key)
		}
		flight.health, flight.err = health, err
		flight.callerCanceled = err != nil && parent.Err() != nil
		close(flight.done)
		s.healthFlightMu.Unlock()
		return health, err
	}
}

func (s *Service) runHealth(ctx context.Context) (protocol.Health, error) {
	if s.discProgress.Load() != nil {
		return s.healthDuringDiscCopy(ctx)
	}
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Health{}, err
	}
	defer release()
	health, err := s.refreshTargetConnection(ctx)
	if err != nil {
		return protocol.Health{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return health, nil
}

func (s *Service) Status(parent context.Context) (protocol.Status, error) {
	if targetID := PairedTargetFromContext(parent); targetID != "" {
		return s.statusPairedTarget(parent, targetID)
	}
	if name := SessionTargetFromContext(parent); name != "" {
		return s.StatusTarget(parent, name)
	}
	return s.statusTarget(parent, "")
}

func (s *Service) statusPairedTarget(parent context.Context, targetID string) (protocol.Status, error) {
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	name := s.pairedTargetName(targetID)
	if name == "" {
		return protocol.Status{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	client, ok := s.pairedTargetClient(targetID)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	status, err := client.Status(ctx)
	if err != nil {
		return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	s.executionMu.Lock()
	play, hasPlay := s.plays[name]
	matchingPackage := status.CorePackage == nil && play.packageID == "" && play.packageGeneration == 0
	if status.CorePackage != nil {
		matchingPackage = status.CorePackage.PackageID != "" && status.CorePackage.Generation != 0 &&
			status.CorePackage.PackageID == play.packageID && status.CorePackage.Generation == play.packageGeneration
	}
	if hasPlay && matchingPackage && (status.State == protocol.StateActive || status.State == protocol.StateStopping) {
		status = attachSavedCoreID(status, play)
		if status.GameID == nil && play.gameID != "" {
			status.GameID = stringPtr(play.gameID)
		}
		if status.System == nil && play.system != "" {
			status.System = systemPtr(play.system)
		}
		if status.LastError == nil {
			status.LastError = play.packageRejection
		}
	}
	s.executionMu.Unlock()
	return s.adoptObservedKit(name, status), nil
}

func (s *Service) pairedTargetName(targetID string) string {
	s.pairedTargetMu.Lock()
	defer s.pairedTargetMu.Unlock()
	for _, target := range s.pairedTargetConfigs {
		if target.Enabled && target.TargetID == targetID {
			return target.Name
		}
	}
	return ""
}

// StatusTarget observes one configured target without changing which target
// unscoped browser Status considers foreground.
func (s *Service) StatusTarget(parent context.Context, target string) (protocol.Status, error) {
	if strings.TrimSpace(target) == "" {
		return protocol.Status{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	return s.statusTarget(parent, target)
}

func (s *Service) statusTarget(parent context.Context, target string) (protocol.Status, error) {
	if target != "" {
		parent = WithSessionTarget(parent, target)
	}
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	releaseLifecycle, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer releaseLifecycle()
	if target != "" {
		s.targetMu.Lock()
		cfg := targetByName(s.targets, target)
		_, clientAvailable := s.targetClientLocked(target)
		s.targetMu.Unlock()
		if cfg.Name == "" || !cfg.Enabled {
			return protocol.Status{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		if !clientAvailable {
			return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
	}
	var (
		status         protocol.Status
		observedTarget string
		haveStatus     bool
	)
	if s.discoveryEnabledForContext(ctx) {
		key := SessionTargetFromContext(ctx)
		var statusFlight *healthFlight
		s.healthFlightMu.Lock()
		if s.healthFlights == nil {
			s.healthFlights = make(map[string]*healthFlight)
		}
		if s.healthFlights[key] == nil {
			statusFlight = &healthFlight{done: make(chan struct{})}
			s.healthFlights[key] = statusFlight
		}
		s.healthFlightMu.Unlock()
		health, refreshedTarget, refreshedStatus, gotStatus, err := s.refreshTargetConnectionWithStatus(ctx, true)
		if statusFlight != nil {
			s.healthFlightMu.Lock()
			if s.healthFlights[key] == statusFlight {
				delete(s.healthFlights, key)
			}
			if err != nil {
				statusFlight.err = canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
				statusFlight.callerCanceled = parent.Err() != nil
			} else {
				statusFlight.health = health
			}
			close(statusFlight.done)
			s.healthFlightMu.Unlock()
		}
		if err != nil {
			return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
		if gotStatus {
			observedTarget = refreshedTarget
			status = refreshedStatus
			haveStatus = true
		}
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	if haveStatus && target == "" && observedTarget != s.selectedTarget {
		// Selection changed between releasing refreshTargetConnection's lock
		// and starting reconciliation; observe the newly selected target.
		haveStatus = false
	}
	if !haveStatus {
		var client serviceClient
		var ok bool
		if target != "" {
			client, ok = s.targetClients[target]
			ok = client != nil
		} else {
			client, ok = s.selectedClientLocked()
		}
		if !ok {
			s.allowSelectedTargetRepair(parent)
			return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
		var err error
		status, err = client.Status(ctx)
		if err != nil {
			s.allowSelectedTargetRepair(parent)
			return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	{
		// Project catalog identity from the target-owned record.
		s.executionMu.Lock()
		kitTarget := target
		if kitTarget == "" {
			kitTarget, _ = s.selectedKitPlayLocked()
		}
		play, hasPlay := s.plays[kitTarget]
		matchingPackage := status.CorePackage == nil && play.packageID == "" && play.packageGeneration == 0
		if status.CorePackage != nil {
			matchingPackage = status.CorePackage.PackageID != "" && status.CorePackage.Generation != 0 &&
				status.CorePackage.PackageID == play.packageID && status.CorePackage.Generation == play.packageGeneration
		}
		if hasPlay && matchingPackage && (status.State == protocol.StateActive || status.State == protocol.StateStopping) {
			status = attachSavedCoreID(status, play)
			if status.GameID == nil && play.gameID != "" {
				status.GameID = stringPtr(play.gameID)
			}
			if status.System == nil && play.system != "" {
				status.System = systemPtr(play.system)
			}
			if status.LastError == nil {
				status.LastError = play.packageRejection
			}
		}
		s.executionMu.Unlock()
	}
	kitStatusTarget := target
	if kitStatusTarget == "" {
		s.executionMu.Lock()
		kitStatusTarget, _ = s.selectedKitPlayLocked()
		s.executionMu.Unlock()
	}
	status = s.adoptObservedKit(kitStatusTarget, status)
	s.executionMu.Lock()
	if target == "" && status.State != protocol.StateIdle {
		s.activeTarget = kitStatusTarget
	}
	if rejection := s.plays[kitStatusTarget].packageRejection; rejection != nil {
		status.LastError = rejection
		status.GameID = nil
		status.System = nil
	}
	s.executionMu.Unlock()
	return status, nil
}

func attachSavedCoreID(status protocol.Status, play targetPlay) protocol.Status {
	if status.CorePackage == nil || status.CorePackage.CoreID != "" || play.coreID == "" {
		return status
	}
	corePackage := *status.CorePackage
	corePackage.CoreID = play.coreID
	status.CorePackage = &corePackage
	return status
}

// adoptObservedKit records the kit observation. A failed development status
// keeps the development execution and the kit's package and recovery evidence,
// and the returned status drops the game the kit was recovering from.
func (s *Service) adoptObservedKit(target string, status protocol.Status) protocol.Status {
	s.executionMu.Lock()
	defer s.executionMu.Unlock()
	play := s.plays[target]
	if status.State == protocol.StateIdle {
		if target == s.selectedTarget {
			s.selectedTargetReconciled = true
			s.selectedTargetRepairAllowed = false
		}
		if play.packageRejection != nil {
			s.plays[target] = targetPlay{packageRejection: play.packageRejection}
		} else {
			delete(s.plays, target)
			if s.activeTarget == target {
				s.activeTarget = ""
			}
			if s.boundKitTarget == target {
				s.boundKitTarget = ""
			}
		}
		return status
	}
	if status.State == protocol.StateFailed && !status.Development {
		if play.packageRejection != nil {
			s.plays[target] = targetPlay{packageRejection: play.packageRejection}
		} else {
			delete(s.plays, target)
			if s.activeTarget == target {
				s.activeTarget = ""
			}
			if s.boundKitTarget == target {
				s.boundKitTarget = ""
			}
		}
		if target == s.selectedTarget {
			s.selectedTargetReconciled = false
			s.selectedTargetRepairAllowed = false
		}
		return status
	}
	if target == s.selectedTarget {
		s.selectedTargetReconciled = false
		s.selectedTargetRepairAllowed = false
	}
	if status.Development {
		play.execution = ExecutionFPGADevelopment
		previousID, previousGeneration := play.packageID, play.packageGeneration
		if pkg := status.CorePackage; pkg != nil {
			play.packageID, play.packageGeneration = pkg.PackageID, pkg.Generation
			if recognizedPlayContract(pkg.ABI) {
				play.execution = ExecutionFPGANative
			}
		} else {
			play.packageID, play.packageGeneration = "", 0
		}
		if previousID != play.packageID || previousGeneration != play.packageGeneration {
			play.gameID, play.system, play.coreID = "", "", ""
		}
	} else if status.State == protocol.StateActive {
		play.execution = ExecutionFPGANative
	}
	if status.State == protocol.StateFailed {
		// Development recovery keeps the kit's execution, not the game it was running.
		play.gameID, play.system = "", ""
		s.plays[target] = play
		status.GameID, status.System = nil, nil
		return status
	}
	if status.GameID != nil {
		play.gameID = *status.GameID
	}
	if status.System != nil {
		play.system = *status.System
	}
	s.plays[target] = play
	return status
}

func (s *Service) allowSelectedTargetRepair(parent context.Context) {
	if parent.Err() != nil {
		return
	}
	s.executionMu.Lock()
	s.selectedTargetReconciled = false
	s.selectedTargetRepairAllowed = s.activeExecution == ""
	s.executionMu.Unlock()
}
