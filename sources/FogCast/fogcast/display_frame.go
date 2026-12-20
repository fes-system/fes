package fogcast

import (
	"context"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

type displayFrameTarget interface {
	CaptureFrame(context.Context, protocol.DisplayFrameOptions) (protocol.CapturedFrame, error)
	OpenDisplayStream(context.Context, protocol.DisplayStreamOptions) (*http.Response, error)
}

func (s *Service) resolveDisplayFrameClient(targetName string) (serviceClient, error) {
	name := strings.TrimSpace(targetName)
	s.targetMu.RLock()
	if name == "" {
		client, ok := s.selectedClientLocked()
		if ok {
			s.targetMu.RUnlock()
			return client, nil
		}
		name = s.sessionTargetNameLocked()
	} else {
		cfg := targetByName(s.targets, name)
		if cfg.Name == "" || !cfg.Enabled {
			s.targetMu.RUnlock()
			return nil, &protocol.APIError{Code: protocol.CodeTargetNotFound, Message: "target is not configured"}
		}
		if client := s.targetClients[name]; client != nil {
			s.targetMu.RUnlock()
			return client, nil
		}
	}
	s.targetMu.RUnlock()

	s.targetMu.Lock()
	defer s.targetMu.Unlock()
	client, ok := s.targetClientLocked(name)
	if !ok {
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "target is unavailable"}
	}
	return client, nil
}

// CaptureFrame fetches a single read-only frame from targetName (or the active
// foreground/selected target when empty) without acquiring the lifecycle lock
// or a kit lease.
func (s *Service) CaptureFrame(ctx context.Context, targetName string, opts protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return protocol.CapturedFrame{}, protocol.DisplayFrameRequestError(err.Error())
	}
	client, err := s.resolveDisplayFrameClient(targetName)
	if err != nil {
		return protocol.CapturedFrame{}, err
	}
	target, ok := client.(displayFrameTarget)
	if !ok {
		return protocol.CapturedFrame{}, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "display frame capture is unsupported"}
	}
	out, err := target.CaptureFrame(ctx, opts)
	if err != nil {
		return protocol.CapturedFrame{}, preserveCorePackageError(err)
	}
	return out, nil
}

// OpenDisplayStream opens a read-only MJPEG or raw FESF display stream from
// targetName (or the active foreground/selected target when empty) without
// acquiring the lifecycle lock or a kit lease.
func (s *Service) OpenDisplayStream(ctx context.Context, targetName string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return nil, protocol.DisplayFrameRequestError(err.Error())
	}
	client, err := s.resolveDisplayFrameClient(targetName)
	if err != nil {
		return nil, err
	}
	target, ok := client.(displayFrameTarget)
	if !ok {
		return nil, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "display frame capture is unsupported"}
	}
	resp, err := target.OpenDisplayStream(ctx, opts)
	if err != nil {
		return nil, preserveCorePackageError(err)
	}
	return resp, nil
}
