package fogcast

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type liveMediaClient interface {
	ReplaceLiveMedia(context.Context, int64, io.Reader, protocol.DevelopmentMediaBinding) (protocol.Status, error)
	ClearLiveMedia(context.Context, protocol.DevelopmentMediaBinding) (protocol.Status, error)
}

func liveMediaIdentityErrFor(prior protocol.Status) error {
	if prior.CorePackage != nil && protocol.ComputerMediaABI(prior.CorePackage.ABI.ID, int64(prior.CorePackage.ABI.Major), int64(prior.CorePackage.ABI.Minor)) {
		return protocol.MediaUnitIdentityError()
	}
	return protocol.LiveMediaIdentityError()
}

// ReplaceLiveMedia arms a household core-media id into one explicit media unit
// of the active generation. Unit dispatch is driven solely by the runtime's
// observed interface for that unit (or legacy unit 0 fes.media.blob); the file
// extension only selects the converter within that interface.
func (s *Service) ReplaceLiveMedia(parent context.Context, unit uint8, mediaID, name string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || protocol.ValidateDigest(mediaID) != nil || !protocol.ValidMediaUnit(unit) {
		return protocol.Status{}, mediaUnchanged(protocol.LiveMediaRequestError())
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 150*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	defer release()
	prior, err := s.observeLiveMediaPrior(ctx, b)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	if observed, ok := protocol.MediaUnit(prior.CorePackage, unit); ok {
		return s.replaceComputerUnitLocked(ctx, parent, prior, observed, mediaID, name, b)
	}
	if unit == 0 && b.MatchesLive(prior) {
		if !protocol.AdmitTapeMediaName(name) {
			return prior, mediaUnchanged(protocol.LiveMediaRequestError())
		}
		media, err := s.readLiveTapeMedia(ctx, mediaID)
		if err != nil {
			return prior, mediaUnchanged(err)
		}
		defer media.Close()
		return s.replaceLegacyLiveMediaLocked(ctx, prior, media.size, media.ReadCloser, b)
	}
	return prior, mediaUnchanged(liveMediaIdentityErrFor(prior))
}

// ClearLiveMedia ejects one explicit media unit of the active generation.
func (s *Service) ClearLiveMedia(parent context.Context, unit uint8, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" || !protocol.ValidMediaUnit(unit) {
		return protocol.Status{}, mediaUnchanged(protocol.LiveMediaRequestError())
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	defer release()
	return s.clearLiveMediaLocked(ctx, parent, unit, b)
}

func (s *Service) observeLiveMediaPrior(ctx context.Context, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	scoped := WithSessionTarget(ctx, b.Target)
	if err := s.prepareLiveMediaClient(scoped, b); err != nil {
		return protocol.Status{}, err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(scoped)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	prior, err := client.Status(scoped)
	if err != nil {
		return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return prior, nil
}

func (s *Service) readLiveTapeMedia(ctx context.Context, mediaID string) (*coreEntryMedia, error) {
	store, ok := s.catalog.(coreMediaCatalog)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	info, err := store.CoreMediaInfo(ctx, mediaID)
	if err != nil {
		return nil, mapCoreMediaError(err)
	}
	if !protocol.AdmitTapeMediaSize(info.Size) {
		return nil, protocol.LiveMediaRequestError()
	}
	opened, reader, err := store.OpenCoreMedia(ctx, mediaID)
	if err != nil {
		return nil, mapCoreMediaError(err)
	}
	if opened != info {
		_ = reader.Close()
		return nil, canonicalError(protocol.CodeInternal, nil)
	}
	return &coreEntryMedia{ReadCloser: reader, size: info.Size}, nil
}

func (s *Service) replaceLegacyLiveMediaLocked(ctx context.Context, prior protocol.Status, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	scoped := WithSessionTarget(ctx, b.Target)
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(scoped)
	if !ok {
		return protocol.Status{}, mediaUnchanged(canonicalError(protocol.CodeMiSTerUnavailable, nil))
	}
	loader, ok := client.(liveMediaClient)
	if !ok {
		return protocol.Status{}, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
	}
	if !b.MatchesLive(prior) {
		return prior, mediaUnchanged(protocol.LiveMediaIdentityError())
	}
	if !protocol.AdmitTapeMediaSize(size) {
		return prior, mediaUnchanged(protocol.LiveMediaRequestError())
	}
	status, err := loader.ReplaceLiveMedia(scoped, size, body, b)
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if !b.MatchesLive(status) {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return s.retainLiveSessionIdentity(status, b), nil
}

func removableEjectInterface(iface protocol.RuntimeContract) bool {
	switch iface {
	case protocol.Apple2FloppyInterface(), protocol.C64DiskInterface(),
		protocol.AtariStFloppyInterface(), protocol.PcxtFloppyInterface(),
		protocol.C64TapeInterface(), protocol.SpectrumTapeInterface(), protocol.Zx81TapeInterface(),
		protocol.SpectrumDiskInterface(), protocol.PcFloppyInterface(),
		protocol.AtapiCdInterface():
		return true
	default:
		return false
	}
}

func (s *Service) ejectComputerUnitLocked(ctx, owner context.Context, client interface{}, prior protocol.Status, b protocol.DevelopmentMediaBinding, observed protocol.MediaUnitStatus) (protocol.Status, error) {
	if !removableEjectInterface(observed.Interface) {
		return prior, mediaUnchanged(protocol.MediaUnitRequestError())
	}
	unit := protocol.MediaUnitBinding{
		PackageID: b.PackageID, Generation: b.Generation, Unit: observed.Unit,
		Target: b.Target, TargetID: b.TargetID,
	}
	if !unit.Matches(prior) {
		return prior, mediaUnchanged(protocol.MediaUnitIdentityError())
	}
	units, ok := client.(mediaUnitClient)
	if !ok {
		return prior, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
	}
	needsSaveBudget := protocol.MediaDataBound(prior.CorePackage) || observed.Interface == protocol.PcFloppyInterface()
	if needsSaveBudget {
		operation, cancel := serviceTimeout(owner, 150*time.Second)
		defer cancel()
		ctx = WithSessionTarget(operation, b.Target)
	}
	var status protocol.Status
	var err error
	if saved, ok := client.(savedMediaUnitClient); ok && needsSaveBudget {
		status, err = saved.EjectMediaWithSave(ctx, unit)
	} else {
		status, err = units.EjectMedia(ctx, unit)
	}
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if state, ok := protocol.MediaUnit(status.CorePackage, unit.Unit); !unit.Matches(status) || !ok || state.State != protocol.MediaUnitEmpty {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return s.retainLiveSessionIdentity(status, b), nil
}

func (s *Service) clearLiveMediaLocked(ctx, owner context.Context, unit uint8, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	scoped := WithSessionTarget(ctx, b.Target)
	if err := s.prepareLiveMediaClient(scoped, b); err != nil {
		return protocol.Status{}, mediaUnchanged(err)
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(scoped)
	if !ok {
		return protocol.Status{}, mediaUnchanged(canonicalError(protocol.CodeMiSTerUnavailable, nil))
	}
	prior, err := client.Status(scoped)
	if err != nil {
		return protocol.Status{}, mediaUnchanged(canonicalRemoteError(err, protocol.CodeMiSTerUnavailable))
	}
	if observed, ok := protocol.MediaUnit(prior.CorePackage, unit); ok {
		return s.ejectComputerUnitLocked(scoped, owner, client, prior, b, observed)
	}
	if unit == 0 && b.MatchesLive(prior) {
		loader, ok := client.(liveMediaClient)
		if !ok {
			return protocol.Status{}, mediaUnchanged(canonicalError(protocol.CodeUnsupportedOperation, nil))
		}
		status, err := clearLiveMediaRetry(scoped, loader, b)
		if err != nil {
			return status, preserveCorePackageError(err)
		}
		if !b.MatchesLive(status) {
			return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
		}
		return s.retainLiveSessionIdentity(status, b), nil
	}
	return prior, mediaUnchanged(liveMediaIdentityErrFor(prior))
}

func clearLiveMediaRetry(ctx context.Context, loader liveMediaClient, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	var status protocol.Status
	var err error
	uncertain := false
	waits := []time.Duration{0, 20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond}
	for attempt, wait := range waits {
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				if err != nil {
					return status, protocol.LiveMediaRetryError(err, uncertain)
				}
				return status, ctx.Err()
			case <-timer.C:
			}
		}
		status, err = loader.ClearLiveMedia(ctx, b)
		if err != nil && !protocol.LiveMediaNoChange(err) {
			uncertain = true
		}
		// Retry loader busy and transport glitches only. A hard input-phase
		// unavailable report is the link, not loader contention.
		if err == nil || !ejectRetryable(err) || attempt == len(waits)-1 {
			return status, protocol.LiveMediaRetryError(err, uncertain)
		}
	}
	return status, protocol.LiveMediaRetryError(err, uncertain)
}

func ejectRetryable(err error) bool {
	var apiErr *protocol.APIError
	return errors.As(err, &apiErr) && apiErr.Code == protocol.CodeBusy && apiErr.Phase == "input"
}

func (s *Service) prepareLiveMediaClient(ctx context.Context, b protocol.DevelopmentMediaBinding) error {
	s.executionMu.Lock()
	blocked := s.plays[b.Target].packageRejection != nil
	s.executionMu.Unlock()
	if blocked {
		return protocol.LiveMediaIdentityError()
	}
	if s.protocolAdmissionEnabled() {
		if _, err := s.refreshTargetAdmission(ctx); err != nil {
			return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	if err := s.incompatibleSessionTargetError(ctx); err != nil {
		return err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	s.executionMu.Lock()
	target := SessionTargetFromContext(ctx)
	if target == "" {
		target = s.activeTarget
	}
	s.executionMu.Unlock()
	if target == "" {
		target = s.selectedTarget
	}
	if target != b.Target || targetByName(s.targets, target).TargetID != b.TargetID {
		return protocol.LiveMediaIdentityError()
	}
	return nil
}

func (s *Service) retainLiveSessionIdentity(status protocol.Status, b protocol.DevelopmentMediaBinding) protocol.Status {
	s.executionMu.Lock()
	defer s.executionMu.Unlock()
	if play := s.plays[b.Target]; play.packageID == b.PackageID && play.packageGeneration == b.Generation && play.gameID != "" {
		status.GameID = stringPtr(play.gameID)
		status.System = systemPtr(play.system)
	}
	return status
}
