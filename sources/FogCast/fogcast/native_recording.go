package fogcast

import (
	"context"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

// RecordingControl addresses the already-held kit that owns a single play.
type RecordingControl func(context.Context, protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error)

type RecordingSource struct {
	Address     string
	SourceClock string
}

// NativeRecordingTarget returns the actual connected agent host and the clock
// of the identified package, with control bound to this exact kit grant.
func (s *Service) NativeRecordingTarget(ctx context.Context, b protocol.DevelopmentMediaBinding) (RecordingSource, RecordingControl, error) {
	stale := &protocol.APIError{Code: protocol.CodeBusy, Message: "recording requires the current host-owned pc386 play"}
	if !b.Valid() || b.Target == "" {
		return RecordingSource{}, nil, stale
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client, ok := s.targetClients[b.Target].(*targetclient.Client)
	if !ok || client.KitLease() == nil {
		return RecordingSource{}, nil, stale
	}
	owned, grant := client.KitLease().Ownership()
	if !owned {
		return RecordingSource{}, nil, stale
	}
	endpoint := client.EndpointURL().String()
	valid := func() bool { // caller holds targetMu
		config := targetByName(s.targets, b.Target)
		held, currentGrant := client.KitLease().Ownership()
		if !config.Enabled || config.TargetID != b.TargetID || s.targetClients[b.Target] != client ||
			!held || currentGrant != grant || client.EndpointURL().String() != endpoint {
			return false
		}
		s.executionMu.Lock()
		defer s.executionMu.Unlock()
		play := s.plays[b.Target]
		return play.gameID != "" && play.execution == ExecutionFPGANative && play.packageRejection == nil &&
			play.packageID == b.PackageID && play.packageGeneration == b.Generation
	}
	if !valid() {
		return RecordingSource{}, nil, stale
	}
	status, err := client.Status(ctx)
	if err != nil {
		return RecordingSource{}, nil, preserveCorePackageError(err)
	}
	if status.State != protocol.StateActive || status.Recovery != "" || status.LastError != nil ||
		!protocol.NativeCaptureCapable(status.CorePackage) || status.CorePackage.PackageID != b.PackageID ||
		status.CorePackage.Generation != b.Generation || !valid() {
		return RecordingSource{}, nil, stale
	}
	control := func(ctx context.Context, req protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error) {
		s.targetMu.RLock()
		defer s.targetMu.RUnlock()
		if !valid() || req.PackageID != b.PackageID || req.CoreGeneration != b.Generation {
			return protocol.NativeCaptureResult{}, stale
		}
		return client.NativeCapture(ctx, req)
	}
	clock := status.CorePackage.CaptureSourceClock
	if clock != "" {
		if !protocol.ValidCaptureSourceClock(clock) {
			return RecordingSource{}, nil, stale
		}
	} else if status.CorePackage.ProgrammingProfile == "de25-linux-computer-v1" {
		if status.CorePackage.CoreID == "fes.pcp5" {
			clock = "de25-pcp5"
		} else {
			clock = "de25-486sx"
		}
	} else {
		clock = "de10"
	}
	return RecordingSource{Address: client.EndpointURL().Hostname(), SourceClock: clock}, control, nil
}
