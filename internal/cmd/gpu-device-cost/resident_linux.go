//go:build linux && !android && (amd64 || arm64)

package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
)

func residentCounter() (read func() (int64, error), close func(), err error) {
	return func() (int64, error) {
		data, err := os.ReadFile("/proc/self/smaps_rollup")
		if err != nil {
			return 0, err
		}
		for line := range bytes.Lines(data) {
			fields := bytes.Fields(line)
			if len(fields) == 3 && string(fields[0]) == "Rss:" && string(fields[2]) == "kB" {
				kibibytes, err := strconv.ParseInt(string(fields[1]), 10, 64)
				return kibibytes * 1024, err
			}
		}
		return 0, fmt.Errorf("missing RSS in /proc/self/smaps_rollup")
	}, func() {}, nil
}
