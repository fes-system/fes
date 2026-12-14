package input

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// Each bound record identifies the exact lease, core and launcher queue
// lifetime for one physical HID keyboard event or a keyboard-only reset.
type localDelegation struct {
	RuntimeInstance string `json:"-"`
	Operation       string `json:"operation"`
	LeaseGeneration string `json:"lease_generation"`
	PackageID       string `json:"package_id"`
	CoreGeneration  uint64 `json:"core_generation"`
	Epoch           uint64 `json:"epoch"`
}

var localIdentity = regexp.MustCompile(`^[0-9a-f]{64}$`)

func readLocalDelegation(reader *bufio.Reader) (*localDelegation, error) {
	first, err := reader.Peek(1)
	if err != nil {
		return nil, err
	}
	if first[0] != '{' {
		return nil, nil // The existing local-owner feed uses binary frames.
	}
	line, err := reader.ReadSlice('\n')
	if err != nil || len(line) > 512 {
		return nil, errors.New("invalid local input delegation")
	}
	var binding localDelegation
	decoder := json.NewDecoder(bytes.NewReader(line))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("invalid local input delegation")
	}
	seen := map[string]bool{}
	for decoder.More() {
		tok, err := decoder.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return nil, errors.New("invalid local input delegation")
		}
		seen[key] = true
		switch key {
		case "operation":
			err = decoder.Decode(&binding.Operation)
		case "lease_generation":
			err = decoder.Decode(&binding.LeaseGeneration)
		case "package_id":
			err = decoder.Decode(&binding.PackageID)
		case "core_generation":
			err = decoder.Decode(&binding.CoreGeneration)
		case "epoch":
			err = decoder.Decode(&binding.Epoch)
		default:
			return nil, errors.New("invalid local input delegation")
		}
		if err != nil {
			return nil, errors.New("invalid local input delegation")
		}
	}
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('}') {
		return nil, errors.New("invalid local input delegation")
	}
	if _, err := decoder.Token(); err != io.EOF || len(seen) != 5 || (binding.Operation != "key" && binding.Operation != "reset") || !localIdentity.MatchString(binding.LeaseGeneration) ||
		!localIdentity.MatchString(binding.PackageID) || binding.CoreGeneration == 0 {
		return nil, errors.New("invalid local input delegation")
	}
	return &binding, nil
}

func delegatedKeyboardFrame(frame protocol.InputFrame) bool {
	_, hid := hidkeys.Usage(remoteinput.Code(frame.Code))
	return frame.Device == uint8(remoteinput.DeviceKeyboard) && frame.Kind == uint8(remoteinput.KindKey) &&
		(frame.Action == uint8(remoteinput.ActionPress) || frame.Action == uint8(remoteinput.ActionRelease)) && hid
}

func sameLocalDelegation(a, b localDelegation) bool {
	return a.LeaseGeneration == b.LeaseGeneration && a.RuntimeInstance == b.RuntimeInstance && a.PackageID == b.PackageID &&
		a.CoreGeneration == b.CoreGeneration && a.Epoch == b.Epoch
}

func olderLocalDelegation(a, b localDelegation) bool {
	return a.LeaseGeneration == b.LeaseGeneration && a.RuntimeInstance == b.RuntimeInstance && a.PackageID == b.PackageID &&
		a.CoreGeneration == b.CoreGeneration && b.Epoch < a.Epoch
}

func (c *TargetController) validateLocalDelegation(ctx context.Context, binding localDelegation) error {
	if c == nil || c.localLeases == nil {
		return errNoCore
	}
	leaseCtx, done, err := c.localLeases.BeginLocalInput(binding.LeaseGeneration)
	if err != nil {
		return err
	}
	defer done()
	operation, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(leaseCtx, cancel)
	defer stop()
	if !c.lifecycle.TryLock() {
		return errNoCore
	}
	defer c.lifecycle.Unlock()
	if !c.localKeyboardAdmitted(binding) {
		return errNoCore
	}
	c.mu.Lock()
	observe := c.observe
	c.mu.Unlock()
	if observe == nil || c.ports == nil {
		return errNoCore
	}
	probe, cancelProbe := context.WithTimeout(operation, localCoreObserveTimeout)
	obs, err := observe(probe)
	cancelProbe()
	if err != nil || !obs.Active || obs.KeyboardHID == nil || obs.KeyboardHID.PackageID != binding.PackageID || obs.KeyboardHID.Generation != binding.CoreGeneration {
		return errNoCore
	}
	return operation.Err()
}

// retireDelegatedLocal keeps the single local-feed slot occupied until this
// lease's HID contribution is confirmed neutral, its core is replaced, or
// the lease ends. Each post is bounded; an unavailable runtime is reported
// and retried without stopping or taking over the remote owner's session.
func (c *TargetController) retireDelegatedLocal(ctx context.Context, binding localDelegation) {
	if c == nil || c.localLeases == nil || c.ports == nil || c.ports.hid == nil {
		return
	}
	leaseCtx, done, err := c.localLeases.BeginLocalInput(binding.LeaseGeneration)
	if err != nil {
		return // Revocation/replacement owns cleanup.
	}
	defer done()
	operation, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(leaseCtx, cancel)
	defer stop()
	expected := &KeyboardHIDBinding{PackageID: binding.PackageID, Generation: binding.CoreGeneration}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	nextWarning := time.Time{}
	for operation.Err() == nil {
		if c.lifecycle.TryLock() {
			attempt, cancelAttempt := context.WithTimeout(operation, localCoreWriteTimeout)
			c.mu.Lock()
			observe := c.observe
			c.mu.Unlock()
			if observe == nil {
				err = errNoCore
			} else {
				var obs CoreObservation
				obs, err = observe(attempt)
				if err == nil {
					if !obs.Active || obs.KeyboardHID == nil || *obs.KeyboardHID != *expected {
						// The old generation retired. Never post its release into
						// the successor; replacement owns its neutralization.
						cancelAttempt()
						c.lifecycle.Unlock()
						return
					}
					err = c.ports.hid.releaseSourceContext(attempt, sourceLocal, expected)
				}
			}
			cancelAttempt()
			c.lifecycle.Unlock()
			if err == nil {
				return
			}
		}
		if time.Now().After(nextWarning) {
			slog.Warn("kit-local delegated keyboard neutral is unconfirmed; retrying")
			nextWarning = time.Now().Add(30 * time.Second)
		}
		select {
		case <-operation.Done():
			return
		case <-tick.C:
		}
	}
}

// deliverDelegatedLocal keeps the generation admission until the bounded
// runtime write completes. Revocation waits for this reference before cleanup.
func (c *TargetController) deliverDelegatedLocal(ctx context.Context, frame protocol.InputFrame, binding localDelegation) (result error) {
	defer func() {
		if result != nil && c != nil {
			c.localDrops.Add(1)
		}
	}()
	if c == nil || c.localLeases == nil {
		return errNoCore
	}
	leaseCtx, done, err := c.localLeases.BeginLocalInput(binding.LeaseGeneration)
	if err != nil {
		return err
	}
	defer done()
	operation, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(leaseCtx, cancel)
	defer stop()
	if !c.lifecycle.TryLock() {
		return errNoCore
	}
	defer c.lifecycle.Unlock()
	if !c.localKeyboardAdmitted(binding) {
		return errNoCore
	}
	c.mu.Lock()
	observe := c.observe
	c.mu.Unlock()
	if observe == nil || c.ports == nil {
		return errNoCore
	}
	probe, cancelProbe := context.WithTimeout(operation, localCoreObserveTimeout)
	obs, err := observe(probe)
	cancelProbe()
	if err != nil || !obs.Active || obs.KeyboardHID == nil ||
		obs.KeyboardHID.PackageID != binding.PackageID || obs.KeyboardHID.Generation != binding.CoreGeneration {
		return errNoCore
	}
	if err := c.setLocalObservation(operation, obs); err != nil {
		return err
	}
	write, cancelWrite := context.WithTimeout(operation, localCoreWriteTimeout)
	defer cancelWrite()
	return c.ports.applyContext(write, sourceLocal, frame)
}
