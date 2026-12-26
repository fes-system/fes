// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/audiotap"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

var _ AudioStreamController = (*audiotap.Tap)(nil)

type fakeAudioStreamCtrl struct {
	mu       sync.Mutex
	seq      uint32
	firstSeq uint32
	monoNS   uint64
	zeroTS   bool
	hold     chan struct{}
	started  atomic.Int32
}

func (f *fakeAudioStreamCtrl) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	if f.hold != nil && afterSeq != 0 {
		f.started.Add(1)
		select {
		case <-f.hold:
		case <-ctx.Done():
			return protocol.CapturedAudio{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: ctx.Err().Error()}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// A closed stream's handler can still be capturing when the next stream
	// starts, so each stream counts on its own from f.seq.
	seq := afterSeq + 1
	if afterSeq == 0 {
		seq = max(f.seq, 1)
	}
	first := f.firstSeq
	if first == 0 {
		first = seq
	}
	pcm := bytes.Repeat([]byte{0x01, 0x00, 0xff, 0x7f}, 4)
	ts := f.monoNS
	if ts == 0 && !f.zeroTS {
		ts = 987654
	}
	return protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:        "fpga_fifo",
			SampleRate:    48000,
			Channels:      2,
			SampleFormat:  "s16le",
			Frames:        4,
			ByteCount:     uint32(len(pcm)),
			FirstSequence: first,
			Sequence:      seq,
			MonotonicNS:   ts,
		},
		Data: pcm,
	}, nil
}

func TestAudioStreamHTTPFormatsAuthNoKitLeaseAndConcurrency(t *testing.T) {
	ctrl := &fakeAudioStreamCtrl{}
	leaseMgr := NewKitLeaseManager(KitLeaseManagerConfig{BootID: "boot-test"})
	if _, err := leaseMgr.Claim(kitlease.ClaimRequest{
		RequestID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Owner:     "other-client",
		Purpose:   "exclusive test",
	}); err != nil {
		t.Fatalf("claim kit lease: %v", err)
	}
	base := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	handler := newAudioStreamMux(base, ctrl, "secret-token", false)
	handler = newKitControlMux(handler, NewStateController(StateControllerConfig{Board: "de25-nano"}), leaseMgr, nil, nil, false, "secret-token", false)

	// Unauthenticated rejected.
	wUnauth := httptest.NewRecorder()
	handler.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/v1/audio/stream", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", wUnauth.Code)
	}

	// Bad format rejected.
	reqBad := httptest.NewRequest(http.MethodGet, "/v1/audio/stream?format=flac", nil)
	reqBad.Header.Set("Authorization", "Bearer secret-token")
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", wBad.Code)
	}

	// Non-GET rejected.
	reqPost := httptest.NewRequest(http.MethodPost, "/v1/audio/stream", nil)
	reqPost.Header.Set("Authorization", "Bearer secret-token")
	wPost := httptest.NewRecorder()
	handler.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", wPost.Code)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()

	// PCM, raw, and WAV succeed even while another owner holds the kit lease.
	for _, tc := range []struct {
		format string
		wantCT string
		prefix []byte
	}{
		{"pcm", "audio/L16; rate=48000; channels=2", []byte{0x01, 0x00, 0xff, 0x7f}},
		{"raw", "audio/L16; rate=48000; channels=2", []byte{0x01, 0x00, 0xff, 0x7f}},
		{"wav", "audio/wav", []byte("RIFF")},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/audio/stream?format="+tc.format, nil)
		req.Header.Set("Authorization", "Bearer secret-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("%s request failed: %v", tc.format, err)
		}
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != tc.wantCT {
			cancel()
			resp.Body.Close()
			t.Fatalf("%s unexpected status=%d ct=%q", tc.format, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		buf := make([]byte, len(tc.prefix))
		_, err = io.ReadFull(resp.Body, buf)
		cancel()
		resp.Body.Close()
		if err != nil || !bytes.Equal(buf, tc.prefix) {
			t.Fatalf("%s prefix mismatch: got=%x want=%x err=%v", tc.format, buf, tc.prefix, err)
		}
	}

	// FESA carries capture-time monotonic MonoNS and FirstSequence.
	ctrl.mu.Lock()
	ctrl.firstSeq = 4
	ctrl.seq = 7
	ctrl.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/audio/stream?format=fesa", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("fesa request failed: %v", err)
	}
	var hdrBuf [protocol.RawAudioStreamHeaderBytes]byte
	_, err = io.ReadFull(resp.Body, hdrBuf[:])
	cancel()
	resp.Body.Close()
	if err != nil {
		t.Fatalf("fesa header read failed: %v", err)
	}
	hdr, err := protocol.DecodeRawAudioStreamHeader(hdrBuf)
	if err != nil || hdr.SampleRate != 48000 || hdr.Channels != 2 || hdr.MonoNS != 987654 ||
		hdr.PayloadBytes != 16 || hdr.FirstSequence != 4 || hdr.Sequence != 7 {
		t.Fatalf("unexpected fesa header: %+v err=%v", hdr, err)
	}
	ctrl.mu.Lock()
	ctrl.firstSeq = 0
	ctrl.mu.Unlock()

	// Zero Meta.MonotonicNS falls back to monotonic clock.
	ctrl.mu.Lock()
	ctrl.zeroTS = true
	ctrl.mu.Unlock()
	ctx2, cancel2 := context.WithCancel(context.Background())
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, srv.URL+"/v1/audio/stream?format=fesa", nil)
	req2.Header.Set("Authorization", "Bearer secret-token")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		cancel2()
		t.Fatalf("fesa fallback failed: %v", err)
	}
	_, err = io.ReadFull(resp2.Body, hdrBuf[:])
	cancel2()
	resp2.Body.Close()
	if err != nil {
		t.Fatalf("fesa fallback header read failed: %v", err)
	}
	hdr2, err := protocol.DecodeRawAudioStreamHeader(hdrBuf)
	if err != nil || hdr2.MonoNS == 0 {
		t.Fatalf("expected non-zero fallback MonoNS: %+v err=%v", hdr2, err)
	}
	ctrl.mu.Lock()
	ctrl.zeroTS = false
	ctrl.mu.Unlock()

	// Independent 4-stream semaphore rejects the 5th concurrent audio stream with 503.
	holdCtrl := &fakeAudioStreamCtrl{hold: make(chan struct{})}
	holdSrv := httptest.NewServer(newAudioStreamMux(base, holdCtrl, "secret-token", false))
	defer holdSrv.Close()
	cancels := make([]context.CancelFunc, 0, maxConcurrentAudioStreams)
	resps := make([]*http.Response, 0, maxConcurrentAudioStreams)
	for i := 0; i < maxConcurrentAudioStreams; i++ {
		c, cf := context.WithCancel(context.Background())
		cancels = append(cancels, cf)
		r, _ := http.NewRequestWithContext(c, http.MethodGet, holdSrv.URL+"/v1/audio/stream?format=pcm", nil)
		r.Header.Set("Authorization", "Bearer secret-token")
		rp, err := http.DefaultClient.Do(r)
		if err != nil || rp.StatusCode != http.StatusOK {
			t.Fatalf("stream %d failed: err=%v resp=%v", i, err, rp)
		}
		resps = append(resps, rp)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && holdCtrl.started.Load() < maxConcurrentAudioStreams {
		time.Sleep(time.Millisecond)
	}
	r5, _ := http.NewRequest(http.MethodGet, holdSrv.URL+"/v1/audio/stream?format=pcm", nil)
	r5.Header.Set("Authorization", "Bearer secret-token")
	rp5, err := http.DefaultClient.Do(r5)
	if err != nil {
		t.Fatalf("5th stream request failed: %v", err)
	}
	rp5.Body.Close()
	if rp5.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on 5th stream, got %d", rp5.StatusCode)
	}
	close(holdCtrl.hold)
	for i, rp := range resps {
		cancels[i]()
		rp.Body.Close()
	}
}

func TestAudioStreamCORS(t *testing.T) {
	ctrl := &fakeAudioStreamCtrl{}
	handler := newAudioStreamMux(http.NotFoundHandler(), ctrl, "secret-token", false)
	wOpt := httptest.NewRecorder()
	handler.ServeHTTP(wOpt, httptest.NewRequest(http.MethodOptions, "/v1/audio/stream", nil))
	if wOpt.Code != http.StatusNoContent ||
		wOpt.Header().Get("Access-Control-Allow-Origin") != "*" ||
		wOpt.Header().Get("Access-Control-Allow-Headers") != "Authorization" {
		t.Fatalf("OPTIONS /v1/audio/stream = %d headers=%v", wOpt.Code, wOpt.Header())
	}
	wUnauth := httptest.NewRecorder()
	handler.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/v1/audio/stream", nil))
	if wUnauth.Code != http.StatusUnauthorized || wUnauth.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unauth GET /v1/audio/stream = %d headers=%v", wUnauth.Code, wUnauth.Header())
	}
}
