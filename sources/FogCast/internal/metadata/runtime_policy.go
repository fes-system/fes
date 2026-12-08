package metadata

import (
	"context"
	"errors"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func (r *metadataRuntime) policyBefore(key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.policyBeforeLocked(key)
}

func (r *metadataRuntime) policyBeforeLocked(key string) error {
	if r.closed {
		return newOpError(ErrCanceled, context.Canceled)
	}
	now := r.now()
	if r.latched != "" {
		return newOpError(r.latched, nil)
	}
	if !r.providerRateUntil.IsZero() && now.Before(r.providerRateUntil) {
		err := newOpError(ErrRateLimited, nil)
		err.RetryAfter = r.providerRateUntil.Sub(now)
		return err
	}
	if !r.providerBackoffUntil.IsZero() && now.Before(r.providerBackoffUntil) {
		err := newOpError(ErrUpstreamUnavailable, nil)
		err.RetryAfter = r.providerBackoffUntil.Sub(now)
		return err
	}
	if entry, ok := r.keyPolicy[key]; ok && now.Before(entry.Until) {
		err := newOpError(entry.Code, nil)
		err.RetryAfter = entry.Until.Sub(now)
		return err
	}
	return nil
}

func (r *metadataRuntime) policyAfter(key string, err error) error {
	if err == nil {
		r.mu.Lock()
		r.providerBackoff, r.providerBackoffUntil = 0, time.Time{}
		r.mu.Unlock()
		return nil
	}
	code := opCode(err)
	r.incrementProviderError(code)
	now := r.now()
	purge := false
	r.mu.Lock()
	switch code {
	case ErrUnauthorized, ErrUnconfigured, ErrPolicyBlocked:
		if r.latched == "" {
			r.latched = code
		}
	case ErrProviderRemoved:
		r.providerEpoch++
		r.platformIDs = make(map[protocol.System]platformEntry)
		if r.latched == "" {
			r.latched = ErrProviderRemoved
		}
		purge = true
	case ErrRateLimited:
		delay := 30 * time.Second
		if operation, ok := err.(*OpError); ok && operation.RetryAfter > 0 {
			delay = clampRetryAfter(operation.RetryAfter)
		}
		r.providerRateUntil = now.Add(delay)
	case ErrDeadline, ErrUpstreamUnavailable:
		delay := time.Minute
		r.keyPolicy[key] = policyEntry{Until: now.Add(delay), Code: code}
		if r.providerBackoff == 0 {
			r.providerBackoff = time.Second
		} else {
			r.providerBackoff *= 2
			if r.providerBackoff > 15*time.Minute {
				r.providerBackoff = 15 * time.Minute
			}
		}
		r.providerBackoffUntil = now.Add(r.providerBackoff)
	case ErrInvalidResponse:
		r.keyPolicy[key] = policyEntry{Until: now.Add(5 * time.Minute), Code: code}
	case ErrStorage:
		r.keyPolicy[key] = policyEntry{Until: now.Add(5 * time.Second), Code: code}
	}
	r.mu.Unlock()
	if purge {
		r.publicationMu.Lock()
		defer r.publicationMu.Unlock()
		if resetter, ok := r.provider.(interface{ ResetMetadataState() }); ok {
			resetter.ResetMetadataState()
		}
		if err := r.cache.PurgeProvider(ProviderIGDB); err != nil {
			return newOpError(ErrStorage, nil)
		}
	}
	return nil
}

func clampRetryAfter(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 30 * time.Second
	}
	if delay < time.Second {
		return time.Second
	}
	if delay > 15*time.Minute {
		return 15 * time.Minute
	}
	return delay
}

func (r *metadataRuntime) incrementProviderError(code ErrorCode) {
	switch code {
	case ErrUnauthorized:
		r.incrementObservation(ObservationUnauthorized)
	case ErrUnconfigured, ErrPolicyBlocked:
		r.incrementObservation(ObservationOffline)
	case ErrRateLimited:
		r.incrementObservation(ObservationRateLimited)
	case ErrInvalidResponse:
		r.incrementObservation(ObservationInvalidResponse)
	case ErrUpstreamUnavailable, ErrDeadline, ErrStorage, ErrProviderRemoved:
		r.incrementObservation(ObservationOffline)
	}
}

func (r *metadataRuntime) incrementObservation(kind ObservationKind) {
	r.mu.Lock()
	r.counters[kind]++
	r.mu.Unlock()
}

// CounterSnapshot returns the closed typed observability projection.
func (r *metadataRuntime) CounterSnapshot() CounterSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	counters := make(map[ObservationKind]uint64, len(observationKinds))
	for _, kind := range observationKinds {
		counters[kind] = r.counters[kind]
	}
	return CounterSnapshot{Provider: ProviderIGDB, Counters: counters}
}

// ObservabilitySnapshot returns only coarse counter names and values.
func (r *metadataRuntime) ObservabilitySnapshot() map[string]uint64 {
	snapshot := r.CounterSnapshot()
	out := make(map[string]uint64, len(snapshot.Counters))
	for key, value := range snapshot.Counters {
		out[string(key)] = value
	}
	return out
}

var observationKinds = []ObservationKind{
	ObservationExact, ObservationConfident, ObservationAmbiguous, ObservationNoMatch,
	ObservationUnauthorized, ObservationRateLimited, ObservationOffline,
	ObservationInvalidResponse, ObservationArtworkRejected, ObservationCacheHit,
	ObservationCacheMiss,
}

func classifyProviderError(err error) error {
	if err == nil {
		return nil
	}
	var operation *OpError
	if errors.As(err, &operation) && operation != nil {
		return operation
	}
	return mapContextError(err)
}
