package hostapi_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hubDisplayMock struct {
	displayHostService
	opens atomic.Int32
	fn    func(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error)
}

func (m *hubDisplayMock) CaptureFrame(context.Context, string, protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	return protocol.CapturedFrame{}, nil
}

func (m *hubDisplayMock) OpenDisplayStream(ctx context.Context, target string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	m.opens.Add(1)
	return m.fn(ctx, target, opts)
}

type hubAudioMock struct {
	displayHostService
	opens atomic.Int32
	fn    func(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error)
}

func (m *hubAudioMock) OpenAudioStream(ctx context.Context, target string, opts protocol.AudioStreamOptions) (*http.Response, error) {
	m.opens.Add(1)
	return m.fn(ctx, target, opts)
}

func makeFESFTestFrame(seq uint32, fill byte) []byte {
	const w, h = 2, 1
	payload := bytes.Repeat([]byte{fill}, w*h*3)
	hdr, err := protocol.EncodeRawStreamFrameHeader(protocol.RawStreamFrameHeader{
		Width:        w,
		Height:       h,
		PixelFormat:  protocol.DisplayFramePixelFormatRGB24,
		Source:       protocol.DisplayFrameSourceRaw,
		Sequence:     seq,
		MonoNS:       uint64(seq) * 16_666_667,
		PayloadBytes: uint32(len(payload)),
	})
	if err != nil {
		panic(err)
	}
	return append(hdr[:], payload...)
}

func makeFESATestPacket(seq uint32, fill byte) []byte {
	payload := bytes.Repeat([]byte{fill}, 16) // 4 stereo s16le frames
	hdr, err := protocol.EncodeRawAudioStreamHeader(protocol.RawAudioStreamHeader{
		SampleRate:    48000,
		Channels:      2,
		Sequence:      seq,
		FirstSequence: seq,
		MonoNS:        uint64(seq) * 2_666_667,
		PayloadBytes:  uint32(len(payload)),
	})
	if err != nil {
		panic(err)
	}
	return append(hdr[:], payload...)
}

func TestStreamHubDisplayFESFFanOutAndCancel(t *testing.T) {
	pr, pw := io.Pipe()
	canceled := make(chan struct{})
	svc := &hubDisplayMock{
		fn: func(ctx context.Context, _ string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
			go func() {
				<-ctx.Done()
				close(canceled)
			}()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
				Body:       pr,
			}, nil
		},
	}

	hub := hostapi.NewStreamHub()
	opts := protocol.DisplayStreamOptions{Source: "raw", Format: "raw", FPS: 15}.Normalize()

	sub1, hdr1, err := hub.SubscribeDisplay(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub1 failed: %v", err)
	}
	if hdr1.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("unexpected content-type: %q", hdr1.Get("Content-Type"))
	}

	f1 := makeFESFTestFrame(1, 0x11)
	if _, err := pw.Write(f1); err != nil {
		t.Fatalf("write f1: %v", err)
	}
	got1 := <-sub1.Ch()
	if !bytes.Equal(got1, f1) {
		t.Fatalf("sub1 frame1 mismatch")
	}

	// Late joiner should share the single upstream and immediately receive f1 cleanly.
	sub2, _, err := hub.SubscribeDisplay(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub2 failed: %v", err)
	}
	if svc.opens.Load() != 1 {
		t.Fatalf("expected 1 upstream open, got %d", svc.opens.Load())
	}
	got2First := <-sub2.Ch()
	if !bytes.Equal(got2First, f1) {
		t.Fatalf("late joiner did not receive clean last FESF frame")
	}

	// Closing sub1 must keep upstream alive for sub2.
	sub1.Close()
	select {
	case <-canceled:
		t.Fatalf("upstream canceled while sub2 was still subscribed")
	case <-time.After(30 * time.Millisecond):
	}

	f2 := makeFESFTestFrame(2, 0x22)
	if _, err := pw.Write(f2); err != nil {
		t.Fatalf("write f2: %v", err)
	}
	got2Second := <-sub2.Ch()
	if !bytes.Equal(got2Second, f2) {
		t.Fatalf("sub2 frame2 mismatch")
	}

	// Closing the last subscriber must cancel upstream promptly.
	sub2.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatalf("upstream context was not canceled after last subscriber closed")
	}
}

func TestStreamHubDisplayMJPEGFanOutBoundary(t *testing.T) {
	pr, pw := io.Pipe()
	svc := &hubDisplayMock{
		fn: func(_ context.Context, _ string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"multipart/x-mixed-replace; boundary=fes-frame"}},
				Body:       pr,
			}, nil
		},
	}
	hub := hostapi.NewStreamHub()
	opts := protocol.DisplayStreamOptions{Source: "auto", Format: "mjpeg", FPS: 10, Quality: 75}.Normalize()

	sub1, _, err := hub.SubscribeDisplay(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub1: %v", err)
	}
	defer sub1.Close()

	part1 := "--fes-frame\r\nContent-Type: image/jpeg\r\nContent-Length: 4\r\nX-FES-Frame-Sequence: 1\r\n\r\nJPE1\r\n"
	_, _ = pw.Write([]byte(part1))
	got1 := <-sub1.Ch()
	if !bytes.HasPrefix(got1, []byte("--fes-frame\r\n")) || !bytes.Contains(got1, []byte("JPE1")) {
		t.Fatalf("unexpected mjpeg part1: %q", string(got1))
	}

	sub2, _, err := hub.SubscribeDisplay(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub2: %v", err)
	}
	defer sub2.Close()
	if svc.opens.Load() != 1 {
		t.Fatalf("expected 1 mjpeg upstream open, got %d", svc.opens.Load())
	}
	got2 := <-sub2.Ch()
	if !bytes.HasPrefix(got2, []byte("--fes-frame\r\n")) || !bytes.Contains(got2, []byte("JPE1")) {
		t.Fatalf("late joiner mjpeg boundary mismatch: %q", string(got2))
	}
	_ = pw.Close()
}

func TestStreamHubAudioFESAFanOutBoundary(t *testing.T) {
	pr, pw := io.Pipe()
	svc := &hubAudioMock{
		fn: func(_ context.Context, _ string, _ protocol.AudioStreamOptions) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("Content-Type", "application/octet-stream")
			hdr.Set(protocol.AudioStreamSourceHeader, "pcm2")
			return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: pr}, nil
		},
	}
	hub := hostapi.NewStreamHub()
	opts := protocol.AudioStreamOptions{Format: "fesa"}.Normalize()

	sub1, h1, err := hub.SubscribeAudio(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub1: %v", err)
	}
	defer sub1.Close()
	if h1.Get(protocol.AudioStreamSourceHeader) != "pcm2" {
		t.Fatalf("expected forwarded audio source header, got %v", h1)
	}

	p1 := makeFESATestPacket(1, 0x01)
	_, _ = pw.Write(p1)
	if got := <-sub1.Ch(); !bytes.Equal(got, p1) {
		t.Fatalf("sub1 p1 mismatch")
	}

	sub2, h2, err := hub.SubscribeAudio(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub2: %v", err)
	}
	defer sub2.Close()
	if svc.opens.Load() != 1 || h2.Get(protocol.AudioStreamSourceHeader) != "pcm2" {
		t.Fatalf("expected 1 audio upstream and forwarded header, opens=%d h2=%v", svc.opens.Load(), h2)
	}

	// Write split across chunks to prove boundary reassembly.
	p2 := makeFESATestPacket(2, 0x02)
	_, _ = pw.Write(p2[:10])
	_, _ = pw.Write(p2[10:])

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if got := <-sub1.Ch(); !bytes.Equal(got, p2) {
			t.Errorf("sub1 p2 mismatch")
		}
	}()
	go func() {
		defer wg.Done()
		if got := <-sub2.Ch(); !bytes.Equal(got, p2) {
			t.Errorf("sub2 p2 mismatch")
		}
	}()
	wg.Wait()
	_ = pw.Close()
}

func TestStreamHubAudioWAVPreambleForLateJoiner(t *testing.T) {
	pr, pw := io.Pipe()
	svc := &hubAudioMock{
		fn: func(_ context.Context, _ string, _ protocol.AudioStreamOptions) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"audio/wav"}},
				Body:       pr,
			}, nil
		},
	}
	hub := hostapi.NewStreamHub()
	opts := protocol.AudioStreamOptions{Format: "wav"}.Normalize()
	wavHdr := protocol.EncodeWAVStreamHeader(48000, 2)

	sub1, _, err := hub.SubscribeAudio(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub1: %v", err)
	}
	defer sub1.Close()

	_, _ = pw.Write(wavHdr)
	if got := <-sub1.Ch(); !bytes.Equal(got, wavHdr) {
		t.Fatalf("sub1 missing WAV preamble")
	}

	// Late joiner must receive the 44-byte WAV header first, then live PCM.
	sub2, _, err := hub.SubscribeAudio(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("sub2: %v", err)
	}
	defer sub2.Close()
	if svc.opens.Load() != 1 {
		t.Fatalf("expected 1 WAV upstream open, got %d", svc.opens.Load())
	}
	if got := <-sub2.Ch(); !bytes.Equal(got, wavHdr) {
		t.Fatalf("late joiner missing WAV preamble: len=%d", len(got))
	}

	pcm := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	_, _ = pw.Write(pcm)
	if got := <-sub2.Ch(); !bytes.Equal(got, pcm) {
		t.Fatalf("late joiner missing live PCM: %x", got)
	}
	_ = pw.Close()
}

func TestStreamHubSlowSubscriberDropsOldest(t *testing.T) {
	pr, pw := io.Pipe()
	svc := &hubDisplayMock{
		fn: func(_ context.Context, _ string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
				Body:       pr,
			}, nil
		},
	}
	hub := hostapi.NewStreamHub()
	opts := protocol.DisplayStreamOptions{Source: "raw", Format: "raw", FPS: 15}.Normalize()

	slow, _, err := hub.SubscribeDisplay(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("slow subscribe: %v", err)
	}
	defer slow.Close()
	fast, _, err := hub.SubscribeDisplay(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("fast subscribe: %v", err)
	}
	defer fast.Close()

	// Send 5 frames while slow never reads; fast must receive all 5 without blocking.
	for seq := uint32(1); seq <= 5; seq++ {
		f := makeFESFTestFrame(seq, byte(seq))
		if _, err := pw.Write(f); err != nil {
			t.Fatalf("write seq %d: %v", seq, err)
		}
		got := <-fast.Ch()
		if !bytes.Equal(got, f) {
			t.Fatalf("fast mismatch at seq %d", seq)
		}
	}

	// Slow should retain only the newest queued frames (buffer cap 2 -> frames 4 and 5).
	gotA := <-slow.Ch()
	gotB := <-slow.Ch()
	if !bytes.Equal(gotA, makeFESFTestFrame(4, 4)) || !bytes.Equal(gotB, makeFESFTestFrame(5, 5)) {
		t.Fatalf("slow subscriber did not drop oldest frames cleanly")
	}
	_ = pw.Close()
}
