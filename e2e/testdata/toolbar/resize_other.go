//go:build !(darwin && !ios) && !windows && !(linux && !android)

package main

func resizeNativeWindow(string, float32, float32, float32) error { return nil }
