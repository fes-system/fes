package hostapi_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type trackingCloseReader struct {
	r      io.Reader
	closed atomic.Bool
	closeC chan struct{}
	once   sync.Once
}

func newTrackingCloseReader(r io.Reader) *trackingCloseReader {
	return &trackingCloseReader{r: r, closeC: make(chan struct{})}
}

func (t *trackingCloseReader) Read(p []byte) (int, error) { return t.r.Read(p) }
func (t *trackingCloseReader) Close() error {
	t.closed.Store(true)
	t.once.Do(func() { close(t.closeC) })
	if c, ok := t.r.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

type avStreamTestService struct {
	displayHostService
	openDisplay func(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error)
	openAudio   func(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error)
}

func (s *avStreamTestService) TargetConfigForName(name string) fogcast.TargetConfig {
	for _, cfg := range s.settings.Targets {
		if cfg.Name == name {
			return cfg
		}
	}
	return fogcast.TargetConfig{}
}

func (s *avStreamTestService) CaptureFrame(context.Context, string, protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	return protocol.CapturedFrame{}, errors.New("unused")
}

func (s *avStreamTestService) OpenDisplayStream(ctx context.Context, target string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	return s.openDisplay(ctx, target, opts)
}

func (s *avStreamTestService) OpenAudioStream(ctx context.Context, target string, opts protocol.AudioStreamOptions) (*http.Response, error) {
	return s.openAudio(ctx, target, opts)
}

func encodeTestFESF(t *testing.T, w, h uint16, seq uint32, monoNS uint64, rgbFill [3]byte) []byte {
	t.Helper()
	payload := bytes.Repeat(rgbFill[:], int(w)*int(h))
	hdr, err := protocol.EncodeRawStreamFrameHeader(protocol.RawStreamFrameHeader{
		Width: w, Height: h, PixelFormat: protocol.DisplayFramePixelFormatRGB24,
		Source: protocol.DisplayFrameSourceRaw, Sequence: seq, MonoNS: monoNS, PayloadBytes: uint32(len(payload)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return append(hdr[:], payload...)
}

func encodeTestFESA(t *testing.T, seq uint32, monoNS uint64, pcm []byte) []byte {
	t.Helper()
	hdr, err := protocol.EncodeRawAudioStreamHeader(protocol.RawAudioStreamHeader{
		SampleRate: 48000, Channels: 2, Sequence: seq, MonoNS: monoNS, PayloadBytes: uint32(len(pcm)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return append(hdr[:], pcm...)
}

type testMKVBlock struct {
	track   uint8
	ptsMS   int64
	payload []byte
}

func readTestEBMLID(data []byte, off int) (uint32, int, error) {
	if off >= len(data) {
		return 0, off, io.EOF
	}
	first := data[off]
	width := 0
	for i := 0; i < 4; i++ {
		if first&(0x80>>i) != 0 {
			width = i + 1
			break
		}
	}
	if width == 0 || off+width > len(data) {
		return 0, off, errors.New("bad id")
	}
	var id uint32
	for i := 0; i < width; i++ {
		id = (id << 8) | uint32(data[off+i])
	}
	return id, off + width, nil
}

func readTestEBMLSize(data []byte, off int) (uint64, bool, int, error) {
	if off >= len(data) {
		return 0, false, off, io.EOF
	}
	first := data[off]
	width := 0
	for i := 0; i < 8; i++ {
		if first&(0x80>>i) != 0 {
			width = i + 1
			break
		}
	}
	if width == 0 || off+width > len(data) {
		return 0, false, off, errors.New("bad size")
	}
	mask := byte((1 << (8 - width)) - 1)
	val := uint64(first & mask)
	unk := (first & mask) == mask
	for i := 1; i < width; i++ {
		val = (val << 8) | uint64(data[off+i])
		if data[off+i] != 0xFF {
			unk = false
		}
	}
	return val, unk, off + width, nil
}

func parseTestMKVBlocks(t *testing.T, data []byte) ([]int64, []testMKVBlock) {
	t.Helper()
	off := 0
	id, off, err := readTestEBMLID(data, off)
	if err != nil || id != 0x1A45DFA3 {
		t.Fatalf("missing EBML header: id=%#x err=%v", id, err)
	}
	sz, _, off, err := readTestEBMLSize(data, off)
	if err != nil {
		t.Fatal(err)
	}
	off += int(sz)
	id, off, err = readTestEBMLID(data, off)
	if err != nil || id != 0x18538067 {
		t.Fatalf("missing Segment: id=%#x err=%v", id, err)
	}
	_, unk, off, err := readTestEBMLSize(data, off)
	if err != nil || !unk {
		t.Fatalf("Segment must have unknown size: unk=%v err=%v", unk, err)
	}
	var clusters []int64
	var blocks []testMKVBlock
	var curTS int64
	for off < len(data) {
		eid, next, err := readTestEBMLID(data, off)
		if err != nil {
			t.Fatal(err)
		}
		esz, eunk, next, err := readTestEBMLSize(data, next)
		if err != nil {
			t.Fatal(err)
		}
		switch eid {
		case 0x1F43B675:
			off = next
		case 0xE7:
			var ts int64
			for _, b := range data[next : next+int(esz)] {
				ts = (ts << 8) | int64(b)
			}
			curTS = ts
			clusters = append(clusters, ts)
			off = next + int(esz)
		case 0xA3:
			body := data[next : next+int(esz)]
			blocks = append(blocks, testMKVBlock{
				track:   body[0] & 0x7F,
				ptsMS:   curTS + int64(int16(binary.BigEndian.Uint16(body[1:3]))),
				payload: append([]byte(nil), body[4:]...),
			})
			off = next + int(esz)
		default:
			if eunk {
				t.Fatalf("unexpected unknown size element %#x", eid)
			}
			off = next + int(esz)
		}
	}
	return clusters, blocks
}

func TestHostAPIAVStreamErrors(t *testing.T) {
	settings := fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
		{Name: "kit-a", TargetID: launcherID, Enabled: true},
	}}

	// Unsupported service returns 501.
	w501 := httptest.NewRecorder()
	req501 := httptest.NewRequest(http.MethodGet, "/api/v1/session/av/stream?target=kit-a", nil)
	req501.Host = "127.0.0.1"
	hostapi.New(&displayHostService{settings: settings}).ServeHTTP(w501, req501)
	if w501.Code != http.StatusNotImplemented {
		t.Fatalf("unsupported service status = %d, want 501", w501.Code)
	}

	var videoReader *trackingCloseReader
	svc := &avStreamTestService{
		displayHostService: displayHostService{settings: settings},
		openDisplay: func(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error) {
			videoReader = newTrackingCloseReader(bytes.NewReader(encodeTestFESF(t, 4, 2, 1, 1000, [3]byte{1, 2, 3})))
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: videoReader}, nil
		},
		openAudio: func(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error) {
			return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "audio down"}
		},
	}
	handler := hostapi.New(svc)

	// Unknown target -> 404.
	w404 := httptest.NewRecorder()
	req404 := httptest.NewRequest(http.MethodGet, "/api/v1/session/av/stream?target=missing", nil)
	req404.Host = "127.0.0.1"
	handler.ServeHTTP(w404, req404)
	if w404.Code != http.StatusNotFound {
		t.Fatalf("unknown target status = %d, want 404", w404.Code)
	}

	// Invalid option -> 400.
	w400 := httptest.NewRecorder()
	req400 := httptest.NewRequest(http.MethodGet, "/api/v1/session/av/stream?target=kit-a&format=flv", nil)
	req400.Host = "127.0.0.1"
	handler.ServeHTTP(w400, req400)
	if w400.Code != http.StatusBadRequest {
		t.Fatalf("bad format status = %d, want 400", w400.Code)
	}

	// Audio open failure closes already-opened video upstream and returns 503.
	w503 := httptest.NewRecorder()
	req503 := httptest.NewRequest(http.MethodGet, "/api/v1/session/av/stream?target=kit-a", nil)
	req503.Host = "127.0.0.1"
	handler.ServeHTTP(w503, req503)
	if w503.Code != http.StatusServiceUnavailable || videoReader == nil || !videoReader.closed.Load() {
		t.Fatalf("audio open failure: code=%d videoClosed=%v", w503.Code, videoReader != nil && videoReader.closed.Load())
	}

	// Corrupt initial packet fails before HTTP 200.
	svc.openAudio = func(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader([]byte("BAD!")))}, nil
	}
	wBadStart := httptest.NewRecorder()
	reqBadStart := httptest.NewRequest(http.MethodGet, "/api/v1/session/av/stream?target=kit-a", nil)
	reqBadStart.Host = "127.0.0.1"
	handler.ServeHTTP(wBadStart, reqBadStart)
	if wBadStart.Code != http.StatusServiceUnavailable {
		t.Fatalf("bad initial packet status = %d, want 503", wBadStart.Code)
	}
}

func TestHostAPIAVStreamAlignmentAndResolutionChange(t *testing.T) {
	pcm1 := []byte{1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 6, 0, 7, 0, 8, 0}
	pcm2 := []byte{9, 0, 10, 0, 11, 0, 12, 0, 13, 0, 14, 0, 15, 0, 16, 0}
	const base = uint64(5_000_000_000)

	// Audio has an earlier mono_ns than video (base = audio), even though audio
	// arrives after video on the HTTP pipe.
	for _, tc := range []struct {
		name         string
		videoNS      uint64
		audioNS      uint64
		delayAudio   bool
		wantFirstTrk uint8
		wantV0PTS    int64
		wantA0PTS    int64
	}{
		{"video first", base, base + 40_000_000, false, 1, 0, 40},
		{"audio first delayed arrival", base + 75_000_000, base, true, 2, 75, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotDisplayOpts protocol.DisplayStreamOptions
			var gotAudioOpts protocol.AudioStreamOptions
			svc := &avStreamTestService{
				displayHostService: displayHostService{
					settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
						{Name: "kit-a", TargetID: launcherID, Enabled: true},
					}},
				},
				openDisplay: func(_ context.Context, _ string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
					gotDisplayOpts = opts
					var buf bytes.Buffer
					buf.Write(encodeTestFESF(t, 8, 4, 1, tc.videoNS, [3]byte{0x20, 0x80, 0xD0}))
					// Second frame crosses 1 s cluster rotation AND changes resolution.
					buf.Write(encodeTestFESF(t, 16, 8, 2, tc.videoNS+1_200_000_000, [3]byte{0xE0, 0x40, 0x10}))
					hdr := make(http.Header)
					hdr.Set(protocol.DisplayFrameCoreIDHeader, "fes.pc386")
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(&buf),
					}, nil
				},
				openAudio: func(_ context.Context, _ string, opts protocol.AudioStreamOptions) (*http.Response, error) {
					gotAudioOpts = opts
					pr, pw := io.Pipe()
					go func() {
						defer pw.Close()
						if tc.delayAudio {
							time.Sleep(40 * time.Millisecond)
						}
						_, _ = pw.Write(encodeTestFESA(t, 1, tc.audioNS, pcm1))
						_, _ = pw.Write(encodeTestFESA(t, 2, tc.audioNS+1_250_000_000, pcm2))
					}()
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}, nil
				},
			}
			srv := httptest.NewServer(hostapi.New(svc))
			defer srv.Close()

			resp, err := http.Get(srv.URL + "/api/v1/session/av/stream?target=kit-a&source=raw&fps=20&quality=85")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != protocol.AVStreamContentTypeMKV {
				t.Fatalf("unexpected response: status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
			}
			if gotDisplayOpts.Format != protocol.DisplayStreamFormatRaw || gotDisplayOpts.Source != "raw" || gotDisplayOpts.FPS != 20 || gotDisplayOpts.Quality != 0 {
				t.Fatalf("unexpected display opts: %+v", gotDisplayOpts)
			}
			if gotAudioOpts.Format != protocol.AudioStreamFormatFESA {
				t.Fatalf("unexpected audio opts: %+v", gotAudioOpts)
			}
			if resp.Header.Get(protocol.DisplayFrameCoreIDHeader) != "fes.pc386" || resp.Header.Get(protocol.AudioStreamSampleRateHeader) != "48000" {
				t.Fatalf("missing forwarded headers: %v", resp.Header)
			}

			clusters, blocks := parseTestMKVBlocks(t, body)
			if len(clusters) < 2 {
				t.Fatalf("expected cluster rotation, got clusters=%v", clusters)
			}
			if len(blocks) != 4 {
				t.Fatalf("got %d blocks, want 4", len(blocks))
			}
			if blocks[0].track != tc.wantFirstTrk || blocks[0].ptsMS != 0 {
				t.Fatalf("first block = {track:%d pts:%d}, want {%d 0}", blocks[0].track, blocks[0].ptsMS, tc.wantFirstTrk)
			}

			var vPTS, aPTS []int64
			var vFrames [][]byte
			var aChunks [][]byte
			for _, b := range blocks {
				if b.track == 1 {
					vPTS = append(vPTS, b.ptsMS)
					vFrames = append(vFrames, b.payload)
				} else {
					aPTS = append(aPTS, b.ptsMS)
					aChunks = append(aChunks, b.payload)
				}
			}
			if len(vPTS) != 2 || vPTS[0] != tc.wantV0PTS || vPTS[1] != tc.wantV0PTS+1200 {
				t.Fatalf("video PTS = %v, want [%d %d]", vPTS, tc.wantV0PTS, tc.wantV0PTS+1200)
			}
			if len(aPTS) != 2 || aPTS[0] != tc.wantA0PTS || aPTS[1] != tc.wantA0PTS+1250 {
				t.Fatalf("audio PTS = %v, want [%d %d]", aPTS, tc.wantA0PTS, tc.wantA0PTS+1250)
			}
			img1, err := jpeg.Decode(bytes.NewReader(vFrames[0]))
			if err != nil || img1.Bounds().Dx() != 8 || img1.Bounds().Dy() != 4 {
				t.Fatalf("invalid frame 1: err=%v", err)
			}
			img2, err := jpeg.Decode(bytes.NewReader(vFrames[1]))
			if err != nil || img2.Bounds().Dx() != 16 || img2.Bounds().Dy() != 8 {
				t.Fatalf("invalid frame 2: err=%v", err)
			}
			if !bytes.Equal(aChunks[0], pcm1) || !bytes.Equal(aChunks[1], pcm2) {
				t.Fatal("audio PCM payloads did not match")
			}
		})
	}
}

func TestHostAPIAVStreamConcurrencyCapAndDisconnect(t *testing.T) {
	var opened atomic.Int32
	svc := &avStreamTestService{
		displayHostService: displayHostService{
			settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
				{Name: "kit-a", TargetID: launcherID, Enabled: true},
			}},
		},
		openDisplay: func(_ context.Context, _ string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
			opened.Add(1)
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write(encodeTestFESF(t, 4, 2, 1, 1_000_000, [3]byte{1, 2, 3}))
			}()
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}, nil
		},
		openAudio: func(_ context.Context, _ string, _ protocol.AudioStreamOptions) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write(encodeTestFESA(t, 1, 1_000_000, []byte{1, 0, 2, 0, 3, 0, 4, 0}))
			}()
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}, nil
		},
	}
	srv := httptest.NewServer(hostapi.New(svc))
	defer srv.Close()

	cancels := make([]context.CancelFunc, 4)
	resps := make([]*http.Response, 4)
	for i := 0; i < 4; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/session/av/stream?target=kit-a", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stream %d status = %d, want 200", i, resp.StatusCode)
		}
		// Read at least the MKV header so the server is definitely inside the stream loop.
		buf := make([]byte, 32)
		if _, err := io.ReadFull(resp.Body, buf); err != nil {
			t.Fatalf("stream %d header read failed: %v", i, err)
		}
		resps[i] = resp
	}

	fifthResp, err := http.Get(srv.URL + "/api/v1/session/av/stream?target=kit-a")
	if err != nil {
		t.Fatal(err)
	}
	defer fifthResp.Body.Close()
	if fifthResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("5th concurrent stream status = %d, want 503", fifthResp.StatusCode)
	}

	for i := 0; i < 4; i++ {
		cancels[i]()
		_ = resps[i].Body.Close()
	}

	// Slot must be released after disconnect.
	var lastErr error
	for attempt := 0; attempt < 20; attempt++ {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/session/av/stream?target=kit-a", nil)
		resp, err := http.DefaultClient.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			cancel()
			_ = resp.Body.Close()
			return
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		cancel()
		lastErr = err
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("A/V stream slot did not free after disconnect: %v", lastErr)
}
