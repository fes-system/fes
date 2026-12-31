package catalog

import (
	"context"
	"sort"
	"sync"
)

// shareOpeners files of a network share are opened at once. Opening a zip
// and reading its list of files is a handful of round trips, which the scan
// would otherwise wait for one file after another.
const shareOpeners = 8

// foundCandidates is what a scan has found so far, in the order it was
// settled. With files opened ahead that is not the folder's order, which
// sorted restores.
type foundCandidates struct {
	list  []Candidate
	slots []int
	next  int
}

func (f *foundCandidates) slot() int {
	f.next++
	return f.next
}

func (f *foundCandidates) add(slot int, candidates ...Candidate) {
	f.list = append(f.list, candidates...)
	for range candidates {
		f.slots = append(f.slots, slot)
	}
}

func (f *foundCandidates) Len() int           { return len(f.list) }
func (f *foundCandidates) Less(i, j int) bool { return f.slots[i] < f.slots[j] }
func (f *foundCandidates) Swap(i, j int) {
	f.list[i], f.list[j] = f.list[j], f.list[i]
	f.slots[i], f.slots[j] = f.slots[j], f.slots[i]
}

// sorted is a copy in the folder's order: the saver counts on list as it is.
func (f *foundCandidates) sorted() []Candidate {
	ordered := foundCandidates{list: append([]Candidate(nil), f.list...), slots: append([]int(nil), f.slots...)}
	if !sort.IsSorted(&ordered) {
		sort.Stable(&ordered)
	}
	return ordered.list
}

// openAhead opens files on several goroutines while the walk goes on. The
// walk's goroutine alone hands in work and takes results.
type openAhead struct {
	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
	results chan openedFile
	waiting int // handed in, not taken yet

	mu     sync.Mutex
	more   *sync.Cond
	queue  []openJob
	closed bool
}

type openJob struct {
	slot int
	open func() []Candidate
}

type openedFile struct {
	slot  int
	found []Candidate
}

func newOpenAhead(ctx context.Context, openers int) *openAhead {
	a := &openAhead{results: make(chan openedFile, openers)}
	a.ctx, a.cancel = context.WithCancel(ctx)
	a.more = sync.NewCond(&a.mu)
	for range openers {
		a.workers.Go(a.work)
	}
	return a
}

func (a *openAhead) work() {
	for {
		a.mu.Lock()
		for len(a.queue) == 0 && !a.closed {
			a.more.Wait()
		}
		if a.closed || a.ctx.Err() != nil {
			a.mu.Unlock()
			return
		}
		job := a.queue[0]
		a.queue = a.queue[1:]
		a.mu.Unlock()
		select {
		case a.results <- openedFile{job.slot, job.open()}:
		case <-a.ctx.Done():
			return
		}
	}
}

func (a *openAhead) hand(slot int, open func() []Candidate) {
	a.waiting++
	a.mu.Lock()
	a.queue = append(a.queue, openJob{slot, open})
	a.mu.Unlock()
	a.more.Signal()
}

// ready takes a result if one is there.
func (a *openAhead) ready() (openedFile, bool) {
	select {
	case result := <-a.results:
		a.waiting--
		return result, true
	default:
		return openedFile{}, false
	}
}

// wait takes the next result, and fails when the scan is stopped.
func (a *openAhead) wait() (openedFile, error) {
	select {
	case result := <-a.results:
		a.waiting--
		return result, nil
	case <-a.ctx.Done():
		return openedFile{}, a.ctx.Err()
	}
}

// stop ends the workers, and returns once none has a file open: the scan
// closes its root next.
func (a *openAhead) stop() {
	a.cancel()
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	a.more.Broadcast()
	a.workers.Wait()
}

// eachAhead calls do for 0 to n-1, on several goroutines when openers is
// above 1, until ctx ends.
func eachAhead(ctx context.Context, openers, n int, do func(int)) error {
	var workers sync.WaitGroup
	next := make(chan int)
	for range max(1, min(openers, n)) {
		workers.Go(func() {
			for i := range next {
				do(i)
			}
		})
	}
	for i := 0; i < n && ctx.Err() == nil; i++ {
		next <- i
	}
	close(next)
	workers.Wait()
	return ctx.Err()
}
