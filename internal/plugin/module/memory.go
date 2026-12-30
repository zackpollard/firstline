package module

import (
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"sync/atomic"
)

const (
	// page is the unit in which a module's memory grows.
	page = 64 << 10
	// own is what stays free for the process itself: frames, JSON, and garbage that waits. Making a module
	// for a call leaves 2 to 4 MB of that, whatever the call does.
	own = 40 << 20
	// garbage is how much of that is worth a collection.
	garbage = 16 << 20
)

// Share gets this process ready for so many calls at once. They have the memory together that the
// process's limit leaves, and no more. It belongs behind everything that's done once.
func (p *Program) Share(calls int) {
	if free := spare(); free > 0 {
		p.room.most = max(0, free-own)
	}
	// Go can't interrupt a module, so each has a processor, and so has whoever reads the pipe.
	runtime.GOMAXPROCS(calls + 1)
	debug.SetGCPercent(-1)
	debug.SetMemoryLimit(int64(sample("/memory/classes/total:bytes") + own*4/5)) //nolint:gosec // it fits this process
	p.quiet = &quiet{live: heap()}
}

// room is the memory that all the calls in one process have together. The process has a limit as well,
// but whoever runs into that one ends it with everybody in it, and running into this one is an answer.
type room struct {
	most int64
	used atomic.Int64
}

// take asks for some of the room. If there's too little, crowded says whether others have the rest.
func (r *room) take(n, mine int64) (ok, crowded bool) {
	if used := r.used.Add(n); used > r.most {
		return false, r.used.Add(-n) > mine
	}
	return true, false
}

// quiet collects garbage while nobody calculates. A collection has to stop everybody for a moment, and
// waits for a module that calculates, while all the others wait for the collection. So with Go's own
// times one module would hold up the rest. Only at the limit it still happens whenever it has to.
type quiet struct {
	mu   sync.Mutex
	busy int
	live uint64
}

func (q *quiet) begin() {
	if q != nil {
		q.mu.Lock() // which waits for a collection
		defer q.mu.Unlock()
		q.busy++
	}
}

func (q *quiet) end() {
	if q == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.busy--; q.busy == 0 && heap() > q.live+garbage {
		go q.collect() // the answer doesn't wait for it
	}
}

func (q *quiet) collect() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.busy == 0 {
		runtime.GC()
		q.live = heap()
	}
}

func heap() uint64 { return sample("/memory/classes/heap/objects:bytes") }

func sample(name string) uint64 {
	m := []metrics.Sample{{Name: name}}
	metrics.Read(m)
	return m[0].Value.Uint64()
}
