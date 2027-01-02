package core

// metricPhase names a timed stage of frame execution. UI phases partition
// FrameTime through handoff; acquire and render are measured separately.
type metricPhase uint8

const (
	metricPhaseBuild metricPhase = iota
	metricPhaseLayout
	metricPhaseSummarize
	metricPhasePaint
	metricPhaseSemantics
	metricPhaseAcquire
	metricPhaseRender
	metricPhaseCommit
	metricPhaseOther
	metricPhaseCount
)

// profileEnv names the output directory for AMBI_PROFILE sessions in
// -tags ambi_metrics builds.
const profileEnv = "AMBI_PROFILE"
