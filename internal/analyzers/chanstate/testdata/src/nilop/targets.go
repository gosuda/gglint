package nilop

import "unsafe"

func indexTarget() {
	var ch chan int
	var a [1]int
	a[<-ch] = 1 // want "ch is declared and never made"
	_ = a
}

func compoundMapTarget(m map[int]int) {
	var ch chan int
	m[<-ch] += 1 // want "ch is declared and never made"
}

func pointerTarget() {
	var ch chan *int
	*(<-ch) = 1 // want "ch is declared and never made"
}

func sendDestination() {
	var destinations chan chan int
	(<-destinations) <- 1 // want "destinations is declared and never made"
}

func selectValue(out chan int) {
	var ch chan int
	select {
	case out <- <-ch: // want "ch is declared and never made"
	default:
		return
	}
}

func selectSendDestination() {
	var destinations chan chan int
	select {
	case (<-destinations) <- 1: // want "destinations is declared and never made"
	default:
	}
}

func selectReceiveChannel() {
	var sources chan chan int
	select {
	case v := <-(<-sources): // want "sources is declared and never made"
		_ = v
	default:
	}
}

func selectTargets(in chan int, m map[int]int, seen map[int]bool) {
	var index, okIndex chan int
	select {
	case m[<-index], seen[<-okIndex] = <-in: // want "index is declared and never made" "okIndex is declared and never made"
	default:
	}
}

func selectDisabled() {
	var ch chan int
	var x int
	select {
	case x = (<-ch):
	case ch <- 1:
	default:
	}
	_ = x
}

func selectSkippedOperands(out chan bool) {
	var ch chan bool
	select {
	case out <- (false && <-ch):
	case out <- unsafe.Sizeof(<-ch) == 1:
	default:
	}
}

func madeTarget(m map[int]int) {
	ch := make(chan int, 1)
	ch <- 1
	m[<-ch] = 1
}

func selectTargetDisabledByNilSource() {
	var index, source chan int
	m := map[int]int{}
	select {
	case m[<-index] = <-source:
	default:
	}
	_ = m
}

func destinationInitializer(ch *chan int) []chan int {
	*ch = make(chan int, 1)
	*ch <- 0
	return []chan int{make(chan int, 1)}
}

func destinationInitializesBeforeReceive() {
	var ch chan int
	destinationInitializer(&ch)[<-ch] <- 1
}

func lenOfNilChannelDoesNotHandoff() {
	var ch chan int
	make(chan int, len(ch)+1) <- 1
	<-ch // want "ch is declared and never made"
}
