package corebridge

import "image"

// Agent capability levels matching ambi/agent Cap* constants and core
// capability ordering.
const (
	AgentCapRead      uint8 = 0
	AgentCapInteract  uint8 = 1
	AgentCapMutate    uint8 = 2
	AgentCapSensitive uint8 = 3
)

// Agent protocol error codes matching ambi/agent Err* constants.
const (
	AgentErrBadRequest = "bad_request"
	AgentErrNotFound   = "not_found"
	AgentErrStale      = "stale"
	AgentErrDenied     = "denied"
	AgentErrDisabled   = "disabled"
	AgentErrFailed     = "failed"
	AgentErrTimeout    = "timeout"
)

// AgentError is a pure-value protocol error returned across corebridge without
// importing ambi/agent.
type AgentError struct {
	Code    string
	Message string
}

// AgentWindowInfo describes a window exposed to internal/agentserver.
// InstanceID must be strictly greater than 0; 0 is reserved for windowless
// application-scope invoke operations so reused window IDs never collide in
// replay intent checks.
type AgentWindowInfo struct {
	InstanceID   uint64
	ID           string
	Title        string
	Kind         string
	Hidden       bool
	Parent       string
	Modal        string
	Closed       bool
	HasPresented bool
}

// AgentWindowWaitState reports window presentation and scheduling state needed
// to settle agent waiters and detect failed frame commits. Gen and PresentedGen
// are separated so callers can detect Gen >= nextGen && PresentedGen < nextGen.
// Gen, PresentedGen, and HasPresented must retain their last historical values
// after Closed becomes true (never reset to zero).
type AgentWindowWaitState struct {
	Closed       bool
	HasPresented bool
	Gen          uint64
	PresentedGen uint64
	SemRev       uint64
	WaitersReady bool
	WaiterGated  bool
	Stable       bool
	BusyTasks    int
	BusyForAgent bool
}

// AgentActionInfo describes a registered named action without importing
// ambi/agent.
type AgentActionInfo struct {
	Name       string
	Capability uint8
	HasArg     bool
}

// AgentInlineSemanticSpan mirrors agent.InlineSemanticSpan as UTF-8 byte
// offsets [Start, End) within a node's Label.
type AgentInlineSemanticSpan struct {
	Start int
	End   int
	Role  string
}

// AgentNodeSnapshot mirrors all 42 pure-value fields of agent.Node in exact
// name and order, followed by 2 internal privacy provenance booleans that are
// never serialized in agent.Node wire JSON, without importing encoding/json or
// ambi/agent. Options preserves nil vs non-nil empty slice semantics.
type AgentNodeSnapshot struct {
	ID                        string
	Role                      string
	Label                     string
	Value                     string
	ValueText                 string
	Description               string
	Placeholder               string
	Min                       *float64
	Max                       *float64
	Bounds                    [4]float32
	Checked                   *bool
	Mixed                     bool
	Expanded                  *bool
	HasPopup                  string
	Multiselectable           bool
	Count                     *int
	RowCount                  *int
	ColumnCount               *int
	RowIndex                  *int
	ColumnIndex               *int
	Index                     *int
	Level                     int
	Disabled                  bool
	ReadOnly                  bool
	Required                  bool
	Invalid                   bool
	Orientation               string
	SortDirection             string
	Live                      string
	LiveAtomic                bool
	Focused                   bool
	Selected                  bool
	Secure                    bool
	Modal                     bool
	Busy                      bool
	Private                   bool
	Actions                   []string
	Options                   []string
	InlineSemantics           []AgentInlineSemanticSpan
	LabelledBy                []string
	DescribedBy               []string
	Children                  []*AgentNodeSnapshot
	LabelDerivedPrivate       bool
	DescriptionDerivedPrivate bool
}

// FilterPublicRelationIDs filters relation IDs strictly against isPublic
// (backed by the semantic tree public ID index), never by anonymous alias
// prefix (D4478 A'-1).
func FilterPublicRelationIDs(ids []string, isPublic func(string) bool) []string {
	if len(ids) == 0 {
		return nil
	}
	if isPublic == nil {
		return nil
	}
	var out []string
	for _, id := range ids {
		if id == "" {
			continue
		}
		if !isPublic(id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// AgentObserveSnapshot captures a presented semantic tree and metadata for an
// observe response.
type AgentObserveSnapshot struct {
	Window    string
	Rev       uint64
	Frame     uint64
	Focus     string
	BusyTasks int
	Tree      *AgentNodeSnapshot
}

// AgentActRequest carries a pre-decoded act request into core on the UI
// thread. Value holds the raw JSON bytes (nil when omitted). ValueString and
// ValueIsString are pre-parsed by internal/agentserver so core can handle
// set_value without importing encoding/json.
type AgentActRequest struct {
	Rev           uint64
	Target        string
	Op            string
	Value         []byte
	ValueString   string
	ValueIsString bool
	GrantedCap    uint8
	HiddenMaxCap  uint8
}

// AgentInvokeRequest carries a named action invocation into core on the UI
// thread. Arg holds raw JSON bytes (nil when omitted). DecodeArg is injected
// by internal/agentserver so core can decode typed ActionOf[T] payloads
// without importing encoding/json.
type AgentInvokeRequest struct {
	Action       string
	Arg          []byte
	DecodeArg    func(raw []byte, dst any) error
	Target       string
	GrantedCap   uint8
	HiddenMaxCap uint8
}

// AgentExecResult reports the outcome of an act or invoke execution.
// Successful responses (Err == nil) always enter the replay cache to preserve
// idempotency and conflict detection. Executed distinguishes side-effecting
// handler failures from pre-flight or transient rejections (such as window
// busy, stale revision, or denied capability) so only Executed failures enter
// the AgentErrFailed replay cache.
type AgentExecResult struct {
	NextGen  uint64
	Executed bool
	Err      *AgentError
}

// AgentActionCatalog exposes read-only active action catalog queries on the UI thread.
type AgentActionCatalog interface {
	AgentActionsUpTo(maxCap uint8) []AgentActionInfo
	AgentLookupAction(name string) (AgentActionInfo, bool)
}

// AgentRuntime is the optional AppHandle interface implemented by ambi/core to
// serve internal/agentserver without introducing import cycles.
type AgentRuntime interface {
	AppName() string
	AgentCapabilities() (maxCap, hiddenMaxCap uint8)
	AgentWindows() []AgentWindowInfo
	AgentWindow(id string) AgentWindow
	AgentActionCatalog
	AgentAppModalBlocker() (blockerID string, blocked bool)
	AgentInvokeApp(action string, rawArg []byte, decodeArg func([]byte, any) error) AgentExecResult
}

// AgentWindow is the UI-thread-only per-window contract consumed by
// internal/agentserver.
type AgentWindow interface {
	Info() AgentWindowInfo
	WaitState() AgentWindowWaitState
	FlushDiscreteInput()
	Observe(redactPrivate bool, maxActionCap uint8) (AgentObserveSnapshot, *AgentError)
	NoElementMessage(id string) string
	// BusyActRequiredCap returns the minimum capability required to execute op
	// against target while the window is busy, consulting only immutable
	// presented semantic snapshot metadata (zero flush, zero live arena deref).
	BusyActRequiredCap(rev uint64, target, op string) uint8
	// Act atomically performs read-only preflight, node-level capability and
	// modal checks (AgentErrDenied before Disabled/Stale/BadRequest),
	// FlushDiscreteInput, liveness and presentation rechecks, post-flush
	// NextGen sampling, execution (including post-callback liveness and modal
	// rechecks), and frozen tray panel synchronous frame commit and re-freeze.
	Act(req AgentActRequest) AgentExecResult
	// Invoke atomically performs the same preflight, flush, liveness recheck,
	// NextGen sampling, execution, and frozen tray panel finalization sequence
	// as Act for named actions.
	Invoke(req AgentInvokeRequest) AgentExecResult
	Screenshot(redactPrivate bool, done func(img *image.RGBA, err *AgentError))
}
