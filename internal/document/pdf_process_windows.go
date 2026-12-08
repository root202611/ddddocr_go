//go:build windows

package document

import (
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var pdfKernel = syscall.NewLazyDLL("kernel32.dll")
var pdfCreateJob = pdfKernel.NewProc("CreateJobObjectW")
var pdfSetJob = pdfKernel.NewProc("SetInformationJobObject")
var pdfAssignJob = pdfKernel.NewProc("AssignProcessToJobObject")
var pdfTerminateJob = pdfKernel.NewProc("TerminateJobObject")
var pdfQueryJob = pdfKernel.NewProc("QueryInformationJobObject")
var pdfThreadFirst = pdfKernel.NewProc("Thread32First")
var pdfThreadNext = pdfKernel.NewProc("Thread32Next")
var pdfOpenThread = pdfKernel.NewProc("OpenThread")
var pdfResumeThread = pdfKernel.NewProc("ResumeThread")

// The native ABI uses pointer-sized SIZE_T/ULONG_PTR fields on both Win32/64.
type pdfJobBasicLimits struct {
	PerProcessTime, PerJobTime           int64
	Flags                                uint32
	MinimumWorkingSet, MaximumWorkingSet uintptr
	ActiveProcessLimit                   uint32
	Affinity                             uintptr
	PriorityClass, SchedulingClass       uint32
}
type pdfJobIOLimits struct{ ReadOperations, WriteOperations, OtherOperations, ReadBytes, WriteBytes, OtherBytes uint64 }
type pdfJobLimits struct {
	Basic                                                      pdfJobBasicLimits
	IO                                                         pdfJobIOLimits
	ProcessMemory, JobMemory, PeakProcessMemory, PeakJobMemory uintptr
}

func preparePDFProcess(cmd *exec.Cmd) {
	// Do not execute any child code until it belongs to our kill-on-close Job.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000004}
}

type pdfThreadEntry struct {
	Size, Usage, ThreadID, OwnerProcessID uint32
	BasePriority, DeltaPriority           int32
	Flags                                 uint32
}
type pdfJobAccounting struct {
	UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
	PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
}

func resumePDFProcess(pid uint32) error {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(snapshot)
	entry := pdfThreadEntry{Size: uint32(unsafe.Sizeof(pdfThreadEntry{}))}
	ok, _, err := pdfThreadFirst.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&entry)))
	for ok != 0 {
		if entry.OwnerProcessID == pid {
			thread, _, e := pdfOpenThread.Call(0x0002, 0, uintptr(entry.ThreadID))
			if thread == 0 {
				return e
			}
			defer syscall.CloseHandle(syscall.Handle(thread))
			previous, _, e := pdfResumeThread.Call(thread)
			if uint32(previous) == 0xffffffff {
				return e
			}
			return nil
		}
		ok, _, err = pdfThreadNext.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&entry)))
	}
	return err
}

func ownPDFProcess(cmd *exec.Cmd) (func(), error) {
	handle, _, err := pdfCreateJob.Call(0, 0)
	if handle == 0 {
		return nil, err
	}
	job := syscall.Handle(handle)
	limits := pdfJobLimits{}
	limits.Basic.Flags = 0x00002000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if ok, _, e := pdfSetJob.Call(handle, 9, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		_ = syscall.CloseHandle(job)
		return nil, e
	}
	process, e := syscall.OpenProcess(0x0001|0x0100, false, uint32(cmd.Process.Pid))
	if e != nil {
		_ = syscall.CloseHandle(job)
		return nil, e
	}
	defer syscall.CloseHandle(process)
	if ok, _, e := pdfAssignJob.Call(handle, uintptr(process)); ok == 0 {
		_ = syscall.CloseHandle(job)
		return nil, e
	}
	if e := resumePDFProcess(uint32(cmd.Process.Pid)); e != nil {
		_ = syscall.CloseHandle(job)
		return nil, e
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_, _, _ = pdfTerminateJob.Call(handle, 1)
			// Job termination is asynchronous. Wait for every descendant to exit before
			// allowing the caller to remove the private directory or release admission.
			for {
				var accounting pdfJobAccounting
				ok, _, _ := pdfQueryJob.Call(handle, 1, uintptr(unsafe.Pointer(&accounting)), unsafe.Sizeof(accounting), 0)
				if ok == 0 || accounting.ActiveProcesses == 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			_ = syscall.CloseHandle(job)
		})
	}, nil
}
