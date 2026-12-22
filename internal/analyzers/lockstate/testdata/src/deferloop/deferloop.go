package deferloop

import "sync"

func deferloopReported(xs []int) {
	var mu sync.Mutex
	for _, x := range xs {
		mu.Lock()
		defer mu.Unlock() // want "the deferred unlock runs at function exit"
		_ = x
	}
}

func deferloopSilent(xs []int) int {
	var mu sync.Mutex
	for _, x := range xs {
		mu.Lock()
		defer mu.Unlock()
		_ = x
		return 1
	}
	return 0
}

func deferloopSilent2(xs []int) {
	var mu sync.Mutex
	for _, x := range xs {
		mu.Lock()
		_ = x
		mu.Unlock()
	}
}

func deferloopSilent3(xs []int) {
	for _, x := range xs {
		defer println(x)
	}
}

func deferloopFreshSilent(n int) {
	for range n {
		var mu sync.Mutex
		mu.Lock()
		defer mu.Unlock()
	}
}

func deferloopFreshStructFieldSilent() {
	for range 2 {
		var s struct{ mu sync.Mutex }
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock()
			break
		}
	}
}

type deferloopMutexAlias = sync.Mutex

func deferloopFreshAliasSilent() {
	for range 2 {
		var mu deferloopMutexAlias
		mu.Lock()
		defer mu.Unlock()
	}
}

func deferloopUnlockedSilent(xs []int) {
	var mu sync.RWMutex
	for i := 0; i < len(xs); i++ {
		mu.RLock()
		defer mu.RUnlock()
		mu.RLock()
		mu.RUnlock()
	}
}

func deferloopNoLockSilent(mu *sync.Mutex) {
	mu.Lock()
	for range 1 {
		defer mu.Unlock()
	}
}

func nextItem() (int, bool) {
	return 0, false
}

func deferloopLeavesSilent() {
	var mu sync.Mutex
	for {
		mu.Lock()
		defer mu.Unlock()
		if _, ok := nextItem(); !ok {
			break
		}
		panic("unexpected item")
	}
}

type deferloopStore struct {
	mu    sync.RWMutex
	items []int
}

func (s *deferloopStore) deferloopReportedFieldReadLock(keys []int) int {
	n := 0
	for _, k := range keys {
		s.mu.RLock()
		defer s.mu.RUnlock() // want "the deferred unlock runs at function exit"
		n += s.items[k]
	}
	return n
}
