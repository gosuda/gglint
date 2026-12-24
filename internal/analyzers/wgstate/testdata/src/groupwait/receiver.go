package groupwait

import "golang.org/x/sync/errgroup"

func explicitGo() error {
	var g errgroup.Group
	(*errgroup.Group).Go(&g, func() error {
		return g.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func explicitTryGo() {
	var g errgroup.Group
	(*errgroup.Group).TryGo(&g, func() error {
		return (*errgroup.Group).Wait(&g) // want "so it waits for itself"
	})
}

func rebound() error {
	var a, b errgroup.Group
	p := &a
	p.Go(func() error {
		p = &b
		return p.Wait()
	})
	return a.Wait()
}

func updatedSibling(stop bool) error {
	var g, other errgroup.Group
	s := struct{ first, next *errgroup.Group }{&g, nil}
	s.first.Go(func() error {
		s.next = &other
		if stop {
			s.first = &other
			return s.first.Wait()
		}
		return s.first.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func explicitNamed() {
	var g errgroup.Group
	(*errgroup.Group).Go(&g, work)
}

func conditionalRebind(stop bool) error {
	var g, other errgroup.Group
	p := &g
	p.Go(func() error {
		if stop {
			p = &other
		}
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func bothBranchesRebind(stop bool) error {
	var g, a, b errgroup.Group
	p := &g
	p.Go(func() error {
		if stop {
			p = &a
		} else {
			p = &b
		}
		return p.Wait()
	})
	return g.Wait()
}

func sameGroupAssignment() error {
	var g errgroup.Group
	p := &g
	p.Go(func() error {
		p = &g
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func restoredGroupAssignment() error {
	var g, other errgroup.Group
	p := &g
	p.Go(func() error {
		p = &other
		p = &g
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func rangeReceiverCanBeEmpty(groups []*errgroup.Group) error {
	var g errgroup.Group
	p := &g
	p.Go(func() error {
		for _, p = range groups {
		}
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func reboundBeforeLaunch() error {
	var a, b errgroup.Group
	p := &a
	p = &b
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func localAllocationAlias() error {
	var g errgroup.Group
	p := &g
	p.Go(func() error {
		other := new(errgroup.Group)
		p = other
		return p.Wait()
	})
	return g.Wait()
}

func overwrittenBeforeLaunch(stop bool) error {
	var g, other errgroup.Group
	p := &g
	if stop {
		p = &other
	}
	p = &g
	p.Go(func() error {
		p = &g
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func allocationAliasSelfWait() error {
	g := new(errgroup.Group)
	p := g
	p.Go(func() error {
		p = g
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func savedAliasSelfWait() error {
	var g errgroup.Group
	saved := &g
	p := saved
	p.Go(func() error {
		p = saved
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func rangeAliasInvalidatedSelfWait() error {
	var g errgroup.Group
	p := &g
	p.Go(func() error {
		other := new(errgroup.Group)
		for _, other = range []*errgroup.Group{p} {
		}
		p = other
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func chainedAliasSelfWait() error {
	var g errgroup.Group
	saved := &g
	other := saved
	p := other
	p.Go(func() error {
		p = other
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func chainedAliasComparedWithRootSelfWait() error {
	var g errgroup.Group
	saved := &g
	other := saved
	p := &g
	p.Go(func() error {
		p = other
		return p.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func skippedBlockBeforeLaunch(useA bool) error {
	var a, b errgroup.Group
	p := &a
	if useA {
		goto launch
	}
	{
		p = &b
		return nil
	}
launch:
	p.Go(func() error {
		p = &b
		return p.Wait()
	})
	return a.Wait()
}

func skippedConditionalLoopBeforeLaunch(skip bool, a, spare errgroup.Group) error {
	p := &a
	for skip {
		p = &spare
		return nil
	}
	p.Go(func() error {
		p = &spare
		return p.Wait()
	})
	return a.Wait()
}

func tryGoMultipleAssignmentUsesPriorReceiver() error {
	var a, b errgroup.Group
	p := &a
	p, _ = &b, p.TryGo(func() error {
		p = &b
		return p.Wait()
	})
	return a.Wait()
}

func repeatedTryGoUsesLaterReceiver() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		started := make(chan struct{})
		p, _ = &b, p.TryGo(func() error {
			<-started
			p = &b
			return p.Wait() // want "so it waits for itself"
		})
		close(started)
		if i == 0 {
			_ = a.Wait()
		}
	}
	return a.Wait()
}

func repeatedTryGoDifferentCallbackReceiver() error {
	var a, b, c errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		started := make(chan struct{})
		p, _ = &b, p.TryGo(func() error {
			<-started
			p = &c
			return p.Wait()
		})
		close(started)
		if i == 0 {
			_ = a.Wait()
		}
	}
	return a.Wait()
}

func repeatedTryGoResetBeforeLaunch() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		p = &a
		p, _ = &b, p.TryGo(func() error {
			p = &b
			return p.Wait()
		})
	}
	return a.Wait()
}

func repeatedTryGoResetAfterLaunch() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		p, _ = &b, p.TryGo(func() error {
			p = &b
			return p.Wait()
		})
		p = &a
	}
	return a.Wait()
}

func repeatedTryGoSelfAssignmentPreservesReceiver() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		started := make(chan struct{})
		p, _ = &b, p.TryGo(func() error {
			<-started
			p = &b
			return p.Wait() // want "so it waits for itself"
		})
		p = p
		close(started)
		if i == 0 {
			_ = a.Wait()
		}
	}
	return a.Wait()
}

func returningTupleWritePreservesBinding(skip bool, groups map[string]*errgroup.Group) error {
	var a errgroup.Group
	p := &a
	if skip {
		p, _ = groups["spare"]
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func repeatedTryGoFreshResetBeforeLaunch() error {
	var a, b errgroup.Group
	p := &a
	for range 2 {
		p = new(errgroup.Group)
		launched := p
		started := make(chan struct{})
		p, _ = &b, p.TryGo(func() error {
			<-started
			p = &b
			return p.Wait()
		})
		close(started)
		_ = launched.Wait()
	}
	return a.Wait()
}

func deferredTupleWriteDoesNotHideSelfWait(groups map[string]*errgroup.Group) error {
	var a errgroup.Group
	p := &a
	defer func() { p, _ = groups["spare"] }()
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func returningBranchWriteDoesNotHideSelfWait(skip bool) error {
	var a, b errgroup.Group
	p := &a
	if skip {
		p = &b
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func fieldInitialValueSelfWait() error {
	var g errgroup.Group
	s := struct{ first *errgroup.Group }{&g}
	s.first.Go(func() error {
		s.first = &g
		return s.first.Wait() // want "so it waits for itself"
	})
	return g.Wait()
}

func outerRebindingBeforeNestedLaunch() error {
	var a, b errgroup.Group
	p := &a
	p = &b
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}()
	return b.Wait()
}

func nestedCapturedAliasSelfWait() error {
	var a errgroup.Group
	p := &a
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}()
	return a.Wait()
}

func nestedCapturedSkippedAssignment(skip bool) error {
	var a, b errgroup.Group
	p := &a
	if skip {
		goto launch
	}
	p = &b
launch:
	func() {
		p.Go(func() error {
			p = &b
			return p.Wait()
		})
	}()
	return a.Wait()
}

func nestedCapturedLoopBackedgeRebinding() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		if i == 1 {
			func() {
				p.Go(func() error {
					p = &a
					return p.Wait()
				})
			}()
			_ = b.Wait()
		}
		p = &b
	}
	return a.Wait()
}

func nestedCapturedPostLaunchWritePreservesWarning() error {
	var a, b errgroup.Group
	p := &a
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}()
	_ = a.Wait()
	p = &b
	return nil
}

func directLiteralOuterWriteBeforeNestedLaunch() error {
	var a, b errgroup.Group
	p := &a
	func() { p = &b }()
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}()
	return b.Wait()
}

func conditionalInnerRebindingDoesNotHideSelfWait(switchGroup bool) error {
	var a, b errgroup.Group
	p := &a
	func() {
		if switchGroup {
			func() { p = &b }()
		}
	}()
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}()
	return a.Wait()
}

func directLiteralRestoredOuterWriteSelfWait() error {
	var a, b errgroup.Group
	p := &a
	func() {
		p = &b
		p = &a
	}()
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}()
	return a.Wait()
}

func exhaustiveConditionalRebindingBeforeLaunch(switchGroup bool) error {
	var a, b errgroup.Group
	p := &a
	func() {
		if switchGroup {
			func() { p = &b }()
		} else {
			p = &b
		}
	}()
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}()
	return a.Wait()
}

func optionalThenUnconditionalRebindingBeforeLaunch(switchGroup bool) error {
	var a, b, c errgroup.Group
	p := &a
	func() {
		if switchGroup {
			func() { p = &b }()
		}
		func() { p = &c }()
	}()
	func() {
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}()
	return a.Wait()
}

func conditionalLiteralWriteDoesNotHideSelfWait(swap bool) error {
	var a, b errgroup.Group
	p := &a
	func() {
		if swap {
			p = &b
		}
	}()
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func skippedComplementaryRebindingDoesNotHideSelfWait(rebind, choose bool) error {
	var a, b, c errgroup.Group
	p := &a
	if rebind {
		if choose {
			p = &b
		} else {
			p = &c
		}
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func singleIterationConditionalWriteDoesNotHideSelfWait(swap bool) error {
	var a, b errgroup.Group
	p := &a
	for range 1 {
		if swap {
			p = &b
		}
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}
	return a.Wait()
}

func repeatedConditionalWriteDoesNotHideSelfWait(swap bool) error {
	var a, b errgroup.Group
	p := &a
	for range 2 {
		if swap {
			p = &b
		}
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}
	return a.Wait()
}

func guardedLiteralLaunchUsesReplacement(swap bool) error {
	var a, b errgroup.Group
	p := &a
	if !func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}() {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func guardedLiteralCompoundGateUsesReplacement(swap, stop bool) error {
	var a, b errgroup.Group
	p := &a
	if !func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}() || stop {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func guardedLiteralUnknownReturnKeepsReceiverUnknown(swap bool) error {
	var a, b errgroup.Group
	p := &a
	if !func() bool {
		if !swap {
			return swap
		}
		p = &b
		return true
	}() {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func emptyResultGateStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if swap {
			p = &b
		}
		return false
	}()
	if changed {
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func printSavedResultStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if swap {
			p = &b
		}
		return true
	}()
	println(changed)
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func printNegatedSavedResultStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if swap {
			p = &b
		}
		return true
	}()
	println(!changed)
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return a.Wait()
}

func nestedPrintCopiedResultControlsLaunch(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	launch := false
	println(func(v bool) bool {
		launch = v
		return v
	}(changed))
	if !launch {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func loggingBranchUnknownReturnStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return swap
		}
		p = &b
		return true
	}()
	if changed {
		println("receiver changed")
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return b.Wait()
}

func firstIterationRebindingBeforeLaterLaunch() error {
	var a, b errgroup.Group
	var counts [1]int
	p := &a
	for _, counts[0] = range []int{0} {
	}
	for i := 0; i < 2; i++ {
		if i == 0 {
			p = &b
			continue
		}
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}
	return b.Wait()
}

func guardedLiteralBypassOnLaunchingValueSelfWait(swap bool) error {
	var a, b errgroup.Group
	p := &a
	if func() bool {
		if swap {
			p = &b
		}
		return true
	}() {
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}
	return a.Wait()
}

func skippedSetupIterationStillSelfWaits(skipSetup bool) error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		if skipSetup && i == 0 {
			continue
		}
		if i == 0 {
			p = &b
			continue
		}
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}
	return b.Wait()
}

func nestedOptionalSetupStillSelfWaits(change bool) error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		if change {
			if i == 0 {
				p = &b
				continue
			}
		}
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}
	return b.Wait()
}

func discardedLiteralResultStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	_ = func() bool {
		if swap {
			p = &b
		}
		return true
	}()
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return b.Wait()
}

func savedLiteralResultGateUsesReplacement(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	if !changed {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func savedLiteralSplitGatesUseReplacement(swap, mode bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	if mode {
		if !changed {
			return nil
		}
	} else {
		if !changed {
			return nil
		}
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func fallthroughBranchBeforeFirstIterationSetup(verbose bool) error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		if verbose {
			println(i)
		}
		if i == 0 {
			p = &b
			continue
		}
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}
	return b.Wait()
}

func plainBlockFirstIterationSetup() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		{
			if i == 0 {
				p = &b
				continue
			}
		}
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}
	return b.Wait()
}

func returningBranchBeforeFirstIterationSetup(stop bool) error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		if stop && i == 0 {
			return nil
		}
		if i == 0 {
			p = &b
			continue
		}
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}
	return b.Wait()
}

func nestedIterationContinueBeforeFirstIterationSetup(skipInner bool) error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			if skipInner {
				continue
			}
			println(j)
		}
		if i == 0 {
			p = &b
			continue
		}
		p.Go(func() error {
			p = &a
			return p.Wait()
		})
	}
	return b.Wait()
}

func assignedLiteralResultGateUsesReplacement(swap bool) error {
	var a, b errgroup.Group
	p := &a
	var changed bool
	changed = func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	if !changed {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait()
	})
	return b.Wait()
}

func optionalSavedLiteralGateStillSelfWaits(enforce, swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	if enforce {
		if !changed {
			return nil
		}
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return b.Wait()
}

func varSavedLiteralResultStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	var changed = func() bool {
		if swap {
			p = &b
		}
		return true
	}()
	if !changed {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return b.Wait()
}

func loggingSavedResultStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if swap {
			p = &b
		}
		return true
	}()
	if changed {
		println("checked")
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return b.Wait()
}

func laterSavedCheckStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	if !changed {
		return nil
	}
	return b.Wait()
}

func pointerChangedSavedResultStillSelfWaits(swap bool) error {
	var a, b errgroup.Group
	p := &a
	changed := func() bool {
		if !swap {
			return false
		}
		p = &b
		return true
	}()
	slot := &changed
	*slot = true
	if !changed {
		return nil
	}
	p.Go(func() error {
		p = &a
		return p.Wait() // want "so it waits for itself"
	})
	return b.Wait()
}

func rangeCounterRewriteStillSelfWaits() error {
	var a, b errgroup.Group
	p := &a
	for i := 0; i < 2; i++ {
		for _, i = range []int{1} {
		}
		if i == 0 {
			p = &b
			continue
		}
		p.Go(func() error {
			p = &a
			return p.Wait() // want "so it waits for itself"
		})
	}
	return b.Wait()
}
