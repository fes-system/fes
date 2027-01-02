// SPDX-License-Identifier: GPL-3.0-or-later
// Package computer controls the DE25 Avalon fes.computer mailbox. The platform
// owns mapping, ordering, bridge lifetime and containment; this package supplies
// no physical address, boot proof or runtime admission.
package computer

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

var (
	ErrIdentity = errors.New("computer identity differs from the selected package")
	ErrProtocol = errors.New("computer transport fault or inconsistent acknowledgement")
	ErrRetired  = errors.New("computer transport retired; platform containment required")
	ErrBusy     = errors.New("computer operation already in progress")
	ErrLimit    = errors.New("computer operation exceeded its time or poll limit")
	ErrArgument = errors.New("invalid computer operation argument")
	errChanging = errors.New("computer snapshot changed while being read")
)

// IO uses peripheral-relative byte offsets and exactly one full-width write for
// GPO submission. Calls must finish synchronously within a platform bound,
// preserve order and report bus errors. Neither context nor a poll limit can
// interrupt a hook that does not return. Only one Computer may own an IO epoch.
type IO interface {
	Read32(uint32) (uint32, error)
	Write32(uint32, uint32) error
}

// AccessTiming is optional diagnostic evidence about the last synchronous IO
// call. It supplies no permission, timeout allowance or retry decision.
type AccessTiming struct {
	Offset                  uint32
	Write                   bool
	Before, Register, After time.Duration
	Completed               bool
}

// AccessTimer must return saved counters without performing IO. Computer asks
// for them only when reporting a limit failure; they never affect acceptance.
type AccessTimer interface{ LastAccessTiming() AccessTiming }

// Limits apply to an entire public operation; MaxPolls bounds each command's
// ACK observations independently. Now must be monotonic and Yield must return
// within a platform bound. Yield allows cooperative native scheduling.
type Limits struct {
	Timeout  time.Duration
	MaxPolls uint32
	Now      func() time.Time
	Yield    func()
}

// Identity is supplied from the already selected, verified package and platform
// contract. ABI minor 0 and 1 have explicit identity lengths; no probe fallback
// or inferred capability is permitted. Build contains bytes in manifest order.
type Identity struct {
	Minor        uint16
	Capabilities uint32
	Build        [16]byte
	// EchoScanoutMode selects the bit-1 crop MENU_CONTROL encoding and reply.
	EchoScanoutMode bool
}

// FetchActivity observes instruction-fetch bus cycles since FPGA configuration,
// modulo 2^32, and the address sampled by that count read. It is independent of
// GP command acknowledgements. It does not count retired instructions or prove
// correct emulation, video output, memory containment or runtime admission.
type FetchActivity struct {
	Cycles  uint32
	Address uint16
}

type Computer struct {
	io           IO
	limits       Limits
	identity      Identity
	atariStTracks bool
	active        atomic.Bool
	retired      bool
	retireReason string
	resetHeld    bool
	gpo          uint32
	hasKeyboard  bool
	lastKeyboard [9]uint16
	keyEvents    KeyboardEvents
	initialTape  InitialTapeLoader
}

// Capabilities returns the validated fes.computer capability bitmap reported by
// the live hardware identity when the session was opened.
func (c *Computer) Capabilities() uint32 {
	if c == nil {
		return 0
	}
	return c.identity.Capabilities
}

type inputBatchIO interface {
	WithInputBatch(func(IO) error) error
}

type sessionDisplayBatchIO interface {
	WithSessionDisplayBatch(func(IO) error) error
}

type operation struct {
	c                            *Computer
	io                           IO
	ctx                          context.Context
	start, last                  time.Time
	name, phase                  string
	timeout                      time.Duration
	exchangeStart                time.Time
	inExchange                   bool
	offset, opcode, index, polls uint32
	maxPolls                     uint32
	reads, writes                uint32
}

func (o *operation) limit(reason string, now time.Time) error {
	maxPolls := o.maxPolls
	if maxPolls == 0 {
		maxPolls = o.c.limits.MaxPolls
	}
	err := fmt.Errorf("%w: reason=%s operation=%s phase=%s elapsed=%s step=%s limit=%s offset=%#x opcode=%d index=%d polls=%d/%d reads=%d writes=%d",
		ErrLimit, reason, o.name, o.phase, now.Sub(o.start), now.Sub(o.last), o.timeout,
		o.offset, o.opcode, o.index, o.polls, maxPolls, o.reads, o.writes)
	if timer, ok := o.io.(AccessTimer); ok {
		t := timer.LastAccessTiming()
		return fmt.Errorf("%w access_offset=%#x access_write=%t ownership_before=%s register_io=%s ownership_after=%s access_complete=%t",
			err, t.Offset, t.Write, t.Before, t.Register, t.After, t.Completed)
	}
	return err
}

func (o *operation) check() error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	now := o.c.limits.Now()
	if now.Before(o.last) {
		return o.limit("backwards-clock", now)
	}
	if now.Sub(o.start) >= o.timeout {
		return o.limit("deadline", now)
	}
	if o.inExchange && now.Sub(o.exchangeStart) >= o.c.limits.Timeout {
		return o.limit("ack-deadline", now)
	}
	o.last = now
	return nil
}

func (c *Computer) begin(ctx context.Context, name string) (*operation, error) {
	if ctx == nil {
		return nil, ErrArgument
	}
	if !c.active.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	if c.retired {
		reason := c.retireReason
		c.active.Store(false)
		if reason != "" {
			return nil, fmt.Errorf("%w: %s", ErrRetired, reason)
		}
		return nil, ErrRetired
	}
	if err := ctx.Err(); err != nil {
		c.active.Store(false)
		return nil, err
	}
	now := c.limits.Now()
	return &operation{c: c, io: c.io, ctx: ctx, start: now, last: now, name: name, phase: "begin", timeout: c.limits.Timeout}, nil
}

func (o *operation) finish(err error) {
	// Once I/O begins any failure retires this epoch. An uncertain write is
	// never replayed and a partial input/media update is not called atomic.
	if err != nil {
		o.c.retired = true
		// A later display request may be the first visible failure. Keep the
		// original command for diagnosis without changing error classification.
		o.c.retireReason = fmt.Sprintf("operation=%s phase=%s opcode=%d index=%d: %v", o.name, o.phase, o.opcode, o.index, err)
	}
	o.c.active.Store(false)
}

func (o *operation) read(offset uint32) (uint32, error) {
	o.phase, o.offset = "before-read", offset
	if err := o.check(); err != nil {
		return 0, err
	}
	o.reads++
	v, err := o.io.Read32(offset)
	if err != nil {
		return 0, err
	}
	o.phase = "after-read"
	return v, o.check()
}

type snapshot struct{ status, gpo, gpi, fault uint32 }

func (o *operation) snapshot() (s snapshot, err error) {
	// Bracket a complete snapshot. State may complete while observed, so a
	// changing pair is retried by the bounded caller, never accepted as ACK.
	if s.status, err = o.read(g.FesDe25ComputerStatusOffset); err != nil {
		return s, err
	}
	if s.gpo, err = o.read(g.FesDe25ComputerGpoOffset); err != nil {
		return s, err
	}
	if s.gpi, err = o.read(g.FesDe25ComputerGpiOffset); err != nil {
		return s, err
	}
	if s.fault, err = o.read(g.FesDe25ComputerFaultOffset); err != nil {
		return s, err
	}
	if s.fault != 0 || s.status & ^(g.FesDe25ComputerStatusReady|g.FesDe25ComputerStatusBusy) != 0 ||
		s.status&g.FesDe25ComputerStatusReady == 0 ||
		s.gpi & ^(g.FesComputerAckMask|g.FesComputerErrorMask|g.FesComputerResponseMask) != g.FesComputerSignature {
		return s, ErrProtocol
	}
	return s, nil
}

func acknowledged(s snapshot) bool {
	return (s.gpo&g.FesComputerRequestMask != 0) == (s.gpi&g.FesComputerAckMask != 0)
}

func (o *operation) stable() (snapshot, error) {
	a, err := o.snapshot()
	if err != nil {
		return a, err
	}
	b, err := o.snapshot()
	if err != nil {
		return b, err
	}
	if a != b {
		return b, errChanging
	}
	if (b.status&g.FesDe25ComputerStatusBusy == 0) != acknowledged(b) {
		return b, ErrProtocol
	}
	return b, nil
}

func (o *operation) exchange(opcode, index uint32, argument uint16) (uint16, error) {
	return o.exchangeWithPolls(opcode, index, argument, o.c.limits.MaxPolls, false)
}

func (o *operation) exchangeWithPolls(opcode, index uint32, argument uint16, maxPolls uint32, slowYield bool) (uint16, error) {
	c := o.c
	if maxPolls == 0 {
		maxPolls = c.limits.MaxPolls
	}
	prevMaxPolls := o.maxPolls
	o.maxPolls = maxPolls
	defer func() { o.maxPolls = prevMaxPolls }()
	if err := o.check(); err != nil {
		return 0, err
	}
	o.exchangeStart, o.inExchange = o.last, true
	defer func() { o.inExchange = false }()
	o.opcode, o.index, o.polls = opcode, index, 0
	s, err := o.stable()
	if err != nil {
		return 0, err
	}
	if s.gpo != c.gpo || !acknowledged(s) {
		return 0, ErrProtocol
	}
	word := ((c.gpo ^ g.FesComputerRequestMask) & g.FesComputerRequestMask) |
		opcode<<24 | index<<16 | uint32(argument)
	o.phase, o.offset = "before-write", g.FesDe25ComputerGpoOffset
	if err := o.check(); err != nil {
		return 0, err
	}
	// Unlike a direct GP port, the Avalon adapter rejects writes that do not
	// toggle. There is exactly one write, including for an eventual timeout.
	o.writes++
	if err := o.io.Write32(g.FesDe25ComputerGpoOffset, word); err != nil {
		return 0, err
	}
	o.phase = "after-write"
	if err := o.check(); err != nil {
		return 0, err
	}
	for poll := uint32(0); poll < maxPolls; poll++ {
		o.polls = poll + 1
		s, err = o.stable()
		if err != nil && err != errChanging {
			return 0, err
		}
		if err == nil {
			if s.gpo != word {
				return 0, ErrProtocol
			}
			if acknowledged(s) {
				if s.gpi&g.FesComputerErrorMask != 0 {
					code := uint16(s.gpi & g.FesComputerResponseMask)
					if code >= uint16(g.FesComputerErrorInvalidOpcode) && code <= uint16(g.FesComputerErrorInvalidState) {
						// Valid protocol rejection left the handshake settled on word; keep c.gpo in sync.
						c.gpo = word
					}
					return 0, &gpRejectionError{opcode: opcode, code: code}
				}
				c.gpo = word
				return uint16(s.gpi & g.FesComputerResponseMask), nil
			}
		}
		o.phase = "ack-yield"
		beforeYield := c.limits.Now()
		c.limits.Yield()
		if slowYield && c.limits.Now().Sub(beforeYield) < 200*time.Microsecond {
			timer := time.NewTimer(200 * time.Microsecond)
			select {
			case <-o.ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		if err := o.check(); err != nil {
			return 0, err
		}
	}
	o.phase = "ack-polls"
	return 0, o.limit("ack-polls", o.last)
}

func (o *operation) mutate(opcode, index uint32, argument uint16) error {
	response, err := o.exchange(opcode, index, argument)
	if err == nil && response != 0 {
		return ErrProtocol
	}
	return err
}

// sendBytes streams up to FesComputerMediaChunkMaxBytes as 16-bit little-endian
// data words starting at startIndex (wrapping mod 256). Word 0 uses a full
// checked exchange to prove bridge health, signature, and toggle state; the
// remaining words write GPO and poll GPI for the ACK toggle, followed by one
// settled snapshot check covering status, GPO, GPI, and fault.
func (o *operation) sendBytes(opcode uint32, startIndex uint8, data []byte) error {
	if len(data) == 0 || len(data) > int(g.FesComputerMediaChunkMaxBytes) {
		return ErrArgument
	}
	count := (len(data) + 1) / 2
	arg := func(n int) uint16 {
		v := uint16(data[2*n])
		if 2*n+1 < len(data) {
			v |= uint16(data[2*n+1]) << 8
		}
		return v
	}
	if err := o.mutate(opcode, uint32(startIndex), arg(0)); err != nil {
		return err
	}
	if count == 1 {
		return nil
	}
	c := o.c
	const fixedMask = ^(g.FesComputerAckMask | g.FesComputerErrorMask | g.FesComputerResponseMask)
	o.inExchange = true
	defer func() { o.inExchange = false }()
	o.opcode = opcode
	for n := 1; n < count; n++ {
		idx := uint32(startIndex + uint8(n))
		o.exchangeStart, o.index, o.polls = o.last, idx, 0
		o.phase, o.offset = "before-write", g.FesDe25ComputerGpoOffset
		if err := o.check(); err != nil {
			return err
		}
		word := ((c.gpo ^ g.FesComputerRequestMask) & g.FesComputerRequestMask) |
			opcode<<24 | idx<<16 | uint32(arg(n))
		o.writes++
		if err := o.io.Write32(g.FesDe25ComputerGpoOffset, word); err != nil {
			return err
		}
		c.gpo = word
		o.phase = "after-write"
		if err := o.check(); err != nil {
			return err
		}
		wantAck := word&g.FesComputerRequestMask != 0
		acked := false
		var observed uint32
		for poll := uint32(0); poll < c.limits.MaxPolls; poll++ {
			o.polls = poll + 1
			gpi, err := o.read(g.FesDe25ComputerGpiOffset)
			if err != nil {
				return err
			}
			if gpi&fixedMask != g.FesComputerSignature {
				return ErrProtocol
			}
			if (gpi&g.FesComputerAckMask != 0) == wantAck {
				observed = gpi
				acked = true
				break
			}
			o.phase = "ack-yield"
			c.limits.Yield()
			if err := o.check(); err != nil {
				return err
			}
		}
		if !acked {
			o.phase = "ack-polls"
			return o.limit("ack-polls", o.last)
		}
		if observed&(g.FesComputerErrorMask|g.FesComputerResponseMask) != 0 {
			break
		}
	}
	for poll := uint32(0); poll < c.limits.MaxPolls; poll++ {
		s, err := o.stable()
		if err == errChanging {
			o.phase = "ack-yield"
			c.limits.Yield()
			if err := o.check(); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if s.gpo != c.gpo || !acknowledged(s) {
			return ErrProtocol
		}
		if s.gpi&g.FesComputerErrorMask != 0 {
			code := uint16(s.gpi & g.FesComputerResponseMask)
			return &gpRejectionError{opcode: opcode, code: code}
		}
		if s.gpi&g.FesComputerResponseMask != 0 {
			return ErrProtocol
		}
		return nil
	}
	o.phase = "ack-polls"
	return o.limit("ack-polls", o.last)
}

// Activity reads one count/address observation without sending a GP command.
// The adapter latches the corresponding last-fetch address on the count read;
// ongoing CPU activity cannot tear that pair while the address is read later.
func (c *Computer) Activity(ctx context.Context) (activity FetchActivity, err error) {
	o, err := c.begin(ctx, "activity")
	if err != nil {
		return activity, err
	}
	defer func() { o.finish(err) }()
	check := func() error {
		s, err := o.stable()
		if err == nil && (s.gpo != c.gpo || !acknowledged(s)) {
			err = ErrProtocol
		}
		return err
	}
	if err = check(); err != nil {
		return activity, err
	}
	cycles, err := o.read(g.FesDe25ComputerFetchCountOffset)
	if err != nil {
		return activity, err
	}
	address, err := o.read(g.FesDe25ComputerFetchAddressOffset)
	if err != nil {
		return activity, err
	}
	if address > 0xffff {
		return activity, ErrProtocol
	}
	if err = check(); err != nil {
		return activity, err
	}
	return FetchActivity{Cycles: cycles, Address: uint16(address)}, nil
}

// Open verifies the adapter and the entire live GP identity before returning a
// command-capable handle. It does not reset or release execution. The caller
// must contain/reconfigure the platform on failure; Open must not be retried on
// the same uncertain epoch.
func Open(ctx context.Context, io IO, limits Limits, want Identity) (_ *Computer, err error) {
	return open(ctx, io, limits, want, nil)
}

// OpenWithInitialTape explicitly selects a trusted bounded platform transfer
// for initial media while held. Failure never falls back to per-CSR loading.
// Ordinary LoadTape retains its existing execution-preserving protocol.
func OpenWithInitialTape(ctx context.Context, io IO, limits Limits, want Identity, load InitialTapeLoader) (*Computer, error) {
	if load == nil || want.Minor != 0 {
		return nil, ErrArgument
	}
	return open(ctx, io, limits, want, load)
}

func open(ctx context.Context, io IO, limits Limits, want Identity, load InitialTapeLoader) (_ *Computer, err error) {
	if io == nil || limits.Now == nil || limits.Yield == nil || limits.Timeout <= 0 || limits.MaxPolls == 0 ||
		want.Minor > 1 || (want.Minor == 0 && want.Capabilities>>16 != 0) || want.Build == [16]byte{} ||
		want.Capabilities&g.FesComputerCapabilityVideoFixed720p60 == 0 {
		return nil, ErrArgument
	}
	c := &Computer{io: io, limits: limits, identity: want, initialTape: load, resetHeld: true}
	o, err := c.begin(ctx, "open")
	if err != nil {
		return nil, err
	}
	defer func() { o.finish(err) }()
	id, err := o.read(g.FesDe25ComputerIdOffset)
	if err != nil {
		return nil, err
	}
	version, err := o.read(g.FesDe25ComputerVersionOffset)
	if err != nil {
		return nil, err
	}
	if id != g.FesDe25ComputerIdentity || version != g.FesDe25ComputerVersion {
		return nil, ErrIdentity
	}
	s, err := o.stable()
	if err != nil {
		return nil, err
	}
	if !acknowledged(s) {
		return nil, ErrProtocol
	}
	c.gpo = s.gpo
	var words [17]uint16
	count := int(g.FesComputerIdentityWordCount)
	if want.Minor == 1 {
		count = int(g.FesComputerIdentityExtendedWordCount)
	}
	for i := 0; i < count; i++ {
		words[i], err = o.exchange(g.FesComputerOpcodeIdentity, uint32(i), 0)
		if err != nil {
			return nil, err
		}
	}
	if words[0] != uint16(g.FesComputerIdentityMagic0) || words[1] != uint16(g.FesComputerIdentityMagic1) ||
		words[2] != uint16(g.FesComputerTransportMajor) || words[3] != uint16(g.FesComputerTransportMinor) ||
		words[4] != uint16(g.FesComputerAbiTag) || words[5] != uint16(g.FesComputerAbiMajor) || words[6] != want.Minor ||
		uint32(words[7])|uint32(words[16])<<16 != want.Capabilities {
		return nil, ErrIdentity
	}
	var build [16]byte
	for i := range 8 {
		word := words[int(g.FesComputerIdentityBuildIDStartIndex)+i]
		build[2*i], build[2*i+1] = byte(word), byte(word>>8)
	}
	if build != want.Build {
		return nil, ErrIdentity
	}
	return c, nil
}

func (c *Computer) execution(ctx context.Context, value uint16) (err error) {
	o, err := c.begin(ctx, "execution")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesComputerOpcodeExecution, g.FesComputerControlIndex, value)
}

// Hold holds execution reset and clears input without resetting the GP epoch.
func (c *Computer) Hold(ctx context.Context) error {
	if err := c.execution(ctx, uint16(g.FesComputerExecutionHoldReset)); err != nil {
		return err
	}
	c.hasKeyboard = false
	c.lastKeyboard = [9]uint16{}
	c.keyEvents.Reset()
	c.resetHeld = true
	return nil
}

// Run releases execution reset. An ACK proves command acceptance, not CPU work
// or visible video; that requires independent execution/physical observation.
func (c *Computer) Run(ctx context.Context) error {
	if err := c.execution(ctx, uint16(g.FesComputerExecutionRelease)); err != nil {
		return err
	}
	c.resetHeld = false
	return nil
}

func (o *operation) withInputBatch(run func() error) error {
	batch, ok := o.c.io.(inputBatchIO)
	if !ok {
		return run()
	}
	return batch.WithInputBatch(func(io IO) error {
		prev := o.io
		o.io = io
		defer func() { o.io = prev }()
		return run()
	})
}

func (o *operation) withSessionDisplayBatch(run func() error) error {
	batch, ok := o.c.io.(sessionDisplayBatchIO)
	if !ok {
		return run()
	}
	return batch.WithSessionDisplayBatch(func(io IO) error {
		prev := o.io
		o.io = io
		defer func() { o.io = prev }()
		return run()
	})
}

// Keyboard submits the initial nine HID rows after Open/Hold and only dirty
// changed rows thereafter. Validation precedes all I/O. A partial failure
// retires the transport and requires platform containment.
func (c *Computer) Keyboard(ctx context.Context, rows [9]uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityKeyboardHid == 0 ||
		uint32(rows[0])&g.FesComputerKeyboardReservedRow0Mask != 0 ||
		uint32(rows[g.FesComputerKeyboardModifierRow]) & ^g.FesComputerKeyboardModifierMask != 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "keyboard")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	dirty := false
	if !c.hasKeyboard {
		dirty = true
	} else {
		for i, row := range rows {
			if row != c.lastKeyboard[i] {
				dirty = true
				break
			}
		}
	}
	if !dirty {
		return nil
	}
	err = o.withInputBatch(func() error {
		for i, row := range rows {
			if c.hasKeyboard && row == c.lastKeyboard[i] {
				continue
			}
			if err := o.mutate(g.FesComputerOpcodeKeyboardHid, uint32(i), row); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		c.lastKeyboard = rows
		c.hasKeyboard = true
	}
	return err
}

// ControllerButtons updates one controller port button bitmask using the
// single-word FesComputerOpcodeControllerButtons mailbox command.
func (c *Computer) ControllerButtons(ctx context.Context, port uint8, mask uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityGamepadPorts == 0 ||
		uint32(port) >= g.FesComputerControllerPortCount ||
		uint32(mask) & ^g.FesComputerControllerButtonMask != 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "controller")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.withInputBatch(func() error {
		return o.mutate(g.FesComputerOpcodeControllerButtons, uint32(port), mask)
	})
}

// MouseRelative submits one signed 8-bit relative motion and button update
// using FesComputerOpcodeMouseRelative.
func (c *Computer) MouseRelative(ctx context.Context, dx, dy int8, buttons uint8) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMouseRelative == 0 ||
		uint32(buttons) & ^g.FesComputerMouseButtonMask != 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "mouse")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	arg := uint16(uint8(dx)) | uint16(uint8(dy))<<8
	return o.withInputBatch(func() error {
		return o.mutate(g.FesComputerOpcodeMouseRelative, uint32(buttons), arg)
	})
}
