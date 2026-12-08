// want package:"package main" package:"package main"
package main

import (
	_ "runtime"
	_ "unsafe"
)

// runtime/rand.go defines these by pushing legacy_fastrand and legacy_fastrandn.

//go:linkname fastrand runtime.fastrand
func fastrand() uint32

//go:linkname fastrandn runtime.fastrandn
func fastrandn(n uint32) uint32

func main() {
	_ = fastrand() + fastrandn(2)
}
