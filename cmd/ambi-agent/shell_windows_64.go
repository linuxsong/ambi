//go:build windows && (amd64 || arm64)

package main

// jobObjectBasicLimitInfo matches Windows JOBOBJECT_BASIC_LIMIT_INFORMATION on 64-bit targets.
type jobObjectBasicLimitInfo struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

const (
	expectedJobObjectExtendedLimitInfoSize = 144
	expectedJobObjectIoInfoOffset          = 64
)
