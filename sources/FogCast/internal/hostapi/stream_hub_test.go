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

	"github.com/fes-system/fes/sources/software/fogcast"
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

type selectableHubDisplayMock struct {
	hubDisplayMock
	mu       sync.Mutex
	selected fogcast.TargetConfig
	session  string
	targets  []string
}

func (m *selectableHubDisplayMock) SelectedTargetConfig() fogcast.TargetConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.selected
}

func (m *selectableHubDisplayMock) SessionTargetName() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.session
}

func (m *selectableHubDisplayMock) setSelected(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.selected = fogcast.TargetConfig{Name: name, Enabled: true}
}

func (m *selectableHubDisplayMock) OpenDisplayStream(ctx context.Context, target string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	m.mu.Lock()
	m.targets = append(m.targets, target)
	m.mu.Unlock()
	return m.hubDisplayMock.OpenDisplayStream(ctx, target, opts)
}

func TestStreamHubDefaultTargetFollowsSelectedChange(t *testing.T) {
	prA, pwA := io.Pipe()
	prB, pwB := io.Pipe()
	defer pwA.Close()
	defer pwB.Close()

	svc := &selectableHubDisplayMock{
		selected: fogcast.TargetConfig{Name: "kit-a", Enabled: true},
	}
	svc.fn = func(_ context.Context, target string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
		body := prA
		if target == "kit-b" {
			body = prB
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
			Body:       body,
		}, nil
	}

	hub := hostapi.NewStreamHub()
	opts := protocol.DisplayStreamOptions{Source: "raw", Format: "raw", FPS: 15}.Normalize()

	subA, _, err := hub.SubscribeDisplay(context.Background(), svc, "", opts)
	if err != nil {
		t.Fatalf("subA failed: %v", err)
	}
	defer subA.Close()

	fA := makeFESFTestFrame(1, 0xAA)
	if _, err := pwA.Write(fA); err != nil {
		t.Fatalf("write fA: %v", err)
	}
	if got := <-subA.Ch(); !bytes.Equal(got, fA) {
		t.Fatalf("subA got wrong frame")
	}

	// Switch selected target while subA is still streaming kit-a.
	svc.setSelected("kit-b")

	subB, _, err := hub.SubscribeDisplay(context.Background(), svc, "", opts)
	if err != nil {
		t.Fatalf("subB failed: %v", err)
	}
	defer subB.Close()

	fB := makeFESFTestFrame(1, 0xBB)
	if _, err := pwB.Write(fB); err != nil {
		t.Fatalf("write fB: %v", err)
	}
	if got := <-subB.Ch(); !bytes.Equal(got, fB) {
		t.Fatalf("subB did not receive kit-b frame")
	}

	svc.mu.Lock()
	gotTargets := append([]string(nil), svc.targets...)
	svc.mu.Unlock()
	if len(gotTargets) != 2 || gotTargets[0] != "kit-a" || gotTargets[1] != "kit-b" {
		t.Fatalf("expected opens [kit-a kit-b], got %v", gotTargets)
	}
}

func TestStreamHubDefaultTargetPrefersSessionTargetName(t *testing.T) {
	prA, pwA := io.Pipe()
	defer pwA.Close()

	svc := &selectableHubDisplayMock{
		selected: fogcast.TargetConfig{Name: "kit-b", Enabled: true},
		session:  "kit-a",
	}
	svc.fn = func(_ context.Context, _ string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
			Body:       prA,
		}, nil
	}

	hub := hostapi.NewStreamHub()
	opts := protocol.DisplayStreamOptions{Source: "raw", Format: "raw", FPS: 15}.Normalize()
	sub, _, err := hub.SubscribeDisplay(context.Background(), svc, "", opts)
	if err != nil {
		t.Fatalf("sub failed: %v", err)
	}
	defer sub.Close()

	svc.mu.Lock()
	gotTargets := append([]string(nil), svc.targets...)
	svc.mu.Unlock()
	if len(gotTargets) != 1 || gotTargets[0] != "kit-a" {
		t.Fatalf("expected SessionTargetName kit-a to take precedence over selected kit-b, got %v", gotTargets)
	}
}

func TestStreamHubPCMChunksStayFrameAlignedAcrossDrops(t *testing.T) {
	pr, pw := io.Pipe()
	svc := &hubAudioMock{
		fn: func(_ context.Context, _ string, _ protocol.AudioStreamOptions) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("Content-Type", "audio/L16; rate=48000; channels=2")
			hdr.Set(protocol.AudioStreamChannelsHeader, "2")
			return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: pr}, nil
		},
	}

	hub := hostapi.NewStreamHub()
	opts := protocol.AudioStreamOptions{Format: "pcm"}.Normalize()

	slow, _, err := hub.SubscribeAudio(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("slow subscribe: %v", err)
	}
	defer slow.Close()
	fast, _, err := hub.SubscribeAudio(context.Background(), svc, "kit-a", opts)
	if err != nil {
		t.Fatalf("fast subscribe: %v", err)
	}
	defer fast.Close()

	// Build 40 tagged stereo s16le frames: [seq, seq, ~seq, ~seq].
	var stream bytes.Buffer
	for i := 0; i < 40; i++ {
		b := byte(i + 1)
		stream.Write([]byte{b, b, ^b, ^b})
	}
	raw := stream.Bytes()
	splitSizes := []int{1, 3, 5, 7, 2, 6, 4, 1, 3, 8}
	// The fast subscriber takes every whole frame before the next write, so only
	// the slow one ever has a full queue.
	var fastAll []byte
	for pos, idx := 0, 0; pos < len(raw); idx++ {
		sz := min(splitSizes[idx%len(splitSizes)], len(raw)-pos)
		if _, err := pw.Write(raw[pos : pos+sz]); err != nil {
			t.Fatalf("upstream write: %v", err)
		}
		pos += sz
		for len(fastAll) < pos-pos%protocol.AudioBytesPerFrame {
			chunk, ok := <-fast.Ch()
			if !ok {
				t.Fatalf("fast subscriber closed after %d of %d bytes", len(fastAll), len(raw))
			}
			if len(chunk)%protocol.AudioBytesPerFrame != 0 {
				t.Fatalf("fast chunk length %d not aligned to 4 bytes", len(chunk))
			}
			for i := 0; i < len(chunk); i += 4 {
				if chunk[i] != chunk[i+1] || chunk[i+2] != ^chunk[i] || chunk[i+3] != ^chunk[i] {
					t.Fatalf("fast chunk misaligned at offset %d: %x", i, chunk[i:i+4])
				}
			}
			fastAll = append(fastAll, chunk...)
		}
	}
	pw.Close()
	if !bytes.Equal(fastAll, raw) {
		t.Fatalf("fast subscriber byte mismatch: got %d bytes, want %d", len(fastAll), len(raw))
	}

	// Drain slow subscriber and verify every surviving chunk remained 4-byte aligned.
	for chunk := range slow.Ch() {
		if len(chunk)%protocol.AudioBytesPerFrame != 0 {
			t.Fatalf("slow chunk length %d not aligned to 4 bytes", len(chunk))
		}
		for i := 0; i < len(chunk); i += 4 {
			if chunk[i] != chunk[i+1] || chunk[i+2] != ^chunk[i] || chunk[i+3] != ^chunk[i] {
				t.Fatalf("slow chunk misaligned at offset %d: %x", i, chunk[i:i+4])
			}
		}
	}
}
