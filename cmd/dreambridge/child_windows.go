//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
)

const (
	jobInfoClassExtendedLimit    = 9
	jobObjectLimitKillOnJobClose = 0x2000
	processSetQuota              = 0x0100
	processTerminate             = 0x0001
)

type jobObjectBasicLimitInformation struct {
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

type ioCounters struct {
	ReadOperationCount, WriteOperationCount, OtherOperationCount uint64
	ReadTransferCount, WriteTransferCount, OtherTransferCount    uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// prepareChild has nothing to set before start on Windows.
func prepareChild(*exec.Cmd) {}

// ownChild puts the started process in a job object that kills it when the
// job's last handle closes. dreambridge keeps the handle open, so Windows
// ends sd-server whenever dreambridge exits, even after a crash or when the
// console window is closed. The returned function closes the handle.
func ownChild(cmd *exec.Cmd) (func(), error) {
	job, _, err := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return func() {}, fmt.Errorf("CreateJobObject: %w", err)
	}
	info := jobObjectExtendedLimitInformation{}
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	if r, _, err := procSetInformationJobObject.Call(job, jobInfoClassExtendedLimit,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); r == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return func() {}, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	proc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		syscall.CloseHandle(syscall.Handle(job))
		return func() {}, fmt.Errorf("OpenProcess: %w", err)
	}
	defer syscall.CloseHandle(proc)
	if r, _, err := procAssignProcessToJobObject.Call(job, uintptr(proc)); r == 0 {
		syscall.CloseHandle(syscall.Handle(job))
		return func() {}, fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return func() { syscall.CloseHandle(syscall.Handle(job)) }, nil
}
