//go:build windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"golang.org/x/sys/windows"
)

type stdioSet struct {
	inR, inW   *os.File
	outR, outW *os.File
	errR, errW *os.File
}

func (s *stdioSet) closeChildEnds() {
	if s.errW == s.outW {
		s.errW = nil
	}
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

// An explicit child environment must not silently inherit the parent PATH.
func jobSearchPath(name string, env []string) string {
	if filepath.IsAbs(name) {
		return ""
	}
	if env == nil {
		return os.Getenv("PATH")
	}
	return envValue(adapter.MergeCLIEnv(env), "PATH")
}

func createProcess(name string, args []string, opt TreeOptions) (*winTree, error) {
	name, err := resolveJobExecutable(name, jobSearchPath(name, opt.Env))
	if err != nil {
		return nil, err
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
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW |
		windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NEW_PROCESS_GROUP)
	var pi windows.ProcessInformation
	err = createAttributed(app, cmdLine, dir, envPtr, flags, stdio, &pi)
	runtime.KeepAlive(envBuf)
	runtime.KeepAlive(argv)
	if err != nil {
		return nil, err
	}
	stdio.closeChildEnds()
	child := &winTree{
		pid:     int(pi.ProcessId),
		process: pi.Process,
		thread:  pi.Thread,
		stdinW:  stdio.inW,
		pipes:   &sync.WaitGroup{},
		done:    make(chan struct{}),
	}
	child.startPump(opt.Stdout, stdio.outR)
	child.startPump(opt.Stderr, stdio.errR)
	kept = true
	return child, nil
}

func createAttributed(app, cmdLine, dir, env *uint16, flags uint32, stdio *stdioSet, pi *windows.ProcessInformation) error {
	al, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer al.Delete()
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
	if s.errW != nil && s.errW != s.outW {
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
	// Match os/exec's combined output contract with a single kernel pipe.
	if opt.Stdout != nil && reflect.ValueOf(opt.Stdout).Comparable() && opt.Stdout == opt.Stderr {
		s.errW = s.outW
		return s, nil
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

func (w *winTree) startPump(dst io.Writer, f *os.File) {
	if f == nil {
		return
	}
	w.pipeR = append(w.pipeR, f)
	w.pipes.Go(func() {
		defer f.Close()
		if err := copyTreeOutput(dst, f); err != nil {
			w.mu.Lock()
			w.outputCut = true
			w.mu.Unlock()
		}
	})
}

func (w *winTree) JoinOutputs(limit time.Duration) {
	w.joinOnce.Do(func() { w.joinLimited(limit) })
}

func (w *winTree) NoteRegistered([]ProcIdentity) {}

func (w *winTree) joinLimited(limit time.Duration) {
	if len(w.pipeR) == 0 || !drainWithin(limit, w.pipes.Wait, w.closePipeReads) {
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
