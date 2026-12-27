package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type busPayloadMeta struct {
	PayloadBlobRefs      []string
	PayloadSHA256        string
	PayloadBytes         int
	PayloadExpiresAtUnix int64
	IsRedactedDerivative bool
	DerivativeSHA256     string
	FullBody             string
	HasFullBody          bool
	AttachmentStatus     string
}

func (m busPayloadMeta) hasAttachmentMeta() bool {
	return len(m.PayloadBlobRefs) > 0 || m.PayloadSHA256 != "" || m.PayloadBytes > 0 || m.AttachmentStatus != ""
}

type busRecordAlias busRecord

type busRecordWire struct {
	busRecordAlias
	PayloadBlobRefs      []string `json:"payload_blob_refs,omitempty"`
	PayloadSHA256        string   `json:"payload_sha256,omitempty"`
	PayloadBytes         int      `json:"payload_bytes,omitempty"`
	PayloadExpiresAtUnix int64    `json:"payload_expires_at_unix,omitempty"`
	IsRedactedDerivative bool     `json:"is_redacted_derivative,omitempty"`
	DerivativeSHA256     string   `json:"derivative_sha256,omitempty"`
	PayloadBody          string   `json:"payload_body,omitempty"`
	AttachmentStatus     string   `json:"attachment_status,omitempty"`
}

// Keep attachments on the record. Re-reading a ledger (even in another
// goroutine) must never invalidate or replace an already verified body.
func (r busRecord) payloadMeta() (busPayloadMeta, bool) {
	return r.payload, r.payload.hasAttachmentMeta()
}

func (r *busRecord) attachBody(path, body string, opts busBlobWriteOpts) error {
	opts.Session, opts.FromSeat, opts.ToSeat = r.Envelope.TaskID, r.Envelope.FromSeat, r.Envelope.ToSeat
	refs, prov, err := storeBusPayloadChunks(stateDirFromBusPath(path), []byte(body), opts)
	if err != nil {
		return err
	}
	r.Envelope.ArtifactSHA256 = prov.EffectiveSHA256()
	r.payload = busPayloadMeta{PayloadBlobRefs: refs, PayloadSHA256: prov.EffectiveSHA256(), PayloadBytes: len(body),
		PayloadExpiresAtUnix: prov.ExpiresAtUnix,
		IsRedactedDerivative: prov.IsRedactedDerivative, DerivativeSHA256: prov.DerivativeSHA256,
		FullBody: body, HasFullBody: true}
	return nil
}

func busRecordBody(rec busRecord) string {
	if m, ok := rec.payloadMeta(); ok {
		if m.AttachmentStatus == "unauthorized" {
			return "ERR_EVIDENCE_GAP: attachment unauthorized for viewer"
		}
		if m.AttachmentStatus == "expired" {
			return "ERR_EVIDENCE_GAP: attachment expired"
		}
		if m.HasFullBody {
			return m.FullBody
		}
	}
	return rec.Envelope.Summary
}

func (r busRecord) MarshalJSON() ([]byte, error) {
	m, ok := r.payloadMeta()
	if !ok {
		return json.Marshal(busRecordAlias(r))
	}
	w := busRecordWire{
		busRecordAlias:       busRecordAlias(r),
		PayloadBlobRefs:      m.PayloadBlobRefs,
		PayloadSHA256:        m.PayloadSHA256,
		PayloadBytes:         m.PayloadBytes,
		PayloadExpiresAtUnix: m.PayloadExpiresAtUnix,
		IsRedactedDerivative: m.IsRedactedDerivative,
		DerivativeSHA256:     m.DerivativeSHA256,
		AttachmentStatus:     m.AttachmentStatus,
	}
	if m.HasFullBody {
		w.PayloadBody = m.FullBody
	}
	return json.Marshal(w)
}

func (r *busRecord) UnmarshalJSON(data []byte) error {
	var w busRecordWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*r = busRecord(w.busRecordAlias)
	m := busPayloadMeta{
		PayloadBlobRefs:      w.PayloadBlobRefs,
		PayloadSHA256:        w.PayloadSHA256,
		PayloadBytes:         w.PayloadBytes,
		PayloadExpiresAtUnix: w.PayloadExpiresAtUnix,
		IsRedactedDerivative: w.IsRedactedDerivative,
		DerivativeSHA256:     w.DerivativeSHA256,
		AttachmentStatus:     w.AttachmentStatus,
	}
	if m.AttachmentStatus == "unauthorized" || m.AttachmentStatus == "expired" {
		r.payload = busPayloadMeta{AttachmentStatus: m.AttachmentStatus}
		return nil
	}
	if m.hasAttachmentMeta() {
		// Never upgrade wire payload_body into verified HasFullBody without viewer seat hydration.
		r.payload = m
	}
	return nil
}

func marshalBusRecordDisk(rec busRecord) ([]byte, error) {
	m, ok := rec.payloadMeta()
	if !ok {
		return json.Marshal(busRecordAlias(rec))
	}
	return json.Marshal(busRecordWire{
		busRecordAlias:       busRecordAlias(rec),
		PayloadBlobRefs:      m.PayloadBlobRefs,
		PayloadSHA256:        m.PayloadSHA256,
		PayloadBytes:         m.PayloadBytes,
		PayloadExpiresAtUnix: m.PayloadExpiresAtUnix,
		IsRedactedDerivative: m.IsRedactedDerivative,
		DerivativeSHA256:     m.DerivativeSHA256,
	})
}

func stateDirFromBusPath(busPath string) string {
	parent := filepath.Dir(busPath)
	if filepath.Base(parent) == "bus" {
		return filepath.Dir(parent)
	}
	return parent
}

func hydrateBusRecords(busPath string, recs []busRecord, viewerSeat string) error {
	return busChunkStat((*os.Root).Lstat).hydrate(busPath, recs, viewerSeat)
}

func (stat busChunkStat) hydrate(busPath string, recs []busRecord, viewerSeat string) error {
	sdir := stateDirFromBusPath(busPath)
	now := time.Now().UTC()
	session := strings.TrimSuffix(filepath.Base(busPath), ".jsonl")
	next := make([]busPayloadMeta, len(recs))
	degraded := make([]bool, len(recs))
	var firstDegradeErr error
	var firstIntegrityErr error
	readableCount := 0
	for i, rec := range recs {
		next[i] = rec.payload
		m, ok := rec.payloadMeta()
		if !ok {
			readableCount++
			continue
		}
		if m.AttachmentStatus == "unauthorized" || m.AttachmentStatus == "expired" {
			if firstDegradeErr == nil {
				if m.AttachmentStatus == "expired" {
					firstDegradeErr = errBusAttachmentExpired
				} else {
					firstDegradeErr = errBusAttachmentUnauthorized
				}
			}
			next[i] = busPayloadMeta{AttachmentStatus: m.AttachmentStatus}
			degraded[i] = true
			continue
		}
		raw, err := stat.reconstruct(sdir, m.PayloadBlobRefs, m.PayloadSHA256, m.PayloadBytes, viewerSeat, session, now)
		if err != nil {
			expiredAfterGC := errors.Is(err, errBusAttachmentMissing) && m.PayloadExpiresAtUnix > 0 && now.Unix() > m.PayloadExpiresAtUnix
			if errors.Is(err, errBusAttachmentUnauthorized) || errors.Is(err, errBusAttachmentExpired) || expiredAfterGC {
				status := "unauthorized"
				degradeErr := err
				if errors.Is(err, errBusAttachmentExpired) || expiredAfterGC {
					status = "expired"
					degradeErr = errBusAttachmentExpired
				}
				if firstDegradeErr == nil {
					firstDegradeErr = degradeErr
				}
				// Strip attachment refs/digests/sizes and Envelope.ArtifactSHA256 for degraded in-memory views.
				next[i] = busPayloadMeta{AttachmentStatus: status}
				degraded[i] = true
				continue
			}
			if firstIntegrityErr == nil {
				firstIntegrityErr = err
			}
			continue
		}
		// Integrity checks (ledger session/digest consistency) fail closed after seat authorization.
		if session == "" || rec.Envelope.TaskID != session || m.PayloadSHA256 != rec.Envelope.ArtifactSHA256 {
			if firstIntegrityErr == nil {
				firstIntegrityErr = evidenceGapErr("attachment session or digest disagrees with ledger")
			}
			continue
		}
		m.FullBody, m.HasFullBody, m.AttachmentStatus = string(raw), true, ""
		next[i] = m
		readableCount++
	}
	if firstIntegrityErr != nil {
		// Even on mixed-batch integrity/missing failure, strip any unauthorized/expired records before returning error.
		for i := range recs {
			if degraded[i] {
				recs[i].payload = next[i]
				recs[i].Envelope.ArtifactSHA256 = ""
			}
		}
		return firstIntegrityErr
	}
	if firstDegradeErr != nil && readableCount == 0 {
		for i := range recs {
			if degraded[i] {
				recs[i].payload = next[i]
				recs[i].Envelope.ArtifactSHA256 = ""
			}
		}
		return firstDegradeErr
	}
	// Commit staged payload updates atomically only when the batch succeeds.
	for i := range recs {
		recs[i].payload = next[i]
		if degraded[i] {
			recs[i].Envelope.ArtifactSHA256 = ""
		}
	}
	return nil
}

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
	ticketFlags := registerBusTicketFlags(fs)
	authorAdopt := fs.Bool("author-adopt", false, "")
	redactFlag := fs.Bool("redact", false, "")
	allowSeatsFlag := fs.String("allow-seats", "", "")
	ttlFlag := fs.Duration("ttl", defaultBusBlobTTL, "")
	chunkSizeFlag := fs.Int("chunk-size", defaultBusChunkBytes, "")
	if fs.Parse(rest) != nil || fs.NArg() != 0 {
		return errors.New(busUsage)
	}
	if err := validateBusChunkSize(*chunkSizeFlag); err != nil {
		return err
	}
	if *ttlFlag < 0 {
		return evidenceGapErr("negative attachment ttl rejected")
	}
	if *ttlFlag < minBusBlobTTL || *ttlFlag > maxBusBlobTTL {
		return evidenceGapErr("attachment ttl must be between 5m and 720h")
	}
	kindSet, blockersSet, replySet, bodySet, summarySet, ttlSet, allowSeatsSet := false, false, false, false, false, false, false
	fs.Visit(func(f *flag.Flag) {
		kindSet = kindSet || f.Name == "kind"
		replySet = replySet || f.Name == "reply-to"
		blockersSet = blockersSet || f.Name == "blockers"
		bodySet = bodySet || f.Name == "body"
		summarySet = summarySet || f.Name == "summary"
		ttlSet = ttlSet || f.Name == "ttl"
		allowSeatsSet = allowSeatsSet || f.Name == "allow-seats"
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
	if (bodySet && summarySet) || (*body != "" && *summary != "") {
		return errors.New("--body conflicts with --summary")
	}
	var rawPayload string
	switch {
	case bodySet:
		rawPayload = *body
	case summarySet:
		rawPayload = *summary
	case verdict != "":
		rawPayload = "VERDICT: " + verdict
		if blockersPtr != nil {
			rawPayload += fmt.Sprintf(" BLOCKERS: %d", *blockersPtr)
		}
		if sha16 != "" {
			rawPayload += " sha256_16=" + sha16
		}
	}
	if fromSeat == "" || strings.TrimSpace(rawPayload) == "" {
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
	toSeat := normalizeBusRecipient(*to)

	effectivePayload := rawPayload
	var prov payloadProvenance
	var origBytes []byte
	if *redactFlag {
		cleanBytes, dprov, derr := deriveRedactedPayload([]byte(rawPayload), nil)
		if derr != nil {
			return derr
		}
		effectivePayload, prov, origBytes = string(cleanBytes), dprov, []byte(rawPayload)
	} else {
		pprov, verr := verifyCleanPrimaryPayload([]byte(rawPayload))
		if verr != nil {
			return verr
		}
		prov = pprov
	}

	allowedSeats := parseSeatCSV(*allowSeatsFlag)
	if allowSeatsSet {
		rawParts := strings.Split(*allowSeatsFlag, ",")
		if len(allowedSeats) == 0 || len(rawParts) == 0 {
			return evidenceGapErr("invalid --allow-seats specification")
		}
		for _, p := range rawParts {
			tok := strings.TrimSpace(p)
			if tok == "" || tok == "*" || strings.EqualFold(tok, "all") {
				return evidenceGapErr("invalid --allow-seats specification")
			}
		}
	}
	summaryInput := effectivePayload
	if len(allowedSeats) > 0 {
		summaryInput = "[restricted attachment; authorized seats only]"
	}
	env, ok := mintBusEnvelope(sid, *stage, fromSeat, toSeat, envKind, summaryInput)
	if !ok {
		return errors.New("envelope rejected by pkg/protocol validation")
	}
	if replySet {
		if len(*replyTo) > 128 || !plainTrioArg.MatchString(*replyTo) {
			return errors.New("invalid --reply-to")
		}
		env.ArtifactRef = "reply_to:" + *replyTo
	}

	needsBlob := len(effectivePayload) > busSummaryInlineThreshold ||
		sanitizeEnvelopeSummary(effectivePayload) != effectivePayload ||
		len(allowedSeats) > 0 || ttlSet || prov.IsRedactedDerivative
	rec := busRecord{Envelope: env, TaskID: strings.TrimSpace(*taskID), Verdict: verdict, Blockers: blockersPtr, SHA16: sha16}
	if ticketFlags.enabled(fs) {
		rec.TaskID = *taskID
		if err := ticketFlags.bindVote(&rec, *authorAdopt); err != nil {
			return err
		}
	}
	if needsBlob {
		if err := rec.attachBody(busPath, effectivePayload, busBlobWriteOpts{AllowedSeats: allowedSeats, ChunkSize: *chunkSizeFlag, TTL: *ttlFlag, Original: origBytes}); err != nil {
			return err
		}
	}
	provName := strings.ToLower(strings.TrimSpace(*providerFlag))
	if provName == "" {
		provName = inferSeatProvider(*dir, sid, fromSeat, "")
	}
	rec.Provider = provName
	rec, err = appendBusRecord(busPath, rec)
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
