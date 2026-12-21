package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

func busReplyTo(rec busRecord) string {
	id, ok := strings.CutPrefix(rec.Envelope.ArtifactRef, "reply_to:")
	if !ok {
		return ""
	}
	return id
}

func runBusSend(rest []string) error {
	fs := flag.NewFlagSet("bus send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir, session := fs.String("state-dir", "", ""), fs.String("session", "", "")
	from, to := fs.String("from", os.Getenv("TONGTOU_SEAT"), ""), fs.String("to", "*", "")
	stage, kind := fs.String("stage", "collab", ""), fs.String("kind", "proposal", "")
	summary, taskID := fs.String("summary", "", ""), fs.String("task-id", "", "")
	body, replyTo := fs.String("body", "", ""), fs.String("reply-to", "", "")
	verdictFlag, blockersFlag := fs.String("verdict", "", ""), fs.Int("blockers", -1, "")
	sha16Flag, providerFlag, asJSON := fs.String("sha16", "", ""), fs.String("provider", "", ""), fs.Bool("json", false, "")
	if fs.Parse(rest) != nil || fs.NArg() != 0 {
		return errors.New(busUsage)
	}
	kindSet, blockersSet, replySet := false, false, false
	fs.Visit(func(f *flag.Flag) {
		kindSet = kindSet || f.Name == "kind"
		replySet = replySet || f.Name == "reply-to"
		blockersSet = blockersSet || f.Name == "blockers"
	})

	fromSeat := strings.TrimSpace(*from)
	verdict, err := normalizeBusVerdict(*verdictFlag)
	if err != nil {
		return err
	}
	sha16, err := normalizeBusSHA16(*sha16Flag)
	if err != nil {
		return err
	}
	if blockersSet && *blockersFlag < 0 {
		return errors.New("--blockers must be >= 0")
	}
	if verdict == "ACCEPT" && !blockersSet {
		return errors.New("ERR_BLOCKERS_REQUIRED: --verdict ACCEPT requires explicit --blockers N")
	}
	var blockersPtr *int
	if blockersSet {
		b := *blockersFlag
		blockersPtr = &b
	}
	if *body != "" && *summary != "" {
		return errors.New("--body conflicts with --summary")
	}
	msgSummary := strings.TrimSpace(*summary + *body)
	if msgSummary == "" && verdict != "" {
		msgSummary = "VERDICT: " + verdict
		if blockersPtr != nil {
			msgSummary += fmt.Sprintf(" BLOCKERS: %d", *blockersPtr)
		}
		if sha16 != "" {
			msgSummary += " sha256_16=" + sha16
		}
	}
	if fromSeat == "" || msgSummary == "" {
		return errors.New(busUsage)
	}
	envKind := strings.TrimSpace(*kind)
	if verdict != "" && !kindSet {
		envKind = "vote"
	}

	busPath, err := resolveBusFile(*dir, *session)
	if err != nil {
		return err
	}
	sid := resolveBusSessionID(*session)
	env, ok := mintBusEnvelope(sid, *stage, fromSeat, normalizeBusRecipient(*to), envKind, msgSummary)
	if !ok {
		return errors.New("envelope rejected by pkg/protocol validation")
	}
	if replySet {
		if len(*replyTo) > 128 || !plainTrioArg.MatchString(*replyTo) {
			return errors.New("invalid --reply-to")
		}
		env.ArtifactRef = "reply_to:" + *replyTo
	}
	prov := strings.ToLower(strings.TrimSpace(*providerFlag))
	if prov == "" {
		prov = inferSeatProvider(*dir, sid, fromSeat, "")
	}
	rec, err := appendBusRecord(busPath, busRecord{
		Envelope: env, TaskID: strings.TrimSpace(*taskID),
		Verdict: verdict, Blockers: blockersPtr, SHA16: sha16, Provider: prov,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(rec)
	}
	extra := ""
	if rec.Verdict != "" {
		extra = " verdict=" + rec.Verdict
		if rec.Blockers != nil {
			extra += fmt.Sprintf(" blockers=%d", *rec.Blockers)
		}
		if rec.SHA16 != "" {
			extra += " sha256_16=" + rec.SHA16
		}
	}
	fmt.Fprintf(os.Stdout, "sent seq=%d id=%s %s -> %s (%s)%s\n", rec.Seq, rec.Envelope.EnvelopeID, rec.Envelope.FromSeat, rec.Envelope.ToSeat, rec.Envelope.Kind, extra)
	return nil
}
