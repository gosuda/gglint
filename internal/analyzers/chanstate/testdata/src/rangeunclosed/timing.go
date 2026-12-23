package rangeunclosed

func deferredClose() {
	ch := make(chan int, 1)
	ch <- 1
	defer close(ch)
	for range ch { // want "cannot close ch in time"
	}
}

func afterRange() {
	ch := make(chan int)
	for range ch { // want "cannot close ch in time"
	}
	close(ch)
}

func beforeRange() {
	ch := make(chan int)
	close(ch)
	for range ch {
	}
}

func producerClose() {
	ch := make(chan int)
	go func() {
		defer close(ch)
		ch <- 1
	}()
	for range ch {
	}
}

func earlierIteration() {
	ch := make(chan int)
	for i := range 2 {
		if i == 1 {
			for range ch {
			}
			return
		}
		close(ch)
	}
}

func closeInsideRange() {
	ch := make(chan int, 1)
	ch <- 1
	for range ch {
		close(ch)
	}
}

func breakThenClose() {
	ch := make(chan int, 1)
	ch <- 1
	for range ch {
		break
	}
	close(ch)
}

func newChannelPerIteration() {
	for {
		ch := make(chan int)
		for range ch { // want "cannot close ch in time"
		}
		close(ch)
	}
}
