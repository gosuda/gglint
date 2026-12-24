package fanout

import "sync"

func iterationMutex() int {
	var n int
	var wg sync.WaitGroup
	for range 2 {
		var mu sync.Mutex
		wg.Go(func() {
			mu.Lock()
			n++ // want "n is written by every goroutine"
			mu.Unlock()
		})
	}
	wg.Wait()
	return n
}

func sharedAlias() int {
	var n int
	var wg sync.WaitGroup
	var shared sync.Mutex
	for range 2 {
		mu := &shared
		wg.Go(func() {
			mu.Lock()
			n++
			mu.Unlock()
		})
	}
	wg.Wait()
	return n
}

func iterationToken() int {
	var n int
	var wg sync.WaitGroup
	for range 2 {
		token := make(chan struct{}, 1)
		token <- struct{}{}
		wg.Go(func() {
			<-token
			n++ // want "n is written by every goroutine"
			token <- struct{}{}
		})
	}
	wg.Wait()
	return n
}

func atMostOneWorker() int {
	var n int
	var wg sync.WaitGroup
	for range 0 {
		wg.Go(func() { n++ })
	}
	for range 1 {
		wg.Go(func() { n++ })
	}
	wg.Wait()
	return n
}

func repeatedOuter() int {
	var n int
	var wg sync.WaitGroup
	for range 2 {
		for range 1 {
			wg.Go(func() { n++ }) // want "n is written by every goroutine"
		}
	}
	wg.Wait()
	return n
}
