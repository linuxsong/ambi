package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	minDualVMMemBytes uint64 = 24 << 30
	streamCopyBufSize        = 32 * 1024
	numGUITargetSlots        = 6
)

var guiJoinOrder = []string{"darwin", "darwin-hidden", "darwin-visible", "linux", "linux-arm64", "windows"}

type stepOutputMode uint8

const (
	outputDirect stepOutputMode = iota
	outputBuffered
)

type runSharedState struct {
	raceTriggered atomic.Bool
}

type stepRunEnv struct {
	tier      Tier
	workDir   string
	logDir    string
	hasBase   bool
	mergeBase string
	changed   []string
	headRev   string
	cleanups  *cleanupStack
	hostMem   uint64
}

type resLease struct {
	tracker     *resTracker
	mask        ResourceMask
	countsLocal bool
	once        sync.Once
}

func (l *resLease) release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.tracker.release(l.mask, l.countsLocal)
	})
}

type resTracker struct {
	mu               sync.Mutex
	cond             *sync.Cond
	counts           [numResBits]int
	activeLocalCount int
	totalActive      int
	maxLocalParallel int
	hostMem          uint64
	onWaitEntered    func()
}

func newResTracker(maxLocalParallel int, hostMem uint64) *resTracker {
	t := &resTracker{
		maxLocalParallel: max(maxLocalParallel, 1),
		hostMem:          hostMem,
	}
	t.cond = sync.NewCond(&t.mu)
	return t
}

func (t *resTracker) has(mask ResourceMask) bool {
	for b := range numResBits {
		if mask&(1<<b) != 0 && t.counts[b] > 0 {
			return true
		}
	}
	return false
}

func (t *resTracker) anyActive() bool {
	return t.totalActive > 0
}

// canAcquire enforces a symmetric conflict matrix across all 7 resource bits
// and guards local concurrency capacity and <24 GiB dual-VM mutual exclusion.
func (t *resTracker) canAcquire(req ResourceMask, countsLocal bool) bool {
	if req == ResNone {
		return !t.has(ResExclusive)
	}
	if req == ResExclusive {
		return !t.anyActive()
	}
	if t.has(ResExclusive) {
		return false
	}
	if countsLocal && t.activeLocalCount >= t.maxLocalParallel {
		return false
	}
	switch req {
	case ResTimingSensitive:
		return !t.has(ResTimingSensitive | ResLocalHeavy | ResLocalLinuxVM | ResLocalWindowsVM | ResLocalWindow)
	case ResLocalHeavy:
		return !t.has(ResTimingSensitive | ResLocalWindow)
	case ResLocalLinuxVM:
		if t.has(ResTimingSensitive | ResLocalWindow | ResLocalLinuxVM) {
			return false
		}
		return t.hostMem >= minDualVMMemBytes || !t.has(ResLocalWindowsVM)
	case ResLocalWindowsVM:
		if t.has(ResTimingSensitive | ResLocalWindow | ResLocalWindowsVM) {
			return false
		}
		return t.hostMem >= minDualVMMemBytes || !t.has(ResLocalLinuxVM)
	case ResLocalWindow:
		return !t.has(ResTimingSensitive | ResLocalHeavy | ResLocalLinuxVM | ResLocalWindowsVM | ResLocalWindow)
	case ResRemoteLinux:
		return !t.has(ResRemoteLinux)
	default:
		return false
	}
}

func (t *resTracker) grantLocked(mask ResourceMask, countsLocal bool) *resLease {
	for b := range numResBits {
		if mask&(1<<b) != 0 {
			t.counts[b]++
		}
	}
	if countsLocal {
		t.activeLocalCount++
	}
	t.totalActive++
	return &resLease{
		tracker:     t,
		mask:        mask,
		countsLocal: countsLocal,
	}
}

func (t *resTracker) tryAcquire(mask ResourceMask, countsLocal bool) *resLease {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.canAcquire(mask, countsLocal) {
		return nil
	}
	return t.grantLocked(mask, countsLocal)
}

func (t *resTracker) acquireBlocking(ctx context.Context, mask ResourceMask, countsLocal bool) (*resLease, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if ctx != nil {
		stop := context.AfterFunc(ctx, func() {
			t.mu.Lock()
			t.cond.Broadcast()
			t.mu.Unlock()
		})
		defer stop()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for !t.canAcquire(mask, countsLocal) {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if t.onWaitEntered != nil {
			t.onWaitEntered()
		}
		t.cond.Wait()
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return t.grantLocked(mask, countsLocal), nil
}

func (t *resTracker) release(mask ResourceMask, countsLocal bool) {
	t.mu.Lock()
	for b := range numResBits {
		if mask&(1<<b) != 0 {
			t.counts[b]--
		}
	}
	if countsLocal {
		t.activeLocalCount--
	}
	t.totalActive--
	t.cond.Broadcast()
	t.mu.Unlock()
}

func (t *resTracker) snapshotCounts() (counts [numResBits]int, activeLocal, total int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.counts, t.activeLocalCount, t.totalActive
}

func resourcesCoexist(aRes ResourceMask, aLocal bool, bRes ResourceMask, bLocal bool, maxLocal int, hostMem uint64) bool {
	if maxLocal <= 1 {
		return false
	}
	tr := newResTracker(maxLocal, hostMem)
	lease := tr.tryAcquire(aRes, aLocal)
	if lease == nil {
		return false
	}
	return tr.canAcquire(bRes, bLocal)
}

func guiTargetResource(t guiTarget) (ResourceMask, bool) {
	if t.isRemoteLinux {
		return ResRemoteLinux, false
	}
	switch t.host {
	case HostLocal:
		if t.offscreen {
			return ResLocalHeavy, true
		}
		return ResLocalWindow, true
	case HostLinux:
		return ResLocalLinuxVM, true
	case HostWindows:
		return ResLocalWindowsVM, true
	default:
		return ResLocalWindow, true
	}
}

func stepResource(spec StepSpec) (ResourceMask, bool) {
	switch spec.Resources {
	case ResLocalHeavy:
		return ResLocalHeavy, true
	case ResLocalLinuxVM:
		return ResLocalLinuxVM, true
	case ResLocalWindowsVM:
		return ResLocalWindowsVM, true
	case ResLocalWindow:
		return ResLocalWindow, true
	default:
		return spec.Resources, false
	}
}

func nodePriority(kind dagNodeKind, stepName string, res ResourceMask) int {
	switch kind {
	case nodeGUIRemotePrestart:
		return 0
	case nodeGUIJoin:
		return 1
	case nodeGUIGate:
		return 2
	case nodeStep, nodeGUITarget:
	}
	if stepName == "daily-status" {
		return 3
	}
	switch res {
	case ResExclusive:
		return 4
	case ResRemoteLinux:
		return 5
	case ResTimingSensitive:
		return 6
	case ResLocalLinuxVM, ResLocalWindowsVM:
		return 7
	case ResLocalHeavy:
		return 8
	case ResLocalWindow:
		return 9
	default:
		return 3
	}
}

type dagNodeKind uint8

const (
	nodeStep dagNodeKind = iota
	nodeGUIRemotePrestart
	nodeGUIGate
	nodeGUITarget
	nodeGUIJoin
)

type nodeState uint8

const (
	statePending nodeState = iota
	stateRunning
	stateDone
	stateSkipped
)

type dagNode struct {
	id          int
	kind        dagNodeKind
	stepIdx     int
	stepName    string
	isTopLevel  bool
	res         ResourceMask
	countsLocal bool
	prio        int
	guiSlot     int
	succ        []int
	inDeg       int
	outMode     stepOutputMode
}

type nodeDone struct {
	nodeID          int
	stepIdx         int
	stepName        string
	isTopLevel      bool
	code            int
	label           string
	note            string
	elapsed         time.Duration
	canceledByAbort bool
}

type guiTargetSlot struct {
	nodeID    int
	osName    string
	active    bool
	spec      guiTarget
	outcome   guiOutcome
	hasResult bool
}

type guiRunState struct {
	stepName            string
	narrowLinux         bool
	prestartNodeID      int
	gateNodeID          int
	joinNodeID          int
	targetSlots         [numGUITargetSlots]guiTargetSlot
	plan                GUIPlan
	evalErr             error
	startTime           time.Time
	stepCtx             context.Context
	cancelStep          context.CancelFunc
	gateLog             bytes.Buffer
	gateNotes           []string
	gateFailed          bool
	gateRC              int
	manualOSes          []string
	arm64Skipped        bool
	arm64SkipReason     string
	releaseGateLock     func()
	remote              *remoteTask
	remoteGroups        []string
	remoteReportWritten bool
}

func guiSlotIndex(osName string) int {
	for i, name := range guiJoinOrder {
		if name == osName {
			return i
		}
	}
	return -1
}

type dagGraph struct {
	nodes     []dagNode
	guiStates map[int]*guiRunState
}

func (r *Runner) buildDAGGraph(steps []string, env stepRunEnv, maxLocal int) (*dagGraph, error) {
	g := &dagGraph{guiStates: make(map[int]*guiRunState)}
	edgeSeen := make(map[[2]int]bool)
	addNode := func(n dagNode) int {
		n.id = len(g.nodes)
		g.nodes = append(g.nodes, n)
		return n.id
	}
	addEdge := func(u, v int) {
		if u < 0 || v < 0 || u == v {
			return
		}
		key := [2]int{u, v}
		if edgeSeen[key] {
			return
		}
		edgeSeen[key] = true
		g.nodes[u].succ = append(g.nodes[u].succ, v)
		g.nodes[v].inDeg++
	}

	stepEntries := make([]int, len(steps))
	stepGateOrSingle := make([]int, len(steps))
	stepEnds := make([]int, len(steps))
	stepRes := make([]ResourceMask, len(steps))
	lastExcl := -1
	prevGUI := -1

	for i, name := range steps {
		spec, ok := findStep(r.Manifest, name)
		if !ok {
			return nil, fmt.Errorf("unknown step %q", name)
		}
		if isMultiHostGUIStep(name) {
			st := r.buildGUIGraphNodes(i, name, env, lastExcl, prevGUI, addNode, addEdge)
			g.guiStates[i] = st
			entry := st.gateNodeID
			if st.prestartNodeID >= 0 {
				entry = st.prestartNodeID
			}
			stepEntries[i] = entry
			stepGateOrSingle[i] = st.gateNodeID
			stepEnds[i] = st.joinNodeID
			stepRes[i] = ResNone
			prevGUI = i
			continue
		}
		res, countsLocal := stepResource(spec)
		id := addNode(dagNode{
			kind:        nodeStep,
			stepIdx:     i,
			stepName:    name,
			isTopLevel:  true,
			res:         res,
			countsLocal: countsLocal,
			prio:        nodePriority(nodeStep, name, res),
			guiSlot:     -1,
		})
		stepEntries[i] = id
		stepGateOrSingle[i] = id
		stepEnds[i] = id
		stepRes[i] = res
		if res == ResExclusive {
			lastExcl = i
		}
		if isAnyGUIStep(name) {
			prevGUI = i
		}
	}

	applyDAGRules(steps, stepRes, stepEntries, stepGateOrSingle, stepEnds, g.guiStates, addEdge)
	if err := validateDAG(g.nodes); err != nil {
		return nil, err
	}
	computeNodeOutputModes(g.nodes, maxLocal, env.hostMem)
	return g, nil
}

func (r *Runner) buildGUIGraphNodes(
	stepIdx int,
	name string,
	env stepRunEnv,
	lastExcl, prevGUI int,
	addNode func(dagNode) int,
	addEdge func(int, int),
) *guiRunState {
	st := &guiRunState{
		stepName:       name,
		narrowLinux:    name == "gui-if-touched",
		prestartNodeID: -1,
	}
	for i := range st.targetSlots {
		st.targetSlots[i].nodeID = -1
	}

	needOSes := guiTargetOSes
	var plan GUIPlan
	var evalErr error
	if st.narrowLinux {
		plan, evalErr = r.evalGUIStep(env.hasBase, env.changed)
		st.plan = plan
		st.evalErr = evalErr
		if evalErr == nil {
			needOSes = neededGUIOses(plan, r.localOS())
		} else {
			needOSes = nil
		}
	}

	var candidates []guiTarget
	if evalErr == nil && len(needOSes) > 0 {
		candidates, st.manualOSes = r.resolveGUITargetPlan(env.workDir, env.hasBase, env.changed, needOSes, st.narrowLinux, plan)
	}

	if r.shouldPrestartGUI(stepIdx, lastExcl, prevGUI, candidates) {
		for i := range candidates {
			if candidates[i].isRemoteLinux {
				st.remoteGroups = slices.Clone(candidates[i].remotePlan.groups)
				break
			}
		}
		st.prestartNodeID = addNode(dagNode{
			kind:     nodeGUIRemotePrestart,
			stepIdx:  stepIdx,
			stepName: name,
			res:      ResNone,
			prio:     nodePriority(nodeGUIRemotePrestart, name, ResNone),
			guiSlot:  -1,
		})
	}

	st.gateNodeID = addNode(dagNode{
		kind:     nodeGUIGate,
		stepIdx:  stepIdx,
		stepName: name,
		res:      ResNone,
		prio:     nodePriority(nodeGUIGate, name, ResNone),
		guiSlot:  -1,
	})
	st.joinNodeID = addNode(dagNode{
		kind:       nodeGUIJoin,
		stepIdx:    stepIdx,
		stepName:   name,
		isTopLevel: true,
		res:        ResNone,
		prio:       nodePriority(nodeGUIJoin, name, ResNone),
		guiSlot:    -1,
	})

	if st.prestartNodeID >= 0 {
		addEdge(st.prestartNodeID, st.gateNodeID)
	}

	if len(candidates) == 0 {
		addEdge(st.gateNodeID, st.joinNodeID)
		return st
	}
	for i := range candidates {
		cand := &candidates[i]
		slot := guiSlotIndex(cand.osName)
		if slot < 0 {
			continue
		}
		res, countsLocal := guiTargetResource(*cand)
		tid := addNode(dagNode{
			kind:        nodeGUITarget,
			stepIdx:     stepIdx,
			stepName:    name,
			res:         res,
			countsLocal: countsLocal,
			prio:        nodePriority(nodeGUITarget, name, res),
			guiSlot:     slot,
		})
		st.targetSlots[slot].nodeID = tid
		st.targetSlots[slot].osName = cand.osName
		st.targetSlots[slot].spec = *cand
		addEdge(st.gateNodeID, tid)
		addEdge(tid, st.joinNodeID)
	}
	hiddenSlot := guiSlotIndex("darwin-hidden")
	visibleSlot := guiSlotIndex("darwin-visible")
	if hiddenSlot >= 0 && visibleSlot >= 0 &&
		st.targetSlots[hiddenSlot].nodeID >= 0 && st.targetSlots[visibleSlot].nodeID >= 0 {
		addEdge(st.targetSlots[hiddenSlot].nodeID, st.targetSlots[visibleSlot].nodeID)
	}
	return st
}

func (r *Runner) shouldPrestartGUI(stepIdx, lastExcl, prevGUI int, candidates []guiTarget) bool {
	if resolveRemoteLinuxConfig(r.Config).Host == "" || stepIdx <= 0 {
		return false
	}
	bound := max(lastExcl, prevGUI)
	if stepIdx-bound <= 1 {
		return false
	}
	return slices.ContainsFunc(candidates, func(t guiTarget) bool { return t.isRemoteLinux })
}

// applyDAGRules encodes ordering rules 1-4 over the step intervals separated
// by ResExclusive barriers.
func applyDAGRules(
	steps []string,
	stepRes []ResourceMask,
	stepEntries, stepGateOrSingle, stepEnds []int,
	guiStates map[int]*guiRunState,
	addEdge func(int, int),
) {
	// Rule 1: ResExclusive full barrier.
	for e, res := range stepRes {
		if res != ResExclusive {
			continue
		}
		for j := range e {
			addEdge(stepEnds[j], stepEntries[e])
		}
		for k := e + 1; k < len(steps); k++ {
			addEdge(stepEnds[e], stepEntries[k])
			if st, ok := guiStates[k]; ok {
				addEdge(stepEnds[e], st.gateNodeID)
			}
		}
	}

	// Rules 2 & 3 within each interval between ResExclusive barriers.
	segStart := 0
	for i := 0; i <= len(steps); i++ {
		if i < len(steps) && stepRes[i] != ResExclusive {
			continue
		}
		applyIntervalRules(steps, stepRes, stepEntries, stepGateOrSingle, stepEnds, guiStates, segStart, i, addEdge)
		segStart = i + 1
	}

	// Rule 4: serialize identical step names and any pair of GUI steps so
	// concurrent steps never race over the same local window or VM targets.
	for i := range steps {
		for j := i + 1; j < len(steps); j++ {
			if steps[i] == steps[j] || (isAnyGUIStep(steps[i]) && isAnyGUIStep(steps[j])) {
				addEdge(stepEnds[i], stepEntries[j])
				if st, ok := guiStates[j]; ok {
					addEdge(stepEnds[i], st.gateNodeID)
				}
			}
		}
	}
}

func applyIntervalRules(
	steps []string,
	stepRes []ResourceMask,
	stepEntries, stepGateOrSingle, stepEnds []int,
	guiStates map[int]*guiRunState,
	start, end int,
	addEdge func(int, int),
) {
	prevTiming := -1
	for i := start; i < end; i++ {
		if steps[i] == "daily-status" {
			for k := i + 1; k < end; k++ {
				addEdge(stepEnds[i], stepEntries[k])
			}
		}
		if stepRes[i] == ResTimingSensitive {
			if prevTiming >= 0 {
				addEdge(stepEnds[prevTiming], stepEntries[i])
			}
			prevTiming = i
		}
	}

	// Rule 3: timing-sensitive steps stay ordered against guiGate / guiJoin
	// without delaying guiRemotePrestart.
	for g := start; g < end; g++ {
		st, ok := guiStates[g]
		if !ok {
			continue
		}
		for t := start; t < end; t++ {
			if stepRes[t] != ResTimingSensitive {
				continue
			}
			if t < g {
				addEdge(stepEnds[t], st.gateNodeID)
			} else if t > g {
				addEdge(st.joinNodeID, stepGateOrSingle[t])
			}
		}
	}
}

// validateDAG checks for cycles using Kahn's topological algorithm.
func validateDAG(nodes []dagNode) error {
	inDeg := make([]int, len(nodes))
	queue := make([]int, 0, len(nodes))
	for i := range nodes {
		inDeg[i] = nodes[i].inDeg
		if inDeg[i] == 0 {
			queue = append(queue, i)
		}
	}
	visited := 0
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		visited++
		for _, v := range nodes[u].succ {
			inDeg[v]--
			if inDeg[v] == 0 {
				queue = append(queue, v)
			}
		}
	}
	if visited != len(nodes) {
		return fmt.Errorf("internal DAG cycle detected (%d of %d nodes reachable)", visited, len(nodes))
	}
	return nil
}

// computeNodeOutputModes assigns outputBuffered to any node that can coexist
// concurrently with at least one other unordered async output-producing node.
func computeNodeOutputModes(nodes []dagNode, maxLocal int, hostMem uint64) {
	n := len(nodes)
	reach := make([][]bool, n)
	for i := range n {
		reach[i] = make([]bool, n)
		dfsReach(nodes, i, reach[i])
	}
	producesOutput := func(k dagNodeKind) bool {
		return k == nodeStep || k == nodeGUIGate || k == nodeGUIJoin
	}
	for i := range n {
		if !producesOutput(nodes[i].kind) {
			continue
		}
		for j := range n {
			if i == j || nodes[j].kind == nodeGUIRemotePrestart || nodes[j].kind == nodeGUITarget {
				continue
			}
			if reach[i][j] || reach[j][i] {
				continue
			}
			if resourcesCoexist(nodes[i].res, nodes[i].countsLocal, nodes[j].res, nodes[j].countsLocal, maxLocal, hostMem) {
				nodes[i].outMode = outputBuffered
				break
			}
		}
	}
}

func dfsReach(nodes []dagNode, start int, seen []bool) {
	stack := append([]int(nil), nodes[start].succ...)
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[u] {
			continue
		}
		seen[u] = true
		stack = append(stack, nodes[u].succ...)
	}
}

type dagScheduler struct {
	runner       *Runner
	env          stepRunEnv
	steps        []string
	stepTimeout  time.Duration
	keepGoing    bool
	rootCtx      context.Context
	schedCtx     context.Context
	cancelSched  context.CancelFunc
	lockedStdout *lockedWriter
	shared       *runSharedState
	res          *resTracker
	graph        *dagGraph
	states       []nodeState
	inDeg        []int
	doneCh       chan nodeDone
	workersWG    sync.WaitGroup
	activeAsync  int
	ran          []bool
	results      []StepResult
	notes        []string
	summaryBuf   bytes.Buffer
}

func (r *Runner) newDAGScheduler(
	rootCtx context.Context,
	stepTimeout time.Duration,
	steps []string,
	env stepRunEnv,
	keepGoing bool,
	maxLocal int,
) (*dagScheduler, error) {
	graph, err := r.buildDAGGraph(steps, env, maxLocal)
	if err != nil {
		return nil, err
	}
	schedCtx, cancelSched := context.WithCancel(rootCtx)
	sched := &dagScheduler{
		runner:       r,
		env:          env,
		steps:        steps,
		stepTimeout:  stepTimeout,
		keepGoing:    keepGoing,
		rootCtx:      rootCtx,
		schedCtx:     schedCtx,
		cancelSched:  cancelSched,
		lockedStdout: &lockedWriter{w: r.Stdout},
		shared:       &runSharedState{},
		res:          newResTracker(maxLocal, env.hostMem),
		graph:        graph,
		states:       make([]nodeState, len(graph.nodes)),
		inDeg:        make([]int, len(graph.nodes)),
		doneCh:       make(chan nodeDone, len(graph.nodes)),
		ran:          make([]bool, len(steps)),
		results:      make([]StepResult, len(steps)),
		notes:        make([]string, len(steps)),
	}
	for i := range graph.nodes {
		sched.inDeg[i] = graph.nodes[i].inDeg
	}
	return sched, nil
}

func (r *Runner) runTierDAG(
	rootCtx context.Context,
	stepTimeout time.Duration,
	steps []string,
	env stepRunEnv,
	keepGoing bool,
	maxLocal int,
) (ran []bool, results []StepResult, summaryBuf bytes.Buffer, err error) {
	sched, err := r.newDAGScheduler(rootCtx, stepTimeout, steps, env, keepGoing, maxLocal)
	if err != nil {
		return nil, nil, bytes.Buffer{}, err
	}
	sched.run()
	return sched.ran, sched.results, sched.summaryBuf, nil
}

func (s *dagScheduler) run() {
	// Register GUI lock fallback below <-runDone so LIFO signal teardown runs
	// remotes/containers -> <-runDone (workers & abort finalize) -> releaseAllGUIGateLocks -> worktree.
	runOrYieldLocks := s.env.cleanups.pushScoped(s.releaseAllGUIGateLocks, s.releaseAllGUIGateLocks)
	runDone := make(chan struct{})
	unregRun := s.env.cleanups.push(func() { <-runDone })
	defer func() {
		s.cancelSched()
		s.workersWG.Wait()
		s.finalizeAllGUIStatesOnAbort()
		close(runDone)
		unregRun()
		runOrYieldLocks()
	}()

	for {
		if s.schedCtx.Err() == nil {
			if s.dispatchReady() {
				continue
			}
		}
		if s.activeAsync == 0 {
			break
		}
		done := <-s.doneCh
		s.activeAsync--
		s.handleNodeDone(done)
	}
}

func (s *dagScheduler) readyNodes() []int {
	var ready []int
	for i := range s.graph.nodes {
		if s.states[i] == statePending && s.inDeg[i] == 0 {
			ready = append(ready, i)
		}
	}
	slices.SortFunc(ready, func(a, b int) int {
		na, nb := s.graph.nodes[a], s.graph.nodes[b]
		if na.prio != nb.prio {
			return na.prio - nb.prio
		}
		if na.stepIdx != nb.stepIdx {
			return na.stepIdx - nb.stepIdx
		}
		return na.id - nb.id
	})
	return ready
}

func (s *dagScheduler) dispatchReady() (progressed bool) {
	for _, id := range s.readyNodes() {
		node := &s.graph.nodes[id]
		if node.kind == nodeGUIRemotePrestart {
			s.runGUIRemotePrestart(node)
			s.states[id] = stateDone
			s.unlockSucc(id)
			return true
		}
		lease := s.res.tryAcquire(node.res, node.countsLocal)
		if lease == nil {
			continue
		}
		outMode := node.outMode
		s.announceDispatch(node, outMode)
		s.states[id] = stateRunning
		s.activeAsync++
		s.launchWorker(node, lease, outMode)
		progressed = true
	}
	return progressed
}

func (s *dagScheduler) announceDispatch(node *dagNode, outMode stepOutputMode) {
	switch node.kind {
	case nodeStep:
		if outMode == outputDirect {
			fmt.Fprintf(s.lockedStdout, "=== %s\n", node.stepName)
		} else {
			fmt.Fprintf(s.lockedStdout, "=== start %s\n", node.stepName)
		}
	case nodeGUIGate:
		if outMode == outputBuffered {
			fmt.Fprintf(s.lockedStdout, "=== start %s\n", node.stepName)
		}
	case nodeGUIRemotePrestart, nodeGUITarget, nodeGUIJoin:
	}
}

func (s *dagScheduler) launchWorker(node *dagNode, lease *resLease, outMode stepOutputMode) {
	s.workersWG.Add(1)
	go func(n *dagNode, l *resLease, mode stepOutputMode) {
		defer s.workersWG.Done()
		done := func() nodeDone {
			defer func() {
				if l != nil {
					l.release()
				}
			}()
			return s.execAsyncNode(n, &l, mode)
		}()
		s.doneCh <- done
	}(node, lease, outMode)
}

func (s *dagScheduler) unlockSucc(nodeID int) {
	for _, succID := range s.graph.nodes[nodeID].succ {
		s.inDeg[succID]--
	}
}

func (s *dagScheduler) handleNodeDone(done nodeDone) {
	s.states[done.nodeID] = stateDone
	node := &s.graph.nodes[done.nodeID]
	if node.kind == nodeGUIGate {
		s.applyGUIGateOutcome(node.stepIdx)
	}
	s.unlockSucc(done.nodeID)

	if !done.isTopLevel || done.canceledByAbort {
		return
	}
	s.ran[done.stepIdx] = true
	s.results[done.stepIdx] = StepResult{
		Name:    done.stepName,
		Code:    done.code,
		Label:   done.label,
		Elapsed: done.elapsed,
	}
	s.notes[done.stepIdx] = done.note
	s.rebuildSummary()

	if done.code == 1 && !s.keepGoing {
		s.cancelSched()
	}
}

func (s *dagScheduler) applyGUIGateOutcome(stepIdx int) {
	st := s.graph.guiStates[stepIdx]
	if st == nil {
		return
	}
	for i := range st.targetSlots {
		slot := &st.targetSlots[i]
		if slot.nodeID < 0 {
			continue
		}
		if st.gateFailed || !slot.active {
			s.states[slot.nodeID] = stateSkipped
			s.unlockSucc(slot.nodeID)
		}
	}
}

func (s *dagScheduler) rebuildSummary() {
	s.summaryBuf.Reset()
	for i, name := range s.steps {
		if !s.ran[i] {
			continue
		}
		res := s.results[i]
		note := s.notes[i]
		if note != "" {
			note = "  (" + note + ")"
		}
		fmt.Fprintf(&s.summaryBuf, "%-17s %-9s %6ds%s\n", name, res.Label, int64(res.Elapsed.Seconds()), note)
	}
	_ = os.WriteFile(filepath.Join(s.env.logDir, "summary"), s.summaryBuf.Bytes(), 0o644)
}

func (s *dagScheduler) execAsyncNode(n *dagNode, leasePtr **resLease, outMode stepOutputMode) nodeDone {
	switch n.kind {
	case nodeStep:
		return s.execStepNode(n, outMode)
	case nodeGUIGate:
		return s.execGUIGateNode(n)
	case nodeGUITarget:
		return s.execGUITargetNode(n, leasePtr)
	case nodeGUIJoin:
		return s.execGUIJoinNode(n)
	default:
		return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
	}
}

func (s *dagScheduler) newStepContext(ctx context.Context) *stepContext {
	return &stepContext{
		ctx:       ctx,
		session:   newSessionID(),
		tier:      s.env.tier,
		workDir:   s.env.workDir,
		logDir:    s.env.logDir,
		hasBase:   s.env.hasBase,
		mergeBase: s.env.mergeBase,
		changed:   s.env.changed,
		headRev:   s.env.headRev,
		cleanups:  s.env.cleanups,
		shared:    s.shared,
	}
}

func (s *dagScheduler) execStepNode(n *dagNode, outMode stepOutputMode) nodeDone {
	ctx := s.newStepContext(s.schedCtx)
	start := s.runner.Now()
	rawRC, note, canceledByAbort := s.runner.runStepWithLogMode(
		s.rootCtx, s.schedCtx, s.stepTimeout, n.stepName, ctx, s.env.logDir, s.env.cleanups, outMode, s.lockedStdout,
	)
	elapsed := s.runner.Now().Sub(start)
	code, label := NormalizeExitCode(rawRC)
	return nodeDone{
		nodeID:          n.id,
		stepIdx:         n.stepIdx,
		stepName:        n.stepName,
		isTopLevel:      true,
		code:            code,
		label:           label,
		note:            note,
		elapsed:         elapsed,
		canceledByAbort: canceledByAbort,
	}
}

// runGUIRemotePrestart runs synchronously on the coordinator before sibling
// steps in the same interval are dispatched, preserving pre-DAG happens-before.
func (s *dagScheduler) runGUIRemotePrestart(n *dagNode) {
	st := s.graph.guiStates[n.stepIdx]
	if st == nil || len(st.remoteGroups) == 0 {
		return
	}
	task, err := s.runner.newRemoteTask(
		newSessionID(),
		s.env.workDir,
		s.runner.RepoDir,
		s.runner.Config.Get("AMBI_TEST_REV"),
		s.env.logDir,
		s.stepTimeout,
		st.remoteGroups,
		true,
	)
	if err != nil {
		return
	}
	task.start(s.schedCtx, s.env.cleanups)
	st.remote = task
}

func (s *dagScheduler) execGUIGateNode(n *dagNode) nodeDone {
	st := s.graph.guiStates[n.stepIdx]
	st.startTime = s.runner.Now()

	if st.evalErr != nil {
		fmt.Fprintf(&st.gateLog, "gui: %v\n", st.evalErr)
		st.gateFailed = true
		st.gateRC = 1
		s.abortGUIRemote(st, st.stepName)
		return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
	}

	if st.narrowLinux {
		for _, h := range st.plan.Hits {
			if h.Target == "all" {
				fmt.Fprintf(&st.gateLog, "gui: real windows on every OS (%s)\n", h.Reason)
			} else {
				fmt.Fprintf(&st.gateLog, "gui: real windows on %s (%s)\n", h.Target, h.Reason)
			}
		}
		if !st.plan.RunLocal && len(st.plan.ManualOSes) == 0 {
			fmt.Fprintln(&st.gateLog, "gui: no platform or window code changed; the Headless tests cover the rest")
			st.gateFailed = true
			st.gateRC = 0
			s.abortGUIRemote(st, st.stepName)
			return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
		}
	}

	st.stepCtx, st.cancelStep = withStepTimeout(s.schedCtx, s.stepTimeout)

	activeCount := 0
	for i := range st.targetSlots {
		slot := &st.targetSlots[i]
		if slot.nodeID < 0 {
			continue
		}
		if slot.spec.isRemoteLinux && slot.spec.remotePlan.addLocalArm64 {
			fmt.Fprintf(&st.gateLog, "gui: linux native layer touched (%s); running local arm64 alongside remote amd64\n", slot.spec.remotePlan.nativeHitReason)
		}
		if !slot.spec.isRemoteLinux && slot.spec.host != HostLocal {
			if ok, reason := s.runner.probeHost(slot.spec.host); !ok {
				fmt.Fprintf(&st.gateLog, "gui: skipping %s (%s)\n", slot.spec.osName, reason)
				st.gateNotes = append(st.gateNotes, fmt.Sprintf("%s skipped: %s", slot.spec.osName, reason))
				st.manualOSes = append(st.manualOSes, slot.spec.osName)
				if slot.spec.osName == "linux-arm64" {
					st.arm64Skipped = true
					st.arm64SkipReason = reason
				}
				continue
			}
		}
		slot.active = true
		activeCount++
	}

	if activeCount == 0 {
		s.abortGUIRemote(st, st.stepName)
		return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
	}

	// Keep LOCK_SH outside cleanupStack so SIGINT drains workers and stops
	// remote tasks inside finalizeAllGUIStatesOnAbort before releasing LOCK_SH.
	releaseLock, ok := s.runner.acquireGUISharedLockRaw(st.stepCtx, &st.gateLog)
	if !ok {
		st.gateFailed = true
		st.gateRC = 1
		s.abortGUIRemote(st, st.stepName)
		return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
	}
	st.releaseGateLock = releaseLock
	return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
}

func (s *dagScheduler) execGUITargetNode(n *dagNode, leasePtr **resLease) nodeDone {
	st := s.graph.guiStates[n.stepIdx]
	slot := &st.targetSlots[n.guiSlot]
	ctx := s.newStepContext(st.stepCtx)
	ctx.step = st.stepName
	o := &slot.outcome
	o.osName = slot.spec.osName
	slot.hasResult = true

	if !slot.spec.isRemoteLinux {
		o.code = s.runner.runGUITarget(ctx, st.stepName, slot.spec, o)
		return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
	}

	target := slot.spec
	task, oldPre, oldOut, err := s.runner.prepareRemoteTaskForTarget(ctx, st.stepName, &target, st.remote)
	if oldPre != nil {
		appendRemoteEnvReport(s.env.logDir, st.stepName+"-prestarted", oldPre, oldOut)
	}
	if err != nil {
		fmt.Fprintf(&o.log, "gui: remote linux setup error: %v\n", err)
		o.code = 1
		st.remote = nil
		return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
	}
	target.remoteTask = task
	st.remote = task

	beforeFallback := func(fbCtx context.Context) error {
		if leasePtr != nil && *leasePtr != nil {
			(*leasePtr).release()
		}
		fbLease, acqErr := s.res.acquireBlocking(fbCtx, ResLocalLinuxVM, true)
		if acqErr != nil {
			return acqErr
		}
		if leasePtr != nil {
			*leasePtr = fbLease
		}
		return nil
	}
	o.code = s.runner.runRemoteGUITargetWithHooks(ctx, st.stepName, target, o, func(rt *remoteTask) {
		st.remote = rt
	}, beforeFallback)
	return nodeDone{nodeID: n.id, stepIdx: n.stepIdx, stepName: n.stepName}
}

func (s *dagScheduler) execGUIJoinNode(n *dagNode) nodeDone {
	st := s.graph.guiStates[n.stepIdx]
	var arm64Outcome *guiOutcome
	if arm64Slot := guiSlotIndex("linux-arm64"); arm64Slot >= 0 && st.targetSlots[arm64Slot].hasResult {
		arm64Outcome = &st.targetSlots[arm64Slot].outcome
	}
	for i := range st.targetSlots {
		slot := &st.targetSlots[i]
		if !slot.hasResult {
			continue
		}
		if slot.outcome.needsDeferredFallback {
			s.runner.applyDeferredArm64Fallback(&slot.outcome, arm64Outcome, st.arm64Skipped, st.arm64SkipReason)
		}
		if slot.outcome.remoteTask != nil {
			s.finalizeRemoteEnvReport(st, st.stepName, slot.outcome.remoteTask, slot.outcome.remoteOut)
		}
	}
	if st.remote != nil && !st.remoteReportWritten {
		s.abortGUIRemote(st, st.stepName)
	}

	// Snapshot deadline state before st.cancelStep() cancels stepCtx.
	// Once guiJoin runs, all targets have finished and written their reports,
	// so it is never retroactively discarded as canceledByAbort.
	timedOut := st.stepCtx != nil && s.rootCtx.Err() == nil && errors.Is(st.stepCtx.Err(), context.DeadlineExceeded)

	logPath := filepath.Join(s.env.logDir, st.stepName+".log")
	f, err := os.Create(logPath)
	var stepLog *syncSafeFile
	unregLog := func() {}
	if err != nil {
		fmt.Fprintf(s.lockedStdout, "test.sh: create %s: %v\n", logPath, err)
	} else {
		stepLog = &syncSafeFile{f: f}
		unregLog = s.env.cleanups.push(func() { _ = stepLog.closeSync() })
	}
	defer unregLog()

	var overall int
	var notes []string
	notes = append(notes, st.gateNotes...)

	if stepLog != nil && st.gateLog.Len() > 0 {
		_, _ = stepLog.Write(st.gateLog.Bytes())
	}

	if st.gateFailed {
		overall = st.gateRC
	} else {
		var targetNotes []string
		overall, targetNotes = appendGUITargetLogs(st, stepLog, slices.Clone(st.manualOSes))
		notes = append(notes, targetNotes...)
	}

	if timedOut {
		if stepLog != nil {
			fmt.Fprintf(stepLog, "test.sh: %s timed out after %s (AMBI_TEST_STEP_TIMEOUT); its processes were stopped\n", st.stepName, s.stepTimeout)
		}
		overall = 1
		notes = append([]string{"timed out after " + s.stepTimeout.String()}, notes...)
	}

	if stepLog == nil {
		overall = 1
		notes = append([]string{fmt.Sprintf("create log failed: %v", err)}, notes...)
	} else if cErr := stepLog.closeSync(); cErr != nil {
		fmt.Fprintf(s.lockedStdout, "test.sh: write %s: %v\n", logPath, cErr)
		if overall == 0 || overall == 2 {
			overall = 1
		}
		notes = []string{fmt.Sprintf("log write failed: %v", cErr)}
	} else if s.rootCtx.Err() == nil {
		replayStepLog(s.lockedStdout, s.rootCtx, st.stepName, logPath)
	}

	s.env.cleanups.runIfNotDraining(func() {
		if st.releaseGateLock != nil {
			st.releaseGateLock()
			st.releaseGateLock = nil
		}
	})
	if st.cancelStep != nil {
		st.cancelStep()
		st.cancelStep = nil
	}

	var elapsed time.Duration
	if !st.startTime.IsZero() {
		elapsed = s.runner.Now().Sub(st.startTime)
	}
	code, label := NormalizeExitCode(overall)
	return nodeDone{
		nodeID:          n.id,
		stepIdx:         n.stepIdx,
		stepName:        n.stepName,
		isTopLevel:      true,
		code:            code,
		label:           label,
		note:            strings.Join(notes, "; "),
		elapsed:         elapsed,
		canceledByAbort: false,
	}
}

func appendGUITargetLogs(st *guiRunState, stepLog *syncSafeFile, manualOSes []string) (overall int, notes []string) {
	copyBuf := make([]byte, streamCopyBufSize)
	for _, osName := range guiJoinOrder {
		idx := guiSlotIndex(osName)
		if idx < 0 || !st.targetSlots[idx].hasResult {
			continue
		}
		o := &st.targetSlots[idx].outcome
		if o.skipManual != "" {
			manualOSes = append(manualOSes, o.skipManual)
		}
		notes = append(notes, o.notes...)
		writeOneGUITargetLog(stepLog, o, copyBuf)
		if o.code == 1 {
			overall = 1
		} else if o.code == 2 && overall == 0 {
			overall = 2
		}
	}
	if len(manualOSes) > 0 {
		if stepLog != nil {
			fmt.Fprintf(stepLog, "gui: also run the real-window tests on: %s\n", strings.Join(sortManualOSes(manualOSes), " "))
		}
		if overall != 1 {
			overall = 2
		}
	}
	return overall, notes
}

func sortManualOSes(manual []string) []string {
	if len(manual) <= 1 {
		return manual
	}
	ordered := make([]string, 0, len(manual))
	seen := make([]bool, len(manual))
	for _, target := range guiJoinOrder {
		for i, m := range manual {
			if !seen[i] && m == target {
				ordered = append(ordered, m)
				seen[i] = true
			}
		}
	}
	for i, m := range manual {
		if !seen[i] {
			ordered = append(ordered, m)
		}
	}
	return ordered
}

func writeOneGUITargetLog(stepLog *syncSafeFile, o *guiOutcome, copyBuf []byte) {
	if stepLog == nil {
		return
	}
	fmt.Fprintf(stepLog, "=== gui (%s)\n", o.osName)
	if o.log.Len() > 0 {
		_, _ = stepLog.Write(o.log.Bytes())
	}
	if o.logPath == "" {
		return
	}
	if cpErr := copyFileToWriter(stepLog, o.logPath, copyBuf); cpErr != nil {
		fmt.Fprintf(stepLog, "gui: read %s: %v\n", o.logPath, cpErr)
		o.code = 1
	}
}

func (s *dagScheduler) abortGUIRemote(st *guiRunState, label string) {
	if st == nil || st.remote == nil {
		return
	}
	rem := st.remote
	rem.stopAndWait()
	if s.rootCtx.Err() == nil {
		s.finalizeRemoteEnvReport(st, label, rem, rem.wait())
	}
}

func (s *dagScheduler) finalizeRemoteEnvReport(st *guiRunState, label string, task *remoteTask, out remoteOutcome) {
	if st == nil || task == nil || st.remoteReportWritten {
		return
	}
	st.remoteReportWritten = true
	appendRemoteEnvReport(s.env.logDir, label, task, out)
}

func (s *dagScheduler) finalizeAllGUIStatesOnAbort() {
	for i := range s.steps {
		st, ok := s.graph.guiStates[i]
		if !ok || st == nil {
			continue
		}
		s.finalizeGUIStateOnAbort(st)
	}
}

func (s *dagScheduler) releaseAllGUIGateLocks() {
	for i := range s.steps {
		st, ok := s.graph.guiStates[i]
		if !ok || st == nil || st.releaseGateLock == nil {
			continue
		}
		st.releaseGateLock()
		st.releaseGateLock = nil
	}
}

func (s *dagScheduler) finalizeGUIStateOnAbort(st *guiRunState) {
	if st == nil {
		return
	}
	if st.remote != nil {
		rem := st.remote
		rem.stopAndWait()
		if s.rootCtx.Err() == nil && !st.remoteReportWritten {
			s.finalizeRemoteEnvReport(st, st.stepName, rem, rem.wait())
		}
	}
	if st.cancelStep != nil {
		st.cancelStep()
		st.cancelStep = nil
	}
}

func copyFileToWriter(dst io.Writer, path string, buf []byte) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyBuffer(dst, f, buf)
	return err
}

func replayStepLog(lockedOut *lockedWriter, rootCtx context.Context, stepName, logPath string) {
	if lockedOut == nil || (rootCtx != nil && rootCtx.Err() != nil) {
		return
	}
	f, err := os.Open(logPath)
	if err != nil {
		fmt.Fprintf(lockedOut, "=== %s\ntest.sh: read %s: %v\n", stepName, logPath, err)
		return
	}
	defer f.Close()
	buf := make([]byte, streamCopyBufSize)
	lockedOut.withLock(func(w io.Writer) {
		if rootCtx != nil && rootCtx.Err() != nil {
			return
		}
		fmt.Fprintf(w, "=== %s\n", stepName)
		for {
			if rootCtx != nil && rootCtx.Err() != nil {
				return
			}
			n, rErr := f.Read(buf)
			if n > 0 {
				if _, wErr := w.Write(buf[:n]); wErr != nil {
					return
				}
			}
			if rErr != nil {
				return
			}
		}
	})
}
