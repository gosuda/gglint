package doneskip

import "sync"

func branchDefer(alt, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if alt {
			defer wg.Done()
			return
		}
		if stop {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func laterDefer(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if stop {
			return // want "skips wg.Done"
		}
		defer wg.Done()
	}()
	wg.Wait()
}

func independentGroups(stop bool) {
	var a, b sync.WaitGroup
	a.Add(1)
	b.Add(1)
	go func() {
		defer a.Done()
		unused := func() { defer b.Done() }
		_ = unused
		if stop {
			return // want "skips b.Done"
		}
		b.Done()
	}()
	a.Wait()
	b.Wait()
}

func explicitWaitGroup(stop bool) {
	var workers, tasks sync.WaitGroup
	tasks.Add(1)
	(*sync.WaitGroup).Go(&workers, func() {
		if stop {
			return // want "skips tasks.Done"
		}
		defer tasks.Done()
	})
	tasks.Wait()
	workers.Wait()
}

func priorDefer(alt, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if alt {
			return
		}
		if stop {
			return
		}
	}()
	wg.Wait()
}

func packageGroupBelow(stop bool) {
	packageWG.Add(1)
	go func() {
		if stop {
			return // want "skips packageWG.Done"
		}
		packageWG.Done()
	}()
	packageWG.Wait()
}

var packageWG sync.WaitGroup
