package protocol

import (
	"bytes"
	"testing"
)

func TestRemoteInputRoundTripAndBounds(t *testing.T) {
	frame := InputFrame{Header: InputHeader{Type: InputTypeInput, Session: 42}, Seq: 7, Player: 1, Device: 1, Kind: 1, Action: 1, Code: 104, Value: -3}
	wire, err := EncodeInputFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeInputFrame(bytes.NewReader(wire), 1024)
	if err != nil {
		t.Fatal(err)
	}
	if got != frame {
		t.Fatalf("got %#v want %#v", got, frame)
	}
	if _, err := DecodeInputFrame(bytes.NewReader(wire), uint32(len(wire)-5)); err == nil {
		t.Fatal("oversize frame accepted")
	}
}

func TestRemoteInputControlFrameRoundTrip(t *testing.T) {
	frame := InputFrame{Header: InputHeader{Type: InputTypePing, Session: 42}, Seq: 8}
	wire, err := EncodeInputFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeInputFrame(bytes.NewReader(wire), 1024)
	if err != nil || got != frame {
		t.Fatalf("got %#v err=%v", got, err)
	}
}

func TestRemoteInputCarriesExplicitGamepadCCode(t *testing.T) {
	if InputCodeButtonC != 108 {
		t.Fatalf("C code = %d, want 108", InputCodeButtonC)
	}
	frame := InputFrame{
		Header: InputHeader{Type: InputTypeInput, Session: 42},
		Seq:    9,
		Device: 1,
		Kind:   1,
		Action: 1,
		Code:   InputCodeButtonC,
	}
	wire, err := EncodeInputFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeInputFrame(bytes.NewReader(wire), 1024)
	if err != nil {
		t.Fatal(err)
	}
	if got.Code != 108 {
		t.Fatalf("decoded C code = %d, want 108", got.Code)
	}
}

func TestRemoteInputRejectsHeaderAndValues(t *testing.T) {
	frame := InputFrame{Header: InputHeader{Type: InputTypeInput, Session: 1}, Seq: 1, Device: 9}
	if _, err := EncodeInputFrame(frame); err == nil {
		t.Fatal("invalid device accepted")
	}
	wire, err := EncodeInputFrame(InputFrame{Header: InputHeader{Type: InputTypeInput, Session: 1}, Seq: 1, Device: 0, Kind: 0, Action: 1, Code: 1})
	if err != nil {
		t.Fatal(err)
	}
	wire[0] = 'X'
	if _, err := DecodeInputFrame(bytes.NewReader(wire), 1024); err == nil {
		t.Fatal("bad magic accepted")
	}
}

func TestSequenceTrackerRejectsStaleAndAcceptsDuplicateIdempotently(t *testing.T) {
	var tracker SequenceTracker
	if !tracker.Accept(10) {
		t.Fatal("first sequence rejected")
	}
	if !tracker.Accept(10) {
		t.Fatal("duplicate should be idempotent")
	}
	if tracker.Accept(9) {
		t.Fatal("stale sequence accepted")
	}
	if !tracker.Accept(11) {
		t.Fatal("next sequence rejected")
	}
}

func TestSessionGuardRejectsWrongTokenSessionAndVersion(t *testing.T) {
	guard := SessionGuard{Version: InputVersion, Session: 9, Token: []byte("secret")}
	for name, got := range map[string]SessionHello{
		"version": {Version: 2, Session: 9, Token: []byte("secret")},
		"session": {Version: InputVersion, Session: 8, Token: []byte("secret")},
		"token":   {Version: InputVersion, Session: 9, Token: []byte("wrong")},
	} {
		t.Run(name, func(t *testing.T) {
			if err := guard.Validate(got); err == nil {
				t.Fatal("invalid hello accepted")
			}
		})
	}
}

func TestStateRecoverySnapshot(t *testing.T) {
	r := NewInputState()
	if err := r.Apply(InputFrame{Header: InputHeader{Type: InputTypeInput, Session: 1}, Seq: 1, Device: 0, Kind: 0, Action: 1, Code: 1}); err != nil {
		t.Fatal(err)
	}
	if !r.Pressed(1) {
		t.Fatal("press missing")
	}
	r.ApplySnapshot(StateSnapshot{Pressed: []uint16{2}})
	if r.Pressed(1) || !r.Pressed(2) {
		t.Fatal("snapshot not authoritative")
	}
}

func TestInputReceiptControlFrames(t *testing.T) {
	valid := []InputFrame{
		{Header: InputHeader{Type: InputTypePing, Flags: InputFlagReceiptRequested, Session: 42}, Seq: 7, ClientMonoNS: 99},
		{Header: InputHeader{Type: InputTypeReceipt, Session: 42}, Seq: 7, ClientMonoNS: 99, ServerMonoNS: 100},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: InputFlagReceiptRejected, Session: 42}, Seq: 7, ClientMonoNS: 99, ServerMonoNS: 100},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: InputFlagReceiptRefused, Session: 42}, Seq: 7, ClientMonoNS: 99, ServerMonoNS: 100},
		{Header: InputHeader{Type: InputTypePing, Flags: InputFlagTapProbe, Session: 42}, Seq: 7, ClientMonoNS: 99},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: InputFlagTapSupported, Session: 42}, Seq: 7, ClientMonoNS: 99, ServerMonoNS: 100},
		{Header: InputHeader{Type: InputTypeTap, Session: 42}, Seq: 8, ClientMonoNS: 99, ServerMonoNS: 9, Action: 1, Code: 0x1004, Value: InputTapHoldMS},
		{Header: InputHeader{Type: InputTypePing, Flags: InputFlagTapChordProbe, Session: 42}, Seq: 7, ClientMonoNS: 99},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: InputFlagTapChordSupported, Session: 42}, Seq: 7, ClientMonoNS: 99, ServerMonoNS: 100},
		{Header: InputHeader{Type: InputTypeTapChord, Session: 42}, Seq: 8, ClientMonoNS: 99, ServerMonoNS: 9, Action: 1, Code: 0x1004, Reserved: 2, Value: InputTapHoldMS},
	}
	for _, frame := range valid {
		wire, err := EncodeInputFrame(frame)
		if err != nil {
			t.Fatalf("encode %+v: %v", frame, err)
		}
		got, err := DecodeInputFrame(bytes.NewReader(wire), 1024)
		if err != nil || got != frame {
			t.Fatalf("roundtrip %+v = %+v, %v", frame, got, err)
		}
	}
	invalid := []InputFrame{
		{Header: InputHeader{Type: InputTypePing, Flags: 8, Session: 42}},
		{Header: InputHeader{Type: InputTypeInput, Flags: 1, Session: 42}},
		{Header: InputHeader{Type: InputTypePong, Flags: 1, Session: 42}, ServerMonoNS: 1},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: 16, Session: 42}, ServerMonoNS: 1},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: InputFlagReceiptRefused | InputFlagReceiptRejected, Session: 42}, ServerMonoNS: 1},
		{Header: InputHeader{Type: InputTypeReceipt, Flags: InputFlagReceiptRefused | InputFlagTapSupported, Session: 42}, ServerMonoNS: 1},
		{Header: InputHeader{Type: InputTypeTapChord, Session: 42}, Seq: 1, ServerMonoNS: 1, Action: 1, Code: 0x1004, Value: InputTapHoldMS},
		{Header: InputHeader{Type: InputTypeTapChord, Session: 42}, Seq: 1, ServerMonoNS: 1, Action: 1, Code: 0x1004, Reserved: 256, Value: InputTapHoldMS},
		{Header: InputHeader{Type: InputTypeTap, Session: 42}, Seq: 1, ServerMonoNS: 1, Action: 1, Code: 0x1004, Value: 1000},
		{Header: InputHeader{Type: InputTypeTap, Session: 42}, Seq: 1, Action: 1, Code: 0x1004, Value: InputTapHoldMS},
		{Header: InputHeader{Type: InputTypeReceipt, Session: 42}},
		{Header: InputHeader{Type: InputTypeReceipt, Session: 42}, ServerMonoNS: 1, Value: 1},
	}
	for _, frame := range invalid {
		if _, err := EncodeInputFrame(frame); err == nil {
			t.Fatalf("accepted invalid frame %+v", frame)
		}
	}
}
