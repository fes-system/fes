// SPDX-License-Identifier: GPL-3.0-or-later

package atapaged

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sort"
	"strings"
	"sync"
	"time"
)

// Diagnostic only, never for main. It shows what fills Go's memory, what the
// garbage collector costs, and how long a goroutine that allocates is held up.
// The memory limit alternates between today's 128 MiB and 148 MiB.
const limitLength = 30 * time.Second

var (
	memTiming sync.Once
	beatSink  []byte
)

type gcState struct {
	assist, dedicated, idle, pause float64
	cycles, allocs, live, goal     uint64
}

func readGC() gcState {
	m := []metrics.Sample{
		{Name: "/cpu/classes/gc/mark/assist:cpu-seconds"}, {Name: "/cpu/classes/gc/mark/dedicated:cpu-seconds"},
		{Name: "/cpu/classes/gc/mark/idle:cpu-seconds"}, {Name: "/cpu/classes/gc/pause:cpu-seconds"},
		{Name: "/gc/cycles/total:gc-cycles"}, {Name: "/gc/heap/allocs:bytes"},
		{Name: "/gc/heap/live:bytes"}, {Name: "/gc/heap/goal:bytes"},
	}
	metrics.Read(m)
	return gcState{m[0].Value.Float64(), m[1].Value.Float64(), m[2].Value.Float64(), m[3].Value.Float64(),
		m[4].Value.Uint64(), m[5].Value.Uint64(), m[6].Value.Uint64(), m[7].Value.Uint64()}
}

func startMemTiming() { memTiming.Do(func() { go beat(); go reportMemory() }) }

// beat does what most of FesOS does, sleep and allocate, and prints long delays.
func beat() {
	for {
		before, began := debug.GCStats{}, time.Now()
		debug.ReadGCStats(&before)
		time.Sleep(20 * time.Millisecond)
		woke := time.Now()
		beatSink = make([]byte, 4096)
		done := time.Now()
		if done.Sub(began) > 200*time.Millisecond {
			after := debug.GCStats{}
			debug.ReadGCStats(&after)
			fmt.Printf("FES_BEAT sleep_ms=%d alloc_ms=%d gcs=%d..%d since_gc_ms=%d\n", woke.Sub(began).Milliseconds(),
				done.Sub(woke).Milliseconds(), before.NumGC, after.NumGC, done.Sub(after.LastGC).Milliseconds())
		}
	}
}

func reportMemory() {
	limits, i, changed := [2]int64{128 << 20, 148 << 20}, 0, time.Now()
	old, oldAlloc := readGC(), map[[32]uintptr]int64{}
	for round := 0; ; round++ {
		time.Sleep(phaseLength)
		now := readGC()
		ms := func(s float64) int { return int(s * 1000) }
		fmt.Printf("FES_GC limit_mib=%d cycles=%d assist_ms=%d worker_ms=%d idle_ms=%d pause_ms=%d alloc_kib=%d live_kib=%d goal_kib=%d\n",
			limits[i]>>20, now.cycles-old.cycles, ms(now.assist-old.assist), ms(now.dedicated-old.dedicated), ms(now.idle-old.idle),
			ms(now.pause-old.pause), (now.allocs-old.allocs)>>10, now.live>>10, now.goal>>10)
		old = now
		if round%3 == 2 {
			printSites(oldAlloc)
		}
		if time.Since(changed) >= limitLength {
			i, changed = 1-i, time.Now()
			debug.SetMemoryLimit(limits[i])
		}
	}
}

// printSites prints the eight places that allocated most since the last time,
// and the eight that hold most.
func printSites(old map[[32]uintptr]int64) {
	n, _ := runtime.MemProfile(nil, true)
	records := make([]runtime.MemProfileRecord, n+50)
	n, ok := runtime.MemProfile(records, true)
	if !ok {
		return
	}
	records = records[:n]
	grown := make([]int64, n)
	order := make([]int, n)
	for i := range records {
		r := &records[i]
		grown[i], order[i] = r.AllocBytes-old[r.Stack0], i
		old[r.Stack0] = r.AllocBytes
	}
	show := func(kind string, value func(int) int64) {
		sort.Slice(order, func(a, b int) bool { return value(order[a]) > value(order[b]) })
		for _, i := range order[:min(8, n)] {
			if value(i) <= 0 {
				return
			}
			fmt.Printf("FES_MEM %s kib=%d %s\n", kind, value(i)>>10, callers(records[i].Stack()))
		}
	}
	show("allocated", func(i int) int64 { return grown[i] })
	show("held", func(i int) int64 { return records[i].InUseBytes() })
}

func callers(stack []uintptr) string {
	var names []string
	frames := runtime.CallersFrames(stack)
	for len(names) < 5 {
		f, more := frames.Next()
		if f.Function != "" && !strings.HasPrefix(f.Function, "runtime.") {
			names = append(names, fmt.Sprintf("%s:%d", f.Function[strings.LastIndexByte(f.Function, '/')+1:], f.Line))
		}
		if !more {
			break
		}
	}
	return strings.Join(names, " < ")
}
