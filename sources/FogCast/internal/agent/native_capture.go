package agent

import (
	"context"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type nativeCaptureRuntime interface {
	runtimeStatusObserver
	NativeCapture(context.Context, protocol.NativeCaptureRequest, string, string) (protocol.NativeCaptureResult, *protocol.APIError)
}

type nativeCaptureSession struct {
	start                  protocol.NativeCaptureRequest
	peer, instance, lease  string
	leaseGuard, agentGuard func() bool
	terminal               bool
}

func (s *nativeCaptureSession) finish() {
	s.leaseGuard()
	s.agentGuard()
	s.terminal = true
}

func captureConflict() *protocol.APIError {
	return &protocol.APIError{Code: protocol.CodeBusy, Message: "native capture requires the same active package, generation and lease", Phase: "admission"}
}

// The runtime owns the worker and serializes it against hardware transitions.
// Only individual control requests hold this lock. The recording outlives the
// start HTTP request and remains bound to the execution lease.
func (c *Coordinator) NativeCapture(ctx context.Context, req protocol.NativeCaptureRequest, peer string) (protocol.NativeCaptureResult, *protocol.APIError) {
	var empty protocol.NativeCaptureResult
	lease, lifetime := kitlease.Generation(ctx), kitlease.LeaseLifetime(ctx)
	if !req.Valid() {
		return empty, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "invalid native capture request"}
	}
	if !kitlease.Admitted(ctx) || lease == "" || lifetime == nil || lifetime.Err() != nil {
		return empty, &protocol.APIError{Code: protocol.CodeKitLeaseDenied, Message: "native capture requires the live execution lease"}
	}
	ctx, cancelRequest := context.WithTimeout(ctx, 4*time.Second)
	defer cancelRequest()
	runtime, ok := c.runtime.(nativeCaptureRuntime)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "native capture is unavailable"}
	}
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	if ctx.Err() != nil || lifetime.Err() != nil {
		return empty, captureConflict()
	}
	status := c.StatusWithRuntimeInput(ctx)
	id := status.RuntimeInput
	if status.State != protocol.StateActive || status.Recovery != "" || status.LastError != nil ||
		!protocol.NativeCaptureCapable(status.CorePackage) || status.CorePackage.PackageID != req.PackageID ||
		status.CorePackage.Generation != req.CoreGeneration || id == nil || id.Kind != protocol.RuntimeInputDescribed ||
		id.PackageID != req.PackageID || id.Generation != req.CoreGeneration {
		return empty, captureConflict()
	}
	current := c.capture
	if req.Action == "start" {
		if current != nil && current.start.CaptureID == req.CaptureID {
			if current.start != req || current.lease != lease || current.peer != peer {
				return empty, captureConflict()
			}
			// An identical retry observes the original operation, including an
			// uncertain dispatch whose first response was lost.
			req.Action, req.Port, req.Ticket = "status", 0, ""
		} else {
			if current != nil && !current.terminal {
				// The first client may not have polled after automatic completion.
				status := current.start
				status.Action, status.Port, status.Ticket = "status", 0, ""
				res, err := runtime.NativeCapture(ctx, status, "", current.instance)
				if err != nil && err.Code != protocol.CodeBadRequest {
					return empty, err
				}
				if err == nil && res.CaptureState == "running" {
					return empty, captureConflict()
				}
				// The runtime arbitrates new starts while an old worker exists.
			}
			next := &nativeCaptureSession{start: req, peer: peer, instance: id.RuntimeInstance, lease: lease}
			// Install cancellation even for an ambiguous dispatch error. The
			// runtime fences abort with the same capture and runtime identity.
			cancel := func() {
				c.captureMu.Lock()
				defer c.captureMu.Unlock()
				if next.terminal {
					return
				}
				abort := next.start
				abort.Action, abort.Port, abort.Ticket = "abort", 0, ""
				cleanup, done := context.WithTimeout(context.Background(), 4*time.Second)
				defer done()
				_, _ = runtime.NativeCapture(cleanup, abort, "", next.instance)
				next.finish()
			}
			next.leaseGuard = context.AfterFunc(lifetime, cancel)
			next.agentGuard = context.AfterFunc(c.operationContext, cancel)
			receipt, err := runtime.NativeCapture(ctx, req, peer, next.instance)
			if err != nil && err.Code != protocol.CodeMiSTerUnavailable {
				next.finish()
				return empty, err
			}
			if current != nil {
				current.finish()
			}
			c.capture = next
			if err == nil && receipt.CaptureState != "running" {
				next.finish()
			}
			return receipt, err
		}
	}
	if current == nil || current.start.CaptureID != req.CaptureID || current.start.PackageID != req.PackageID ||
		current.start.CoreGeneration != req.CoreGeneration || current.lease != lease || current.peer != peer || current.instance != id.RuntimeInstance {
		return empty, captureConflict()
	}
	receipt, err := runtime.NativeCapture(ctx, req, "", current.instance)
	if err == nil && receipt.CaptureState != "running" {
		current.finish()
	}
	return receipt, err
}
