package agent

import (
	"context"
	"errors"
	"os"

	"github.com/fes-system/fes/sources/software/internal/hdmiprshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellRuntime interface {
	HdmiPrShell(context.Context, protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError)
}

// SetHdmiPrShellStore attaches the target's verified HDMI+PR shell store and
// trust verification policy. The policy stays enforced even if the store is nil.
func (c *Coordinator) SetHdmiPrShellStore(store *hdmiprshell.Store, verifyOpts hdmiprshell.VerifyOptions) {
	c.mu.Lock()
	c.hdmiPrShellStore = store
	c.hdmiPrShellVerifyOpts = verifyOpts
	c.mu.Unlock()
}

// ActiveHdmiPrShellPackageID returns the currently active shell package_id, if any.
func (c *Coordinator) ActiveHdmiPrShellPackageID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.hdmiPrShellActive {
		return ""
	}
	return c.hdmiPrShellActivePkg
}

func hdmiPrShellStoreError(err error) *protocol.APIError {
	if errors.Is(err, hdmiprshell.ErrNoSelection) || errors.Is(err, hdmiprshell.ErrBundleNotFound) || errors.Is(err, os.ErrNotExist) {
		return &protocol.APIError{Code: protocol.CodeHdmiPrShellNotFound, Message: err.Error()}
	}
	return &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()}
}

// HdmiPrShell forwards opt-in DE25 persistent HDMI+PR shell queries and
// transitions under coordinator read/transition ownership.
func (c *Coordinator) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	var empty protocol.HdmiPrShellStatus
	if !req.Valid() {
		return empty, protocol.HdmiPrShellRequestError()
	}
	if req.Action == "status" {
		if !c.beginRead(ctx) {
			return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
		}
		defer c.endRead()
		rt, ok := c.runtime.(hdmiPrShellRuntime)
		if !ok {
			return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
		}
		got, apiErr := rt.HdmiPrShell(ctx, req)
		if apiErr == nil && got.Supported {
			c.setHdmiPrShellState(got.Active || got.Poisoned, got.PackageID)
		}
		return got, apiErr
	}
	if !c.beginContext(ctx) {
		return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "another target transition is running"}
	}
	defer c.end()
	opCtx, cancel := context.WithCancel(c.operationContext)
	defer cancel()
	if ctx != nil {
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
	}
	status := c.Status()
	canTransitionRunning := req.Action == "switch" || req.Action == "stop_to_idle" || req.Action == "shutdown"
	if status.State != protocol.StateIdle {
		shellActive := c.hdmiPrShellActiveState()
		if canTransitionRunning && status.State == protocol.StateActive && !shellActive {
			if probeRT, ok := c.runtime.(hdmiPrShellRuntime); ok {
				if probed, probeErr := probeRT.HdmiPrShell(opCtx, protocol.HdmiPrShellRequest{Action: "status"}); probeErr == nil && probed.Supported {
					shellActive = probed.Active || probed.Poisoned
					c.setHdmiPrShellState(shellActive, probed.PackageID)
				}
			}
		}
		if !(canTransitionRunning && status.State == protocol.StateActive && shellActive) {
			return empty, &protocol.APIError{Code: protocol.CodeBusy, Message: "persistent HDMI+PR shell requires an idle target"}
		}
	}
	rt, ok := c.runtime.(hdmiPrShellRuntime)
	if !ok {
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "requested operation is unsupported"}
	}
	store, verifyOpts := c.hdmiPrShellStoreRef()
	policyRequired := verifyOpts.RequireSignature || len(verifyOpts.TrustedKeys) > 0 || (store != nil && store.PolicyRequired())
	if req.Action == "start" {
		if req.BundlePath == "" && req.PackageID == "" {
			if store == nil {
				return empty, &protocol.APIError{Code: protocol.CodeHdmiPrShellStoreUnavailable, Message: "persistent HDMI+PR shell store is unavailable"}
			}
			resolvedPath, info, err := store.Selected(opCtx)
			if err != nil {
				return empty, hdmiPrShellStoreError(err)
			}
			req.BundlePath = resolvedPath
			req.PackageID = info.PackageID
		} else if req.BundlePath == "" && req.PackageID != "" {
			if store == nil {
				return empty, &protocol.APIError{Code: protocol.CodeHdmiPrShellStoreUnavailable, Message: "persistent HDMI+PR shell store is unavailable"}
			}
			resolvedPath, _, err := store.Resolve(opCtx, req.PackageID)
			if err != nil {
				return empty, hdmiPrShellStoreError(err)
			}
			req.BundlePath = resolvedPath
		}
		if req.BundlePath != "" && policyRequired {
			var info protocol.HdmiPrShellBundleInfo
			var err error
			if store != nil && store.PolicyRequired() {
				info, err = store.VerifyDirectory(req.BundlePath)
			} else {
				var verified hdmiprshell.VerifiedBundle
				verified, err = hdmiprshell.VerifyDirectory(req.BundlePath, verifyOpts, "installed")
				info = verified.Info
			}
			if err != nil {
				return empty, hdmiPrShellStoreError(err)
			}
			if req.PackageID != "" && info.PackageID != req.PackageID {
				return empty, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "HDMI+PR shell bundle package_id does not match requested package_id"}
			}
			if req.PackageID == "" {
				req.PackageID = info.PackageID
			}
		}
	}
	wasActive, prevPkg := c.hdmiPrShellSnapshot()
	got, apiErr := rt.HdmiPrShell(opCtx, req)
	if got.Supported {
		nextPkg := ""
		if got.Active || got.Poisoned {
			switch {
			case got.PackageID != "":
				nextPkg = got.PackageID
			case req.PackageID != "":
				nextPkg = req.PackageID
			default:
				nextPkg = prevPkg
			}
		}
		c.setHdmiPrShellState(got.Active || got.Poisoned, nextPkg)
	} else if req.Action == "shutdown" && apiErr == nil {
		c.setHdmiPrShellState(false, "")
	} else if apiErr != nil || wasActive {
		c.setHdmiPrShellState(true, prevPkg)
	}
	if req.Action == "switch" || req.Action == "stop_to_idle" || req.Action == "shutdown" ||
		apiErr != nil || got.Poisoned {
		c.set(c.runtime.Reconcile(opCtx))
	}
	return got, apiErr
}

func (c *Coordinator) hdmiPrShellStoreRef() (*hdmiprshell.Store, hdmiprshell.VerifyOptions) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hdmiPrShellStore, c.hdmiPrShellVerifyOpts
}

func (c *Coordinator) hdmiPrShellActiveState() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hdmiPrShellActive
}

func (c *Coordinator) hdmiPrShellSnapshot() (bool, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hdmiPrShellActive, c.hdmiPrShellActivePkg
}

func (c *Coordinator) setHdmiPrShellActive(active bool) {
	c.mu.Lock()
	c.hdmiPrShellActive = active
	if !active {
		c.hdmiPrShellActivePkg = ""
	}
	c.mu.Unlock()
}

func (c *Coordinator) setHdmiPrShellState(active bool, packageID string) {
	c.mu.Lock()
	c.hdmiPrShellActive = active
	if active {
		c.hdmiPrShellActivePkg = packageID
	} else {
		c.hdmiPrShellActivePkg = ""
	}
	c.mu.Unlock()
}
