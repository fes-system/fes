package fogcast

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
	"github.com/fes-system/fes/sources/software/protocol"
)

type kitSoftwareInventoryClient interface {
	KitSoftwareReleases(context.Context) ([]software.Release, error)
}

type kitSoftwareControlClient interface {
	KitSoftwareStatus(context.Context) (softwarecontrol.Status, error)
	InstallKitSoftware(context.Context, int64, io.Reader, string) (software.Release, error)
	QueueKitSoftware(context.Context, softwarecontrol.Request) (softwarecontrol.Status, error)
}

// kitSoftwareClient returns the target client for a kit software call without
// holding foreground admission while it runs: inventory verifies release bytes
// and an install uploads a whole bundle, both of which can be slow.
func (s *Service) kitSoftwareClient(ctx context.Context) (serviceClient, error) {
	var client serviceClient
	var ok bool
	if targetID := PairedTargetFromContext(ctx); targetID != "" {
		// Paired reads must not wait behind another target's launch lock.
		client, ok = s.pairedTargetClient(targetID)
	} else {
		release, err := s.acquireLifecycle(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := s.refreshTargetConnection(ctx); err != nil {
			release()
			return nil, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
		client, ok = s.selectedClientSnapshot()
		release()
	}
	if !ok {
		return nil, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return client, nil
}

// KitSoftwareReleases reads immutable release contracts from the same target
// as health. It neither claims a lease nor changes the software selection.
func (s *Service) KitSoftwareReleases(parent context.Context) ([]software.Release, error) {
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	client, err := s.kitSoftwareClient(ctx)
	if err != nil {
		return nil, err
	}
	inventory, ok := client.(kitSoftwareInventoryClient)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	releases, err := inventory.KitSoftwareReleases(ctx)
	if err != nil {
		return nil, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return releases, nil
}

func (s *Service) kitSoftwareControl(ctx context.Context) (kitSoftwareControlClient, error) {
	client, err := s.kitSoftwareClient(ctx)
	if err != nil {
		return nil, err
	}
	control, ok := client.(kitSoftwareControlClient)
	if !ok {
		return nil, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return control, nil
}

// KitSoftwareStatus reads the supervisor's selection, pending operation and
// receipts. It neither claims a lease nor changes the software selection.
func (s *Service) KitSoftwareStatus(parent context.Context) (softwarecontrol.Status, error) {
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	control, err := s.kitSoftwareControl(ctx)
	if err != nil {
		return softwarecontrol.Status{}, err
	}
	status, err := control.KitSoftwareStatus(ctx)
	if err != nil {
		return softwarecontrol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return status, nil
}

// InstallKitSoftware uploads one immutable bundle to the supervisor. It never
// selects the bundle. The caller's context bounds the upload; the supervisor
// refuses a bundle this base image cannot run.
func (s *Service) InstallKitSoftware(ctx context.Context, size int64, content io.Reader, expectedID string) (software.Release, error) {
	control, err := s.kitSoftwareControl(ctx)
	if err != nil {
		return software.Release{}, err
	}
	release, err := control.InstallKitSoftware(ctx, size, content, expectedID)
	if err != nil {
		return software.Release{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return release, nil
}

// QueueKitSoftware asks the supervisor to switch to an installed candidate at
// the next idle boundary. It reads the current generation and sends a fresh
// request ID once; a competing change is refused rather than replaced.
func (s *Service) QueueKitSoftware(parent context.Context, candidate, requester string) (softwarecontrol.Status, error) {
	if !software.ValidID(candidate) {
		return softwarecontrol.Status{}, canonicalError(protocol.CodeBadRequest, errors.New("invalid software candidate"))
	}
	ctx, cancel := serviceTimeout(parent, s.requestTimeout)
	defer cancel()
	control, err := s.kitSoftwareControl(ctx)
	if err != nil {
		return softwarecontrol.Status{}, err
	}
	current, err := control.KitSoftwareStatus(ctx)
	if err != nil {
		return softwarecontrol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return softwarecontrol.Status{}, err
	}
	status, err := control.QueueKitSoftware(ctx, softwarecontrol.Request{ID: hex.EncodeToString(id[:]), Candidate: candidate, Requester: requester, Generation: current.Generation})
	if err != nil {
		return softwarecontrol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return status, nil
}
