//go:build linux

package rooms

import (
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// readThreadUsage reads the calling OS thread's CPU time, switches, faults
// and block reads: one clock_gettime and one getrusage, the whole cost of a
// sample inside a callback's elapsed window. The caller keeps its goroutine
// locked to that thread between samples.
func readThreadUsage() (threadUsage, bool) {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &ts) != nil {
		return threadUsage{}, false
	}
	var ru unix.Rusage
	if unix.Getrusage(unix.RUSAGE_THREAD, &ru) != nil {
		return threadUsage{}, false
	}
	return threadUsage{
		cpu:         time.Duration(ts.Nano()),
		voluntary:   int64(ru.Nvcsw),
		involuntary: int64(ru.Nivcsw),
		majorFaults: int64(ru.Majflt),
		minorFaults: int64(ru.Minflt),
		blocksRead:  int64(ru.Inblock),
	}, true
}

// threadCPUSupported says currentThread reads a thread's CPU time here.
const threadCPUSupported = true

// currentThread is the calling OS thread's id and CPU time, for the ends of
// a usage window.
func currentThread() (tid int, cpu time.Duration, ok bool) {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &ts) != nil {
		return 0, 0, false
	}
	return unix.Gettid(), time.Duration(ts.Nano()), true
}

// schedstatReader reads the calling thread's run-queue wait from
// /proc/thread-self/schedstat ("<cpu ns> <run delay ns> <timeslices>"). The
// file needs CONFIG_SCHED_INFO; the locked DE10-Nano kernel (5.15.1-MiSTer)
// has it. Where it is missing or unreadable the field is omitted.
//
// Opening the file costs several times the rest of a sample, so the reader
// keeps it open for the thread that opened it and reopens only when a callback
// runs on another thread. A cached file whose thread has exited fails its read
// (even if the thread id is reused), and the reader opens the current one.
// os.File closes a file the Instance drops without Close. A read is one
// pread on its descriptor: os.File.ReadAt would pread again at the end of the
// short line to fill the buffer, which costs a second syscall for EOF.
type schedstatReader struct {
	tid int
	f   *os.File
	fd  int
	buf [96]byte
}

func (s *schedstatReader) runDelay() (time.Duration, bool) {
	tid := unix.Gettid()
	for attempt := 0; attempt < 2; attempt++ {
		if s.f == nil || s.tid != tid || attempt > 0 {
			s.close()
			f, err := os.Open("/proc/thread-self/schedstat")
			if err != nil {
				return 0, false
			}
			s.f, s.fd, s.tid = f, int(f.Fd()), tid
		}
		if n, err := unix.Pread(s.fd, s.buf[:], 0); err == nil && n > 0 {
			return parseRunDelay(s.buf[:n])
		}
	}
	return 0, false
}

func (s *schedstatReader) close() {
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
}

// parseRunDelay returns the second space-separated decimal field.
func parseRunDelay(b []byte) (time.Duration, bool) {
	i := 0
	for i < len(b) && b[i] != ' ' {
		i++
	}
	i++
	var v int64
	digits := 0
	for ; i < len(b) && b[i] >= '0' && b[i] <= '9'; i++ {
		v = v*10 + int64(b[i]-'0')
		digits++
	}
	if digits == 0 {
		return 0, false
	}
	return time.Duration(v), true
}

// Sample the pinned thread while it is still stalled. Once Lua returns,
// wchan would describe the reader itself. Never wait for procfs on the UI.
func (g *cpuGuard) watchWait() *time.Timer {
	tid := unix.Gettid()
	return time.AfterFunc(time.Until(g.next), func() {
		b, err := os.ReadFile("/proc/self/task/" + strconv.Itoa(tid) + "/wchan")
		if w := strings.TrimSpace(string(b)); err == nil && w != "" && w != "0" {
			g.wait.Store(&w)
		}
	})
}
