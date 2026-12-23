//go:build windows && (386 || arm)

package main

// jobObjectBasicLimitInfo matches Windows JOBOBJECT_BASIC_LIMIT_INFORMATION on 32-bit targets.
// The trailing pad aligns the following IO_COUNTERS field to an 8-byte Windows ABI boundary.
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
	_                       uint32
}

const (
	expectedJobObjectExtendedLimitInfoSize = 112
	expectedJobObjectIoInfoOffset          = 48
)
