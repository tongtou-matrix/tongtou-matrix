package main

import (
	"bytes"
	"fmt"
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
// Stream pause/resume stays on startOwned; native git is the production caller.
func RunManagedCommand(name string, args []string, opt TreeOptions) (string, string, AppJobReport, ConsoleJobReport, error) {
	var stdout, stderr bytes.Buffer
	opt.Stdout = &stdout
	opt.Stderr = &stderr
	tree, err := LaunchManagedTree(name, args, opt)
	if err != nil {
		return stdout.String(), stderr.String(), AppJobReport{}, ConsoleJobReport{}, err
	}
	// A command that exits inside its budget is not signaled. Shutdown still
	// force-reaps anything still alive, inside the same grace.
	if tree.rt.WaitFor(tree.grace) != nil {
		tree.grace = time.Millisecond
	}
	app, con := tree.Shutdown()
	out, errOut := stdout.String(), stderr.String()
	if exitErr := tree.ExitError(); exitErr != nil {
		return out, errOut, app, con, exitErr
	}
	if !app.ZeroOrphansInScope {
		return out, errOut, app, con, errString("in-scope processes remain")
	}
	return out, errOut, app, con, nil
}
