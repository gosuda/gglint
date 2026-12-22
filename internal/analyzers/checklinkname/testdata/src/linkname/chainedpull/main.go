package main

import (
	_ "unsafe"

	_ "linkname/chainedlib"
)

//go:linkname useSecond linkname/chainedlib.second
func useSecond(n int) int

//go:linkname useThird linkname/chainedlib.third
func useThird(s string) string

func main() {
	_ = useSecond(1)
	_ = useThird("x")
}
