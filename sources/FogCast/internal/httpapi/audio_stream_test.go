package httpapi_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeAudioStreamController struct {
	*fakeController
	mu      sync.Mutex
	seq     uint32
	monoNS  uint64
	zeroTS  bool
	hold    chan struct{}
	started atomic.Int32
	apiErr  *protocol.APIError
}

func (f *fakeAudioStreamController) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	if f.apiErr != nil {
		return protocol.CapturedAudio{}, f.apiErr
	}
	if f.hold != nil {
		f.started.Add(1)
		select {
		case <-f.hold:
		case <-ctx.Done():
			return protocol.CapturedAudio{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "canceled"}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if afterSeq != 0 && f.seq == afterSeq {
		f.seq++
	} else if afterSeq == 0 && f.seq == 0 {
		f.seq = 1
	} else if afterSeq != 0 {
		f.seq = afterSeq + 1
	}
	pcm := bytes.Repeat([]byte{0x01, 0x00, 0xff, 0x7f}, 4)
	ts := f.monoNS
	if ts == 0 && !f.zeroTS {
		ts = 1000
	}
	return protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:       "silence",
			SampleRate:   protocol.AudioSampleRate,
			Channels:     protocol.AudioChannels,
			SampleFormat: protocol.AudioSampleFormat,
			Frames:       4,
			ByteCount:    uint32(len(pcm)),
			Sequence:     f.seq,
			MonotonicNS:  ts,
		},
		Data: pcm,
	}, nil
}

func TestAudioStreamFormatsAndAuth(t *testing.T) {
	ctrl := &fakeAudioStreamController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil)

	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/v1/audio/stream", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", unauth.Code)
	}

	bad := httptest.NewRequest(http.MethodGet, "/v1/audio/stream?format=mp3", nil)
	bad.Header.Set("Authorization", "Bearer test-token")
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, bad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad format, got %d", wBad.Code)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/audio/stream?format=pcm", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("pcm request failed: %v", err)
	}
	buf := make([]byte, 16)
	n, _ := io.ReadFull(resp.Body, buf)
	cancel()
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || n != 16 {
		t.Fatalf("unexpected pcm stream: status=%d n=%d ct=%q", resp.StatusCode, n, resp.Header.Get("Content-Type"))
	}

	ctxWAV, cancelWAV := context.WithCancel(context.Background())
	wavReq, _ := http.NewRequestWithContext(ctxWAV, http.MethodGet, srv.URL+"/v1/audio/stream?format=wav", nil)
	wavReq.Header.Set("Authorization", "Bearer test-token")
	wavResp, err := http.DefaultClient.Do(wavReq)
	if err != nil {
		cancelWAV()
		t.Fatalf("wav request failed: %v", err)
	}
	wavHdr := make([]byte, 44)
	_, wavErr := io.ReadFull(wavResp.Body, wavHdr)
	cancelWAV()
	wavResp.Body.Close()
	if wavErr != nil || string(wavHdr[0:4]) != "RIFF" || binary.LittleEndian.Uint32(wavHdr[24:28]) != 48000 {
		t.Fatalf("unexpected wav header: err=%v hdr=%x", wavErr, wavHdr)
	}

	ctxFESA, cancelFESA := context.WithCancel(context.Background())
	fesaReq, _ := http.NewRequestWithContext(ctxFESA, http.MethodGet, srv.URL+"/v1/audio/stream?format=fesa", nil)
	fesaReq.Header.Set("Authorization", "Bearer test-token")
	fesaResp, err := http.DefaultClient.Do(fesaReq)
	if err != nil {
		cancelFESA()
		t.Fatalf("fesa request failed: %v", err)
	}
	var hdrBuf [protocol.RawAudioStreamHeaderBytes]byte
	_, fesaErr := io.ReadFull(fesaResp.Body, hdrBuf[:])
	cancelFESA()
	fesaResp.Body.Close()
	if fesaErr != nil {
		t.Fatalf("read fesa header failed: %v", fesaErr)
	}
	hdr, err := protocol.DecodeRawAudioStreamHeader(hdrBuf)
	if err != nil || hdr.SampleRate != 48000 || hdr.Channels != 2 || hdr.PayloadBytes == 0 || hdr.MonoNS != 1000 {
		t.Fatalf("decode fesa header failed: %+v err=%v", hdr, err)
	}

	ctrl.mu.Lock()
	ctrl.zeroTS = true
	ctrl.mu.Unlock()
	ctxFB, cancelFB := context.WithCancel(context.Background())
	fbReq, _ := http.NewRequestWithContext(ctxFB, http.MethodGet, srv.URL+"/v1/audio/stream?format=fesa", nil)
	fbReq.Header.Set("Authorization", "Bearer test-token")
	fbResp, err := http.DefaultClient.Do(fbReq)
	if err != nil {
		cancelFB()
		t.Fatalf("fallback fesa request failed: %v", err)
	}
	_, fbErr := io.ReadFull(fbResp.Body, hdrBuf[:])
	cancelFB()
	fbResp.Body.Close()
	if fbErr != nil {
		t.Fatalf("read fallback fesa header failed: %v", fbErr)
	}
	fbHdr, err := protocol.DecodeRawAudioStreamHeader(hdrBuf)
	if err != nil || fbHdr.MonoNS == 0 {
		t.Fatalf("expected non-zero fallback fesa MonoNS, got %+v err=%v", fbHdr, err)
	}
}

func TestAudioStreamConcurrencyCapAndCancel(t *testing.T) {
	hold := make(chan struct{})
	ctrl := &fakeAudioStreamController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
		hold:           hold,
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil)
	srv := httptest.NewServer(handler)
	defer srv.Close()

	var cancels []context.CancelFunc
	holdClosed := false
	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
		if !holdClosed {
			close(hold)
		}
	}()

	for i := 0; i < 4; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancels = append(cancels, cancel)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/audio/stream", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		go func() {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for ctrl.started.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ctrl.started.Load() < 4 {
		t.Fatalf("expected 4 held streams, got %d", ctrl.started.Load())
	}

	fifth, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/audio/stream", nil)
	fifth.Header.Set("Authorization", "Bearer test-token")
	fifthResp, err := http.DefaultClient.Do(fifth)
	if err != nil {
		t.Fatalf("fifth stream request failed: %v", err)
	}
	fifthResp.Body.Close()
	if fifthResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for fifth stream, got %d", fifthResp.StatusCode)
	}

	cancels[0]()
	close(hold)
	holdClosed = true
	deadline = time.Now().Add(2 * time.Second)
	freed := false
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/audio/stream?format=pcm", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		status := resp.StatusCode
		resp.Body.Close()
		if status != http.StatusServiceUnavailable {
			freed = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !freed {
		t.Fatal("expected a freed audio stream slot after cancellation")
	}
}

func TestAudioStreamAllowedWithoutKitLease(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	claimKit(t, manager)
	ctrl := &fakeAudioStreamController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}},
	}
	handler := httpapi.New(ctrl, "test-token", "test", nil, httpapi.WithKitLease(manager))
	srv := httptest.NewServer(handler)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/audio/stream?format=raw", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("stream without kit lease failed: %v", err)
	}
	buf := make([]byte, 8)
	_, readErr := io.ReadFull(resp.Body, buf)
	cancel()
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || readErr != nil {
		t.Fatalf("expected 200 stream without kit lease, got status=%d err=%v", resp.StatusCode, readErr)
	}
}

// batchingAudioController answers as the runtime tap does: every 256-frame
// block published since after_seq, four per request, with one real gap.
type batchingAudioController struct {
	*fakeController
	t *testing.T
}

const (
	batchBlocks    = 4
	batchGapAfter  = 20 // the block after this one is lost
	batchLastBlock = 40
)

func (f *batchingAudioController) CaptureAudio(ctx context.Context, after uint32) (protocol.CapturedAudio, *protocol.APIError) {
	if after%batchBlocks != 0 {
		f.t.Errorf("after_seq %d is not the last block of a batch", after)
	}
	if after >= batchLastBlock {
		<-ctx.Done()
		return protocol.CapturedAudio{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "canceled"}
	}
	first := after + 1
	if after == batchGapAfter {
		first++
	}
	last := after + batchBlocks
	var pcm []byte
	for sample := (first - 1) * 256; sample < last*256; sample++ {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(sample))
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(sample))
	}
	return protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source: "pcm1", SampleRate: protocol.AudioSampleRate, Channels: protocol.AudioChannels,
			SampleFormat: protocol.AudioSampleFormat, Frames: uint32(len(pcm) / 4), ByteCount: uint32(len(pcm)),
			FirstSequence: first, Sequence: last, MonotonicNS: uint64(first) * 1000,
		},
		Data: pcm,
	}, nil
}

func TestAudioStreamDeliversBatchesAndMarksGaps(t *testing.T) {
	ctrl := &batchingAudioController{
		fakeController: &fakeController{status: protocol.Status{State: protocol.StateIdle}}, t: t,
	}
	srv := httptest.NewServer(httpapi.New(ctrl, "test-token", "test", nil))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/audio/stream?format=fesa", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var prev protocol.RawAudioStreamHeader
	var gaps []uint32
	next := uint32(0)
	for prev.Sequence < batchLastBlock {
		var raw [protocol.RawAudioStreamHeaderBytes]byte
		if _, err := io.ReadFull(resp.Body, raw[:]); err != nil {
			t.Fatal(err)
		}
		hdr, err := protocol.DecodeRawAudioStreamHeader(raw)
		if err != nil {
			t.Fatal(err)
		}
		if hdr.MonoNS != uint64(hdr.FirstSequence)*1000 {
			t.Fatalf("mono_ns %d is not the first block's", hdr.MonoNS)
		}
		if prev.Sequence != 0 && !hdr.Follows(prev) {
			gaps = append(gaps, prev.Sequence)
			next = (hdr.FirstSequence - 1) * 256
		}
		pcm := make([]byte, hdr.PayloadBytes)
		if _, err := io.ReadFull(resp.Body, pcm); err != nil {
			t.Fatal(err)
		}
		for ; len(pcm) > 0; pcm = pcm[4:] {
			if got := binary.LittleEndian.Uint16(pcm); got != uint16(next) {
				t.Fatalf("sample %d reads %d", next, got)
			}
			next++
		}
		prev = hdr
	}
	if len(gaps) != 1 || gaps[0] != batchGapAfter || next != batchLastBlock*256 {
		t.Fatalf("gaps after %v, %d samples", gaps, next)
	}
}
