package main

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"time"
)

type exitStatusError struct {
	code int
}

func (e exitStatusError) Error() string {
	return fmt.Sprintf("exit status %d", e.code)
}

// ExitError is the leader wait result stored before Shutdown closes the process handle.
func (t *ManagedProcessTree) ExitError() error {
	if t == nil || t.rt == nil {
		return nil
	}
	return t.rt.ExitError()
}

// RunManagedCommand launches through LaunchManagedTree and always Shutdowns.
// ExecTimeout bounds the command itself. Grace is only the stop budget and stays intact.
// Stream pause/resume stays on startOwned; native git is the production caller.
func RunManagedCommand(name string, args []string, opt TreeOptions) (string, string, AppJobReport, ConsoleJobReport, error) {
	var stdout, stderr lockedBuffer
	opt.Stdout = &stdout
	opt.Stderr = &stderr
	if opt.Grace <= 0 {
		opt.Grace = directChildShutdown
	}
	budget := opt.ExecTimeout
	if budget <= 0 {
		budget = managedExecTimeout
	}
	tree, err := LaunchManagedTree(name, args, opt)
	if err != nil {
		return "", "", AppJobReport{}, ConsoleJobReport{}, err
	}
	waitErr := tree.rt.WaitFor(budget)
	app, con := tree.Shutdown()
	tree.rt.JoinOutputs(200 * time.Millisecond)
	out, errOut := stdout.String(), stderr.String()
	if waitErr != nil {
		return out, errOut, app, con, errWaitTimeout
	}
	if exitErr := tree.ExitError(); exitErr != nil {
		return out, errOut, app, con, exitErr
	}
	if !app.ZeroOrphansInScope {
		return out, errOut, app, con, errString("in-scope processes remain")
	}
	return out, errOut, app, con, nil
}

// lockedBuffer lets a pump finish writing after JoinOutputs has returned.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// drainWithin bounds an output wait. A stuck destination is not waited out:
// the timer closes readers and returns so the caller can record incomplete output.
func drainWithin(limit time.Duration, wait func(), closeReaders func()) bool {
	if wait == nil {
		return false
	}
	if limit <= 0 {
		limit = 200 * time.Millisecond
	}
	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return false
	case <-timer.C:
		if closeReaders != nil {
			closeReaders()
		}
		return true
	}
}

func managedFailureText(app AppJobReport, con ConsoleJobReport) string {
	var b strings.Builder
	if app.Diagnostic != "" {
		b.WriteString(app.Diagnostic)
		b.WriteByte('\n')
	}
	if con.Diagnostic != "" && con.Diagnostic != app.Diagnostic {
		b.WriteString(con.Diagnostic)
		b.WriteByte('\n')
	}
	for _, row := range reportResiduals(app, con) {
		b.WriteString(row)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func reportResiduals(app AppJobReport, con ConsoleJobReport) []string {
	out := make([]string, 0, len(app.AuditResiduals)+len(con.AuditResiduals))
	for _, row := range app.AuditResiduals {
		out = append(out, row.Kind+":"+row.Detail)
	}
	for _, row := range con.AuditResiduals {
		out = append(out, row.Kind+":"+row.Detail)
	}
	return out
}
