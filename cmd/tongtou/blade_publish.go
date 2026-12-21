package main

import (
	"errors"
	"fmt"
)

func publishBladeToBus(stateDir, busSID, taskID, mode, cliName, channel, modelSlug, targetSHA16, artifactSHA16, verdict string, blockers int, hasBlockers, coverageFull, targetBound, targetRedactedAltered bool, evasions []string, finalText string, effort effortReceipt) (string, error) {
	busPath, err := resolveBusFile(stateDir, busSID)
	if err != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", err)
	}
	bRec := busRecord{TaskID: taskID, SHA16: artifactSHA16, Provider: "anthropic"}
	prefix, kind := "artifact_sha256_16="+artifactSHA16+" ", "critique"
	if mode == "plan" {
		kind = "proposal"
	} else if targetBound && targetSHA16 != "" && coverageFull && verdict == "ACCEPT" && hasBlockers && blockers == 0 && len(evasions) == 0 {
		zero := 0
		kind, bRec.Verdict, bRec.Blockers, bRec.SHA16 = "vote", "ACCEPT", &zero, targetSHA16
		prefix = fmt.Sprintf("sha256_16=%s artifact_sha256_16=%s ", targetSHA16, artifactSHA16)
	} else if targetBound && targetSHA16 != "" && verdict == "CONTEST" {
		kind, bRec.Verdict, bRec.SHA16 = "vote", "CONTEST", targetSHA16
		if hasBlockers {
			b := blockers
			bRec.Blockers = &b
		}
		prefix = fmt.Sprintf("sha256_16=%s artifact_sha256_16=%s ", targetSHA16, artifactSHA16)
	}
	if targetRedactedAltered {
		prefix = "target content changed under redaction; downgraded to advisory critique. " + prefix
	}
	env, ok := mintBusEnvelope(busSID, "review", "blade", "*", kind, prefix+finalText)
	if !ok {
		return "", errors.New("cannot publish blade result to bus: envelope rejected by pkg/protocol validation")
	}
	bRec.Envelope = env
	// Routing and vote annotations belong in the preview. Bind the raw
	// model output separately, including its exact line endings.
	if len(prefix+finalText) > busSummaryInlineThreshold || env.Summary != prefix+finalText {
		if err := bRec.attachBody(busPath, finalText, busBlobWriteOpts{}); err != nil {
			return "", fmt.Errorf("cannot publish blade result to bus: %w", err)
		}
	}
	if serr := saveBladeSeatReceipt(stateDir, bladeSeatReceipt{
		Session: busSID, Role: "blade", CLI: cliName, Provider: "anthropic",
		effortReceipt: effort, Via: channel, Model: modelSlug, TaskID: taskID,
	}); serr != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", serr)
	}
	if _, err := appendBusRecord(busPath, bRec); err != nil {
		return "", fmt.Errorf("cannot publish blade result to bus: %w", err)
	}
	return kind, nil
}
