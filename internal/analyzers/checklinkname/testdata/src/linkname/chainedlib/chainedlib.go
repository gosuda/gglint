package chainedlib

import _ "unsafe"

//go:linkname first linkname/chainedlib.second
func first(n int) int { return n }

//go:linkname second linkname/chainedlib.third
func second(s string) string { return s }
