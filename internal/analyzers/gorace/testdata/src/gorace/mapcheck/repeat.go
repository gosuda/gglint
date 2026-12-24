package mapcheck

import "sync"

func privateSemaphore() {
	m := map[int]int{}
	var wg sync.WaitGroup
	for i := range 2 {
		sem := make(chan struct{}, 1)
		wg.Go(func() { // want "m is a map written by this goroutine"
			sem <- struct{}{}
			m[i] = i
			<-sem
		})
	}
	wg.Wait()
}

func sharedSemaphoreAlias() {
	m := map[int]int{}
	var wg sync.WaitGroup
	outer := make(chan struct{}, 1)
	for i := range 2 {
		sem := outer
		wg.Go(func() {
			sem <- struct{}{}
			m[i] = i
			<-sem
		})
	}
	wg.Wait()
}

func oneMapWorker() {
	m := map[int]int{}
	var wg sync.WaitGroup
	for range 1 {
		wg.Go(func() { m[1] = 1 })
	}
	wg.Wait()
}

func concurrentParent() {
	m := map[int]int{}
	var wg sync.WaitGroup
	for range 1 {
		wg.Go(func() { m[1] = 1 }) // want "m is a map written by this goroutine"
	}
	_ = m[1]
	wg.Wait()
}
