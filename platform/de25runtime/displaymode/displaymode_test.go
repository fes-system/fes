// SPDX-License-Identifier: GPL-3.0-or-later
package displaymode

import (
	"errors"
	"testing"
	"time"
)

type fakeBackend struct {
	modeWord       uint32
	writes         []uint32
	edid           []byte
	emulateTagHide bool
}

func (f *fakeBackend) ReadModeWord() (uint32, error) { return f.modeWord, nil }
func (f *fakeBackend) WriteModeCommand(cmd uint32) error {
	f.writes = append(f.writes, cmd)
	if f.emulateTagHide {
		raw := cmd &^ StatusMode1080pSupported
		if raw == CommandMode720p60 || raw == CommandMode720p50 {
			if cmd&StatusMode1080pSupported != 0 {
				f.modeWord |= StatusMode1080pSupported
			} else {
				f.modeWord &^= StatusMode1080pSupported
			}
		} else if raw == CommandMode1080p60 || raw == CommandMode1080p50 {
			f.modeWord |= StatusMode1080pSupported
		}
	}
	return nil
}
func (f *fakeBackend) ReadEDID() ([]byte, error) { return f.edid, nil }

func makeTestEDID(vics ...byte) []byte {
	raw := make([]byte, 256)
	copy(raw[:8], []byte{0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00})
	raw[18], raw[19] = 1, 4
	raw[126] = 1
	var sum byte
	for i := 0; i < 127; i++ {
		sum += raw[i]
	}
	raw[127] = -sum

	ext := raw[128:]
	ext[0] = 0x02
	ext[1] = 0x03
	ext[2] = byte(4 + 1 + len(vics))
	ext[3] = 0x40
	ext[4] = (2 << 5) | byte(len(vics))
	copy(ext[5:], vics)
	sum = 0
	for i := 0; i < 127; i++ {
		sum += ext[i]
	}
	ext[127] = -sum
	return raw
}

func Test1080pSwitchConfirmAnd15sRevert(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	fb := &fakeBackend{
		modeWord: StatusModeSupported | StatusEDIDSupported | StatusMode1080pSupported,
		edid:     makeTestEDID(4, 16, 31),
	}
	c := NewController(fb, func() time.Time { return now }, DefaultRevertTimeout)

	// Switch to 1080p60 with EDID advertising VIC 16.
	st, err := c.RequestSwitch(Mode1080p60)
	if err != nil {
		t.Fatalf("RequestSwitch(1080p60): %v", err)
	}
	if !st.TrialPending || st.Active != Mode1080p60 || st.Confirmed != Mode720p60 {
		t.Fatalf("unexpected trial state: %+v", st)
	}
	if !st.EDIDKnown || !st.EDIDSupported {
		t.Fatalf("expected EDID VIC 16 supported: %+v", st)
	}

	// Before 15 s: stays in trial.
	now = now.Add(14 * time.Second)
	if _, rev, err := c.Tick(); err != nil || rev {
		t.Fatalf("premature revert at 14s: rev=%v err=%v", rev, err)
	}

	// At 15 s: auto-reverts to 720p60.
	now = now.Add(1 * time.Second)
	st, rev, err := c.Tick()
	if err != nil || !rev || st.Active != Mode720p60 || st.TrialPending {
		t.Fatalf("expected revert at 15s: rev=%v err=%v st=%+v", rev, err, st)
	}
	if got := fb.writes[len(fb.writes)-1]; got != CommandMode720p60|StatusMode1080pSupported {
		t.Fatalf("revert command=%#x want %#x", got, CommandMode720p60|StatusMode1080pSupported)
	}

	// Try 1080p50 and confirm before timeout.
	if _, err := c.RequestSwitch(Mode1080p50); err != nil {
		t.Fatalf("RequestSwitch(1080p50): %v", err)
	}
	now = now.Add(3 * time.Second)
	st = c.Confirm()
	if st.TrialPending || st.Confirmed != Mode1080p50 || st.Active != Mode1080p50 {
		t.Fatalf("unexpected confirmed state: %+v", st)
	}
	now = now.Add(30 * time.Second)
	if _, rev, err := c.Tick(); err != nil || rev {
		t.Fatalf("confirmed mode reverted: rev=%v err=%v", rev, err)
	}
}

func Test720pSwitchAndRevertPreserve1080pCapabilityTag(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	fb := &fakeBackend{
		modeWord:       StatusModeSupported | StatusEDIDSupported | StatusMode1080pSupported,
		edid:           makeTestEDID(4, 19, 16, 31),
		emulateTagHide: true,
	}
	c := NewController(fb, func() time.Time { return now }, DefaultRevertTimeout)

	// Normal 720p50 switch preserves the 1080p capability tag so a later 1080p60 request succeeds.
	if _, err := c.RequestSwitch(Mode720p50); err != nil {
		t.Fatalf("RequestSwitch(720p50): %v", err)
	}
	if got := fb.writes[len(fb.writes)-1]; got != CommandMode720p50|StatusMode1080pSupported {
		t.Fatalf("720p50 cmd=%#x want %#x", got, CommandMode720p50|StatusMode1080pSupported)
	}
	if _, err := c.RequestSwitch(Mode1080p60); err != nil {
		t.Fatalf("RequestSwitch(1080p60) after 720p50: %v", err)
	}

	// Auto-revert to confirmed 720p60 also preserves the tag so another 1080p switch succeeds.
	now = now.Add(DefaultRevertTimeout)
	if _, rev, err := c.Tick(); err != nil || !rev {
		t.Fatalf("expected revert: rev=%v err=%v", rev, err)
	}
	if got := fb.writes[len(fb.writes)-1]; got != CommandMode720p60|StatusMode1080pSupported {
		t.Fatalf("revert 720p60 cmd=%#x want %#x", got, CommandMode720p60|StatusMode1080pSupported)
	}
	if _, err := c.RequestSwitch(Mode1080p50); err != nil {
		t.Fatalf("RequestSwitch(1080p50) after revert: %v", err)
	}

	// Explicit switch back to 720p60 preserves the tag too.
	if _, err := c.RequestSwitch(Mode720p60); err != nil {
		t.Fatalf("RequestSwitch(720p60): %v", err)
	}
	if got := fb.writes[len(fb.writes)-1]; got != CommandMode720p60|StatusMode1080pSupported {
		t.Fatalf("explicit 720p60 cmd=%#x want %#x", got, CommandMode720p60|StatusMode1080pSupported)
	}
	if _, err := c.RequestSwitch(Mode1080p60); err != nil {
		t.Fatalf("RequestSwitch(1080p60) after explicit 720p60: %v", err)
	}

	// On a 720p-only endpoint, 720p commands remain untagged.
	fb720 := &fakeBackend{modeWord: StatusModeSupported}
	c720 := NewController(fb720, func() time.Time { return now }, DefaultRevertTimeout)
	if _, err := c720.RequestSwitch(Mode720p50); err != nil {
		t.Fatalf("RequestSwitch(720p50 on 720p-only): %v", err)
	}
	if got := fb720.writes[0]; got != CommandMode720p50 {
		t.Fatalf("720p-only cmd=%#x want bare %#x", got, CommandMode720p50)
	}
}

func Test1080pRefusedOn720pOnlyScanout(t *testing.T) {
	fb := &fakeBackend{modeWord: StatusModeSupported | StatusEDIDSupported}
	c := NewController(fb, time.Now, DefaultRevertTimeout)
	if _, err := c.RequestSwitch(Mode1080p60); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	if len(fb.writes) != 0 {
		t.Fatalf("wrote command to unsupported endpoint: %v", fb.writes)
	}
}

func TestEDIDMissingAllowsTrialWithRevert(t *testing.T) {
	fb := &fakeBackend{modeWord: StatusModeSupported | StatusMode1080pSupported}
	c := NewController(fb, time.Now, DefaultRevertTimeout)
	st, err := c.RequestSwitch(Mode1080p60)
	if err != nil {
		t.Fatalf("RequestSwitch with missing EDID: %v", err)
	}
	if st.EDIDKnown || st.EDIDSupported || !st.TrialPending {
		t.Fatalf("unexpected state: %+v", st)
	}
	st, err = c.RevertNow()
	if err != nil || st.TrialPending || st.Active != Mode720p60 {
		t.Fatalf("RevertNow() = %+v, err=%v", st, err)
	}
	if !Mode1080p60.Valid() || !Mode1080p60.Is1080p() || Mode1080p60.Hz() != 60 || Mode1080p60.String() != "1080p60" {
		t.Fatalf("unexpected Mode1080p60 helpers")
	}
	if Mode(99).Valid() || Mode(99).Is1080p() || Mode(99).Hz() != 0 || Mode(99).String() != "Mode(99)" {
		t.Fatalf("unexpected invalid Mode(99) helpers")
	}
}
