package bridge

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type timedTestSink struct {
	testSink
	muTap  sync.Mutex
	taps   []protocol.InputFrame
	tapErr error
}

func (s *timedTestSink) Tap(_ context.Context, f protocol.InputFrame) error {
	s.muTap.Lock()
	defer s.muTap.Unlock()
	s.taps = append(s.taps, f)
	return s.tapErr
}
func (s *timedTestSink) countTap() int { s.muTap.Lock(); defer s.muTap.Unlock(); return len(s.taps) }

func tapProbe(t *testing.T, c io.Writer, r io.Reader) protocol.InputFrame {
	t.Helper()
	f := protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagTapProbe, Session: 9}, ClientMonoNS: 100}
	if err := WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got.Header.Type != protocol.InputTypeReceipt || got.ClientMonoNS != 100 {
		t.Fatalf("bad probe: %+v", got)
	}
	return got
}
func validTap() protocol.InputFrame {
	return protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypeTap, Session: 9}, Seq: 1, ClientMonoNS: 101, ServerMonoNS: 7, Action: 1, Code: 0x1004, Value: protocol.InputTapHoldMS}
}

func TestTapProbeAndReceiptUseActualBridge(t *testing.T) {
	sink := &timedTestSink{}
	c, r := receiptFixture(t, sink)
	if got := tapProbe(t, c, r); got.Header.Flags != protocol.InputFlagTapSupported {
		t.Fatalf("unsupported: %+v", got)
	}
	f := validTap()
	if err := WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got.Header.Type != protocol.InputTypeReceipt || got.Header.Flags != 0 || got.Seq != f.Seq || got.ClientMonoNS != f.ClientMonoNS || sink.countTap() != 1 {
		t.Fatalf("tap receipt %+v taps=%d", got, sink.countTap())
	}
	// Tap requests are transient: replay of the same sequence must not
	// reapply a key, even though ordinary held-state frames are idempotent.
	if err := WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("duplicate tap did not close stream")
	}
	if sink.countTap() != 1 {
		t.Fatal("duplicate tap applied")
	}
}

func TestTapProbeWithoutSinkCapabilityDoesNotDispatch(t *testing.T) {
	sink := &testSink{}
	c, r := receiptFixture(t, sink)
	if got := tapProbe(t, c, r); got.Header.Flags != 0 {
		t.Fatalf("capability advertised: %+v", got)
	}
	if err := WriteFrame(c, validTap()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("unnegotiated tap did not close stream")
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.events) != 0 {
		t.Fatalf("unnegotiated tap dispatched: %+v", sink.events)
	}
}

func TestChordProbeDoesNotSendInputToTapOnlySink(t *testing.T) {
	sink := &timedTestSink{}
	c, r := receiptFixture(t, sink)
	f := protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagTapChordProbe, Session: 9}, ClientMonoNS: 100}
	if err := WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err != nil || got.Header.Type != protocol.InputTypeReceipt || got.Header.Flags != 0 {
		t.Fatalf("chord capability reply %+v: %v", got, err)
	}
	f = validTap()
	f.Header.Type = protocol.InputTypeTapChord
	f.Reserved = 2
	if err := WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("unnegotiated chord did not close stream")
	}
	if sink.countTap() != 0 {
		t.Fatal("chord dispatched without capability")
	}
}

func TestTapRefusedKeepsStreamOpenAndFatalErrorCloses(t *testing.T) {
	sink := &timedTestSink{tapErr: ErrTapRefused}
	c, r := receiptFixture(t, sink)
	if got := tapProbe(t, c, r); got.Header.Flags != protocol.InputFlagTapSupported {
		t.Fatalf("unsupported: %+v", got)
	}
	f := validTap()
	if err := WriteFrame(c, f); err != nil {
		t.Fatal(err)
	}
	got, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got.Header.Type != protocol.InputTypeReceipt || got.Header.Flags != protocol.InputFlagReceiptRefused || got.Seq != f.Seq {
		t.Fatalf("refused receipt = %+v", got)
	}
	// Stream stays open: next tap succeeds on the same connection.
	sink.muTap.Lock()
	sink.tapErr = nil
	sink.muTap.Unlock()
	f2 := validTap()
	f2.Seq = 2
	f2.ClientMonoNS = 102
	if err := WriteFrame(c, f2); err != nil {
		t.Fatal(err)
	}
	got2, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err != nil {
		t.Fatalf("stream closed after pre-post refusal: %v", err)
	}
	if got2.Header.Type != protocol.InputTypeReceipt || got2.Header.Flags != 0 || got2.Seq != f2.Seq {
		t.Fatalf("accepted receipt after refusal = %+v", got2)
	}
	// Non-refused failure sends InputFlagReceiptRejected and closes the stream.
	sink.muTap.Lock()
	sink.tapErr = errors.New("partial post failure")
	sink.muTap.Unlock()
	f3 := validTap()
	f3.Seq = 3
	f3.ClientMonoNS = 103
	if err := WriteFrame(c, f3); err != nil {
		t.Fatal(err)
	}
	got3, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got3.Header.Type != protocol.InputTypeReceipt || got3.Header.Flags != protocol.InputFlagReceiptRejected || got3.Seq != f3.Seq {
		t.Fatalf("fatal receipt = %+v", got3)
	}
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("fatal tap did not close stream")
	}
}

func TestTapRefusedAfterCancelStillClosesStream(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	sink := &blockingRefusedTapSink{started: started, release: release}
	token := []byte("0123456789abcdef")
	s, err := New(Config{Addr: "127.0.0.1:0", Token: token, Session: 9, Core: "snes", HeartbeatTimeout: time.Second}, sink)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.ListenAndServe(ctx) }()
	<-s.Ready()
	t.Cleanup(func() { cancel(); _ = s.Close(); <-done })
	c, err := net.Dial("tcp", s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = fmt.Fprintf(c, `{"version":1,"session":9,"core":"snes","proof":"%s"}`+"\n", hex.EncodeToString(token)); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	if line, err := r.ReadString('\n'); err != nil || line != "{\"ok\":true}\n" {
		t.Fatalf("welcome = %q, %v", line, err)
	}
	if got := tapProbe(t, c, r); got.Header.Flags != protocol.InputFlagTapSupported {
		t.Fatalf("unsupported: %+v", got)
	}
	if err := WriteFrame(c, validTap()); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	close(release)
	got, err := protocol.DecodeInputFrame(r, MaxFrameBytes)
	if err == nil && got.Header.Flags == protocol.InputFlagReceiptRefused {
		t.Fatalf("canceled context sent refused receipt: %+v", got)
	}
}

type blockingRefusedTapSink struct {
	testSink
	started chan struct{}
	release chan struct{}
}

func (s *blockingRefusedTapSink) Tap(_ context.Context, _ protocol.InputFrame) error {
	close(s.started)
	<-s.release
	return ErrTapRefused
}
