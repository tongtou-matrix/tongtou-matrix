//go:build windows

package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// JOBOBJECT_BASIC_PROCESS_ID_LIST includes descendants in nested jobs.
// The private job enforces jobProcessLimit before the leader is assigned.
func jobMembers(job windows.Handle) ([]uintptr, error) {
	var info struct {
		Assigned, Returned uint32
		IDs                [jobProcessLimit]uintptr
	}
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	runtime.KeepAlive(&info)
	if err != nil {
		return nil, err
	}
	if info.Returned != info.Assigned || info.Returned > jobProcessLimit {
		return nil, errString("incomplete job process list")
	}
	return info.IDs[:info.Returned], nil
}

func (w *winTree) Enumerate() ([]ProcIdentity, []ProcIdentity) {
	ids, err := jobMembers(w.job)
	if err != nil {
		return nil, nil
	}
	var members []childProc
	for _, id := range ids {
		if id <= 4 || int(id) == w.pid {
			continue
		}
		if child, ok := w.jobChild(id); ok {
			members = append(members, child)
		}
	}
	return splitEnumerated(w.pid, members)
}

func (w *winTree) jobChild(id uintptr) (childProc, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(id))
	if err != nil {
		return childProc{}, false
	}
	defer windows.CloseHandle(h)
	// Re-read membership with the process handle pinned before recording a
	// creation stamp. The first snapshot may already contain a stale PID.
	born, ok := creationOf(h)
	ids, err := jobMembers(w.job)
	if err != nil || !ok || !slices.Contains(ids, id) {
		return childProc{}, false
	}
	child := childProc{PID: int(id), Born: born, BornOK: true}
	var path [1024]uint16
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(h, 0, &path[0], &n) == nil {
		child.Image = filepath.Base(windows.UTF16ToString(path[:n]))
	}
	return child, true
}

func jobEmpty(job windows.Handle) bool {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION (winnt.h).
	var info struct {
		Times                                          [4]int64
		PageFaults, Total, ActiveProcesses, Terminated uint32
	}
	var size uint32
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &size)
	runtime.KeepAlive(&info)
	return err == nil && size == uint32(unsafe.Sizeof(info)) && info.Total != 0 && info.ActiveProcesses == 0
}

// TerminateJobObject can return before all members have actually exited.
// Keep the private job open for accounting until Release.
func (w *winTree) Reap(deadline time.Time) bool {
	if w.job == 0 || !w.identityMatches(w.Direct()) || w.WaitFor(time.Until(deadline)) != nil {
		return false
	}
	if event, err := windows.WaitForSingleObject(w.process, 0); err != nil || event != windows.WAIT_OBJECT_0 {
		return false
	}
	for time.Now().Before(deadline) {
		if jobEmpty(w.job) {
			return true
		}
		time.Sleep(min(10*time.Millisecond, time.Until(deadline)))
	}
	return false
}
