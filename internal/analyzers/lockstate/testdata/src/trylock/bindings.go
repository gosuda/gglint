package trylock

import "sync"

func discardedBindings(mu *sync.RWMutex) {
	_, x := mu.TryLock(), 1 // want "result of mu.TryLock is dropped"
	var _ = mu.TryRLock()   // want "result of mu.TryRLock is dropped"
	x, _ = 2, mu.TryLock()  // want "result of mu.TryLock is dropped"
	_ = x
}

func checkedBindings(mu *sync.RWMutex) {
	ok, _ := mu.TryLock(), 1
	if ok {
		mu.Unlock()
	}
	var read, _ = mu.TryRLock(), 2
	if read {
		mu.RUnlock()
	}
}
