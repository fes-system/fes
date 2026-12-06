package metadata

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

func (r *metadataRuntime) finishProviderLookup(ctx context.Context, input LookupInput, normalized, platformID string, key []byte, providerResult ProviderResult, epoch uint64, previous *cacheEntry) (Result, error) {
	decision, err := MatchCandidates(input, platformID, providerResult.Candidates)
	if err != nil {
		return Result{}, err
	}
	result := Result{Outcome: decision.Outcome}
	var artwork []ArtworkCacheEntry
	if decision.Outcome == OutcomeExact || decision.Outcome == OutcomeConfident {
		result.Presentation = presentationFromCandidate(decision.Candidate)
		result.Attribution = Attribution{Provider: ProviderIGDB, Label: "Data from IGDB.com"}
		for _, reference := range decision.Candidate.Artwork {
			transform := artworkTransformCover
			if reference.Role == ArtworkBackdrop {
				transform = artworkTransformBackdrop
			}
			provenanceUnchanged := previous != nil &&
				previous.metadata.ProviderGameID == decision.Candidate.ProviderID &&
				previous.metadata.ProviderChecksum == decision.Candidate.Checksum &&
				previous.metadata.ProviderUpdatedAt.Equal(decision.Candidate.UpdatedAt)
			if provenanceUnchanged {
				for _, old := range previous.artwork {
					if old.Role == reference.Role && old.ProviderImageID == reference.ID && old.Transform == transform && old.ContentDigest != "" {
						artwork = append(artwork, old)
						if reference.Role == ArtworkCover {
							result.Presentation.CoverArtworkID = old.Handle
						} else {
							result.Presentation.BackdropArtworkID = old.Handle
						}
						goto nextArtwork
					}
				}
			}
			artwork = append(artwork, r.fetchArtworkReference(ctx, key, reference, transform, &result.Presentation))
		nextArtwork:
		}
	}
	ttl := negativeMetadataTTL
	if result.Outcome == OutcomeExact || result.Outcome == OutcomeConfident {
		ttl = positiveMetadataTTL
	}
	if err := r.publishCache(epoch, key, CacheRecordMetadata{
		Provider:          ProviderIGDB,
		PlatformID:        platformID,
		NormalizedTitle:   normalized,
		ProviderGameID:    decision.Candidate.ProviderID,
		MatchScore:        decision.Score,
		ProviderUpdatedAt: decision.Candidate.UpdatedAt,
		ProviderChecksum:  decision.Candidate.Checksum,
	}, result, r.now().Add(ttl), artwork); err != nil {
		return Result{}, err
	}
	switch result.Outcome {
	case OutcomeExact:
		r.incrementObservation(ObservationExact)
	case OutcomeConfident:
		r.incrementObservation(ObservationConfident)
	case OutcomeAmbiguous:
		r.incrementObservation(ObservationAmbiguous)
	case OutcomeNoMatch:
		r.incrementObservation(ObservationNoMatch)
	}
	return result, nil
}

func (r *metadataRuntime) publishCache(epoch uint64, key []byte, metadata CacheRecordMetadata, result Result, expiresAt time.Time, artwork []ArtworkCacheEntry) error {
	if err := r.lockPublication(r.rootCtx); err != nil {
		return err
	}
	defer r.publicationMu.Unlock()
	r.mu.Lock()
	err := r.ensureEpochLocked(epoch)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if err := r.rootCtx.Err(); err != nil {
		return mapContextError(err)
	}
	if err := r.cache.PutWithMetadataContext(r.rootCtx, key, metadata, result, expiresAt, artwork); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ensureEpochLocked(epoch)
}

func (r *metadataRuntime) lockPublication(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if r.publicationMu.TryLock() {
			return nil
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return mapContextError(ctx.Err())
		case <-timer.C:
		}
	}
}

func (r *metadataRuntime) fetchArtworkReference(ctx context.Context, key []byte, reference ArtworkRef, transform string, presentation *Presentation) ArtworkCacheEntry {
	suppressionKey := artworkSuppressionKey(reference.Role, reference.ID, transform)
	r.mu.Lock()
	suppressed := r.now().Before(r.artworkUntil[suppressionKey])
	r.mu.Unlock()
	if suppressed {
		return ArtworkCacheEntry{Handle: artworkHandle(key, reference.Role, reference.ID), Role: reference.Role, ProviderImageID: reference.ID, Transform: transform}
	}
	object, fetchErr := r.artwork.Fetch(ctx, key, reference)
	if fetchErr != nil {
		r.mu.Lock()
		r.artworkUntil[suppressionKey] = r.now().Add(5 * time.Minute)
		r.mu.Unlock()
		r.incrementObservation(ObservationArtworkRejected)
		return ArtworkCacheEntry{Handle: artworkHandle(key, reference.Role, reference.ID), Role: reference.Role, ProviderImageID: reference.ID, Transform: transform}
	}
	entry := ArtworkCacheEntry{Handle: object.Handle, Role: reference.Role, ProviderImageID: reference.ID, Transform: transform, ContentDigest: object.Digest, MIME: object.MIME, ByteCount: object.Size, Width: object.Width, Height: object.Height}
	if reference.Role == ArtworkCover {
		presentation.CoverArtworkID = object.Handle
	} else {
		presentation.BackdropArtworkID = object.Handle
	}
	return entry
}

func artworkSuppressionKey(role ArtworkRole, imageID, transform string) string {
	return string(ProviderIGDB) + "\x00" + string(role) + "\x00" + imageID + "\x00" + transform
}

func (r *metadataRuntime) retryMissingArtwork(ctx context.Context, key []byte, cached cacheEntry) (Result, error) {
	r.recordCachedOutcome(cached.result.Outcome)
	if cached.result.Outcome != OutcomeExact && cached.result.Outcome != OutcomeConfident {
		return cached.result, nil
	}
	result := cached.result
	for index, ref := range cached.artwork {
		if ref.ContentDigest != "" {
			continue
		}
		transform := ref.Transform
		suppressionKey := artworkSuppressionKey(ref.Role, ref.ProviderImageID, transform)
		r.mu.Lock()
		suppressed := r.now().Before(r.artworkUntil[suppressionKey])
		r.mu.Unlock()
		if suppressed {
			continue
		}
		object, fetchErr := r.artwork.Fetch(ctx, key, ArtworkRef{Role: ref.Role, ID: ref.ProviderImageID})
		if fetchErr != nil {
			r.mu.Lock()
			r.artworkUntil[suppressionKey] = r.now().Add(5 * time.Minute)
			r.mu.Unlock()
			r.incrementObservation(ObservationArtworkRejected)
			continue
		}
		attached := ArtworkCacheEntry{Handle: object.Handle, Role: ref.Role, ProviderImageID: ref.ProviderImageID, Transform: transform, ContentDigest: object.Digest, MIME: object.MIME, ByteCount: object.Size, Width: object.Width, Height: object.Height}
		if err := r.cache.AttachArtwork(key, attached); err != nil {
			r.mu.Lock()
			r.artworkUntil[suppressionKey] = r.now().Add(5 * time.Minute)
			r.mu.Unlock()
			r.incrementObservation(ObservationArtworkRejected)
			continue
		}
		cached.artwork[index] = attached
		if ref.Role == ArtworkCover {
			result.Presentation.CoverArtworkID = object.Handle
		} else {
			result.Presentation.BackdropArtworkID = object.Handle
		}
	}
	return result, nil
}

func (r *metadataRuntime) recordCachedOutcome(outcome Outcome) {
	switch outcome {
	case OutcomeExact:
		r.incrementObservation(ObservationExact)
	case OutcomeConfident:
		r.incrementObservation(ObservationConfident)
	case OutcomeAmbiguous:
		r.incrementObservation(ObservationAmbiguous)
	case OutcomeNoMatch:
		r.incrementObservation(ObservationNoMatch)
	}
}

func (r *metadataRuntime) ensureEpochLocked(epoch uint64) error {
	if r.closed {
		return newOpError(ErrCanceled, context.Canceled)
	}
	if r.providerEpoch != epoch {
		return newOpError(ErrProviderRemoved, nil)
	}
	if r.latched != "" {
		return newOpError(r.latched, nil)
	}
	return nil
}

func presentationFromCandidate(candidate Candidate) Presentation {
	return Presentation{
		Summary: boundedText(candidate.Summary, 240),
		Year:    yearText(candidate.FirstReleaseYear),
		Genre:   boundedText(strings.Join(candidate.Genres, ", "), 40),
		Studio:  boundedText(strings.Join(candidate.Studios, ", "), 60),
		Players: boundedText(candidate.Players, 40),
		Series:  boundedText(candidate.Series, 80),
	}
}

func boundedText(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

func yearText(year int) string {
	if year <= 0 {
		return ""
	}
	return boundedText(strconvItoa(year), 20)
}

func (r *metadataRuntime) OpenArtwork(ctx context.Context, handle string) (Artwork, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Artwork{}, mapContextError(err)
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return Artwork{}, newOpError(ErrCanceled, context.Canceled)
	}
	lookup, ok, err := r.cache.Artwork(handle)
	if err != nil {
		return Artwork{}, err
	}
	if !ok {
		return Artwork{}, newOpError(ErrStorage, nil)
	}
	artwork, err := r.artwork.OpenDigest(lookup.ContentDigest)
	if err != nil {
		return Artwork{}, err
	}
	if artwork.MIME != lookup.MIME || artwork.Size != lookup.ByteCount {
		_ = artwork.Reader.Close()
		return Artwork{}, newOpError(ErrStorage, nil)
	}
	return artwork, nil
}

func (r *metadataRuntime) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		reaper := &runtimeReaper{done: make(chan struct{})}
		r.reaper = reaper
		r.mu.Unlock()
		r.cancel()
		go r.runReaper(reaper)
		select {
		case <-reaper.done:
			if reaper.err != nil {
				r.closeErr = newOpError(ErrStorage, reaper.err)
			}
		case <-time.After(2 * time.Second):
			r.closeErr = newOpError(ErrStorage, errors.New("metadata shutdown retained by reaper"))
		}
	})
	if r.closeErr != nil {
		return r.closeErr
	}
	return nil
}

func (r *metadataRuntime) runReaper(reaper *runtimeReaper) {
	defer close(reaper.done)
	var errs []error
	if closer, ok := r.provider.(interface{ Close() error }); ok {
		if err := closer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	r.leaders.Wait()
	if err := r.artwork.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := r.cache.Close(); err != nil {
		errs = append(errs, err)
		if retirement := r.cache.retirementRecord(); retirement != nil {
			<-retirement.done
			if err := retirement.error(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	reaper.err = errors.Join(errs...)
}

var derivedArtifactHookState struct {
	sync.Mutex
	beforeDelete func()
}

// setDerivedArtifactBeforeUseHookForTest is a deterministic adversarial-test
// seam. Production callers never install a hook; the hook is invoked after a
// held derived-artifact root has been validated and before its final use.
func setDerivedArtifactBeforeUseHookForTest(hook func()) func() {
	derivedArtifactHookState.Lock()
	previous := derivedArtifactHookState.beforeDelete
	derivedArtifactHookState.beforeDelete = hook
	derivedArtifactHookState.Unlock()
	return func() {
		derivedArtifactHookState.Lock()
		derivedArtifactHookState.beforeDelete = previous
		derivedArtifactHookState.Unlock()
	}
}

// setPurgeBeforeDeleteHookForTest is retained for the existing purge
// contracts; all derived-artifact operations share the same seam.
func setPurgeBeforeDeleteHookForTest(hook func()) func() {
	return setDerivedArtifactBeforeUseHookForTest(hook)
}

func derivedArtifactBeforeUseHook() func() {
	derivedArtifactHookState.Lock()
	defer derivedArtifactHookState.Unlock()
	return derivedArtifactHookState.beforeDelete
}

func purgeBeforeDeleteHook() func() {
	return derivedArtifactBeforeUseHook()
}

func purgeMetadataRoot(root string) error {
	if root == "" {
		return nil
	}
	owner, err := acquirePrivateRoot(root, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lease, err := acquireCacheRootLease(owner.info)
	if err != nil {
		_ = owner.abort(false)
		return err
	}
	artwork, err := openArtworkDirectory(owner, false)
	if errors.Is(err, os.ErrNotExist) {
		artwork = nil
	} else if err != nil {
		_ = owner.abort(false)
		lease.release()
		return err
	}
	cleanup := func(cause error) error {
		if artwork != nil {
			cause = errors.Join(cause, artwork.close())
		}
		// Keep the physical-root lease until every descriptor is closed and the
		// owner has released its root. A future opener must never race cleanup.
		cause = errors.Join(cause, owner.abort(false))
		lease.release()
		return cause
	}
	if err := purgeDerivedFilesOwned(owner, artwork); err != nil {
		return cleanup(err)
	}
	if artwork != nil {
		if err := artwork.removeIfEmpty(); err != nil {
			return cleanup(err)
		}
	}
	return cleanup(nil)
}
