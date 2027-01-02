package fogcast

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/internal/kitquiet"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func (s *Service) publishTargetConnection(name string, connection TargetConnection, current bool) {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	if s.targetConnections == nil {
		s.targetConnections = make(map[string]targetConnectionState)
	}
	state := s.targetConnections[name]
	state.connection = connection
	s.targetConnections[name] = state
	if current {
		s.connection = connection
	}
}

func (s *Service) publishTargetConnected(name string, connection TargetConnection, current bool) {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	if s.targetConnections == nil {
		s.targetConnections = make(map[string]targetConnectionState)
	}
	state := s.targetConnections[name]
	state.connection = connection
	state.nextLookup = time.Time{}
	state.lookupFailures = 0
	s.targetConnections[name] = state
	if current {
		s.connection = connection
		s.nextLookup = time.Time{}
		s.lookupFailures = 0
	}
}

func (s *Service) connectionFailedForTarget(name string, previous TargetConnection, err error, current bool) (protocol.Health, error) {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	previous.State = "disconnected"
	previous.Message = err.Error()
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeVersionMismatch {
		previous.State = "version_mismatch"
	}
	if s.targetConnections == nil {
		s.targetConnections = make(map[string]targetConnectionState)
	}
	state := s.targetConnections[name]
	state.connection = previous
	delay := time.Second << min(state.lookupFailures, 4)
	if delay > 15*time.Second {
		delay = 15 * time.Second
	}
	state.lookupFailures++
	state.nextLookup = time.Now().Add(delay)
	s.targetConnections[name] = state
	if current {
		s.connection = previous
		s.lookupFailures = state.lookupFailures
		s.nextLookup = state.nextLookup
	}
	return protocol.Health{}, err
}

func (s *Service) publishConnection(connection TargetConnection) {
	s.connectionMu.Lock()
	s.connection = connection
	s.connectionMu.Unlock()
}

func (s *Service) connectionFailed(previous TargetConnection, err error) (protocol.Health, error) {
	s.connectionMu.Lock()
	defer s.connectionMu.Unlock()
	previous.State = "disconnected"
	previous.Message = err.Error()
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeVersionMismatch {
		previous.State = "version_mismatch"
	}
	s.connection = previous
	delay := time.Second << min(s.lookupFailures, 4)
	if delay > 15*time.Second {
		delay = 15 * time.Second
	}
	s.lookupFailures++
	s.nextLookup = time.Now().Add(delay)
	return protocol.Health{}, err
}

func (s *Service) startTargetMonitor() {
	ctx, cancel := context.WithCancel(context.Background())
	s.monitorCancel = cancel
	s.monitorDone = make(chan struct{})
	go func() {
		defer close(s.monitorDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var nextInventory time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.monitorTargetTick(ctx, &nextInventory, time.Now)
			}
		}
	}()
}

// monitorTargetTick keeps the health retry tick separate from inventory's
// slower browse cadence. The first tick also starts an inventory scan.
func (s *Service) monitorTargetTick(ctx context.Context, nextInventory *time.Time, now func() time.Time) {
	request, cancel := context.WithTimeout(ctx, 4*time.Second)
	_, _ = s.Health(request)
	cancel()
	if ctx.Err() != nil {
		return
	}
	current := now()
	if current.Before(*nextInventory) || kitquiet.Job() != "" {
		return
	}
	*nextInventory = current.Add(meshInventoryInterval)
	// Inventory browsing is independent of the selected target's Phase 0 bind.
	// Admission still checks discoveryEnabled.
	observe, observeCancel := context.WithTimeout(ctx, meshInventoryWindow)
	_, _ = s.ObserveMesh(observe)
	observeCancel()
}

func (s *Service) discoveryEnabled() bool {
	return s.discoveryEnabledForTarget("")
}

func (s *Service) discoveryEnabledForContext(ctx context.Context) bool {
	return s.discoveryEnabledForTarget(SessionTargetFromContext(ctx))
}

func (s *Service) discoveryEnabledForTarget(name string) bool {
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	if name == "" {
		name = s.sessionTargetNameLocked()
	}
	_, real := s.targetClients[name].(*targetclient.Client)
	return real && targetByName(s.targets, name).TargetID != ""
}

func (s *Service) protocolAdmissionEnabled() bool {
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, _ := s.selectedClientLocked()
	_, real := client.(*targetclient.Client)
	// Address-only peers require the same protocol admission as discovered peers.
	return real
}

const (
	postStopLaunchSettleWindow = 20 * time.Second
	postStopLaunchRetryBudget  = 10 * time.Second
	postStopLaunchPollInterval = 200 * time.Millisecond
)

func (s *Service) noteTargetStopLocked(target string) {
	if target == "" {
		return
	}
	if s.lastTargetStop == nil {
		s.lastTargetStop = make(map[string]time.Time)
	}
	s.lastTargetStop[target] = time.Now()
}

func (s *Service) recentTargetStop(target string, window time.Duration) bool {
	if target == "" || window <= 0 {
		return false
	}
	s.executionMu.Lock()
	last := s.lastTargetStop[target]
	s.executionMu.Unlock()
	return !last.IsZero() && time.Since(last) < window
}

func transientPostStopAdmissionError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) && (apiErr.Code == protocol.CodeVersionMismatch || apiErr.Code == protocol.CodeUnauthorized) {
		return false
	}
	var obs *targetObservationError
	if errors.As(err, &obs) {
		switch obs.stage {
		case "admission_health", "admission_ownership", "admission_status":
			return true
		default:
			return false
		}
	}
	return errors.Is(err, context.DeadlineExceeded)
}

// Explicit Launch is an interactive request, not a background observation.
// Ignore the monitor's lookup backoff timer while retaining fresh protocol,
// identity, ownership and status checks. Right after a Stop or lease release,
// retry transient admission errors across a bounded settle window while the
// target reloads its idle MENU. This never retries a mutation.
func (s *Service) refreshLaunchAdmission(ctx context.Context) (protocol.Health, error) {
	admit := func() (protocol.Health, error) {
		target := SessionTargetFromContext(ctx)
		if target == "" && s.discoveryEnabledForContext(ctx) {
			return s.refreshTargetConnectionWithBackoff(ctx, false)
		}
		s.targetMu.Lock()
		var client serviceClient
		var ok bool
		if target == "" {
			client, ok = s.selectedClientLocked()
		} else {
			client, ok = s.targetClientLocked(target)
		}
		s.targetMu.Unlock()
		if !ok {
			return protocol.Health{}, errors.New("target unavailable")
		}
		health, err := client.Health(ctx)
		if err == nil {
			err = protocol.CheckAPIVersion(health.APIVersion)
		}
		if err != nil {
			if target != "" {
				return protocol.Health{}, err
			}
			return s.connectionFailed(s.TargetConnection(), &targetObservationError{"admission_health", err})
		}
		if target == "" {
			connection := s.TargetConnection()
			if connection.State == "version_mismatch" {
				connection.State, connection.Message = "connecting", ""
				s.publishConnection(connection)
			}
		}
		return health, nil
	}
	health, err := admit()
	if err == nil || ctx.Err() != nil || !transientPostStopAdmissionError(err) {
		return health, err
	}
	name := SessionTargetFromContext(ctx)
	if name == "" {
		name = s.SessionTargetName()
	}
	if !s.recentTargetStop(name, postStopLaunchSettleWindow) {
		return health, err
	}
	deadline := time.Now().Add(postStopLaunchRetryBudget)
	for time.Now().Before(deadline) {
		timer := time.NewTimer(postStopLaunchPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return protocol.Health{}, err
		case <-timer.C:
		}
		health, err = admit()
		if err == nil || ctx.Err() != nil || !transientPostStopAdmissionError(err) {
			return health, err
		}
	}
	return health, err
}

// Explicit Stop is a recovery request, not a background observation. Ignore only
// the lookup timer; retain the same fresh protocol, identity, ownership and status
// checks and their existing deadlines. This never retries a mutation.
func (s *Service) refreshStopAdmission(ctx context.Context) (protocol.Health, error) {
	if s.discoveryEnabledForContext(ctx) {
		return s.refreshTargetConnectionWithBackoff(ctx, false)
	}
	return s.refreshTargetAdmission(ctx)
}

// Address-only mutation admission checks the contract without adding discovery,
// status, or lease reconciliation to the existing execution path.
func (s *Service) refreshTargetAdmission(ctx context.Context) (result protocol.Health, resultErr error) {
	target := SessionTargetFromContext(ctx)
	if target == "" && s.discoveryEnabledForContext(ctx) {
		return s.refreshTargetConnection(ctx)
	}
	s.targetMu.Lock()
	var client serviceClient
	var ok bool
	if target == "" {
		client, ok = s.selectedClientLocked()
	} else {
		client, ok = s.targetClientLocked(target)
	}
	s.targetMu.Unlock()
	if !ok {
		return protocol.Health{}, errors.New("target unavailable")
	}
	health, err := client.Health(ctx)
	if err == nil {
		err = protocol.CheckAPIVersion(health.APIVersion)
	}
	if err != nil {
		if target != "" {
			return protocol.Health{}, err
		}
		return s.connectionFailed(s.TargetConnection(), &targetObservationError{"admission_health", err})
	}
	if target == "" {
		connection := s.TargetConnection()
		if connection.State == "version_mismatch" {
			connection.State, connection.Message = "connecting", ""
			s.publishConnection(connection)
		}
	}
	return health, nil
}

func (s *Service) incompatibleTargetError() error {
	s.targetMu.RLock()
	selected := s.selectedTarget
	s.targetMu.RUnlock()
	s.executionMu.Lock()
	active := s.activeTarget
	s.executionMu.Unlock()
	if active != "" && active != selected {
		return nil
	}
	if s.TargetConnection().State != "version_mismatch" {
		return nil
	}
	return &protocol.APIError{
		Code:    protocol.CodeVersionMismatch,
		Message: "target API version is missing or unsupported; expected v1",
	}
}

// A target-scoped operation has already selected and admitted its own client;
// the selected kit's connection warning must not block a healthy sibling.
func (s *Service) incompatibleSessionTargetError(ctx context.Context) error {
	if SessionTargetFromContext(ctx) != "" {
		return nil
	}
	return s.incompatibleTargetError()
}

// SetTargetReset registers target-specific input teardown at composition time.
func (s *Service) SetTargetReset(reset func(string)) {
	s.targetMu.Lock()
	s.targetReset = reset
	s.targetMu.Unlock()
}

// targetMu must never be held while acquiring RemoteInput.mu or calling
// external hooks: bridge Dial holds RemoteInput.mu and reads targetMu.
// The caller holds targetMu and lifecycle admission while temporarily dropping
// targetMu for the callback, then resumes reconciliation under the lock.
func (s *Service) resetTargetInputsOutsideTargetMu(name string) {
	reset := s.targetReset
	s.targetMu.Unlock()
	if reset != nil {
		reset(name)
	}
	s.targetMu.Lock()
}

func (s *Service) probeTarget(ctx context.Context, client *targetclient.Client, selected TargetConfig) (protocol.Health, string, error) {
	healthCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	health, directErr := client.Health(healthCtx)
	cancel()
	valid := func(h protocol.Health) bool {
		return selected.TargetID == "" || h.TargetID == selected.TargetID
	}
	if directErr == nil && valid(health) {
		if err := protocol.CheckAPIVersion(health.APIVersion); err != nil {
			return protocol.Health{}, "", err
		}
		return health, client.EndpointURL().String(), nil
	}
	if selected.TargetID == "" {
		return protocol.Health{}, "", errors.New("Target unavailable; check its configured address.")
	}
	if s.kitHost {
		// A slow loopback health must not move a kit host onto its agent's
		// LAN address, or hand the bearer to whatever answers mDNS.
		return protocol.Health{}, "", errors.New("Kit agent unavailable at its loopback address.")
	}
	resolve := s.resolveTarget
	if resolve == nil {
		resolve = discovery.Resolve
	}
	browseCtx, browseCancel := context.WithTimeout(ctx, time.Second)
	// Resolve parses mesh-protocol version and the capability bag additively.
	// Phase 0 announcements that omit them still return an endpoint. Parsed
	// advertisement TTL does not release the kit lease.
	candidates, err := resolve(browseCtx, selected.TargetID)
	browseCancel()
	unique := map[string]bool{}
	for _, candidate := range candidates {
		if origin, e := normalizeHTTPOrigin(candidate); e == nil {
			unique[origin] = true
		}
	}
	// FPGA programming can outlast the direct probe while mDNS either times out
	// or reports no alternative endpoint. Recheck only the configured endpoint,
	// once, within the original lookup budget.
	recheck := errors.Is(directErr, context.DeadlineExceeded) &&
		(err == nil || errors.Is(err, context.DeadlineExceeded)) && len(candidates) == 0 && ctx.Err() == nil
	var address string
	switch {
	case recheck:
		address = client.EndpointURL().String()
	case err == nil && len(unique) == 1:
		for candidate := range unique {
			address = candidate
		}
	default:
		return protocol.Health{}, "", errors.New("Cannot uniquely find the configured kit; check its network or manual address.")
	}
	base, _ := url.Parse(address)
	healthCtx, cancel = context.WithTimeout(ctx, 750*time.Millisecond)
	health, err = client.Peer(base).Health(healthCtx)
	cancel()
	if err != nil || !valid(health) {
		if recheck {
			return protocol.Health{}, "", errors.New("Target unavailable; check its configured address.")
		}
		return protocol.Health{}, "", errors.New("Discovered kit failed identity, authentication, or protocol validation.")
	}
	if err := protocol.CheckAPIVersion(health.APIVersion); err != nil {
		return protocol.Health{}, "", err
	}
	return health, address, nil
}

// The explicit development reboot holds lifecycle admission. The poller takes
// targetMu only for snapshots and local session invalidation.
func (s *Service) developmentRecoveryHealth(client serviceClient, oldBoot string) func(context.Context) (protocol.Health, error) {
	s.targetMu.RLock()
	selected := targetByName(s.targets, s.sessionTargetNameLocked())
	s.targetMu.RUnlock()
	concrete, ok := client.(*targetclient.Client)
	if !ok || selected.TargetID == "" {
		return client.Health
	}
	var retryAfter time.Time
	var failures uint
	return func(ctx context.Context) (protocol.Health, error) {
		if time.Now().Before(retryAfter) {
			return protocol.Health{}, errors.New("recovery lookup backoff")
		}
		health, address, err := s.probeTarget(ctx, concrete, selected)
		if err != nil {
			delay := time.Second << min(failures, 4)
			if delay > 15*time.Second {
				delay = 15 * time.Second
			}
			failures++
			retryAfter = time.Now().Add(delay)
			return protocol.Health{}, err
		}
		failures = 0
		retryAfter = time.Time{}
		if health.BootID != "" && health.BootID != oldBoot {
			base, _ := url.Parse(address)
			s.targetMu.Lock()
			s.invalidateTargetSession(concrete)
			targetName := selected.Name
			reset := s.targetReset
			s.targetMu.Unlock()
			if reset != nil {
				reset(targetName)
			}
			if _, err := concrete.AdoptEndpoint(ctx, base, true); err != nil {
				return protocol.Health{}, err
			}
			s.publishConnection(TargetConnection{State: "connecting", Address: address, TargetID: selected.TargetID, BootID: health.BootID})
		}
		return health, nil
	}
}

func (s *Service) invalidateTargetSession(client *targetclient.Client) {
	client.InvalidateKitSession()
	s.executionMu.Lock()
	defer s.executionMu.Unlock()
	invalidatedSelected := false
	invalidatedActive := false
	for name, candidate := range s.targetClients {
		if candidate == client {
			invalidatedSelected = invalidatedSelected || name == s.selectedTarget
			delete(s.plays, name)
			if s.boundKitTarget == name {
				s.boundKitTarget = ""
			}
			invalidatedActive = invalidatedActive || s.activeTarget == name
		}
	}
	if invalidatedActive {
		s.activeExecution, s.activeTarget, s.activeGameID, s.activeSystem = "", "", "", ""
	}
	// Forget this client's grant only. Another target's Soft-stop lease
	// stays reachable for a later explicit release.
	s.stoppedKitLeases = dropStoppedKitLease(s.stoppedKitLeases, client.KitLease())
	if invalidatedSelected {
		s.selectedTargetReconciled = false
	}
}
