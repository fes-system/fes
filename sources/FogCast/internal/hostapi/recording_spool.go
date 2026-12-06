package hostapi

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync/atomic"
	"time"
)

type recordingSpoolStats struct {
	bytesReceived, bytesWritten           int64
	readCalls, writeCalls                 int
	queuePeakBlocks, peakAllocatedBlocks  int
	bufferWaits                           int
	receiveTime, spoolTime, maxBufferWait time.Duration
	maxReadGap, maxReadTime, maxWriteTime time.Duration
	failureStage                          string
}

func (s recordingSpoolStats) log(id string) {
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	slog.Info("native recording spool", "capture_id", id,
		"bytes_received", s.bytesReceived, "bytes_written", s.bytesWritten,
		"receive_ms", ms(s.receiveTime), "spool_ms", ms(s.spoolTime),
		"read_calls", s.readCalls, "max_read_gap_ms", ms(s.maxReadGap), "max_read_ms", ms(s.maxReadTime),
		"write_calls", s.writeCalls, "max_write_ms", ms(s.maxWriteTime),
		"queue_peak_blocks", s.queuePeakBlocks, "peak_allocated_blocks", s.peakAllocatedBlocks,
		"buffer_waits", s.bufferWaits, "max_buffer_wait_ms", ms(s.maxBufferWait), "failure_stage", s.failureStage)
}

// DE10 sends the stream back over the same private IPv4 LAN as its agent RPC.
func recordingListener(ctx context.Context, target string) (*net.TCPListener, net.IP, error) {
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", target)
	if err != nil {
		return nil, nil, err
	}
	for _, ip := range ips {
		if !ip.IsPrivate() {
			continue
		}
		route, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: ip, Port: 9})
		if err != nil {
			continue
		}
		local := route.LocalAddr().(*net.UDPAddr).IP
		route.Close()
		if !local.IsPrivate() {
			continue
		}
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: local})
		return l, ip, err
	}
	return nil, nil, errors.New("target has no private IPv4 route")
}

func receiveRecording(listener *net.TCPListener, peer net.IP, ticket string, raw *os.File) (recordingSpoolStats, error) {
	defer listener.Close()
	deadline := time.Now().Add(15 * time.Second)
	if err := listener.SetDeadline(deadline); err != nil {
		return recordingSpoolStats{failureStage: "accept"}, err
	}
	for {
		conn, err := listener.AcceptTCP()
		if err != nil {
			return recordingSpoolStats{failureStage: "accept"}, err
		}
		if !peer.Equal(conn.RemoteAddr().(*net.TCPAddr).IP) {
			conn.Close()
			continue
		}
		conn.SetReadDeadline(minTime(time.Now().Add(2*time.Second), deadline))
		buffered := bufio.NewReaderSize(conn, 64<<10)
		proof := make([]byte, 65)
		_, err = io.ReadFull(buffered, proof)
		if err != nil || subtle.ConstantTimeCompare(proof, []byte(ticket+"\n")) != 1 {
			conn.Close()
			continue
		}
		listener.Close()
		defer conn.Close()
		end := time.Now().Add(1815 * time.Second)
		return spoolRecording(buffered, raw, 65_500_000_000, func() error {
			return conn.SetReadDeadline(minTime(time.Now().Add(12*time.Second), end))
		})
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// While the disk writer flushes, continue receiving into at most 256 MiB.
// Reuse buffers; small reads from TCP must not reserve a MiB for each packet.
func spoolRecording(src io.Reader, dst io.Writer, limit int64, deadline func() error) (recordingSpoolStats, error) {
	const chunkSize = 256 << 10
	const chunks = 1024
	pending := make(chan []byte, chunks)
	free := make(chan []byte, chunks)
	writerDone := make(chan struct{})
	var queued atomic.Int32
	var writeErr error
	var bytesWritten int64
	var writeCalls int
	var maxWriteTime time.Duration
	go func() {
		defer close(writerDone)
		for block := range pending {
			started := time.Now()
			n, e := dst.Write(block)
			maxWriteTime = max(maxWriteTime, time.Since(started))
			bytesWritten += int64(n)
			writeCalls++
			queued.Add(-1)
			if e == nil && n != len(block) {
				e = io.ErrShortWrite
			}
			if e != nil {
				writeErr = e
				return
			}
			free <- block[:cap(block)]
		}
	}()
	var stats recordingSpoolStats
	started := time.Now()
	lastRead := started
	created := 0
	var readErr error
	for readErr == nil {
		var block []byte
		select {
		case <-writerDone:
			readErr = writeErr
		case block = <-free:
		default:
			if created < chunks {
				block = make([]byte, chunkSize)
				created++
			} else {
				waitStarted := time.Now()
				stats.bufferWaits++
				select {
				case block = <-free:
				case <-writerDone:
					readErr = writeErr
				}
				stats.maxBufferWait = max(stats.maxBufferWait, time.Since(waitStarted))
			}
		}
		if readErr != nil {
			break
		}
		if readErr = deadline(); readErr != nil {
			break
		}
		readStarted := time.Now()
		n, err := io.ReadFull(src, block)
		finished := time.Now()
		stats.readCalls++
		stats.maxReadTime = max(stats.maxReadTime, finished.Sub(readStarted))
		stats.bytesReceived += int64(n)
		readErr = err
		if stats.bytesReceived > limit {
			stats.failureStage = "byte_limit"
			readErr = errors.New("recording exceeds byte limit")
			break
		}
		if n > 0 {
			stats.maxReadGap = max(stats.maxReadGap, finished.Sub(lastRead))
			lastRead = finished
			// Include the writer's in-progress block along with queued blocks.
			depth := int(queued.Add(1))
			select {
			case pending <- block[:n]:
				stats.queuePeakBlocks = max(stats.queuePeakBlocks, depth)
			case <-writerDone:
				queued.Add(-1)
				readErr = writeErr
			}
		}
	}
	stats.receiveTime = time.Since(started)
	close(pending)
	<-writerDone
	// The closed writerDone channel publishes the writer's counters.
	stats.spoolTime = time.Since(started)
	stats.peakAllocatedBlocks = created
	stats.bytesWritten = bytesWritten
	stats.writeCalls = writeCalls
	stats.maxWriteTime = maxWriteTime
	if writeErr != nil {
		stats.failureStage = "write"
		return stats, writeErr
	}
	if stats.bytesReceived > 0 && (readErr == io.EOF || readErr == io.ErrUnexpectedEOF) {
		return stats, nil
	}
	if readErr != nil && stats.failureStage == "" {
		stats.failureStage = "read"
	}
	return stats, readErr
}
