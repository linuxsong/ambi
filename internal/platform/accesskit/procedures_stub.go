//go:build !wasm && !android && !ios && (!darwin || !arm64) && (!linux || (!amd64 && !arm64)) && (!windows || (!amd64 && !arm64))

package accesskit

type platformProcedures struct{}

func (p *platformProcedures) table() []symbolBinding         { return nil }
func (p *platformProcedures) optionalTable() []symbolBinding { return nil }
