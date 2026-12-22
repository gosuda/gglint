package orphansend

func eagerSendValue(out chan int) {
	ch := make(chan int)
	go func() { ch <- 1 }()
	select {
	case out <- <-ch:
	default:
		return
	}
}
