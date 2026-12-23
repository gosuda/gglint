package renamedlib

import _ "unsafe"

//go:linkname old linkname/renamedlib.replacement
func old(x int) int { return x }
