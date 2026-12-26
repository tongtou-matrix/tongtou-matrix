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

func allowedGitCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "version":
		return len(args) == 1
	case "rev-parse", "status", "ls-files", "ls-tree", "check-attr", "merge-base":
		return true
	case "cat-file":
		return len(args) == 3 && args[1] == "blob" && wtOID.MatchString(args[2])
	case "symbolic-ref":
		return slices.Equal(args[1:], []string{"-q", "HEAD"})
	case "rm":
		return len(args) == 4 && args[1] == "-f" && args[2] == "--" && args[3] != "" && !strings.HasPrefix(args[3], "-")
	case "checkout":
		return len(args) == 4 && args[1] == "HEAD" && args[2] == "--" && args[3] != "" && !strings.HasPrefix(args[3], "-")
	case "config":
		return slices.Equal(args[1:], []string{"--local", "--get-all", "remote.origin.url"}) ||
			slices.Equal(args[1:], []string{"--name-only", "--list", "-z"})
	case "worktree", "update-ref":
		// Except for the exact list query, mutationOK must also validate the full argv and pin.
		return true
	case "diff", "show", "log":
		for _, arg := range args[1:] {
			switch arg {
			case "--":
				return true
			case "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--inter-hunk-context=0",
				"-U3", "--cached", "--numstat", "-z", "--binary", "-p", "-1":
			default:
				if strings.HasPrefix(arg, "-") {
					return false
				}
			}
		}
		return true
	}
	return false
}

// Return the complete argv so diff protections always precede revisions and paths.
func gitOptions(extraC []string, args []string) ([]string, error) {
	if !allowedGitCommand(args) {
		return nil, errors.New("git_command_forbidden")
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
	opts = append(opts, args[0])
	switch args[0] {
	case "diff", "show", "log":
		opts = append(opts, "--no-ext-diff", "--no-textconv")
	}
	return append(opts, args[1:]...), nil
}

type gitResolvedKey struct{}
type gitEnvKey struct{}

// Read-only version probe. It takes no repository lock and no caller argv.
// The env value is always installed so the probe cannot fall back to the parent PATH.
func gitVersionOneShot(ctx context.Context, env []string) (string, string, bool, error) {
	holder := new(string)
	ctx = context.WithValue(ctx, gitResolvedKey{}, holder)
	ctx = context.WithValue(ctx, gitEnvKey{}, append([]string(nil), env...))
	out := &limitedOutputWriter{max: 64 << 10}
	err := gitOneShotTo(ctx, "", out, nil, nil, "version")
	return *holder, out.buf.String(), out.truncated, err
}

func gitOneShotTo(ctx context.Context, dir string, out io.Writer, pin *wtPin, extraC []string, args ...string) error {
	opts, err := gitOptions(extraC, args)
	if err != nil {
		return err
	}
	desktopEnv, desktopVersion := desktopGitVersionEnv(ctx, args)
	var mutation bool
	if !(desktopVersion && dir == "") {
		mutation = args[0] == "update-ref" || args[0] == "worktree" && !slices.Equal(args, []string{"worktree", "list", "--porcelain", "-z"})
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
	}
	name := "git"
	bin := name
	if desktopVersion {
		resolved, rerr := ResolveDesktopSubprocessBinary(name, envValue(desktopEnv, "PATH"))
		if rerr != nil {
			return rerr
		}
		bin = resolved
	}
	cmd := exec.CommandContext(ctx, bin, opts...)
	if holder, ok := ctx.Value(gitResolvedKey{}).(*string); ok && holder != nil {
		*holder = cmd.Path
	}
	if !(desktopVersion && dir == "") {
		cmd.Dir = dir
	}
	cmd.Stdout = out
	if desktopVersion {
		cmd.Env = append([]string(nil), desktopEnv...)
	} else {
		cmd.Env = append(testCommandEnv(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=")
	}
	if !mutation {
		return runOwned(ctx, cmd, "")
	}
	group, err := startChecked(ctx, cmd, "", func() error {
		if !pin.mutationOK(cmd.Dir, args) {
			return errWTChanged
		}
		return nil
	})
	if err != nil {
		return err
	}
	err, _ = group.wait(ctx, cmd)
	return err
}

func desktopGitVersionEnv(ctx context.Context, args []string) ([]string, bool) {
	custom, ok := ctx.Value(gitEnvKey{}).([]string)
	if !ok || len(args) != 1 || args[0] != "version" {
		return nil, false
	}
	return custom, true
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
