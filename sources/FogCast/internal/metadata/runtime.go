package metadata

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type ConfigState string

const (
	StateUnconfigured ConfigState = "unconfigured"
	StateDisabled     ConfigState = "disabled"
	StateReady        ConfigState = "ready"

	platformPolicyKey = "platform-map-v1"
)

type RuntimeConfig struct {
	Root         string
	Configured   bool
	Enabled      bool
	ProviderName ProviderName
	ClientID     string
	ClientSecret string
	HTTPClient   *http.Client
	Provider     Provider
	Now          func() time.Time
	Archive      string
}

func StateForConfig(config RuntimeConfig) ConfigState {
	if !config.Configured {
		return StateUnconfigured
	}
	if !config.Enabled {
		return StateDisabled
	}
	return StateReady
}

func Open(ctx context.Context, config RuntimeConfig) (Runtime, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !config.Configured || !config.Enabled {
		if err := purgeMetadataRoot(config.Root); err != nil {
			return nil, newOpError(ErrStorage, nil)
		}
		return nil, nil
	}
	if config.ProviderName == ProviderLaunchBox {
		if config.Provider != nil || strings.TrimSpace(config.ClientID) != "" || strings.TrimSpace(config.ClientSecret) != "" {
			return nil, newOpError(ErrPolicyBlocked, nil)
		}
		if archive := strings.TrimSpace(config.Archive); archive != "" {
			return OpenLaunchBoxArchiveWithCache(archive, config.HTTPClient, config.Root)
		}
		if config.HTTPClient != nil {
			return nil, newOpError(ErrPolicyBlocked, nil)
		}
		return openLaunchBoxRuntime(config)
	}
	if config.ProviderName != ProviderIGDB || config.Provider == nil && (strings.TrimSpace(config.ClientID) == "" || strings.TrimSpace(config.ClientSecret) == "") {
		return nil, newOpError(ErrUnconfigured, nil)
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	provider := config.Provider
	if provider == nil {
		var err error
		provider, err = NewIGDBProvider(IGDBConfig{ClientID: config.ClientID, ClientSecret: config.ClientSecret, HTTPClient: config.HTTPClient, Now: now})
		if err != nil {
			return nil, err
		}
	}
	if provider.Name() != ProviderIGDB {
		return nil, newOpError(ErrPolicyBlocked, nil)
	}
	cache, err := OpenCache(ctx, CacheConfig{Root: config.Root, CredentialScope: config.ClientID, Now: now})
	if err != nil {
		if closer, ok := provider.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		return nil, err
	}
	if attach, ok := provider.(interface{ AttachCache(*Cache) }); ok {
		attach.AttachCache(cache)
	}
	artwork, err := newArtworkFetcherFromCache(cache, ArtworkFetcherConfig{Root: config.Root, HTTPClient: config.HTTPClient})
	if err != nil {
		_ = cache.Close()
		if closer, ok := provider.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		return nil, err
	}
	rootCtx, cancel := context.WithCancel(context.Background())
	return &metadataRuntime{
		rootCtx: rootCtx, cancel: cancel, provider: provider, cache: cache, artwork: artwork,
		now: now, platformIDs: make(map[protocol.System]platformEntry), inFlight: make(map[string]*lookupCall), keyPolicy: make(map[string]policyEntry), artworkUntil: make(map[string]time.Time), counters: make(map[ObservationKind]uint64),
	}, nil
}

type metadataRuntime struct {
	rootCtx  context.Context
	cancel   context.CancelFunc
	provider Provider
	cache    *Cache
	artwork  *ArtworkFetcher
	now      func() time.Time

	mu                   sync.Mutex
	publicationMu        sync.Mutex
	closed               bool
	platformIDs          map[protocol.System]platformEntry
	inFlight             map[string]*lookupCall
	keyPolicy            map[string]policyEntry
	artworkUntil         map[string]time.Time
	providerRateUntil    time.Time
	providerBackoffUntil time.Time
	providerBackoff      time.Duration
	latched              ErrorCode
	providerEpoch        uint64
	counters             map[ObservationKind]uint64
	leaders              sync.WaitGroup
	closeOnce            sync.Once
	closeErr             error
	reaper               *runtimeReaper
}

type runtimeReaper struct {
	done chan struct{}
	err  error
}

type platformEntry struct {
	ID        string
	ExpiresAt time.Time
}

type policyEntry struct {
	Until time.Time
	Code  ErrorCode
}

type lookupCall struct {
	done       chan struct{}
	leaderCtx  context.Context
	leaderStop context.CancelFunc
	result     Result
	err        error
}

type platformResolver interface {
	ResolvePlatform(context.Context, protocol.System) (string, error)
}

func (r *metadataRuntime) Lookup(parent context.Context, input LookupInput) (Result, error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return Result{}, mapContextError(err)
	}
	input = copyLookupInput(input)
	if err := protocol.ValidateSystem(input.System); err != nil {
		return Result{}, newOpError(ErrPolicyBlocked, nil)
	}
	normalized, err := NormalizeTitle(input.Title)
	if err != nil {
		return Result{}, newOpError(ErrPolicyBlocked, nil)
	}
	flightKeyBytes, err := BuildCacheKey(ProviderIGDB, "system:"+string(input.System), normalized, "")
	if err != nil {
		return Result{}, err
	}
	flightKey := string(flightKeyBytes)
	if err := r.policyBefore(flightKey); err != nil {
		return Result{}, err
	}
	return r.joinLookup(parent, flightKey, input, normalized)
}

func (r *metadataRuntime) joinLookup(parent context.Context, flightKey string, input LookupInput, normalized string) (Result, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return Result{}, newOpError(ErrCanceled, context.Canceled)
	}
	if existing := r.inFlight[flightKey]; existing != nil {
		done := existing.done
		r.mu.Unlock()
		select {
		case <-done:
			return existing.result, existing.err
		case <-parent.Done():
			return Result{}, mapContextError(parent.Err())
		}
	}
	if err := r.policyBeforeLocked(flightKey); err != nil {
		r.mu.Unlock()
		return Result{}, err
	}
	leaderCtx, leaderStop := context.WithCancel(r.rootCtx)
	call := &lookupCall{done: make(chan struct{}), leaderCtx: leaderCtx, leaderStop: leaderStop}
	r.inFlight[flightKey] = call
	r.leaders.Add(1)
	r.mu.Unlock()
	go r.runLookup(call, flightKey, input, normalized)
	select {
	case <-call.done:
		return call.result, call.err
	case <-parent.Done():
		return Result{}, mapContextError(parent.Err())
	}
}

func (r *metadataRuntime) runLookup(call *lookupCall, flightKey string, input LookupInput, normalized string) {
	defer r.leaders.Done()
	ctx, cancel := context.WithTimeout(call.leaderCtx, lookupTimeout)
	result, err := r.lookupLeader(ctx, flightKey, input, normalized)
	cancel()
	call.result, call.err = result, err
	r.mu.Lock()
	delete(r.inFlight, flightKey)
	r.mu.Unlock()
	call.leaderStop()
	close(call.done)
}

func (r *metadataRuntime) lookupLeader(ctx context.Context, flightKey string, input LookupInput, normalized string) (Result, error) {
	platformID, epoch, err := r.resolvePlatform(ctx, input.System)
	if err != nil {
		return Result{}, err
	}
	if platformID == "unknown" {
		providerResult, providerEpoch, callErr := r.providerLookup(ctx, flightKey, ProviderQuery{NormalizedTitle: normalized, System: input.System})
		if callErr != nil {
			return Result{}, callErr
		}
		epoch = providerEpoch
		platformID = providerResult.PlatformID
		if strings.TrimSpace(platformID) == "" {
			return Result{}, newOpError(ErrInvalidResponse, nil)
		}
		r.mu.Lock()
		r.platformIDs[input.System] = platformEntry{ID: platformID, ExpiresAt: r.now().Add(positiveMetadataTTL)}
		r.mu.Unlock()
		key, keyErr := BuildCacheKey(ProviderIGDB, platformID, normalized, "")
		if keyErr != nil {
			return Result{}, keyErr
		}
		cached, state, cacheErr := r.cache.getState(key)
		if cacheErr != nil {
			return Result{}, cacheErr
		}
		if state == cacheFresh {
			r.incrementObservation(ObservationCacheHit)
			return r.retryMissingArtwork(ctx, key, cached)
		}
		r.incrementObservation(ObservationCacheMiss)
		var previous *cacheEntry
		if state == cacheExpiredPositive {
			previous = &cached
		}
		return r.finishProviderLookup(ctx, input, normalized, platformID, key, providerResult, epoch, previous)
	}

	key, keyErr := BuildCacheKey(ProviderIGDB, platformID, normalized, "")
	if keyErr != nil {
		return Result{}, keyErr
	}
	cached, state, cacheErr := r.cache.getState(key)
	if cacheErr != nil {
		return Result{}, cacheErr
	}
	if state == cacheFresh {
		r.incrementObservation(ObservationCacheHit)
		return r.retryMissingArtwork(ctx, key, cached)
	}
	if state == cacheMiss || state == cacheExpiredPositive {
		r.incrementObservation(ObservationCacheMiss)
	}
	providerResult, providerEpoch, callErr := r.providerLookup(ctx, string(key), ProviderQuery{NormalizedTitle: normalized, System: input.System})
	if callErr != nil {
		return Result{}, callErr
	}
	if providerResult.PlatformID != "" && providerResult.PlatformID != platformID {
		return Result{}, newOpError(ErrInvalidResponse, nil)
	}
	if providerEpoch != epoch {
		epoch = providerEpoch
	}
	if state == cacheExpiredPositive {
		return r.finishProviderLookup(ctx, input, normalized, platformID, key, providerResult, epoch, &cached)
	}
	return r.finishProviderLookup(ctx, input, normalized, platformID, key, providerResult, epoch, nil)
}

func (r *metadataRuntime) resolvePlatform(ctx context.Context, system protocol.System) (string, uint64, error) {
	r.mu.Lock()
	if entry, ok := r.platformIDs[system]; ok && entry.ID != "" && r.now().Before(entry.ExpiresAt) {
		epoch := r.providerEpoch
		r.mu.Unlock()
		return entry.ID, epoch, nil
	}
	if r.closed {
		r.mu.Unlock()
		return "", 0, newOpError(ErrCanceled, context.Canceled)
	}
	resolver, ok := r.provider.(platformResolver)
	r.mu.Unlock()
	if !ok {
		r.mu.Lock()
		epoch := r.providerEpoch
		r.mu.Unlock()
		return "unknown", epoch, nil
	}
	if err := r.policyBefore(platformPolicyKey); err != nil {
		return "", 0, err
	}
	r.mu.Lock()
	epoch := r.providerEpoch
	r.mu.Unlock()
	id, callErr := resolver.ResolvePlatform(ctx, system)
	callErr = classifyProviderError(callErr)
	if policyErr := r.policyAfter(platformPolicyKey, callErr); policyErr != nil {
		return "", epoch, policyErr
	}
	if callErr != nil {
		return "", epoch, callErr
	}
	if strings.TrimSpace(id) == "" {
		invalid := newOpError(ErrInvalidResponse, nil)
		r.policyAfter(platformPolicyKey, invalid)
		return "", epoch, invalid
	}
	r.mu.Lock()
	if epoch != r.providerEpoch {
		r.mu.Unlock()
		return "", epoch, newOpError(ErrProviderRemoved, nil)
	}
	r.platformIDs[system] = platformEntry{ID: id, ExpiresAt: r.now().Add(positiveMetadataTTL)}
	r.mu.Unlock()
	return id, epoch, nil
}

func (r *metadataRuntime) providerLookup(ctx context.Context, key string, query ProviderQuery) (ProviderResult, uint64, error) {
	if err := r.policyBefore(key); err != nil {
		return ProviderResult{}, 0, err
	}
	r.mu.Lock()
	epoch := r.providerEpoch
	r.mu.Unlock()
	result, callErr := r.provider.Lookup(ctx, query)
	callErr = classifyProviderError(callErr)
	if policyErr := r.policyAfter(key, callErr); policyErr != nil {
		return ProviderResult{}, epoch, policyErr
	}
	if callErr != nil {
		return ProviderResult{}, epoch, callErr
	}
	return result, epoch, nil
}
