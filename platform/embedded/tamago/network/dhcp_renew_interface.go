// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// interfaceLease coordinates DHCP lease state and single-renewer ownership for Interface.
type interfaceLease struct {
	mu            sync.RWMutex
	lease         DHCPLease
	acquiredAt    time.Time
	hasLease      bool
	generation    uint64
	activeRenewer *LeaseRenewer
	renewInFlight bool
}

func (s *interfaceLease) init(lease DHCPLease, acquiredAt time.Time, hasLease bool) {
	s.mu.Lock()
	s.lease = cloneLease(lease)
	s.acquiredAt = acquiredAt
	s.hasLease = hasLease
	s.mu.Unlock()
}

func (s *interfaceLease) get() (DHCPLease, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.hasLease {
		return DHCPLease{}, false
	}
	return cloneLease(s.lease), true
}

func (s *interfaceLease) newRenewer(port DHCPFramePort, mac string, cfg RenewConfig, checkReady func() error, onTerminal func(error)) (*LeaseRenewer, error) {
	s.mu.RLock()
	hasLease := s.hasLease
	lease := cloneLease(s.lease)
	acquiredAt := s.acquiredAt
	initialGen := s.generation
	s.mu.RUnlock()
	if !hasLease {
		return nil, fmt.Errorf("%w: interface has no active DHCP lease", ErrDHCPInvalidConfig)
	}
	explicitAcquiredAt := !cfg.AcquiredAt.IsZero()
	if !explicitAcquiredAt {
		cfg.AcquiredAt = acquiredAt
	}
	ren, err := NewLeaseRenewer(port, mac, lease, cfg)
	if err != nil {
		return nil, err
	}
	portClaim := ren.onClaim
	portRelease := ren.onRelease
	ren.onClaim = func() error {
		if checkReady != nil {
			if err := checkReady(); err != nil {
				return err
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.hasLease {
			return fmt.Errorf("%w: interface has no active DHCP lease", ErrDHCPInvalidConfig)
		}
		if s.activeRenewer != nil || s.renewInFlight {
			return ErrRenewerActive
		}
		if portClaim != nil {
			if err := portClaim(); err != nil {
				return err
			}
		}
		if s.generation != initialGen {
			if s.lease.Server != ren.lease.Server {
				ren.cfg.ServerMAC = ""
			}
			ren.lease = cloneLease(s.lease)
			ren.acquiredAt = s.acquiredAt
		} else if !explicitAcquiredAt {
			ren.acquiredAt = s.acquiredAt
		}
		s.activeRenewer = ren
		return nil
	}
	ren.onUpdate = func(next DHCPLease, at time.Time) {
		s.mu.Lock()
		if s.activeRenewer == ren {
			s.lease = cloneLease(next)
			s.acquiredAt = at
			s.generation++
		}
		s.mu.Unlock()
	}
	ren.onTerminal = func(err error) {
		s.mu.RLock()
		owned := s.activeRenewer == ren
		s.mu.RUnlock()
		if owned && onTerminal != nil {
			onTerminal(err)
		}
	}
	ren.onRelease = func() {
		if portRelease != nil {
			portRelease()
		}
		s.mu.Lock()
		if s.activeRenewer == ren {
			s.activeRenewer = nil
		}
		s.mu.Unlock()
	}
	return ren, nil
}

func (s *interfaceLease) renewOnce(ctx context.Context, port DHCPFramePort, mac string, rebind bool, cfg RenewConfig, checkReady func() error, onTerminal func(error)) (DHCPLease, error) {
	if ctx == nil {
		return DHCPLease{}, fmt.Errorf("%w: nil context", ErrDHCPInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return DHCPLease{}, err
	}
	if checkReady != nil {
		if err := checkReady(); err != nil {
			return DHCPLease{}, err
		}
	}
	s.mu.Lock()
	if !s.hasLease {
		s.mu.Unlock()
		return DHCPLease{}, fmt.Errorf("%w: interface has no active DHCP lease", ErrDHCPInvalidConfig)
	}
	if s.activeRenewer != nil || s.renewInFlight {
		s.mu.Unlock()
		return DHCPLease{}, ErrRenewerActive
	}
	var releasePort func()
	if claimer, ok := port.(renewerClaimer); ok {
		if !claimer.claimRenewer() {
			s.mu.Unlock()
			return DHCPLease{}, ErrRenewerActive
		}
		releasePort = claimer.releaseRenewer
	}
	s.renewInFlight = true
	current := cloneLease(s.lease)
	s.mu.Unlock()

	defer func() {
		if releasePort != nil {
			releasePort()
		}
		s.mu.Lock()
		s.renewInFlight = false
		s.mu.Unlock()
	}()

	next, sentAt, err := renewDHCPOnceWithTime(ctx, port, mac, current, renewRequestState(rebind), cfg)
	if err != nil {
		if errors.Is(err, ErrLeaseNAK) || errors.Is(err, ErrLeaseChanged) {
			if onTerminal != nil {
				onTerminal(err)
			} else if f, ok := port.(interface{ fail(error) }); ok {
				f.fail(err)
			}
		}
		return DHCPLease{}, err
	}
	s.mu.Lock()
	s.lease = cloneLease(next)
	s.acquiredAt = sentAt
	s.generation++
	s.mu.Unlock()
	return cloneLease(next), nil
}
