package fogcast

import (
	"bytes"
	"context"
	"io"

	"github.com/fes-system/fes/sources/software/protocol"
)

type developmentMediaClient interface {
	LoadDevelopmentMedia(context.Context, int64, io.Reader, protocol.DevelopmentMediaBinding) (protocol.Status, error)
}

func (s *Service) LoadDevelopmentMedia(parent context.Context, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() || b.Target == "" {
		return protocol.Status{}, protocol.DevelopmentMediaRequestError()
	}
	if b.Stream {
		if size < 1 || size > protocol.MaxMediaStreamBytes || body == nil {
			return protocol.Status{}, protocol.DevelopmentMediaRequestError()
		}
	} else {
		data, apiErr := protocol.ReadDevelopmentMedia(size, body)
		if apiErr != nil {
			return protocol.Status{}, apiErr
		}
		body = bytes.NewReader(data)
	}
	ctx, cancel := serviceTimeout(parent, s.uploadTimeout)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.Status{}, err
	}
	defer release()
	return s.loadDevelopmentMediaReaderLocked(ctx, size, body, b)
}

// Caller holds lifecycle admission and supplies an already bounded snapshot.
func (s *Service) loadDevelopmentMediaLocked(ctx context.Context, data []byte, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	return s.loadDevelopmentMediaReaderLocked(ctx, int64(len(data)), bytes.NewReader(data), b)
}

func (s *Service) loadDevelopmentMediaReaderLocked(ctx context.Context, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	s.executionMu.Lock()
	blocked := s.plays[b.Target].packageRejection != nil
	s.executionMu.Unlock()
	if blocked {
		return protocol.Status{}, protocol.DevelopmentMediaIdentityError()
	}
	if s.protocolAdmissionEnabled() {
		if _, err := s.refreshTargetAdmission(ctx); err != nil {
			return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	if err := s.incompatibleSessionTargetError(ctx); err != nil {
		return protocol.Status{}, err
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	s.executionMu.Lock()
	target := SessionTargetFromContext(ctx)
	if target == "" {
		target, _ = s.selectedKitPlayLocked()
	}
	s.executionMu.Unlock()
	if target != b.Target || targetByName(s.targets, target).TargetID != b.TargetID {
		return protocol.Status{}, protocol.DevelopmentMediaIdentityError()
	}
	client, ok := s.clientForSessionContextLocked(ctx)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	loader, ok := client.(developmentMediaClient)
	if !ok {
		return protocol.Status{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	prior, err := client.Status(ctx)
	if err != nil {
		return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	if !b.Matches(prior) {
		return prior, protocol.DevelopmentMediaIdentityError()
	}
	if !b.AcceptsSize(prior, size) {
		if protocol.MisterShellActive(prior.CorePackage) && prior.CorePackage.CoreID == protocol.MisterFesPCECore &&
			protocol.PceDiscExtension(b.Extension) && int64(prior.CorePackage.MediaStream.MaxBytes) < protocol.PceCDMaxBytes {
			return prior, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "admission",
				Message: "update the DE25 kit software to use the read-only PC Engine CD drive"}
		}
		return prior, protocol.DevelopmentMediaRequestError()
	}
	status, err := loader.LoadDevelopmentMedia(ctx, size, body, b)
	if err != nil {
		// A status read cannot prove media delivery; never replay.
		return status, preserveCorePackageError(err)
	}
	if !b.Matches(status) {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	s.executionMu.Lock()
	if play := s.plays[b.Target]; play.packageID == b.PackageID && play.packageGeneration == b.Generation && play.gameID != "" {
		status.GameID = stringPtr(play.gameID)
		status.System = systemPtr(play.system)
	}
	s.executionMu.Unlock()
	return status, nil
}
