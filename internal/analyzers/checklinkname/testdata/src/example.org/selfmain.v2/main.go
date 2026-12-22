package main

import (
	_ "unsafe"
)

//go:linkname scale example.org/selfmain.v2.scale
func scale(x int) int { return x * 2 }

//go:linkname halve example.org/selfmain%2ev2.halve
func halve(x int) int { return x / 2 }

func main() {
	_ = scale(4) + halve(4)
}
