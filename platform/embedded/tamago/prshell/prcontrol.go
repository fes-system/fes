// SPDX-License-Identifier: GPL-3.0-or-later

// Package prshell implements DE25-Nano persistent HDMI+PR static shell control,
// bundle admission, persona discovery, and hot-swap orchestration for TamaGo.
package prshell

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

const (
	// IdlePersonaID is the fixed hardware persona identifier for idle/MENU scanout.
	IdlePersonaID uint32 = 0xc0030001

	prStatusMask = cg.FesDe25PrControlStatusReady |
		cg.FesDe25PrControlStatusBusy |
		cg.FesDe25PrControlStatusFrozen |
		cg.FesDe25PrControlStatusRunning |
		cg.FesDe25PrControlStatusFault

	defaultPrPollInterval = 100 * time.Microsecond
)

var (
	// ErrPoisoned indicates the PR controller or session failed mid-transition and
	// requires a full FPGA configuration/teardown before retry.
	ErrPoisoned = errors.New("prshell: endpoint poisoned; reload required")
	// ErrCoreMismatch indicates hardware identity, version, or build ID mismatch.
	ErrCoreMismatch = errors.New("prshell: identity or control build differs from bundle")
	// ErrInvalidRequest indicates malformed parameters or invalid state for the requested action.
	ErrInvalidRequest = errors.New("prshell: invalid request")
	// ErrBusy indicates another PR transition is already running.
	ErrBusy = errors.New("prshell: busy")
	// ErrProgramFailed indicates SDM partial or full configuration failed while frozen.
	ErrProgramFailed = errors.New("prshell: FPGA programming failed")
)

// IO accesses the 32-bit CSRs of fes_de25_pr_control (offset 0x10700).
type IO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

// ControllerConfig configures a Controller bound to fes_de25_pr_control.
type ControllerConfig struct {
	IO                IO
	AllowCorePersonas bool
	Now               func() time.Time
	Yield             func()
	Timeout           time.Duration
}

// Identity captures the verified hardware state of fes_de25_pr_control.
type Identity struct {
	BuildID           string
	CompletedSequence uint32
	PersonaID         uint32
	Frozen            bool
}

type prSnapshot struct {
	status   uint32
	sequence uint32
	persona  uint32
}

// Controller drives the fes.fabric.de25-pr-control register endpoint.
type Controller struct {
	mu                sync.Mutex
	io                IO
	allowCorePersonas bool
	now               func() time.Time
	yield             func()
	timeout           time.Duration

	identified    bool
	poisoned      bool
	expectedBuild string
	sequence      uint32
	lastTime      time.Time
}

// NewController creates a PR slot controller over cfg.IO.
func NewController(cfg ControllerConfig) (*Controller, error) {
	if cfg.IO == nil {
		return nil, fmt.Errorf("%w: missing fes_de25_pr_control IO", ErrInvalidRequest)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	yield := cfg.Yield
	if yield == nil {
		yield = func() { time.Sleep(defaultPrPollInterval) }
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Controller{
		io:                cfg.IO,
		allowCorePersonas: cfg.AllowCorePersonas,
		now:               now,
		yield:             yield,
		timeout:           timeout,
	}, nil
}

// Poisoned reports whether the controller has entered a fail-closed state.
func (c *Controller) Poisoned() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.poisoned
}

// Reset clears identified and poisoned controller state after verified full
// FPGA teardown so a subsequent static-shell load can re-identify cleanly.
func (c *Controller) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.identified = false
	c.poisoned = false
	c.expectedBuild = ""
	c.sequence = 0
	c.lastTime = time.Time{}
	c.mu.Unlock()
}

func canonicalBuild32(input string) (string, bool) {
	if len(input) != 32 {
		return "", false
	}
	lower := strings.ToLower(input)
	if lower == strings.Repeat("0", 32) {
		return "", false
	}
	for i := 0; i < len(lower); i++ {
		ch := lower[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return "", false
		}
	}
	return lower, true
}

// DecodeBuildWords formats 4 big-endian/MSB-first CSR words as 32 lowercase hex chars.
func DecodeBuildWords(words [4]uint32) string {
	var raw [16]byte
	for i, w := range words {
		raw[i*4+0] = byte(w >> 24)
		raw[i*4+1] = byte(w >> 16)
		raw[i*4+2] = byte(w >> 8)
		raw[i*4+3] = byte(w)
	}
	return hex.EncodeToString(raw[:])
}

// ParseBuildWords parses a 32-char lowercase hex control_build_id into 4 uint32 CSR words.
func ParseBuildWords(buildID string) ([4]uint32, error) {
	var out [4]uint32
	canon, ok := canonicalBuild32(buildID)
	if !ok {
		return out, fmt.Errorf("%w: invalid 32-hex control_build_id", ErrInvalidRequest)
	}
	raw, err := hex.DecodeString(canon)
	if err != nil || len(raw) != 16 {
		return out, fmt.Errorf("%w: decode control_build_id: %v", ErrInvalidRequest, err)
	}
	for i := 0; i < 4; i++ {
		out[3-i] = uint32(raw[i*4])<<24 | uint32(raw[i*4+1])<<16 | uint32(raw[i*4+2])<<8 | uint32(raw[i*4+3])
	}
	return out, nil
}

func (c *Controller) validPersona(persona uint32) bool {
	if c.allowCorePersonas {
		return persona != 0
	}
	return persona == cg.FesDe25PrControlPersonaA || persona == cg.FesDe25PrControlPersonaB
}

func (c *Controller) fail(err error) error {
	c.poisoned = true
	c.identified = false
	return err
}

func (c *Controller) checkDeadline(ctx context.Context, start time.Time) error {
	if err := ctx.Err(); err != nil {
		return c.fail(fmt.Errorf("prshell: context cancelled: %w", err))
	}
	now := c.now()
	if now.Before(c.lastTime) {
		return c.fail(errors.New("prshell: clock moved backwards; completion is uncertain"))
	}
	c.lastTime = now
	if now.Sub(start) >= c.timeout {
		return c.fail(errors.New("prshell: operation timed out; completion is uncertain"))
	}
	return nil
}

func (c *Controller) begin(ctx context.Context) (time.Time, error) {
	if ctx == nil {
		return time.Time{}, fmt.Errorf("%w: nil context", ErrInvalidRequest)
	}
	if c.poisoned {
		return time.Time{}, fmt.Errorf("%w: discard failed PR controller", ErrPoisoned)
	}
	now := c.now()
	if c.identified && now.Before(c.lastTime) {
		return time.Time{}, c.fail(errors.New("prshell: clock moved backwards"))
	}
	c.lastTime = now
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

func (c *Controller) read32(ctx context.Context, start time.Time, offset uint32) (uint32, error) {
	if err := c.checkDeadline(ctx, start); err != nil {
		return 0, err
	}
	v, err := c.io.Read32(offset)
	if err != nil {
		return 0, c.fail(fmt.Errorf("prshell: register read %#x failed: %w", offset, err))
	}
	if err := c.checkDeadline(ctx, start); err != nil {
		return 0, err
	}
	return v, nil
}

func (c *Controller) write32(ctx context.Context, start time.Time, offset, value uint32) error {
	if err := c.checkDeadline(ctx, start); err != nil {
		return err
	}
	if err := c.io.Write32(offset, value); err != nil {
		return c.fail(fmt.Errorf("prshell: register write %#x failed: %w", offset, err))
	}
	return c.checkDeadline(ctx, start)
}

func (c *Controller) readSnapshot(ctx context.Context, start time.Time) (prSnapshot, error) {
	for {
		before, err := c.read32(ctx, start, cg.FesDe25PrControlCompletedSeqOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		status, err := c.read32(ctx, start, cg.FesDe25PrControlStatusOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		fault, err := c.read32(ctx, start, cg.FesDe25PrControlFaultOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		persona, err := c.read32(ctx, start, cg.FesDe25PrControlPersonaIdOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		after, err := c.read32(ctx, start, cg.FesDe25PrControlCompletedSeqOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		if fault != 0 || status&cg.FesDe25PrControlStatusFault != 0 {
			return prSnapshot{}, c.fail(fmt.Errorf("prshell: PR endpoint reports permanent fault (status=%#x fault=%#x)", status, fault))
		}
		state := status & (cg.FesDe25PrControlStatusBusy | cg.FesDe25PrControlStatusFrozen | cg.FesDe25PrControlStatusRunning)
		if status&^prStatusMask != 0 || status&cg.FesDe25PrControlStatusReady == 0 || state == 0 || (state&(state-1)) != 0 {
			return prSnapshot{}, c.fail(fmt.Errorf("prshell: PR endpoint status invalid or not ready (status=%#x)", status))
		}
		if (before|after)&^cg.FesDe25PrControlSequenceMask != 0 {
			return prSnapshot{}, c.fail(errors.New("prshell: PR sequence has reserved bits set"))
		}
		if before != after {
			c.yield()
			continue
		}
		if status&cg.FesDe25PrControlStatusBusy == 0 {
			if status&(cg.FesDe25PrControlStatusFrozen|cg.FesDe25PrControlStatusRunning) == 0 {
				return prSnapshot{}, c.fail(errors.New("prshell: idle PR endpoint is neither frozen nor running"))
			}
			if status&cg.FesDe25PrControlStatusRunning != 0 && !c.validPersona(persona) {
				return prSnapshot{}, c.fail(fmt.Errorf("prshell: running PR endpoint has unknown persona %#x", persona))
			}
		}
		return prSnapshot{status: status, sequence: after, persona: persona}, nil
	}
}

func (c *Controller) verifyIdentity(ctx context.Context, start time.Time) (prSnapshot, error) {
	buildOffsets := [4]uint32{
		cg.FesDe25PrControlBuildId0Offset,
		cg.FesDe25PrControlBuildId1Offset,
		cg.FesDe25PrControlBuildId2Offset,
		cg.FesDe25PrControlBuildId3Offset,
	}
	for sample := 0; sample < 2; sample++ {
		id, err := c.read32(ctx, start, cg.FesDe25PrControlIdOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		version, err := c.read32(ctx, start, cg.FesDe25PrControlVersionOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		var words [4]uint32
		for i, off := range buildOffsets {
			words[i], err = c.read32(ctx, start, off)
			if err != nil {
				return prSnapshot{}, err
			}
		}
		timeoutCycles, err := c.read32(ctx, start, cg.FesDe25PrControlTimeoutCyclesOffset)
		if err != nil {
			return prSnapshot{}, err
		}
		observed := DecodeBuildWords(words)
		if id != cg.FesDe25PrControlIdentity ||
			version != cg.FesDe25PrControlVersion ||
			observed != c.expectedBuild ||
			timeoutCycles != cg.FesDe25PrControlTimeoutCycles {
			return prSnapshot{}, c.fail(fmt.Errorf("%w: id=%#x version=%#x build=%s timeout=%d expectedBuild=%s",
				ErrCoreMismatch, id, version, observed, timeoutCycles, c.expectedBuild))
		}
	}
	return c.readSnapshot(ctx, start)
}

// Identify validates the static shell PR control endpoint against expectedBuild
// and captures the current completed command sequence.
func (c *Controller) Identify(ctx context.Context, expectedBuild string) (Identity, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	canon, ok := canonicalBuild32(expectedBuild)
	if !ok {
		return Identity{}, fmt.Errorf("%w: selected PR build must be nonzero 32-char hex", ErrInvalidRequest)
	}
	if c.identified && canon != c.expectedBuild {
		return Identity{}, fmt.Errorf("%w: identified PR controller cannot change selected build", ErrInvalidRequest)
	}
	start, err := c.begin(ctx)
	if err != nil {
		return Identity{}, err
	}
	alreadyIdentified := c.identified
	c.identified = false
	c.expectedBuild = canon
	snap, err := c.verifyIdentity(ctx, start)
	if err != nil {
		return Identity{}, err
	}
	if snap.status&cg.FesDe25PrControlStatusBusy != 0 {
		return Identity{}, c.fail(errors.New("prshell: PR endpoint already owns an in-flight command"))
	}
	if alreadyIdentified && snap.sequence != c.sequence {
		return Identity{}, c.fail(errors.New("prshell: PR command ownership changed during re-identification"))
	}
	c.sequence = snap.sequence
	c.identified = true
	return Identity{
		BuildID:           c.expectedBuild,
		CompletedSequence: c.sequence,
		PersonaID:         snap.persona,
		Frozen:            snap.status&cg.FesDe25PrControlStatusFrozen != 0,
	}, nil
}

func (c *Controller) command(ctx context.Context, start time.Time, opcode, argument uint32) error {
	before, err := c.verifyIdentity(ctx, start)
	if err != nil {
		return err
	}
	if before.status&cg.FesDe25PrControlStatusBusy != 0 || before.sequence != c.sequence {
		return c.fail(errors.New("prshell: PR command ownership changed"))
	}
	if opcode == cg.FesDe25PrControlCommandResume && before.status&cg.FesDe25PrControlStatusFrozen == 0 {
		return c.fail(errors.New("prshell: resume requires a frozen PR slot"))
	}
	if c.sequence == cg.FesDe25PrControlSequenceMask {
		return c.fail(errors.New("prshell: PR command sequence exhausted; reload FPGA"))
	}
	next := c.sequence + 1
	if err := c.write32(ctx, start, cg.FesDe25PrControlArgumentOffset, argument); err != nil {
		return err
	}
	staged, err := c.readSnapshot(ctx, start)
	if err != nil {
		return err
	}
	if staged.status&cg.FesDe25PrControlStatusBusy != 0 || staged.sequence != c.sequence || staged.status != before.status {
		return c.fail(errors.New("prshell: PR endpoint changed while staging command"))
	}
	if err := c.write32(ctx, start, cg.FesDe25PrControlCommandOffset, (opcode<<cg.FesDe25PrControlCommandShift)|next); err != nil {
		return err
	}
	for {
		current, err := c.readSnapshot(ctx, start)
		if err != nil {
			return err
		}
		if current.sequence != c.sequence && current.sequence != next {
			return c.fail(fmt.Errorf("prshell: unexpected PR sequence ack %d (want %d or %d)", current.sequence, c.sequence, next))
		}
		if current.sequence == next {
			if current.status&cg.FesDe25PrControlStatusBusy != 0 {
				return c.fail(errors.New("prshell: PR completed sequence remains busy"))
			}
			required := cg.FesDe25PrControlStatusRunning
			if opcode == cg.FesDe25PrControlCommandFreeze {
				required = cg.FesDe25PrControlStatusFrozen
			}
			if current.status&required == 0 || (opcode == cg.FesDe25PrControlCommandResume && current.persona != argument) {
				return c.fail(fmt.Errorf("prshell: PR command completed with unexpected state=%#x persona=%#x", current.status, current.persona))
			}
			c.sequence = next
			return nil
		}
		c.yield()
	}
}

// Freeze places the PR slot into a quiet frozen state before partial reconfiguration or shutdown.
func (c *Controller) Freeze(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.poisoned {
		return fmt.Errorf("%w: discard failed PR controller", ErrPoisoned)
	}
	if !c.identified {
		return fmt.Errorf("%w: identify PR controller before freeze", ErrInvalidRequest)
	}
	start, err := c.begin(ctx)
	if err != nil {
		return err
	}
	return c.command(ctx, start, cg.FesDe25PrControlCommandFreeze, 0)
}

// Reconfigure freezes the PR slot, executes configure while verified frozen,
// and resumes execution under persona on success. Never resumes if configure fails or panics.
func (c *Controller) Reconfigure(ctx context.Context, persona uint32, configure func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.validPersona(persona) || configure == nil {
		return fmt.Errorf("%w: select a valid persona and configure callback", ErrInvalidRequest)
	}
	if c.poisoned {
		return fmt.Errorf("%w: discard failed PR controller", ErrPoisoned)
	}
	if !c.identified {
		return fmt.Errorf("%w: identify PR controller before reconfigure", ErrInvalidRequest)
	}
	start, err := c.begin(ctx)
	if err != nil {
		return err
	}
	if err := c.command(ctx, start, cg.FesDe25PrControlCommandFreeze, 0); err != nil {
		return err
	}
	frozen, err := c.verifyIdentity(ctx, start)
	if err != nil {
		return err
	}
	wantFrozen := cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusFrozen
	if frozen.status != wantFrozen || frozen.sequence != c.sequence {
		return c.fail(errors.New("prshell: PR programming requires an idle frozen slot"))
	}
	if err := c.checkDeadline(ctx, start); err != nil {
		return err
	}

	var cfgErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				cfgErr = fmt.Errorf("persona configure panicked: %v", r)
			}
		}()
		cfgErr = configure()
	}()
	if cfgErr != nil {
		return c.fail(fmt.Errorf("%w: %v", ErrProgramFailed, cfgErr))
	}
	if err := c.checkDeadline(ctx, start); err != nil {
		return err
	}
	afterCfg, err := c.verifyIdentity(ctx, start)
	if err != nil {
		return err
	}
	if afterCfg.status != wantFrozen || afterCfg.sequence != c.sequence {
		return c.fail(errors.New("prshell: PR root or frozen ownership changed during configuration"))
	}
	return c.command(ctx, start, cg.FesDe25PrControlCommandResume, persona)
}
