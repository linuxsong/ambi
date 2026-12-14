//go:build !((darwin && !ios && arm64) || (linux && !android) || windows)

package text

func lookupSystemFamily(string) ([]sysFontCandidate, bool) {
	return nil, false
}
