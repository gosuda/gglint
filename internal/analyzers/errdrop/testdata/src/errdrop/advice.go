package errdrop

import (
	"bufio"
	"errors"
)

func oneResult() error { return errors.New("failed") }

func threeResults(n *int) (int, bool, error) {
	*n = 1
	return 1, false, errors.New("failed")
}

func ignoreOne() error {
	oneResult() // want "return the error, or write _ = oneResult"
	return nil
}

func ignoreTwo(r *bufio.Reader) error {
	r.Discard(2) // want "return the error, or write _, _ = r.Discard"
	return nil
}

func ignoreThree() int {
	var n int
	threeResults(&n) // want "check the error, or write _, _, _ = threeResults"
	return n
}

func explicitDiscards(r *bufio.Reader) {
	var n int
	_ = oneResult()
	_, _ = r.Discard(2)
	_, _, _ = threeResults(&n)
}
