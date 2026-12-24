package doneskip

import (
	"log"
	"sync"
	"testing"
)

func bad() bool { return false }

func work() {}

func doneskipReported() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			return // want "any Wait on it blocks forever"
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}

func doneskipSilent() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if bad() {
			return
		}
		work()
	}()
	wg.Wait()
}

func doneskipSilentBefore() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			wg.Done()
			return
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}

func doneskipSilentLabeledDone() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			goto Done
		Done:
			wg.Done()
			return
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}
func doneskipSilentDoneEarlier() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		wg.Done()
		if bad() {
			return
		}
		work()
	}()
	wg.Wait()
}

func doneskipReportedTestError(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			t.Error(bad())
			return // want "any Wait on it blocks forever"
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}
func doneskipSilentBlockedDone() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			{
				wg.Done()
			}
			return
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}

func finish(wg *sync.WaitGroup) { wg.Done() }

func doneskipSilentHelper() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			finish(&wg)
			return
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}

func doneskipSilentLogFatal() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			log.Fatal("bad")
			return
		}
		work()
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedWgGo() {
	var wg sync.WaitGroup
	wg.Add(1)
	wg.Go(func() {
		if bad() {
			return // want "any Wait on it blocks forever"
		}
		work()
		wg.Done()
	})
	wg.Wait()
}

func doneskipSilentDeferredAndPlain() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if bad() {
			return
			wg.Done()
		}
		work()
	}()
	wg.Wait()
}

func doneskipSilentBranchDoneBefore() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if true {
			wg.Done()
		}
		if true {
			return
		}
		work()
	}()
	wg.Wait()
}

func doneskipSilentNestedDone() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		if bad() {
			done := wg.Done
			done()
			return
		}
		fn := func() { wg.Done() }
		fn()
	}()
	wg.Wait()
}

func doneskipIteratorExit(next func() (int, bool), handle func(int), n int) {
	var wg sync.WaitGroup
	wg.Add(n)
	go func() {
		for {
			x, ok := next()
			if !ok {
				return
			}
			handle(x)
			wg.Done()
		}
	}()
	wg.Wait()
}

func doneskipRetryNoCarry(try func() error) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		for attempt := 0; ; attempt++ {
			if err := try(); err != nil {
				if attempt == 3 {
					return // want "skips.*Done"
				}
				continue
			}
			wg.Done()
			return
		}
	}()
	wg.Wait()
}

func doneskipLoopBreakBad(next func() bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		for {
			if !next() {
				return // want "skips.*Done"
			}
			wg.Done()
			break
		}
	}()
	wg.Wait()
}

func packageGroupBelowWithoutSetup(stop bool) {
	go func() {
		if stop {
			return
		}
		uninitializedBelowWG.Add(1)
		defer uninitializedBelowWG.Done()
	}()
	uninitializedBelowWG.Wait()
}

var uninitializedBelowWG sync.WaitGroup

func doneskipReportedRuntimeCount(tasks []int, stop bool) {
	var wg sync.WaitGroup
	wg.Add(len(tasks))
	go func() {
		if stop {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedMethodExprSetup(stop bool) {
	var wg sync.WaitGroup
	(*sync.WaitGroup).Add(&wg, 1)
	go func() {
		if stop {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedParameterSetup(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedPassedGroup(wg *sync.WaitGroup, stop bool) {
	go func() {
		if stop {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipSilentFreshGroupArgument(disabled bool) {
	var batch sync.WaitGroup
	batch.Add(1)
	go func(local *sync.WaitGroup) {
		defer batch.Done()
		if disabled {
			return
		}
		local.Add(1)
		defer local.Done()
	}(new(sync.WaitGroup))
	batch.Wait()
}

func doneskipSilentZeroCountOnReturn(enabled bool) {
	var wg sync.WaitGroup
	n := 0
	if enabled {
		n = 1
	}
	wg.Add(n)
	go func() {
		if !enabled {
			return
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipSilentSelfRegisteredPassedGroup(wg *sync.WaitGroup, enabled bool) {
	go func() {
		if !enabled {
			return
		}
		wg.Add(1)
		defer wg.Done()
		work()
	}()
}

func doneskipSilentSelfRegisteredPassedGroupPlainBlock(wg *sync.WaitGroup, stop bool) {
	go func() {
		if stop {
			return
		}
		{
			wg.Add(1)
		}
		defer wg.Done()
		work()
	}()
}

func doneskipSilentSelfRegisteredPassedGroupSwitch(wg *sync.WaitGroup, stop bool, mode int) {
	go func() {
		if stop {
			return
		}
		switch mode {
		case 1:
			wg.Add(1)
			defer wg.Done()
			work()
		}
	}()
}

func doneskipSilentSelfRegisteredPassedGroupSelect(wg *sync.WaitGroup, stop bool, ch <-chan int) {
	go func() {
		if stop {
			return
		}
		select {
		case <-ch:
			wg.Add(1)
			defer wg.Done()
			work()
		}
	}()
}

func doneskipReportedMutatedCountGuard(enabled bool) {
	var wg sync.WaitGroup
	n := 0
	if enabled {
		n = 1
	}
	enabled = !enabled
	wg.Add(n)
	go func() {
		if !enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedUnrelatedCountGuard(stop, other bool) {
	var wg sync.WaitGroup
	n := 0
	if other {
		n = 1
	}
	wg.Add(n)
	go func() {
		if !stop {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedAliasedCountWrite(enabled bool) {
	var wg sync.WaitGroup
	n := 0
	if enabled {
		p := &n
		*p = 1
	}
	wg.Add(n)
	go func() {
		if !enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedSwitchCountWrite(enabled bool) {
	var wg sync.WaitGroup
	n := 1
	switch enabled {
	case false:
		n = 0
	}
	wg.Add(n)
	go func() {
		if enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

var doneskipGlobalCount int

func resetDoneskipGlobalCount() {
	doneskipGlobalCount = 1
}

func doneskipReportedGlobalCountWrite(enabled bool) {
	var wg sync.WaitGroup
	doneskipGlobalCount = 0
	if enabled {
		doneskipGlobalCount = 1
	}
	resetDoneskipGlobalCount()
	wg.Add(doneskipGlobalCount)
	go func() {
		if !enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

var doneskipGlobalEnabled = true

func clearDoneskipGlobalEnabled() {
	doneskipGlobalEnabled = false
}

func doneskipReportedGlobalCountGuard() {
	var wg sync.WaitGroup
	n := 0
	if doneskipGlobalEnabled {
		n = 1
	}
	clearDoneskipGlobalEnabled()
	wg.Add(n)
	go func() {
		if !doneskipGlobalEnabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedGotoCountWrite(enabled bool) {
	var wg sync.WaitGroup
	n := 1
	if enabled {
		goto countDone
	}
	n = 0
countDone:
	wg.Add(n)
	go func() {
		if enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedAdditionalPositiveAdd(enabled bool) {
	var wg sync.WaitGroup
	n := 0
	if enabled {
		n = 1
	}
	wg.Add(n)
	if !enabled {
		wg.Add(1)
	}
	go func() {
		if !enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedPassedGroupLaterAdd(wg *sync.WaitGroup, stop, extra bool) {
	go func() {
		if stop {
			return // want "skips wg.Done"
		}
		if extra {
			wg.Add(1)
			defer wg.Done()
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedRangeCountWrite(enabled bool) {
	var wg sync.WaitGroup
	n := 0
	for _, n = range []int{1} {
	}
	wg.Add(n)
	go func() {
		if !enabled {
			return // want "skips wg.Done"
		}
		wg.Done()
	}()
	wg.Wait()
}

func doneskipReportedLoopGuardCarryover() {
	var wg sync.WaitGroup
	n := 0
	for _, enabled := range []bool{true, false} {
		if enabled {
			n = 1
		}
		wg.Add(n)
		go func() {
			if !enabled {
				return // want "skips wg.Done"
			}
			wg.Done()
		}()
	}
	wg.Wait()
}

type doneHold struct {
	wg *sync.WaitGroup
}

func doneskipReportedCopiedPointerField(stop bool) {
	var wg sync.WaitGroup
	holder := doneHold{wg: &wg}
	holder.wg.Add(1)
	go func(local doneHold) {
		if stop {
			return // want "skips local.wg.Done"
		}
		local.wg.Done()
	}(holder)
	wg.Wait()
}

func doneskipSilentCopiedPointerFieldReplaced(stop bool) {
	var wg sync.WaitGroup
	holder := doneHold{wg: &wg}
	holder.wg.Add(1)
	go func(local doneHold) {
		if stop {
			return
		}
		local.wg = new(sync.WaitGroup)
		local.wg.Add(1)
		local.wg.Done()
	}(holder)
	wg.Wait()
}

func doneskipSilentCopiedReceiverReplacement(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	holder := doneHold{wg: &wg}
	go func(local doneHold) {
		defer local.wg.Done()
		if stop {
			return
		}
		replacement := new(sync.WaitGroup)
		replacement.Add(1)
		defer replacement.Done()
		local.wg = replacement
	}(holder)
	wg.Wait()
}

func doneskipSilentCopiedReceiverHiddenRelease(stop bool) {
	var wg sync.WaitGroup
	holder := doneHold{wg: &wg}
	holder.wg.Add(1)
	go func(local doneHold) {
		defer func() { holder.wg.Done() }()
		if stop {
			return
		}
		local.wg = new(sync.WaitGroup)
		local.wg.Add(1)
		local.wg.Done()
	}(holder)
	wg.Wait()
}

type doneValueHolder struct {
	wg sync.WaitGroup
}

func doneskipReportedStructPointerReceiver(stop bool) {
	var holder doneValueHolder
	holder.wg.Add(1)
	go func(local *doneValueHolder) {
		if stop {
			return // want "skips local.wg.Done"
		}
		local.wg.Done()
	}(&holder)
	holder.wg.Wait()
}

type doneNestedPointerHolder struct {
	inner *doneValueHolder
}

func doneskipReportedCopiedNestedPointerReceiver(stop bool) {
	var holder doneValueHolder
	outer := doneNestedPointerHolder{inner: &holder}
	outer.inner.wg.Add(1)
	go func(local doneNestedPointerHolder) {
		if stop {
			return // want "skips local.inner.wg.Done"
		}
		local.inner.wg.Done()
	}(outer)
	holder.wg.Wait()
}

func doneskipReportedLateReceiverReassignment(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(local *sync.WaitGroup) {
		if stop {
			return // want "skips local.Done"
		}
		local.Done()
		local = new(sync.WaitGroup)
	}(&wg)
	wg.Wait()
}

func doneskipReportedConditionalReceiverReassignment(reset, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(local *sync.WaitGroup) {
		if reset {
			local = new(sync.WaitGroup)
		}
		if stop {
			return // want "skips local.Done"
		}
		local.Done()
	}(&wg)
	wg.Wait()
}

func doneskipSilentDominatingReceiverReplacement(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(local *sync.WaitGroup) {
		local = new(sync.WaitGroup)
		if stop {
			return
		}
		local.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedCallerCaseBeforeSelfRegisteredCase(stop, self bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		switch {
		case stop:
			return // want "skips wg.Done"
		case self:
			wg.Done()
		default:
			wg.Add(1)
			wg.Done()
		}
	}()
	wg.Wait()
}

func doneskipSilentStaleFieldRegistration(stop bool) {
	var first, second sync.WaitGroup
	holder := doneHold{wg: &first}
	holder.wg.Add(1)
	holder.wg = &second
	go func(local doneHold) {
		if stop {
			return
		}
		local.wg.Add(1)
		local.wg.Done()
	}(holder)
	first.Wait()
}

func doneskipReportedSkippedReceiverReplacement(skip, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(local *sync.WaitGroup) {
		if skip {
			goto release
		}
		{
			local = new(sync.WaitGroup)
		}
	release:
		if stop {
			return // want "skips local.Done"
		}
		local.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedLoopResetBeforeRegistration(stop bool) {
	var holder doneHold
	for range 2 {
		holder.wg = new(sync.WaitGroup)
		holder.wg.Add(1)
		go func() {
			if stop {
				return // want "skips holder.wg.Done"
			}
			holder.wg.Done()
		}()
		holder.wg.Wait()
	}
}

func doneskipReportedAliasPreservingAssignment(stop bool) {
	var wg sync.WaitGroup
	alias := &wg
	p := &wg
	p.Add(1)
	p = alias
	go func(local *sync.WaitGroup) {
		if stop {
			return // want "skips local.Done"
		}
		local.Done()
	}(p)
	wg.Wait()
}

func doneskipReportedAllocationBeforeRegistration(stop bool) {
	var holder doneHold
	holder.wg = new(sync.WaitGroup)
	holder.wg.Add(1)
	go func() {
		if stop {
			return // want "skips holder.wg.Done"
		}
		holder.wg.Done()
	}()
	holder.wg.Wait()
}

func doneskipReportedUnlaunchedReplacementClosure(stop bool) {
	var holder doneHold
	holder.wg = new(sync.WaitGroup)
	replacement := func() {
		holder.wg = new(sync.WaitGroup)
	}
	_ = replacement
	holder.wg.Add(1)
	go func() {
		if stop {
			return // want "skips holder.wg.Done"
		}
		holder.wg.Done()
	}()
	holder.wg.Wait()
}

func doneskipReportedAliasAfterRebinding(stop bool) {
	var a, wg sync.WaitGroup
	p := &a
	p = &wg
	alias := &wg
	p.Add(1)
	p = alias
	go func(local *sync.WaitGroup) {
		if stop {
			return // want "skips local.Done"
		}
		local.Done()
	}(p)
	wg.Wait()
}

func doneskipReportedNewHolderPreservesGroup(active, stop bool) {
	var wg sync.WaitGroup
	holder := &doneHold{wg: &wg}
	if active {
		holder.wg.Add(1)
		holder = &doneHold{wg: &wg}
	}
	go func() {
		if !active || stop {
			return // want "skips holder.wg.Done"
		}
		holder.wg.Done()
	}()
	wg.Wait()
}

func doneskipSilentAssignedFieldRegistration(stop bool) {
	var first, second sync.WaitGroup
	var holder doneHold
	holder.wg = &first
	holder.wg.Add(1)
	holder.wg.Done()
	holder.wg = &second
	go func(local doneHold) {
		if stop {
			return
		}
		local.wg.Add(1)
		local.wg.Done()
	}(holder)
}

func doneskipSilentWholeHolderReplacement(stop bool) {
	holder := doneHold{wg: new(sync.WaitGroup)}
	holder.wg.Add(1)
	holder.wg.Done()
	holder = doneHold{wg: new(sync.WaitGroup)}
	go func(local doneHold) {
		if stop {
			return
		}
		local.wg.Add(1)
		local.wg.Done()
	}(holder)
}

func doneskipReportedReusedNewHolder(stop bool) {
	shared := new(sync.WaitGroup)
	holder := doneHold{wg: shared}
	holder.wg.Add(1)
	holder = doneHold{wg: shared}
	go func() {
		if stop {
			return // want "skips holder.wg.Done"
		}
		holder.wg.Done()
	}()
	shared.Wait()
}

func doneskipReportedWholeHolderNewestBinding(stop bool) {
	var a, b sync.WaitGroup
	var holder doneHold
	holder.wg = &a
	holder = doneHold{wg: &b}
	holder.wg.Add(1)
	holder.wg = &b
	go func() {
		if stop {
			return // want "skips holder.wg.Done"
		}
		holder.wg.Done()
	}()
	b.Wait()
}

func doneskipSilentNamedFreshParameterReplacement(p *sync.WaitGroup, stop bool) {
	p.Add(1)
	p.Done()
	fresh := new(sync.WaitGroup)
	p = fresh
	go func() {
		if stop {
			return
		}
		p.Add(1)
		p.Done()
	}()
	p.Wait()
}

func doneskipReportedLoopSameFreshReceiver(stop bool) {
	for range 2 {
		fresh := new(sync.WaitGroup)
		p := fresh
		p.Add(1)
		p = fresh
		go func() {
			if stop {
				return // want "skips p.Done"
			}
			p.Done()
		}()
		p.Wait()
	}
}

func doneskipSilentLoopNewFreshReceiverAfterAdd(stop bool) {
	var wg sync.WaitGroup
	p := &wg
	p.Add(1)
	fresh := new(sync.WaitGroup)
	p = fresh
	go func() {
		if stop {
			return
		}
		p.Done()
	}()
	p.Wait()
}

func doneskipSilentLoopFreshReceiverAcrossIterations(stop bool) {
	var p *sync.WaitGroup
	for range 2 {
		fresh := new(sync.WaitGroup)
		p = fresh
		go func(wg *sync.WaitGroup) {
			if stop {
				return
			}
			wg.Add(1)
			wg.Done()
		}(p)
		p.Add(1)
		p.Done()
	}
}

func doneskipReportedSyncLiteralTupleWrite(stop bool, groups map[string]*sync.WaitGroup) {
	var a, b sync.WaitGroup
	p := &a
	func() { p, _ = groups["spare"] }()
	p.Add(1)
	p = &b
	go func() {
		if stop {
			return // want "skips p.Done"
		}
		p.Done()
	}()
	p.Wait()
}

func doneskipReportedSelfAssignedParameter(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		w = w
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipSilentCopiedWholeCallbackReplacement(stop bool) {
	var wg sync.WaitGroup
	holder := doneHold{wg: &wg}
	holder.wg.Add(1)
	holder.wg.Done()
	go func(local doneHold) {
		if stop {
			return
		}
		local = doneHold{wg: new(sync.WaitGroup)}
		local.wg.Add(1)
		local.wg.Done()
	}(holder)
}

func doneskipReportedCopiedWholeCallbackSameGroup(stop bool) {
	var wg sync.WaitGroup
	holder := doneHold{wg: &wg}
	holder.wg.Add(1)
	go func(local doneHold) {
		local = doneHold{wg: &wg}
		if stop {
			return // want "skips local.wg.Done"
		}
		local.wg.Done()
	}(holder)
	wg.Wait()
}

func doneskipSafeZeroValueOriginalDeferred(stop bool) {
	var a, b sync.WaitGroup
	a.Add(1)
	go func(w *sync.WaitGroup) {
		defer a.Done()
		w = &b
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(&a)
	a.Wait()
}

func doneskipSafeZeroValueCompletedReplacement(stop bool) {
	var wg, other sync.WaitGroup
	wg.Add(1)
	wg.Done()
	go func(w *sync.WaitGroup) {
		if stop {
			return
		}
		w = &other
		w.Add(1)
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedParameterAliasSameGroup(stop bool) {
	var wg sync.WaitGroup
	launch := func(other *sync.WaitGroup) {
		wg.Add(1)
		go func(w *sync.WaitGroup) {
			w = other
			if stop {
				return // want "skips w.Done"
			}
			w.Done()
		}(&wg)
		wg.Wait()
	}
	launch(&wg)
}

func doneskipReportedRestoredOriginalGroup(stop bool) {
	var wg, other sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		w = &other
		w = &wg
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipSafeReplacementCopiedThroughLocal(stop bool) {
	var a, b sync.WaitGroup
	a.Add(1)
	go func(w *sync.WaitGroup) {
		defer a.Done()
		w = &b
		saved := w
		w = saved
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(&a)
	a.Wait()
}

func doneskipSafeReplacementSelfAssignment(stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		defer wg.Done()
		w = new(sync.WaitGroup)
		w = w
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipSafeIncomingParameterDistinctLocal(other *sync.WaitGroup, stop bool) {
	var a sync.WaitGroup
	p := &a
	p.Add(1)
	p = other
	go func(w *sync.WaitGroup) {
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(p)
}

func doneskipReportedConditionalAliasRestore(restore, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		saved := new(sync.WaitGroup)
		if restore {
			saved = w
		}
		w = saved
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedParallelWholeFieldAssignment(stop bool) {
	var wg sync.WaitGroup
	holder := doneHold{wg: &wg}
	holder.wg.Add(1)
	go func(local doneHold) {
		local.wg, local = new(sync.WaitGroup), doneHold{wg: local.wg}
		if stop {
			return // want "skips local.wg.Done"
		}
		local.wg.Done()
	}(holder)
	holder.wg.Wait()
}

func doneskipReportedTupleAliasRestore(restore, stop bool, groups map[string]*sync.WaitGroup) {
	var wg, spare sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		saved := &spare
		if restore {
			saved, _ = groups["original"]
		}
		w = saved
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedParallelAliasFieldAssignment(stop bool) {
	var a, spare sync.WaitGroup
	holder := doneHold{wg: &a}
	holder.wg.Add(1)
	go func(local doneHold) {
		saved := local.wg
		saved, local = &spare, doneHold{wg: saved}
		if stop {
			return // want "skips local.wg.Done"
		}
		local.wg.Done()
	}(holder)
	holder.wg.Wait()
}

func doneskipReportedTemporaryParameterReplacement(other *sync.WaitGroup, stop bool) {
	var a sync.WaitGroup
	p := &a
	p.Add(1)
	p = other
	p = &a
	go func(w *sync.WaitGroup) {
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(p)
	a.Wait()
}

func doneskipReportedIndirectParameterWrite(other *sync.WaitGroup, stop bool) {
	var a sync.WaitGroup
	a.Add(1)
	ptr := &other
	*ptr = &a
	go func(w *sync.WaitGroup) {
		w = other
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&a)
	a.Wait()
}

func doneskipSafeReassignedArgumentFreshReplacement(stop bool) {
	var a, b sync.WaitGroup
	p := &a
	p = &b
	p.Add(1)
	p.Done()
	go func(w *sync.WaitGroup) {
		if stop {
			return
		}
		w = new(sync.WaitGroup)
		w.Add(1)
		w.Done()
	}(p)
	p.Wait()
}

func doneskipSafeMergedFreshAliasReplacement(choose, stop bool) {
	var caller sync.WaitGroup
	caller.Add(1)
	go func(w *sync.WaitGroup) {
		defer caller.Done()
		target := new(sync.WaitGroup)
		if choose {
			target = new(sync.WaitGroup)
		}
		w = target
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(&caller)
	caller.Wait()
}

func doneskipReportedConditionalReceiverRestore(restore, stop bool) {
	var wg, spare sync.WaitGroup
	p := &spare
	p = &wg
	p.Add(1)
	go func(w *sync.WaitGroup) {
		saved := w
		w = new(sync.WaitGroup)
		if restore {
			w = saved
		}
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(p)
	wg.Wait()
}

func doneskipReportedRangeAliasRestore(choose, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		target := new(sync.WaitGroup)
		if choose {
			target = new(sync.WaitGroup)
		}
		for _, target = range []*sync.WaitGroup{w} {
		}
		w = target
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipSilentLiteralReplacement(stop bool) {
	var original sync.WaitGroup
	p := &original
	p.Add(1)
	p.Done()
	p = &sync.WaitGroup{}
	go func() {
		if stop {
			return
		}
		p.Add(1)
		p.Done()
	}()
	p.Wait()
}

func doneskipSilentAlternateFreshReplacement(useAlternate, stop bool) {
	var original sync.WaitGroup
	p := &original
	p.Add(1)
	p.Done()
	p = new(sync.WaitGroup)
	if useAlternate {
		p = new(sync.WaitGroup)
	}
	go func() {
		if stop {
			return
		}
		p.Add(1)
		p.Done()
	}()
	p.Wait()
}

func doneskipReportedUnstableIncomingFreshAlias(stop bool) {
	fresh := new(sync.WaitGroup)
	p := fresh
	p = p
	p.Add(1)
	go func(w *sync.WaitGroup) {
		w = fresh
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(p)
	p.Wait()
}

func doneskipReportedAliasRestoredOriginalAllocation(restore, stop bool) {
	caller := new(sync.WaitGroup)
	caller.Add(1)
	go func(w *sync.WaitGroup) {
		target := new(sync.WaitGroup)
		if restore {
			target = caller
		}
		w = target
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(caller)
	caller.Wait()
}

func doneskipReportedReplacementRestoredRegisteredFreshGroup(restore, stop bool) {
	original := new(sync.WaitGroup)
	p := original
	p.Add(1)
	p = new(sync.WaitGroup)
	if restore {
		p = original
	}
	go func() {
		if stop {
			return // want "skips p.Done"
		}
		p.Done()
	}()
	p.Wait()
}

func doneskipSafeConditionalSelfAssignmentAfterReplacement(keep, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		defer wg.Done()
		w = new(sync.WaitGroup)
		if keep {
			w = w
		}
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipReportedAliasedMultiTargetRestoresOriginal(restore, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		w = new(sync.WaitGroup)
		slot := &w
		if restore {
			w, *slot = w, &wg
		}
		if stop {
			return // want "skips w.Done"
		}
		w.Done()
	}(&wg)
	wg.Wait()
}

func doneskipSafeFreshAfterAmbiguousRegisteredGroup(choose, replace, stop bool) {
	var a, b sync.WaitGroup
	p := &a
	if choose {
		p = &b
	}
	p.Add(1)
	p.Done()
	p = new(sync.WaitGroup)
	if replace {
		p = new(sync.WaitGroup)
	}
	go func() {
		if stop {
			return
		}
		p.Add(1)
		p.Done()
	}()
	p.Wait()
}

func doneskipSafeFreshAfterParameterGroup(p *sync.WaitGroup, choose, stop bool) {
	p.Add(1)
	p.Done()
	p = new(sync.WaitGroup)
	if choose {
		p = new(sync.WaitGroup)
	}
	go func() {
		if stop {
			return
		}
		p.Add(1)
		p.Done()
	}()
	p.Wait()
}

func doneskipSafeFreshAliasAfterReplacement(choose, stop bool) {
	var old sync.WaitGroup
	p := &old
	p.Add(1)
	p.Done()
	p = new(sync.WaitGroup)
	if choose {
		alt := new(sync.WaitGroup)
		p = alt
	}
	go func() {
		if stop {
			return
		}
		p.Add(1)
		p.Done()
	}()
	p.Wait()
}

func doneskipSafeConditionalSelfAssignmentWithUnrelatedArrayWrite(assign, stop bool) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func(w *sync.WaitGroup) {
		defer wg.Done()
		w = new(sync.WaitGroup)
		var counts [1]int
		if assign {
			w, counts[0] = w, 1
		}
		if stop {
			return
		}
		w.Add(1)
		w.Done()
	}(&wg)
	wg.Wait()
}
