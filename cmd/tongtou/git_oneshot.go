package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
)

const gitMaintOff = "maintenance.auto=false"

// All production Git subprocesses use this path. Evidence streams directly
// into a hash, while ordinary callers keep the existing bounded output.
func gitOneShot(ctx context.Context, dir string, extraC []string, args ...string) ([]byte, error) {
	var out hunkGitOutput
	if err := gitOneShotTo(ctx, dir, &out, nil, extraC, args...); err != nil {
		return nil, err
	}
	return out.buffer.Bytes(), nil
}

func gitOptions(extraC []string, args []string) ([]string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || args[0] == "stash" || args[0] == "clean" || args[0] == "reset" {
		return nil, errors.New("git_command_forbidden")
	}
	if args[0] == "config" && !slices.Equal(args[1:], []string{"--local", "--get-all", "remote.origin.url"}) && !slices.Equal(args[1:], []string{"--name-only", "--list", "-z"}) {
		return nil, errors.New("git_config_forbidden")
	}
	opts := []string{"--literal-pathspecs", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", gitMaintOff}
	// The PR driver probe builds its own validated attribute pathspecs.
	if len(args) > 5 && slices.Equal(args[:5], []string{"ls-files", "--cached", "--with-tree=HEAD", "-z", "--"}) {
		opts = opts[1:]
	}
	for _, v := range extraC {
		switch v {
		case "core.hooksPath=" + os.DevNull, "branch.autoSetupMerge=false", "protocol.allow=never", "submodule.recurse=false", "diff.suppressBlankEmpty=false":
			if !slices.Contains(opts, v) {
				opts = append(opts, "-c", v)
				continue
			}
		}
		return nil, errors.New("git_config_key_forbidden")
	}
	return opts, nil
}

func gitOneShotTo(ctx context.Context, dir string, out io.Writer, pin *wtPin, extraC []string, args ...string) error {
	opts, err := gitOptions(extraC, args)
	if err != nil {
		return err
	}
	mutation := args[0] == "update-ref" || args[0] == "worktree" && !slices.Equal(args, []string{"worktree", "list", "--porcelain", "-z"})
	if mutation && (pin == nil || dir != pin.main.Path) {
		return errWTChanged
	}
	if dir == "" {
		return errors.New("git_directory_unavailable")
	}
	dir, err = packAbsolute(dir)
	if err != nil || !realWorktreeDir(dir) {
		if mutation {
			return errWTChanged
		}
		return errors.New("git_directory_unavailable")
	}
	cmd := exec.CommandContext(ctx, "git", append(opts, args...)...)
	cmd.Dir, cmd.Stdout = dir, out
	cmd.Env = append(testCommandEnv(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=")
	configureSubprocessGroup(cmd)
	if mutation && !pin.mutationOK(cmd.Dir, args) {
		return errWTChanged
	}
	return cmd.Run()
}

func worktreeGitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitOneShot(ctx, dir, worktreeOptions(), args...)
}

func (p *wtPin) runMutation(ctx context.Context, args ...string) error {
	return gitOneShotTo(ctx, p.main.Path, io.Discard, p, worktreeOptions(), args...)
}

func worktreeOptions() []string {
	return []string{"core.hooksPath=" + os.DevNull, "branch.autoSetupMerge=false", "protocol.allow=never", "submodule.recurse=false"}
}
