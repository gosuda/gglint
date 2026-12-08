// want package:"package main" package:"package main"
package main

import (
	_ "sync"
	_ "unsafe"
)

// runtime/proc.go defines these by pushing sync_runtime_canSpin and sync_runtime_doSpin.

//go:linkname canSpin sync.runtime_canSpin
func canSpin(i int) bool

//go:linkname doSpin sync.runtime_doSpin
func doSpin()

func main() {
	if canSpin(0) {
		doSpin()
	}
}
