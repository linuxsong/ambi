package agentserver

import (
	"slices"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneOptions(opts []string) []string {
	if opts == nil {
		return nil
	}
	if len(opts) == 0 {
		return []string{}
	}
	return slices.Clone(opts)
}

func cloneInlineSemantics(spans []corebridge.AgentInlineSemanticSpan) []agent.InlineSemanticSpan {
	if spans == nil {
		return nil
	}
	out := make([]agent.InlineSemanticSpan, len(spans))
	for i, sp := range spans {
		out[i] = agent.InlineSemanticSpan{
			Start: sp.Start,
			End:   sp.End,
			Role:  sp.Role,
		}
	}
	return out
}

// toAgentNode converts a corebridge.AgentNodeSnapshot into an agent.Node,
// copying all 42 wire fields and consuming the 2 internal privacy provenance
// flags while strictly enforcing secret and privacy redaction.
func toAgentNode(src *corebridge.AgentNodeSnapshot, redactPrivate bool) *agent.Node {
	return convertAgentNode(src, redactPrivate, false)
}

func convertAgentNode(src *corebridge.AgentNodeSnapshot, redactPrivate, parentPrivate bool) *agent.Node {
	if src == nil {
		return nil
	}
	dst := &agent.Node{
		ID:              src.ID,
		Role:            src.Role,
		Label:           src.Label,
		Value:           src.Value,
		ValueText:       src.ValueText,
		Description:     src.Description,
		Placeholder:     src.Placeholder,
		Min:             clonePtr(src.Min),
		Max:             clonePtr(src.Max),
		Bounds:          src.Bounds,
		Checked:         clonePtr(src.Checked),
		Mixed:           src.Mixed,
		Expanded:        clonePtr(src.Expanded),
		HasPopup:        src.HasPopup,
		Multiselectable: src.Multiselectable,
		Count:           clonePtr(src.Count),
		RowCount:        clonePtr(src.RowCount),
		ColumnCount:     clonePtr(src.ColumnCount),
		RowIndex:        clonePtr(src.RowIndex),
		ColumnIndex:     clonePtr(src.ColumnIndex),
		Index:           clonePtr(src.Index),
		Level:           src.Level,
		Disabled:        src.Disabled,
		ReadOnly:        src.ReadOnly,
		Required:        src.Required,
		Invalid:         src.Invalid,
		Orientation:     src.Orientation,
		SortDirection:   src.SortDirection,
		Live:            src.Live,
		LiveAtomic:      src.LiveAtomic,
		Focused:         src.Focused,
		Selected:        src.Selected,
		Secure:          src.Secure,
		Modal:           src.Modal,
		Busy:            src.Busy,
		Private:         src.Private,
		Actions:         slices.Clone(src.Actions),
		Options:         cloneOptions(src.Options),
		InlineSemantics: cloneInlineSemantics(src.InlineSemantics),
		LabelledBy:      slices.Clone(src.LabelledBy),
		DescribedBy:     slices.Clone(src.DescribedBy),
	}

	// Secure password fields never report plaintext value to any session (D2-Q2).
	if dst.Secure {
		dst.Value = ""
		dst.ValueText = ""
	}

	inPrivate := parentPrivate || dst.Private
	dst.Private = inPrivate
	if redactPrivate {
		if inPrivate {
			dst.Label = ""
			dst.Value = ""
			dst.ValueText = ""
			dst.Description = ""
			dst.Placeholder = ""
			dst.Min = nil
			dst.Max = nil
			dst.Options = nil
			dst.InlineSemantics = nil
		} else {
			if src.LabelDerivedPrivate {
				dst.Label = ""
				dst.InlineSemantics = nil
			}
			if src.DescriptionDerivedPrivate {
				dst.Description = ""
			}
		}
		if dst.Role == "webview" {
			dst.Value = ""
		}
	}

	if src.Children != nil {
		dst.Children = make([]*agent.Node, 0, len(src.Children))
		for _, child := range src.Children {
			if child == nil {
				continue
			}
			dst.Children = append(dst.Children, convertAgentNode(child, redactPrivate, inPrivate))
		}
	}
	return dst
}
