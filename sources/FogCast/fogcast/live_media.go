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

// ReplaceLiveMedia arms a household core-media id into the active generation
// via the mid-session live path. It does not inject LOAD "" keys.
// A .dsk/.do, .d64, .st or PC floppy .img/.ima name selects the fes.computer disk unit instead; see
// replaceLiveDisk. A .trd or .scl name, or a .dsk on a package with a
// Spectrum disk drive, selects the Spectrum disk unit; see
// replaceLiveSpectrumDisk. A Spectrum tape or snapshot name selects the
// cassette unit; see replaceLiveCassette. So does no name: a Spectrum cassette
// inserted by digest, whose content decides between tape and snapshot.
func (s *Service) ReplaceLiveMedia(parent context.Context, mediaID, name string, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if protocol.AdmitSpectrumDiskName(name) && (!protocol.AdmitComputerDiskName(name) || s.spectrumDiskPackage(parent, b)) {
		return s.replaceLiveSpectrumDisk(parent, mediaID, name, b)
	}
	if protocol.AdmitComputerDiskName(name) {
		return s.replaceLiveDisk(parent, mediaID, name, b)
	}
	if name == "" || protocol.AdmitSpectrumCassetteName(name) {
		return s.replaceLiveCassette(parent, mediaID, name, b)
	}
	if !b.Valid() || b.Target == "" || protocol.ValidateDigest(mediaID) != nil || !protocol.AdmitTapeMediaName(name) {
		return protocol.Status{}, protocol.LiveMediaRequestError()
	}
	ctx, cancel := serviceTimeout(parent, max(s.uploadTimeout, 150*time.Second))
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	zx81, err := s.zx81TapeUnitActive(ctx, b)
	if err != nil {
		return protocol.Status{}, err
	}
	if zx81 {
		return s.replaceLiveZx81TapeLocked(ctx, mediaID, b)
	}
	media, err := s.readLiveTapeMedia(ctx, mediaID)
	if err != nil {
		return protocol.Status{}, err
	}
	defer media.Close()
	return s.replaceLiveMediaLocked(ctx, media.size, media.ReadCloser, b)
}

func (s *Service) ClearLiveMedia(parent context.Context, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" {
		return protocol.Status{}, protocol.LiveMediaRequestError()
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	return s.clearLiveMediaLocked(ctx, parent, b)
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

func (s *Service) replaceLiveMediaLocked(ctx context.Context, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	ctx = WithSessionTarget(ctx, b.Target)
	if err := s.prepareLiveMediaClient(ctx, b); err != nil {
		return protocol.Status{}, err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(ctx)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	loader, ok := client.(liveMediaClient)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if !b.MatchesLive(prior) {
		return prior, protocol.LiveMediaIdentityError()
	}
	if !protocol.AdmitTapeMediaSize(size) {
		return prior, protocol.LiveMediaRequestError()
	}
	status, err := loader.ReplaceLiveMedia(ctx, size, body, b)
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if !b.MatchesLive(status) {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return s.retainLiveSessionIdentity(status, b), nil
}

// ejectComputerUnit empties one fes.computer media unit when the active
// generation's observed interface is that unit. ZX81 tape clearing is unchanged.
func (s *Service) ejectComputerUnit(ctx context.Context, client interface{}, prior protocol.Status, b protocol.DevelopmentMediaBinding, unit protocol.MediaUnitBinding, want protocol.RuntimeContract) (protocol.Status, bool, error) {
	observed, ok := protocol.MediaUnit(prior.CorePackage, unit.Unit)
	if !ok || observed.Interface != want || !unit.Matches(prior) {
		return protocol.Status{}, false, nil
	}
	units, ok := client.(mediaUnitClient)
	if !ok {
		return protocol.Status{}, true, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	var status protocol.Status
	var err error
	if saved, ok := client.(savedMediaUnitClient); ok && protocol.MediaDataBound(prior.CorePackage) {
		status, err = saved.EjectMediaWithSave(ctx, unit)
	} else {
		status, err = units.EjectMedia(ctx, unit)
	}
	if err != nil {
		return status, true, preserveCorePackageError(err)
	}
	if state, ok := protocol.MediaUnit(status.CorePackage, unit.Unit); !unit.Matches(status) || !ok || state.State != protocol.MediaUnitEmpty {
		return protocol.Status{}, true, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return s.retainLiveSessionIdentity(status, b), true, nil
}

func (s *Service) clearLiveMediaLocked(ctx, owner context.Context, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	ctx = WithSessionTarget(ctx, b.Target)
	if err := s.prepareLiveMediaClient(ctx, b); err != nil {
		return protocol.Status{}, err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.clientForSessionContextLocked(ctx)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if protocol.MediaDataBound(prior.CorePackage) {
		operation, cancel := serviceTimeout(owner, 150*time.Second)
		defer cancel()
		ctx = operation
	}
	unit := diskUnitBinding("", b)
	if status, handled, err := s.ejectComputerUnit(ctx, client, prior, b, unit, protocol.Apple2FloppyInterface()); handled || err != nil {
		return status, err
	}
	if status, handled, err := s.ejectComputerUnit(ctx, client, prior, b, unit, protocol.C64DiskInterface()); handled || err != nil {
		return status, err
	}
	if status, handled, err := s.ejectComputerUnit(ctx, client, prior, b, unit, protocol.AtariStFloppyInterface()); handled || err != nil {
		return status, err
	}
	if status, handled, err := s.ejectComputerUnit(ctx, client, prior, b, unit, protocol.PcxtFloppyInterface()); handled || err != nil {
		return status, err
	}
	if status, handled, err := s.ejectComputerUnit(ctx, client, prior, b, cassetteUnitBinding(b), protocol.SpectrumTapeInterface()); handled || err != nil {
		return status, err
	}
	if status, handled, err := s.ejectComputerUnit(ctx, client, prior, b, zx81TapeUnitBinding(b), protocol.Zx81TapeInterface()); handled || err != nil {
		return status, err
	}
	loader, ok := client.(liveMediaClient)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if !b.MatchesLive(prior) {
		return prior, protocol.LiveMediaIdentityError()
	}
	status, err := clearLiveMediaRetry(ctx, loader, b)
	if err != nil {
		return status, preserveCorePackageError(err)
	}
	if !b.MatchesLive(status) {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return s.retainLiveSessionIdentity(status, b), nil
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

// spectrumDiskPackage reports whether the bound package has a Spectrum disk
// drive, which takes a .dsk name that would otherwise be an Apple II disk.
func (s *Service) spectrumDiskPackage(parent context.Context, b protocol.DevelopmentMediaBinding) bool {
	if !b.Valid() {
		return false
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	inspection, err := s.installedCoreInspection(ctx, b.PackageID)
	if err != nil {
		return false
	}
	_, ok := protocol.SpectrumDiskSystem(inspection.Descriptor)
	return ok
}
