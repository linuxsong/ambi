//go:build !ambi_metrics

package ui

// The state style audit (D3562) exists only in ambi_metrics builds.
const stateStyleAuditEnabled = false

func (b *builder) auditDivStateStyles(*DivElement, *node, bool, bool) {}

func (b *builder) auditTextStateStyles(*TextElement, bool) {}
