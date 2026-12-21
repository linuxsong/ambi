//go:build !(darwin && !ios && arm64)

package main

import "errors"

func writeLoadedImages(string) error {
	return errors.New("loaded image capture requires darwin/arm64")
}
