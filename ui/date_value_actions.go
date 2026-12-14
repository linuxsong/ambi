package ui

// valueActions is the value input of a structured field (date, time, date range,
// or color well) or its segment. The setter returns whether the input was accepted.
type valueActions struct {
	set  func(*Cx, string) bool
	step func(*Cx, int)
}

func (n *node) valueActions() *valueActions {
	if n.attrs == nil {
		return nil
	}
	return n.attrs.valueActions
}
