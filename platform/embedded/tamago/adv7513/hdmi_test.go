// SPDX-License-Identifier: GPL-3.0-or-later

package adv7513_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/adv7513"
	"github.com/fes-system/fes/platform/embedded/tamago/i2c"
)

type nackEDIDBus struct{ i2c.Bus }

func (b nackEDIDBus) ReadReg(ctx context.Context, addr uint8, reg uint8, dst []byte) error {
	if addr == adv7513.DefaultEDIDMapAddr {
		return i2c.ErrNACK
	}
	return b.Bus.ReadReg(ctx, addr, reg, dst)
}

func makeDVI128EDID() []byte {
	raw := make([]byte, 128)
	copy(raw, makeSample256EDID()[:128])
	raw[126] = 0
	var sum byte
	for i := 0; i < 127; i++ {
		sum += raw[i]
	}
	raw[127] = byte(256 - int(sum))
	return raw
}

func TestParseAndValidateHDMISpec(t *testing.T) {
	if spec, enabled, err := adv7513.ParseHDMISpec("", "", "", ""); err != nil || enabled || spec != (adv7513.HDMISpec{}) {
		t.Fatalf("empty flags got (%+v, %v, %v), want disabled", spec, enabled, err)
	}

	spec, enabled, err := adv7513.ParseHDMISpec("0", "", "", "")
	if err != nil || !enabled {
		t.Fatalf("ParseHDMISpec defaults err=%v enabled=%v", err, enabled)
	}
	if spec.Bus != 0 || spec.ClockHz != 100_000_000 || spec.MainAddr != adv7513.MainMapAddr7Bit || spec.EnableAudio48k {
		t.Fatalf("unexpected default spec: %+v", spec)
	}

	spec, enabled, err = adv7513.ParseHDMISpec("1", "50000000", "0x3d", "1")
	if err != nil || !enabled {
		t.Fatalf("ParseHDMISpec explicit err=%v enabled=%v", err, enabled)
	}
	if spec.Bus != 1 || spec.ClockHz != 50_000_000 || spec.MainAddr != adv7513.MainMapAddr7BitPDHigh || !spec.EnableAudio48k {
		t.Fatalf("unexpected explicit spec: %+v", spec)
	}

	if spec, enabled, err = adv7513.ParseHDMISpec("4", "400000000", "", "0"); err != nil || !enabled || spec.Bus != 4 || spec.ClockHz != 400_000_000 || spec.EnableAudio48k {
		t.Fatalf("bus 4 400MHz audio=0 got (%+v, %v, %v)", spec, enabled, err)
	}

	if _, err := adv7513.ValidateHDMISpec(adv7513.HDMISpec{Bus: 0, ClockHz: 500_000_000}); !errors.Is(err, adv7513.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig above 400MHz, got %v", err)
	}

	invalidCases := [][4]string{
		{"", "100000000", "", ""},
		{"", "", "0x39", ""},
		{"", "", "", "1"},
		{"-1", "", "", ""},
		{"5", "", "", ""},
		{"abc", "", "", ""},
		{"0", "1000000", "", ""},
		{"0", "400000001", "", ""},
		{"0", "notanumber", "", ""},
		{"0", "", "0", ""},
		{"0", "", "0x38", ""},
		{"0", "", "xyz", ""},
		{"0", "", "", "2"},
	}
	for _, tc := range invalidCases {
		if _, enabled, err := adv7513.ParseHDMISpec(tc[0], tc[1], tc[2], tc[3]); err == nil || enabled {
			t.Fatalf("expected error for %q, got enabled=%v err=%v", tc, enabled, err)
		}
	}
}

func TestBringUpMenu720p60EDIDAndAudioPolicy(t *testing.T) {
	ctx := context.Background()

	// Full HDMI + 48 kHz LPCM monitor EDID.
	edidMem := &edidMemSlave{}
	copy(edidMem.mem[:], makeSample256EDID())
	adv := newADVSimSlave(2, edidMem)
	bus, err := newLocalDWBus(adv, edidMem)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := dev.BringUpMenu720p60(ctx, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatalf("BringUpMenu720p60: %v", err)
	}
	if !summary.Connected || summary.ChipRevision != adv7513.ExpectedChipRevision || summary.Mode != "720p60" ||
		summary.VIC != adv7513.Vic720p60 || !summary.EDIDValid || summary.EDIDError != "" ||
		summary.MonitorName != "FES-HDMI" || summary.Manufacturer != "FES" || !summary.IsHDMI ||
		summary.PreferredMode != "1280x720@60Hz" || !summary.Supports720p60 || !summary.SupportsAudio48k ||
		!summary.AudioEnabled {
		t.Fatalf("unexpected HDMI BringUp summary: %+v", summary)
	}
	if adv.regs[adv7513.RegPacketEnable1] != adv7513.PacketsVideoAudio {
		t.Fatalf("PacketEnable1=%#x, want PacketsVideoAudio (%#x)", adv.regs[adv7513.RegPacketEnable1], adv7513.PacketsVideoAudio)
	}

	// DVI-only base EDID suppresses audio sample packets even when audio is requested.
	dviMem := &edidMemSlave{}
	copy(dviMem.mem[:], makeDVI128EDID())
	advDVI := newADVSimSlave(1, dviMem)
	busDVI, err := newLocalDWBus(advDVI, dviMem)
	if err != nil {
		t.Fatal(err)
	}
	devDVI, err := adv7513.New(busDVI, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	dviSummary, err := devDVI.BringUpMenu720p60(ctx, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatalf("DVI BringUpMenu720p60: %v", err)
	}
	if !dviSummary.EDIDValid || dviSummary.IsHDMI || dviSummary.SupportsAudio48k || dviSummary.AudioEnabled {
		t.Fatalf("expected DVI sink to keep audio muted: %+v", dviSummary)
	}
	if advDVI.regs[adv7513.RegPacketEnable1] != adv7513.PacketsVideoOnly {
		t.Fatalf("DVI PacketEnable1=%#x, want PacketsVideoOnly (%#x)", advDVI.regs[adv7513.RegPacketEnable1], adv7513.PacketsVideoOnly)
	}

	// Missing EDID slave NACK is non-fatal and records EDIDError.
	edidPlaceholder := &edidMemSlave{}
	advNoEDID := newADVSimSlave(1, edidPlaceholder)
	busNoEDID, err := newLocalDWBus(advNoEDID, edidPlaceholder)
	if err != nil {
		t.Fatal(err)
	}
	devNoEDID, err := adv7513.New(nackEDIDBus{Bus: busNoEDID}, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	noEDIDSummary, err := devNoEDID.BringUpMenu720p60(ctx, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatalf("NACK EDID should be non-fatal: %v", err)
	}
	if noEDIDSummary.EDIDValid || noEDIDSummary.EDIDError == "" || !noEDIDSummary.AudioEnabled {
		t.Fatalf("unexpected NACK EDID summary: %+v", noEDIDSummary)
	}

	// Wrong chip revision fails before writing init sequence.
	advBad := newADVSimSlave(1, edidMem)
	advBad.regs[adv7513.RegChipRevision] = 0x12
	busBad, err := newLocalDWBus(advBad, edidMem)
	if err != nil {
		t.Fatal(err)
	}
	devBad, err := adv7513.New(busBad, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devBad.BringUpMenu720p60(ctx, adv7513.BringUpConfig{}); err == nil || len(advBad.history) != 0 {
		t.Fatalf("expected wrong chip rev error with no writes, got err=%v writes=%d", err, len(advBad.history))
	}
}

func TestQuiescePreservesPowerBitsAndRejectsNilContext(t *testing.T) {
	adv := newADVSimSlave(1, nil)
	adv.regs[adv7513.RegPower] = adv7513.PowerUp
	bus, err := newLocalDWBus(adv, nil)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := dev.Quiesce(context.Background()); err != nil {
		t.Fatalf("Quiesce: %v", err)
	}
	if got := adv.regs[adv7513.RegPower]; got != adv7513.PowerUp|adv7513.PowerDown {
		t.Fatalf("RegPower after Quiesce = %#x, want %#x", got, adv7513.PowerUp|adv7513.PowerDown)
	}
	if err := dev.Quiesce(nil); !errors.Is(err, adv7513.ErrInvalidConfig) {
		t.Fatalf("Quiesce(nil) err=%v, want ErrInvalidConfig", err)
	}
}

func TestHDMIControllerHotplugAndQuiesce(t *testing.T) {
	ctx := context.Background()
	edidMem := &edidMemSlave{}
	copy(edidMem.mem[:], makeSample256EDID())
	adv := newADVSimSlave(1, edidMem)
	// Start unplugged (no HPD, no monitor sense, PLL unlocked).
	adv.regs[adv7513.RegStatus] = 0
	adv.regs[adv7513.RegPllStatus] = 0

	bus, err := newLocalDWBus(adv, edidMem)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := adv7513.NewHDMIController(dev, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatal(err)
	}

	s, err := ctrl.BringUp(ctx)
	if err != nil {
		t.Fatalf("BringUp: %v", err)
	}
	if s.Connected || s.Status.HPD || s.Status.PLLLocked {
		t.Fatalf("expected initially disconnected state, got %+v", s)
	}

	// Steady unplugged state does not reinitialize.
	s, reinit, err := ctrl.PollHotplug(ctx)
	if err != nil || reinit || s.Connected {
		t.Fatalf("unexpected steady-unplugged PollHotplug: summary=%+v reinit=%v err=%v", s, reinit, err)
	}

	// Monitor hotplug event asserts HPD + sense + PLL lock -> PollHotplug re-runs BringUp.
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusLinkReady
	adv.regs[adv7513.RegPllStatus] = adv7513.PllLocked
	adv.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 10 {
			_ = ctrl.Summary()
		}
	}()

	s, reinit, err = ctrl.PollHotplug(ctx)
	<-done
	if err != nil || !reinit || !s.Connected || !s.Status.PLLLocked {
		t.Fatalf("expected rising-edge hotplug reinit, got summary=%+v reinit=%v err=%v", s, reinit, err)
	}

	// Next poll sees stable link and does not re-init.
	s, reinit, err = ctrl.PollHotplug(ctx)
	if err != nil || reinit || !s.Connected {
		t.Fatalf("expected steady connected state after reinit, got summary=%+v reinit=%v err=%v", s, reinit, err)
	}

	if err := ctrl.Quiesce(ctx); err != nil {
		t.Fatalf("ctrl.Quiesce: %v", err)
	}
	q := ctrl.Summary()
	if q.Connected || q.Status.PoweredUp {
		t.Fatalf("expected cleared Connected and PoweredUp after Quiesce, got %+v", q)
	}
	_ = i2c.ErrNACK
}

func TestHDMIControllerMonitorSenseHotplugAndPolling(t *testing.T) {
	ctx := context.Background()
	edidMem := &edidMemSlave{}
	copy(edidMem.mem[:], makeSample256EDID())
	adv := newADVSimSlave(1, edidMem)
	// With Power2HpdAlwaysHigh, HPD + PLL lock can read true while MonitorSense is false.
	adv.regs[adv7513.RegStatus] = adv7513.StatusHPD
	adv.regs[adv7513.RegPllStatus] = adv7513.PllLocked

	bus, err := newLocalDWBus(adv, edidMem)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := adv7513.NewHDMIController(dev, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := ctrl.BringUp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Connected || !initial.Status.HPD || initial.Status.MonitorSense {
		t.Fatalf("unexpected initial forced-HPD disconnected state: %+v", initial)
	}

	var mu sync.Mutex
	var events []adv7513.DisplaySummary
	notified := make(chan struct{}, 1)
	stop := ctrl.StartPolling(ctx, 5*time.Millisecond, func(s adv7513.DisplaySummary, err error) {
		if err != nil {
			return
		}
		mu.Lock()
		events = append(events, s)
		mu.Unlock()
		select {
		case notified <- struct{}{}:
		default:
		}
	})
	defer stop()

	// Plugging a monitor raises MonitorSense while HPD was already forced high.
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusLinkReady
	adv.mu.Unlock()

	select {
	case <-notified:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for StartPolling MonitorSense hotplug callback")
	}
	stop()
	stop() // idempotent

	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 || !events[0].Connected || !events[0].Status.MonitorSense || !events[0].EDIDValid {
		t.Fatalf("expected MonitorSense hotplug reinit event, got %+v", events)
	}
}

type transientWriteFaultBus struct {
	i2c.Bus
	mu       sync.Mutex
	failNext bool
}

func (b *transientWriteFaultBus) WriteRegByte(ctx context.Context, addr, reg, val uint8) error {
	b.mu.Lock()
	fail := b.failNext
	b.failNext = false
	b.mu.Unlock()
	if fail {
		return i2c.ErrNACK
	}
	return b.Bus.WriteRegByte(ctx, addr, reg, val)
}

func TestHDMIControllerUnpluggedForcedHPDAndTransientRetry(t *testing.T) {
	ctx := context.Background()
	edidMem := &edidMemSlave{}
	copy(edidMem.mem[:], makeSample256EDID())
	adv := newADVSimSlave(1, edidMem)
	// Forced HPD high while MonitorSense and PLLLocked are false (no monitor plugged in).
	adv.regs[adv7513.RegStatus] = adv7513.StatusHPD
	adv.regs[adv7513.RegPllStatus] = 0

	rawBus, err := newLocalDWBus(adv, edidMem)
	if err != nil {
		t.Fatal(err)
	}
	bus := &transientWriteFaultBus{Bus: rawBus}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := adv7513.NewHDMIController(dev, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.BringUp(ctx); err != nil {
		t.Fatal(err)
	}

	// Unplugged polls with forced HPD and unlocked PLL must perform zero I2C writes.
	adv.mu.Lock()
	adv.history = nil
	adv.mu.Unlock()
	for range 3 {
		s, reinit, err := ctrl.PollHotplug(ctx)
		if err != nil || reinit || s.Connected {
			t.Fatalf("unexpected reinit while unplugged: summary=%+v reinit=%v err=%v", s, reinit, err)
		}
	}
	adv.mu.Lock()
	writes := len(adv.history)
	adv.mu.Unlock()
	if writes != 0 {
		t.Fatalf("expected 0 I2C writes when polling unplugged forced-HPD sink, got %d", writes)
	}

	// Sink connects with PLL already locked, but first reinit hits a transient I2C NACK.
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusLinkReady
	adv.regs[adv7513.RegPllStatus] = adv7513.PllLocked
	adv.mu.Unlock()
	bus.mu.Lock()
	bus.failNext = true
	bus.mu.Unlock()

	if _, reinit, err := ctrl.PollHotplug(ctx); !errors.Is(err, i2c.ErrNACK) || reinit {
		t.Fatalf("expected transient NACK error without reinit success, got reinit=%v err=%v", reinit, err)
	}

	// Next poll must still retry because pendingReinit preserved the hotplug edge.
	s, reinit, err := ctrl.PollHotplug(ctx)
	if err != nil || !reinit || !s.Connected || !s.EDIDValid {
		t.Fatalf("expected preserved edge retry to succeed, got summary=%+v reinit=%v err=%v", s, reinit, err)
	}

	// Steady connected poll should not reinit again.
	if _, reinit, err := ctrl.PollHotplug(ctx); err != nil || reinit {
		t.Fatalf("expected steady state after retry, got reinit=%v err=%v", reinit, err)
	}

	// A failed edge followed by unplugging clears pendingReinit cleanly.
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusHPD
	adv.mu.Unlock()
	if _, reinit, err := ctrl.PollHotplug(ctx); err != nil || reinit {
		t.Fatalf("unplug poll got reinit=%v err=%v", reinit, err)
	}
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusLinkReady
	adv.mu.Unlock()
	bus.mu.Lock()
	bus.failNext = true
	bus.mu.Unlock()
	if _, _, err := ctrl.PollHotplug(ctx); err == nil {
		t.Fatal("expected injected NACK")
	}
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusHPD
	adv.regs[adv7513.RegPllStatus] = 0
	adv.history = nil
	adv.mu.Unlock()
	if s, reinit, err := ctrl.PollHotplug(ctx); err != nil || reinit || s.Connected {
		t.Fatalf("expected unplug to cancel pending retry, got summary=%+v reinit=%v err=%v", s, reinit, err)
	}
}

type slowUnreadyEDIDBus struct{ i2c.Bus }

func (b slowUnreadyEDIDBus) ReadRegByte(ctx context.Context, addr, reg uint8) (uint8, error) {
	if reg == adv7513.RegInt0 {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	return b.Bus.ReadRegByte(ctx, addr, reg)
}

func TestBringUpAndPollHotplugSurviveSlowUnreadyEDIDTimeout(t *testing.T) {
	adv := newADVSimSlave(100_000, nil)
	adv.regs[adv7513.RegStatus] = adv7513.StatusHPD
	adv.regs[adv7513.RegPllStatus] = adv7513.PllLocked
	rawBus, err := newLocalDWBus(adv, nil)
	if err != nil {
		t.Fatal(err)
	}
	bus := slowUnreadyEDIDBus{Bus: rawBus}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dev.BringUpMenu720p60(context.Background(), adv7513.BringUpConfig{EDIDTimeout: -time.Millisecond}); !errors.Is(err, adv7513.ErrInvalidConfig) {
		t.Fatalf("negative EDIDTimeout BringUp err=%v, want %v", err, adv7513.ErrInvalidConfig)
	}
	if _, err := adv7513.NewHDMIController(dev, adv7513.BringUpConfig{EDIDTimeout: -time.Millisecond}); !errors.Is(err, adv7513.ErrInvalidConfig) {
		t.Fatalf("negative EDIDTimeout NewHDMIController err=%v, want %v", err, adv7513.ErrInvalidConfig)
	}

	ctrl, err := adv7513.NewHDMIController(dev, adv7513.BringUpConfig{EnableAudio48k: true})
	if err != nil {
		t.Fatal(err)
	}

	// BringUp has a 250ms parent deadline while unready RegInt0 polls take ~20s without a cap.
	bringUpCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	summary, err := ctrl.BringUp(bringUpCtx)
	if err != nil {
		t.Fatalf("BringUp failed on bounded EDID timeout: %v (ctx err=%v)", err, bringUpCtx.Err())
	}
	if bringUpCtx.Err() != nil {
		t.Fatalf("parent bring-up context expired unexpectedly: %v", bringUpCtx.Err())
	}
	if summary.EDIDValid || !strings.Contains(summary.EDIDError, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected non-fatal deadline EDIDError, got %+v", summary)
	}
	if !summary.AudioEnabled || summary.ChipRevision != adv7513.ExpectedChipRevision {
		t.Fatalf("expected audio + chip rev after bounded EDID probe, got %+v", summary)
	}

	// MonitorSense rising edge should succeed once and NOT leave pendingReinit retrying.
	adv.mu.Lock()
	adv.regs[adv7513.RegStatus] = adv7513.StatusLinkReady
	adv.regs[adv7513.RegPllStatus] = adv7513.PllLocked
	adv.mu.Unlock()

	pollCtx, pollCancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer pollCancel()
	s, reinit, err := ctrl.PollHotplug(pollCtx)
	if err != nil || !reinit || !s.Connected || pollCtx.Err() != nil {
		t.Fatalf("hotplug reinit got summary=%+v reinit=%v err=%v ctxErr=%v", s, reinit, err, pollCtx.Err())
	}
	if !strings.Contains(s.EDIDError, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected EDIDError recorded on hotplug reinit, got %+v", s)
	}

	if _, reinit, err := ctrl.PollHotplug(pollCtx); err != nil || reinit {
		t.Fatalf("expected pendingReinit cleared after successful reinit, got reinit=%v err=%v", reinit, err)
	}

	// Explicit parent cancellation during EDID probing must still fail promptly.
	parentCtx, parentCancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(30*time.Millisecond, parentCancel)
	defer timer.Stop()
	if _, err := dev.BringUpMenu720p60(parentCtx, adv7513.BringUpConfig{EDIDTimeout: 500 * time.Millisecond}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected parent context.Canceled, got %v", err)
	}
}
