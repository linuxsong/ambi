//go:build !(darwin && !ios && arm64)

package ui

func maybeRunDarwinGUIOnNextFrameChild() {}
