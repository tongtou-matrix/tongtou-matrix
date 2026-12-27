package main

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// The server process and tmux's immutable session ID identify a creation
// even before @tongtou_instance is installed. Never clean up by name alone.
const trioCreationFormat = "#{pid}|#{session_id}|#{session_name}"

var trioCreationPattern = regexp.MustCompile("^[0-9]+[|][$][0-9]+[|][A-Za-z0-9][A-Za-z0-9_-]{1,80}$")

func createTrioSession(bin, session, worktree, token, command string) (string, string, error) {
	if !rollbackSessionRe.MatchString(token) || !rollbackSessionRe.MatchString(session) {
		return "", "", errors.New("invalid trio creation identity")
	}
	args := []string{"new-session", "-d", "-P", "-F", trioCreationFormat + "|#{pane_id}", "-s", session, "-c", worktree}
	if command != "" {
		args = append(args, command)
	}
	out, err := controlOutput(exec.Command(bin, args...), false)
	if err != nil {
		return "", "", fmt.Errorf("tmux new-session failed for %s: %w", session, err)
	}
	parts := strings.Split(strings.TrimSpace(string(out)), "|")
	if len(parts) != 4 || parts[2] != session || !isTmuxPaneID(parts[3]) {
		return "", "", errors.New("tmux did not confirm creation identity")
	}
	creation := strings.Join(parts[:3], "|")
	if !trioCreationPattern.MatchString(creation) {
		return "", "", errors.New("invalid tmux creation identity")
	}
	id := parts[1]
	if err := runTerminalControl(exec.Command(bin, "set-option", "-o", "-t", id, "@tongtou_instance", token)); err != nil {
		return "", "", errors.Join(fmt.Errorf("stamp instance %s: %w", session, err), removeOwnedTrioSession(bin, session, token, creation))
	}
	observation, err := observeTrioSession(bin, session)
	if err == nil && observation != creation+"|"+token {
		err = errors.New("tmux instance stamp did not match creation identity")
	}
	if err != nil {
		return "", "", errors.Join(err, removeOwnedTrioSession(bin, session, token, creation))
	}
	return id, parts[3], nil
}

func ownedSessionID(observation, session, token, creation string) (string, error) {
	parts := strings.Split(strings.TrimSpace(observation), "|")
	if len(parts) != 4 || parts[2] != session || token == "" {
		return "", errors.New("session identity missing")
	}
	got := strings.Join(parts[:3], "|")
	if !trioCreationPattern.MatchString(got) || (creation != "" && got != creation) {
		return "", errors.New("session creation changed")
	}
	// Only the immediate failed-stamp path may observe an absent token.
	if parts[3] != token && !(creation != "" && parts[3] == "") {
		return "", errors.New("instance token mismatch")
	}
	return parts[1], nil
}

func observeTrioSession(bin, session string) (string, error) {
	out, err := controlOutput(exec.Command(bin, "display-message", "-p", "-t", tmuxExactPaneTarget(session), trioCreationFormat+"|#{@tongtou_instance}"), false)
	if err != nil {
		return "", fmt.Errorf("verify identity %s: %w", session, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func removeOwnedTrioSession(bin, session, token, creation string) error {
	observation, err := observeTrioSession(bin, session)
	if err != nil {
		return err
	}
	id, err := ownedSessionID(observation, session, token, creation)
	if err != nil {
		return fmt.Errorf("refuse rollback of %s: %w", session, err)
	}
	if err := runTerminalControl(exec.Command(bin, "kill-session", "-t", id)); err != nil {
		return fmt.Errorf("kill %s: %w", session, err)
	}
	return nil
}
