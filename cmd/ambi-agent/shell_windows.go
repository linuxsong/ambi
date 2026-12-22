//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x2000
	processSetQuota                   = 0x0100
	processTerminate                  = 0x0001
)

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInfo
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

var (
	_ [expectedJobObjectExtendedLimitInfoSize]byte = [unsafe.Sizeof(jobObjectExtendedLimitInfo{})]byte{}
	_ [expectedJobObjectIoInfoOffset]byte          = [unsafe.Offsetof(jobObjectExtendedLimitInfo{}.IoInfo)]byte{}
)

var (
	kernel32DLL                  = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32DLL.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32DLL.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32DLL.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32DLL.NewProc("TerminateJobObject")
)

// shellCommand runs command with cmd.exe, the Windows counterpart of sh -c.
// cmd.exe does not unquote arguments the way exec.Command quotes them, so
// the command line is given whole: /s /c "..." runs the text as typed, and
// /d skips the AutoRun commands from the registry.
func shellCommand(command string) *exec.Cmd {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	cmd := exec.Command(shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + shell + `" /d /s /c "` + command + `"`}
	return cmd
}

func createKillOnCloseJob() (syscall.Handle, error) {
	rawJob, _, err := procCreateJobObjectW.Call(0, 0)
	if rawJob == 0 {
		return 0, fmt.Errorf("CreateJobObjectW: %w", err)
	}
	job := syscall.Handle(rawJob)
	info := jobObjectExtendedLimitInfo{
		BasicLimitInformation: jobObjectBasicLimitInfo{
			LimitFlags: jobObjectLimitKillOnJobClose,
		},
	}
	r1, _, setErr := procSetInformationJobObject.Call(
		uintptr(job),
		jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if r1 == 0 {
		_ = syscall.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject: %w", setErr)
	}
	return job, nil
}

func assignProcessToJob(job syscall.Handle, pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(proc) }()
	r1, _, _ := procAssignProcessToJobObject.Call(uintptr(job), uintptr(proc))
	return r1 != 0
}

// startShellProcess starts cmd inside a kill-on-close Job Object so teardown
// terminates the entire process tree. If job assignment fails, it closes the
// job handle and falls back to killing cmd.Process directly.
func startShellProcess(cmd *exec.Cmd) (func(), error) {
	job, err := createKillOnCloseJob()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = syscall.CloseHandle(job)
		return nil, err
	}
	if cmd.Process == nil || !assignProcessToJob(job, cmd.Process.Pid) {
		_ = syscall.CloseHandle(job)
		job = 0
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if job != 0 {
				r1, _, _ := procTerminateJobObject.Call(uintptr(job), 1)
				if r1 == 0 && cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				_ = syscall.CloseHandle(job)
				job = 0
			} else if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		})
	}, nil
}
