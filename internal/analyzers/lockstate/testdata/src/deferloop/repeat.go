package deferloop

import "sync"

func oneIteration() {
	var mu sync.Mutex
	for range 1 {
		mu.Lock()
		defer mu.Unlock()
	}
}

func outerRepeats() {
	var mu sync.Mutex
	for range 2 {
		for range 1 {
			mu.Lock()
			defer mu.Unlock() // want "the deferred unlock runs at function exit"
		}
	}
}

type lockFields struct {
	mu, other *sync.Mutex
}

func replacedField() {
	var s lockFields
	for range 2 {
		s.mu = new(sync.Mutex)
		s.mu.Lock()
		defer s.mu.Unlock()
	}
}

func replacedAncestor() {
	var s struct{ locks lockFields }
	for range 2 {
		s.locks = lockFields{mu: new(sync.Mutex)}
		s.locks.mu.Lock()
		defer s.locks.mu.Unlock()
	}
}

func replacedSibling() {
	s := lockFields{mu: new(sync.Mutex)}
	for range 2 {
		s.other = new(sync.Mutex)
		s.mu.Lock()
		defer s.mu.Unlock() // want "the deferred unlock runs at function exit"
	}
}

func outerReplacement() {
	var s lockFields
	for range 2 {
		s.mu = new(sync.Mutex)
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock() // want "the deferred unlock runs at function exit"
		}
	}
}

func outerReplacementOnce() {
	var s lockFields
	for range 2 {
		s.mu = new(sync.Mutex)
		for range 1 {
			s.mu.Lock()
			defer s.mu.Unlock()
		}
	}
}

func outerReplacementAfterBreak() {
	var s lockFields
	for range 2 {
		s.mu = new(sync.Mutex)
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock()
			break
		}
	}
}

func outerDeclarationAfterBreak() {
	for range 2 {
		var mu sync.Mutex
		for range 2 {
			mu.Lock()
			defer mu.Unlock()
			break
		}
	}
}

func outerSiblingAfterBreak() {
	s := lockFields{mu: new(sync.Mutex)}
	for range 2 {
		s.other = new(sync.Mutex)
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock() // want "the deferred unlock runs at function exit"
			break
		}
	}
}

func outerPointerAliasAfterBreak() {
	var shared sync.Mutex
	for range 2 {
		mu := &shared
		for range 2 {
			mu.Lock()
			defer mu.Unlock() // want "the deferred unlock runs at function exit"
			break
		}
	}
}

func outerFreshPointerAfterBreak() {
	for range 2 {
		mu := new(sync.Mutex)
		for range 2 {
			mu.Lock()
			defer mu.Unlock()
			break
		}
	}
}

func conditionalReplacement(replace bool) {
	s := lockFields{mu: new(sync.Mutex)}
	for range 2 {
		if replace {
			s.mu = new(sync.Mutex)
		}
		s.mu.Lock()
		defer s.mu.Unlock() // want "the deferred unlock runs at function exit"
	}
}

func outerInitializerSiblingAfterBreak(shared *sync.Mutex) {
	for range 2 {
		s := lockFields{mu: shared, other: new(sync.Mutex)}
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock() // want "the deferred unlock runs at function exit"
			break
		}
	}
}

func outerOmittedFreshFieldAfterBreak() {
	for range 2 {
		s := struct {
			mu    sync.Mutex
			other *sync.Mutex
		}{other: new(sync.Mutex)}
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock()
			break
		}
	}
}

type lockHolderFields struct {
	mu    sync.Mutex
	other *sync.Mutex
}

func outerNewHolderFreshFieldAfterBreak() {
	for range 2 {
		s := new(lockHolderFields)
		for range 2 {
			s.mu.Lock()
			defer s.mu.Unlock()
			break
		}
	}
}

func skippedAllocationBeforeContinue(skip bool) {
	s := new(lockHolderFields)
	for range 2 {
		s.mu.Lock()
		defer s.mu.Unlock() // want "the deferred unlock runs at function exit"
		if skip {
			continue
		}
		s = new(lockHolderFields)
	}
}

func sameReceiverSeparateLoops() {
	var mu sync.Mutex
	for range 2 {
		mu.Lock()
		defer mu.Unlock()
		mu.Unlock()
	}
	for range 2 {
		mu.Lock()
		defer mu.Unlock() // want "the deferred unlock runs at function exit"
	}
}

func outerInitializerInnerBreak(n int) {
	var mu sync.Mutex
	p := &mu
	for p = &mu; n > 0; n-- {
		for range 2 {
			p.Lock()
			defer p.Unlock() // want "the deferred unlock runs at function exit"
			break
		}
	}
}
