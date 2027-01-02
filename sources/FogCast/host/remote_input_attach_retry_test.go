// SPDX-License-Identifier: GPL-3.0-or-later

package host

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type countingStreamBridge struct {
	ready     chan struct{}
	failCount int
	dials     int
	failErr   error
}

func (b *countingStreamBridge) Endpoint() string       { return "127.0.0.1:0" }
func (b *countingStreamBridge) Ready() <-chan struct{} { return b.ready }
func (b *countingStreamBridge) Stop(context.Context) error {
	return nil
}

func (b *countingStreamBridge) Dial(context.Context) (net.Conn, error) {
	b.dials++
	if b.dials <= b.failCount {
		return nil, b.failErr
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		buf := make([]byte, 512)
		_, _ = server.Read(buf)
		_, _ = server.Write([]byte(`{"ok":true}` + "\n"))
		_, _ = server.Read(buf)
	}()
	return client, nil
}

func TestConnectInitialLockedRetriesTransientNoStream(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	b := &countingStreamBridge{
		ready:     ready,
		failCount: 2,
		failErr:   ErrRemoteInputNoStream,
	}
	r := &RemoteInput{bridge: b, now: time.Now, dial: time.Second, grace: time.Second}
	if err := r.connectInitialLocked(context.Background()); err != nil {
		t.Fatalf("connectInitialLocked failed: %v", err)
	}
	if b.dials != 3 {
		t.Fatalf("dials = %d, want 3", b.dials)
	}
	r.closeConnLocked()
}

func TestConnectInitialLockedDoesNotRetryLeaseRefusal(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	b := &countingStreamBridge{
		ready:     ready,
		failCount: 10,
		failErr:   &protocol.APIError{Code: protocol.CodeKitLeaseDenied, Message: "denied"},
	}
	r := &RemoteInput{bridge: b, now: time.Now, dial: time.Second, grace: time.Second}
	err := r.connectInitialLocked(context.Background())
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeKitLeaseDenied || b.dials != 1 {
		t.Fatalf("err=%v dials=%d, want single lease refusal", err, b.dials)
	}
}

func TestConnectInitialLockedStopsAfterMaxAttempts(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	b := &countingStreamBridge{
		ready:     ready,
		failCount: 10,
		failErr:   ErrRemoteInputNoStream,
	}
	r := &RemoteInput{bridge: b, now: time.Now, dial: time.Second, grace: time.Second}
	if err := r.connectInitialLocked(context.Background()); !errors.Is(err, ErrRemoteInputNoStream) {
		t.Fatalf("err = %v, want ErrRemoteInputNoStream", err)
	}
	if b.dials != 4 {
		t.Fatalf("dials = %d, want 4", b.dials)
	}
}
