package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
)

type cliInputPlan struct {
	stdin  []byte
	file   string
	finish func() error
}

// The cap is per original item. A handoff may combine several legal fields
// with role, history and workspace instructions into one larger invocation.
func prepareCLIInput(cli adapter.CLIExecutable, spec seatExecSpec) (cliInputPlan, error) {
	var plan cliInputPlan
	prompt := buildCLIFullPrompt(spec)
	if !utf8.ValidString(prompt) || strings.ContainsRune(prompt, 0) || strings.HasPrefix(prompt, "\ufeff") {
		return plan, evidenceGapErr("invalid CLI input")
	}
	// The application's peer usage syntax (e.g. [--delegate-write]) is
	// not JSON. Exclude only this exact generated suffix from the structured
	// content scan, never the original message or any history field.
	checked := prompt
	if spec.rootBridge != nil {
		usage := cliPeerMeshLine("", shellSingleQuote(selfBinaryPath()), spec.DirectChat)
		spec.MeshLine = strings.TrimSuffix(spec.MeshLine, usage)
		checked = buildCLIFullPrompt(spec)
	}
	if verifyBytesWithRedactFinal([]byte(checked)) != nil {
		return plan, evidenceGapErr("unverified CLI input")
	}
	switch cli.Name {
	case "grok":
		// Bare -p reads stdin from Grok Build 1.0.91. Older or unversioned
		// installations must use the native prompt file, never a textual pointer.
		if !semver3Re.MatchString(cli.Version) || compareSemVer3(cli.Version, "1.0.91") < 0 {
			path, finish, err := stageCLIFile(spec, prompt)
			return cliInputPlan{file: path, finish: finish}, err
		}
	case "agy":
		// One user event, one turn. Only the NDJSON delimiter is LF.
		frame, err := json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": prompt}})
		if err != nil {
			return plan, err
		}
		return cliInputPlan{stdin: append(frame, '\n')}, nil
	case "claude", "codex", "gemini", "qwen":
	case "kimi":
		return plan, evidenceGapErr("kimi stdin print mode would auto-approve tools")
	default:
		return plan, evidenceGapErr("no verified CLI input transport")
	}
	plan.stdin = []byte(prompt)
	return plan, nil
}

// Settle before the dispatcher records success. A deferred call covers a
// rejected or duplicate dispatch where the guarded callback was never run.
func (p *cliInputPlan) settle(err error) error {
	if p.finish == nil {
		return err
	}
	finish := p.finish
	p.finish = nil
	return errors.Join(err, finish())
}

func (p cliInputPlan) command(ctx context.Context, cli adapter.CLIExecutable, args, env []string, dir string) *exec.Cmd {
	cmd := cli.CommandContext(ctx, args...)
	cmd.Dir = dir
	cmd.Env = adapter.MergeCLIEnv(env)
	if p.stdin != nil {
		cmd.Stdin = adapter.CLIInput(p.stdin)
	}
	return cmd
}
