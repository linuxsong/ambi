//go:build (darwin && !ios && arm64) || (windows && (amd64 || arm64))

package accesskit

type stagedTreeUpdate struct {
	update treeUpdate
	scale  float64
}
