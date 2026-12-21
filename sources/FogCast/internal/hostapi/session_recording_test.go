package hostapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

func recordingFixture(footer bool) []byte {
	return recordingFixtureForClock(footer, 61_440_000, 1_000_000_000, 61_440_000)
}

func recordingFixtureForClock(footer bool, clockNum, nsNum, nsDen uint64) []byte {
	var stream bytes.Buffer
	add := func(kind string, w, h uint16, seq, ticks uint64) {
		stream.WriteString(kind)
		for _, n := range []uint16{w, h} {
			binary.Write(&stream, binary.LittleEndian, n)
		}
		binary.Write(&stream, binary.LittleEndian, seq)
		binary.Write(&stream, binary.LittleEndian, ticks)
	}
	ns := func(ticks uint64) uint64 { return (ticks/nsDen)*nsNum + (ticks%nsDen)*nsNum/nsDen }
	pixels := make([]byte, 320*400*4)
	base := clockNum
	for i := uint64(0); i < 3; i++ {
		add("FVC2", 320, 400, i+1, ns(base+i*(clockNum*1796/125875)))
		binary.Write(&stream, binary.LittleEndian, crc32.ChecksumIEEE(pixels))
		stream.Write(pixels)
	}
	for i := uint64(0); i < 9; i++ {
		add("FAC1", 256, 0, i+1, ns(base+i*(clockNum*256/48_000)))
		stream.Write(make([]byte, 512))
	}
	if footer {
		add("FVE1", 0, 0, 3, 9)
	}
	return stream.Bytes()
}

// Exercise the actual TCP prefix, independent terminal receipt, repository
// encoder, and file publication together. A record-aligned truncation still
// contains valid video and PCM and must fail even with a successful receipt.
func TestNativeRecordingPublication(t *testing.T) {
	encoder, err := filepath.Abs("../../../../scripts/pc386_native_capture.py")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(encoder); err != nil {
		t.Skip("FES encoder not present")
	}
	for _, tool := range []string{"ffmpeg", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	for _, tc := range []struct {
		name, state                  string
		footer, success              bool
		stopReply, reason, wantError string
	}{
		{name: "complete", state: "complete", footer: true, success: true},
		{name: "record-aligned truncation", state: "complete", wantError: "recording integrity check or encoding failed"},
		{name: "failed producer", state: "failed", footer: true, reason: "video_queue_overflow", wantError: "target video sender queue overflowed"},
		{name: "unknown producer failure", state: "failed", footer: true, reason: "reader implementation details", wantError: "target did not confirm a lossless capture"},
		{name: "failed stop before EOF", state: "complete", footer: true, stopReply: "failed", reason: "transport_timeout", wantError: "target recording sender timed out"},
		{name: "lost stop reply before EOF", state: "complete", footer: true, stopReply: "lost", wantError: "target did not confirm recording stop"},
		{name: "producer failure after lost Stop", state: "failed", footer: true, stopReply: "lost", reason: "video_queue_overflow", wantError: "target did not confirm recording stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			work, err := os.MkdirTemp(dir, ".work")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.Create(filepath.Join(work, "raw"))
			if err != nil {
				t.Fatal(err)
			}
			peer := net.ParseIP("127.0.0.1")
			l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: peer})
			if err != nil {
				t.Fatal(err)
			}
			id, ticket := strings.Repeat("a", 64), strings.Repeat("f", 64)
			r := &hostRecording{result: recordingResult{State: "recording", ID: id}, request: protocol.NativeCaptureRequest{CaptureID: id}}
			lostReply := errors.New("stop response lost")
			abortStarted := make(chan struct{}, 1)
			abortWait, releaseAbort := context.WithCancel(context.Background())
			defer releaseAbort()
			r.control = func(ctx context.Context, req protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error) {
				v := protocol.NativeCaptureResult{CaptureID: req.CaptureID, CaptureState: tc.state}
				if tc.stopReply == "lost" {
					switch req.Action {
					case "stop":
						return protocol.NativeCaptureResult{}, lostReply
					case "abort":
						abortStarted <- struct{}{}
						select {
						case <-abortWait.Done():
						case <-ctx.Done():
							t.Error("recording status blocked behind best-effort abort")
						}
					}
				}
				if tc.state == "failed" || (tc.stopReply == "failed" && req.Action == "stop") {
					v.CaptureState = "failed"
					v.CaptureError = tc.reason
				}
				return v, nil
			}
			m := &recordingManager{dir: dir, encoder: encoder, current: r}
			completed := make(chan struct{})
			go func() { m.finish(r, work, l, peer, ticket, raw); close(completed) }()
			if tc.stopReply != "" {
				for _, action := range []string{"stop", "status"} {
					result, err := m.currentAction(context.Background(), r.session, r.binding, id, action)
					if tc.stopReply == "lost" && action == "stop" {
						if !errors.Is(err, lostReply) {
							t.Fatalf("lost stop reply = %v", err)
						}
						continue
					}
					if err != nil || result.State != "failed" || result.Error != tc.wantError || result.ID != id || result.File != "" {
						t.Fatalf("immediate %s = %+v, %v", action, result, err)
					}
				}
				// The same Start is idempotent during the old spool cleanup.
				result, err := m.start(context.Background(), r.session, r.binding, fogcast.RecordingSource{}, nil)
				if err != nil || result.State != "failed" || result.ID != id {
					t.Fatalf("repeated start = %+v, %v", result, err)
				}
			}
			if tc.stopReply == "lost" {
				select {
				case <-abortStarted:
				case <-time.After(time.Second):
					t.Fatal("lost stop reply did not abort its bound capture")
				}
				// The target processed Stop before the response was lost; let the
				// delayed Abort finish after clients could already observe failure.
				releaseAbort()
			}
			for _, prefix := range []string{strings.Repeat("e", 64), ticket} {
				conn, err := net.Dial("tcp4", l.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				data := []byte(prefix + "\n")
				if prefix == ticket {
					data = append(data, recordingFixture(tc.footer)...)
				}
				if _, err := conn.Write(data); err != nil {
					t.Fatal(err)
				}
				conn.Close()
			}
			<-completed
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.success {
				if len(entries) != 1 || r.result.State != "complete" || entries[0].Name() != r.result.File {
					t.Fatalf("%+v, entries=%v", r.result, entries)
				}
			} else if len(entries) != 0 || r.result.State != "failed" || r.result.Error != tc.wantError {
				t.Fatalf("%+v, entries=%v", r.result, entries)
			}
		})
	}
}

type recordingReadFunc func([]byte) (int, error)

func (fn recordingReadFunc) Read(p []byte) (int, error) { return fn(p) }

type recordingWriteFunc func([]byte) (int, error)

func (fn recordingWriteFunc) Write(p []byte) (int, error) { return fn(p) }

func TestRecordingSpoolTracksReadAndDiskPressure(t *testing.T) {
	const blocks = 3
	wire := bytes.Repeat([]byte{0xfd}, blocks*(256<<10))
	reader := bytes.NewReader(wire)
	readEOF := make(chan struct{})
	releaseWriter := make(chan struct{})
	var file bytes.Buffer
	src := recordingReadFunc(func(p []byte) (int, error) {
		n, err := reader.Read(p)
		if err == io.EOF {
			close(readEOF)
		}
		return n, err
	})
	dst := recordingWriteFunc(func(p []byte) (int, error) {
		<-releaseWriter
		return file.Write(p)
	})
	type result struct {
		stats recordingSpoolStats
		err   error
	}
	done := make(chan result, 1)
	go func() {
		stats, err := spoolRecording(src, dst, int64(len(wire)), func() error { return nil })
		done <- result{stats, err}
	}()
	select {
	case <-readEOF:
		close(releaseWriter)
	case <-time.After(5 * time.Second):
		close(releaseWriter)
		t.Fatal("receiver could not reach EOF while the writer was blocked")
	}
	select {
	case result := <-done:
		s := result.stats
		if result.err != nil || !bytes.Equal(file.Bytes(), wire) {
			t.Fatalf("spooled recording differs from source, err=%v", result.err)
		}
		if s.bytesReceived != int64(len(wire)) || s.bytesWritten != s.bytesReceived || s.queuePeakBlocks != blocks ||
			s.peakAllocatedBlocks != blocks+1 || s.readCalls != blocks+1 || s.writeCalls != blocks || s.bufferWaits != 0 || s.failureStage != "" {
			t.Fatalf("unexpected aggregate spool counters: %+v", s)
		}
		if s.maxReadGap <= 0 || s.maxReadTime <= 0 || s.maxWriteTime <= 0 || s.receiveTime <= 0 || s.spoolTime < s.receiveTime {
			t.Fatalf("missing or inconsistent spool timings: %+v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("receiver did not finish draining its writer")
	}
}

func TestRecordingSpoolReportsWriteFailure(t *testing.T) {
	src := strings.NewReader("pc386")
	dst := recordingWriteFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
	s, err := spoolRecording(src, dst, 100, func() error { return nil })
	if !errors.Is(err, io.ErrShortWrite) || s.failureStage != "write" || s.bytesReceived != 5 || s.bytesWritten != 4 {
		t.Fatalf("short write: stats=%+v err=%v", s, err)
	}
}

func TestRecordingKeepsMatchedReaderFailureWhenListenerCloses(t *testing.T) {
	for _, matched := range []bool{true, false} {
		name := "matched"
		wantError := "target could not connect to the recording receiver"
		if !matched {
			name = "different capture"
			wantError = "recording stream interrupted or spool failed"
		}
		t.Run(name, func(t *testing.T) {
			work := t.TempDir()
			raw, err := os.Create(filepath.Join(work, "raw"))
			if err != nil {
				t.Fatal(err)
			}
			peer := net.ParseIP("127.0.0.1")
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: peer})
			if err != nil {
				t.Fatal(err)
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("a", 64)
			r := &hostRecording{result: recordingResult{State: "recording", ID: id}, request: protocol.NativeCaptureRequest{CaptureID: id}}
			var actions []string
			r.control = func(ctx context.Context, req protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error) {
				actions = append(actions, req.Action)
				if req.Action == "status" {
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) > 2*time.Second {
						t.Error("terminal reader probe lacked its deadline")
					}
				}
				responseID := id
				if !matched {
					responseID = strings.Repeat("b", 64)
				}
				return protocol.NativeCaptureResult{CaptureID: responseID, CaptureState: "failed", CaptureError: "transport_connect"}, nil
			}
			m := &recordingManager{current: r}
			m.finish(r, work, listener, peer, "", raw)
			if strings.Join(actions, " ") != "status abort" {
				t.Fatalf("expected a terminal probe before abort, got %v", actions)
			}
			if r.result.State != "failed" || r.result.Error != wantError || r.result.File != "" {
				t.Fatalf("got recording %+v, want failed with %q", r.result, wantError)
			}
		})
	}
}

func TestRecordingStaleStop(t *testing.T) {
	b := protocol.DevelopmentMediaBinding{Target: "kit", PackageID: strings.Repeat("6", 64), Generation: 8}
	r := &hostRecording{session: "current", binding: b, result: recordingResult{ID: "current-capture", State: "recording"}}
	m := recordingManager{current: r}
	for _, item := range []struct {
		session, id string
		generation  uint64
	}{{"other", "current-capture", 8}, {"current", "old-capture", 8}, {"current", "current-capture", 7}} {
		wrong := b
		wrong.Generation = item.generation
		if _, err := m.currentAction(context.Background(), item.session, wrong, item.id, "stop"); err == nil {
			t.Fatal("accepted stale stop")
		}
	}
}

func TestNativeRecordingPassesModelSourceClockToEncoder(t *testing.T) {
	encoder, err := filepath.Abs("../../../../scripts/pc386_native_capture.py")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(encoder); err != nil {
		t.Skip("FES encoder not present")
	}
	for _, tool := range []string{"ffmpeg", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	for _, tc := range []struct {
		sourceClock               string
		clockNum, clockDen        uint64
		nsNum, nsDen              uint64
	}{
		{sourceClock: "de25-486dx", clockNum: 2_350_000_000, clockDen: 21, nsNum: 420, nsDen: 47},
		{sourceClock: "de25-pcp5", clockNum: 9_400_000_000, clockDen: 153, nsNum: 765, nsDen: 47},
	} {
		t.Run(tc.sourceClock, func(t *testing.T) {
			dir := t.TempDir()
			work, err := os.MkdirTemp(dir, ".work")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.Create(filepath.Join(work, "raw"))
			if err != nil {
				t.Fatal(err)
			}
			peer := net.ParseIP("127.0.0.1")
			l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: peer})
			if err != nil {
				t.Fatal(err)
			}
			id, ticket := strings.Repeat("c", 64), strings.Repeat("d", 64)
			r := &hostRecording{
				result:      recordingResult{State: "recording", ID: id},
				request:     protocol.NativeCaptureRequest{CaptureID: id},
				sourceClock: tc.sourceClock,
				control: func(context.Context, protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error) {
					return protocol.NativeCaptureResult{CaptureID: id, CaptureState: "complete"}, nil
				},
			}
			m := &recordingManager{dir: dir, encoder: encoder, current: r}
			completed := make(chan struct{})
			go func() { m.finish(r, work, l, peer, ticket, raw); close(completed) }()
			var stream bytes.Buffer
			stream.WriteString(ticket + "\n")
			writeRecord := func(kind string, w, h uint16, seq, ticks uint64) {
				stream.WriteString(kind)
				for _, n := range []uint16{w, h} {
					binary.Write(&stream, binary.LittleEndian, n)
				}
				binary.Write(&stream, binary.LittleEndian, seq)
				binary.Write(&stream, binary.LittleEndian, ticks)
			}
			ns := func(ticks uint64) uint64 { return (ticks/tc.nsDen)*tc.nsNum + (ticks%tc.nsDen)*tc.nsNum/tc.nsDen }
			pixels := make([]byte, 320*400*4)
			const base uint64 = 1_000_000
			for i := uint64(0); i < 3; i++ {
				writeRecord("FVC2", 320, 400, i+1, ns(base+(i*tc.clockNum*1796)/(tc.clockDen*125875)))
				binary.Write(&stream, binary.LittleEndian, crc32.ChecksumIEEE(pixels))
				stream.Write(pixels)
			}
			for i := uint64(0); i < 9; i++ {
				writeRecord("FAC1", 256, 0, i+1, ns(base+(i*tc.clockNum*256)/(tc.clockDen*48_000)))
				stream.Write(make([]byte, 512))
			}
			writeRecord("FVE1", 0, 0, 3, 9)
			conn, err := net.Dial("tcp4", l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Write(stream.Bytes()); err != nil {
				t.Fatal(err)
			}
			conn.Close()
			<-completed
			if r.result.State != "complete" || r.result.File == "" {
				t.Fatalf("got %+v, want complete", r.result)
			}
		})
	}
}

func TestNativeRecordingEncoderStderrLogged(t *testing.T) {
	encoder, err := filepath.Abs("../../../../scripts/pc386_native_capture.py")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(encoder); err != nil {
		t.Skip("FES encoder not present")
	}
	for _, tool := range []string{"ffmpeg", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	var logBuf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	defer slog.SetDefault(orig)

	dir := t.TempDir()
	work, err := os.MkdirTemp(dir, ".work")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.Create(filepath.Join(work, "raw"))
	if err != nil {
		t.Fatal(err)
	}
	peer := net.ParseIP("127.0.0.1")
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: peer})
	if err != nil {
		t.Fatal(err)
	}
	id, ticket := strings.Repeat("b", 64), strings.Repeat("c", 64)
	r := &hostRecording{result: recordingResult{State: "recording", ID: id}, request: protocol.NativeCaptureRequest{CaptureID: id}}
	r.control = func(_ context.Context, req protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error) {
		return protocol.NativeCaptureResult{CaptureID: req.CaptureID, CaptureState: "complete"}, nil
	}
	m := &recordingManager{dir: dir, encoder: encoder, current: r}
	completed := make(chan struct{})
	go func() { m.finish(r, work, l, peer, ticket, raw); close(completed) }()
	conn, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(append([]byte(ticket+"\n"), recordingFixture(false)...)); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	<-completed
	if r.result.State != "failed" || r.result.Error != "recording integrity check or encoding failed" {
		t.Fatalf("got %+v, want encoder failure", r.result)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "native recording encoder failed") || !strings.Contains(logged, "missing capture completion record") {
		t.Fatalf("expected encoder stderr in slog output, got: %s", logged)
	}
}
