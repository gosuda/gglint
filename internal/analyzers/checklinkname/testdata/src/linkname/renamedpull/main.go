package main

import (
	_ "unsafe"

	_ "linkname/renamedlib"
)

// want +2 `remote symbol "old" not defined in package "linkname/renamedlib"`

//go:linkname stale linkname/renamedlib.old
func stale(x int) int

//go:linkname replacement linkname/renamedlib.replacement
func replacement(x int) int

func main() {
	_ = stale(1) + replacement(1)
}
