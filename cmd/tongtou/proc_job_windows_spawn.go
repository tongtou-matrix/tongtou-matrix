//go:build windows

package main

import (
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"golang.org/x/sys/windows"
)

// procThreadAttributeJobList is attribute 13 with the input bit.
// golang.org/x/sys v0.49 does not export it.
const procThreadAttributeJobList uintptr = 0x0002000D

type processSpec struct {
	job       windows.Handle
	jobList   bool
	suspended bool
}

type stdioSet struct {
	inR, inW   *os.File
	outR, outW *os.File
	errR, errW *os.File
}

func (s *stdioSet) closeChildEnds() {
	if s.inR != nil {
		_ = s.inR.Close()
		s.inR = nil
	}
	if s.outW != nil {
		_ = s.outW.Close()
		s.outW = nil
	}
	if s.errW != nil {
		_ = s.errW.Close()
		s.errW = nil
	}
}

func (s *stdioSet) closeAll() {
	s.closeChildEnds()
	for _, f := range []*os.File{s.inW, s.outR, s.errR} {
		if f != nil {
			_ = f.Close()
		}
	}
	s.inW, s.outR, s.errR = nil, nil, nil
}

func createProcess(name string, args []string, opt TreeOptions, spec processSpec) (*winTree, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return nil, errString("empty command")
	}
	stdio, err := setupStdio(opt)
	if err != nil {
		return nil, err
	}
	kept := false
	defer func() {
		if !kept {
			stdio.closeAll()
		}
	}()
	argv := make([]string, 0, len(args)+1)
	argv = append(argv, name)
	argv = append(argv, args...)
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return nil, err
	}
	app, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	var dir *uint16
	if opt.Dir != "" {
		dir, err = windows.UTF16PtrFromString(opt.Dir)
		if err != nil {
			return nil, err
		}
	}
	var envPtr *uint16
	var envBuf []uint16
	if opt.Env != nil {
		envBuf, err = createEnvBlock(opt.Env)
		if err != nil {
			return nil, err
		}
		envPtr = &envBuf[0]
	}
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW)
	if spec.suspended {
		flags |= windows.CREATE_SUSPENDED
	}
	var pi windows.ProcessInformation
	if spec.jobList {
		err = createWithJobList(app, cmdLine, dir, envPtr, flags, spec.job, stdio, &pi)
	} else {
		err = createPlain(app, cmdLine, dir, envPtr, flags, stdio, &pi)
	}
	runtime.KeepAlive(envBuf)
	runtime.KeepAlive(argv)
	if err != nil {
		return nil, err
	}
	stdio.closeChildEnds()
	extra := make([]*os.File, 0, 2)
	pipeR := make([]*os.File, 0, 2)
	pipes := &sync.WaitGroup{}
	startPump := func(w io.Writer, f *os.File) {
		pipeR = append(pipeR, f)
		pipes.Add(1)
		go func() {
			defer pipes.Done()
			pump(w, f)
		}()
	}
	if opt.Stdout != nil && stdio.outR != nil {
		startPump(opt.Stdout, stdio.outR)
	} else if stdio.outR != nil {
		extra = append(extra, stdio.outR)
	}
	stdio.outR = nil
	if opt.Stderr != nil && stdio.errR != nil {
		startPump(opt.Stderr, stdio.errR)
	} else if stdio.errR != nil {
		extra = append(extra, stdio.errR)
	}
	stdio.errR = nil
	child := &winTree{
		pid:     int(pi.ProcessId),
		process: pi.Process,
		thread:  pi.Thread,
		stdinW:  stdio.inW,
		extra:   extra,
		pipeR:   pipeR,
		pipes:   pipes,
		done:    make(chan struct{}),
	}
	stdio.inW = nil
	kept = true
	return child, nil
}

func createPlain(app, cmdLine, dir, env *uint16, flags uint32, stdio *stdioSet, pi *windows.ProcessInformation) error {
	return createAttributed(app, cmdLine, dir, env, flags, stdio, 0, false, pi)
}

func createWithJobList(app, cmdLine, dir, env *uint16, flags uint32, job windows.Handle, stdio *stdioSet, pi *windows.ProcessInformation) error {
	return createAttributed(app, cmdLine, dir, env, flags, stdio, job, true, pi)
}

func createAttributed(app, cmdLine, dir, env *uint16, flags uint32, stdio *stdioSet, job windows.Handle, withJob bool, pi *windows.ProcessInformation) error {
	nAttr := uint32(1)
	if withJob {
		nAttr = 2
	}
	al, err := windows.NewProcThreadAttributeList(nAttr)
	if err != nil {
		return err
	}
	defer al.Delete()
	var jobs []windows.Handle
	if withJob {
		jobs = []windows.Handle{job}
		if err = al.Update(procThreadAttributeJobList, unsafe.Pointer(&jobs[0]), unsafe.Sizeof(jobs[0])); err != nil {
			return err
		}
	}
	handles := stdio.inheritHandles()
	if len(handles) == 0 {
		return errString("no inherited handles")
	}
	err = al.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0]))
	if err != nil {
		return err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = al.List()
	fillStd(&si.StartupInfo, stdio)
	flags |= windows.EXTENDED_STARTUPINFO_PRESENT
	err = windows.CreateProcess(app, cmdLine, nil, nil, true, flags, env, dir, &si.StartupInfo, pi)
	runtime.KeepAlive(jobs)
	runtime.KeepAlive(handles)
	runtime.KeepAlive(al)
	return err
}

func fillStd(si *windows.StartupInfo, stdio *stdioSet) {
	si.Flags |= windows.STARTF_USESTDHANDLES
	if stdio.inR != nil {
		si.StdInput = windows.Handle(stdio.inR.Fd())
	}
	if stdio.outW != nil {
		si.StdOutput = windows.Handle(stdio.outW.Fd())
	}
	if stdio.errW != nil {
		si.StdErr = windows.Handle(stdio.errW.Fd())
	}
}

func (s *stdioSet) inheritHandles() []windows.Handle {
	var h []windows.Handle
	if s.inR != nil {
		h = append(h, windows.Handle(s.inR.Fd()))
	}
	if s.outW != nil {
		h = append(h, windows.Handle(s.outW.Fd()))
	}
	if s.errW != nil {
		h = append(h, windows.Handle(s.errW.Fd()))
	}
	return h
}

func setupStdio(opt TreeOptions) (*stdioSet, error) {
	s := &stdioSet{}
	var err error
	s.inR, s.inW, err = inheritablePipe()
	if err != nil {
		return nil, err
	}
	if err = markInherit(s.inW, false); err != nil {
		s.closeAll()
		return nil, err
	}
	s.outR, s.outW, err = childOutput(opt.Stdout)
	if err != nil {
		s.closeAll()
		return nil, err
	}
	s.errR, s.errW, err = childOutput(opt.Stderr)
	if err != nil {
		s.closeAll()
		return nil, err
	}
	return s, nil
}

func childOutput(w io.Writer) (parent, child *os.File, err error) {
	if w == nil {
		child, err = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			return nil, nil, err
		}
		if err = markInherit(child, true); err != nil {
			_ = child.Close()
			return nil, nil, err
		}
		return nil, child, nil
	}
	parent, child, err = inheritablePipe()
	if err != nil {
		return nil, nil, err
	}
	if err = markInherit(parent, false); err != nil {
		_ = parent.Close()
		_ = child.Close()
		return nil, nil, err
	}
	return parent, child, nil
}

func inheritablePipe() (*os.File, *os.File, error) {
	sa := &windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, sa, 0); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(r), "pipe-r"), os.NewFile(uintptr(w), "pipe-w"), nil
}

func markInherit(f *os.File, on bool) error {
	if f == nil {
		return nil
	}
	var flag uint32
	if on {
		flag = windows.HANDLE_FLAG_INHERIT
	}
	return windows.SetHandleInformation(windows.Handle(f.Fd()), windows.HANDLE_FLAG_INHERIT, flag)
}

func createEnvBlock(env []string) ([]uint16, error) {
	var b []uint16
	for _, e := range adapter.MergeCLIEnv(env) {
		if strings.ContainsRune(e, 0) {
			return nil, errString("env contains NUL")
		}
		u, err := windows.UTF16FromString(e)
		if err != nil {
			return nil, err
		}
		b = append(b, u...)
	}
	if len(b) == 0 {
		return []uint16{0, 0}, nil
	}
	b = append(b, 0)
	return b, nil
}

func pump(w io.Writer, f *os.File) {
	_, _ = io.Copy(w, f)
	_ = f.Close()
}

func toolhelpParentIs(pid, parent int) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return false
	}
	for {
		if int(pe.ProcessID) == pid {
			return int(pe.ParentProcessID) == parent
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			return false
		}
	}
}

func (w *winTree) JoinOutputs(limit time.Duration) {
	w.joinOnce.Do(func() { w.joinLimited(limit) })
}

func (w *winTree) NoteRegistered([]ProcIdentity) {}

func (w *winTree) joinLimited(limit time.Duration) {
	if w.pipes == nil {
		return
	}
	cut := drainWithin(limit, w.pipes.Wait, w.closePipeReads)
	if !cut {
		return
	}
	w.mu.Lock()
	w.outputCut = true
	w.mu.Unlock()
}

func (w *winTree) closePipeReads() {
	w.mu.Lock()
	readers := append([]*os.File(nil), w.pipeR...)
	w.mu.Unlock()
	for _, f := range readers {
		if f != nil {
			_ = f.Close()
		}
	}
}
