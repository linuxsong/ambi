package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// ActionInfo describes an active named action registered in the headless App.
type ActionInfo struct {
	Name       string
	Capability core.Capability
	HasArg     bool
}

// mapBridgeCapabilityToCore mirrors core's mapCoreCapabilityToBridge with an
// exact 4-branch switch folding AgentCapSensitive into default: core.Sensitive.
func mapBridgeCapabilityToCore(c uint8) core.Capability {
	switch c {
	case corebridge.AgentCapRead:
		return core.Read
	case corebridge.AgentCapInteract:
		return core.Interact
	case corebridge.AgentCapMutate:
		return core.Mutate
	default:
		return core.Sensitive
	}
}

// Actions returns a sorted snapshot of active named actions registered in the
// headless window's App, or nil if the receiver is nil, zero-value, closed, or
// has no active actions.
func (h *Headless) Actions() []ActionInfo {
	if h.isNil() {
		return nil
	}
	raw := h.handle.Actions()
	if len(raw) == 0 {
		return nil
	}
	out := make([]ActionInfo, len(raw))
	for i, item := range raw {
		out[i] = ActionInfo{
			Name:       item.Name,
			Capability: mapBridgeCapabilityToCore(item.Capability),
			HasArg:     item.HasArg,
		}
	}
	return out
}

// PerformAction dispatches a semantic action against the node identified by id
// in the headless window, returning true if the action was accepted and executed.
func (h *Headless) PerformAction(id, action, value string) bool {
	if h.isNil() {
		return false
	}
	return h.handle.PerformAction(id, action, value)
}
