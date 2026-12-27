package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"path/filepath"
	"slices"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// Keep the generic bus reader and status previews from exposing a blind
// submission. Authenticate the route and sequence as well as the exact text.
// As with transcripts, the local account and private state root are trusted.
func (p *peerRound) ledger() (string, *transcript.AEADCipher, error) {
	root := p.app.b02Dir()
	dir := filepath.Join(root, "bus")
	if root == "" || checkPrivateDirectory(root, false) != nil || privateDirectory(dir) != nil {
		return "", nil, errState
	}
	key, err := stateKey(root)
	if err != nil {
		return "", nil, err
	}
	defer clear(key)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("tongtou.peer.v1:" + p.session))
	sub := mac.Sum(nil)
	defer clear(sub)
	c, err := transcript.NewAEADCipher(sub)
	return filepath.Join(dir, p.session+".jsonl"), c, err
}

type peerMessage struct {
	Seq  int    `json:"seq"`
	ID   string `json:"id"`
	From string `json:"from"`
	protocol.PeerSend
}

type peerPage struct {
	Messages []peerMessage `json:"messages"`
	Cursor   int           `json:"cursor"`
	More     bool          `json:"more"`
}

func peerAAD(env protocol.Envelope) string {
	raw, _ := json.Marshal(env)
	return digestHex(raw)
}

// Account for MCP's second layer of JSON escaping before accepting a send.
// Leave room for the RPC id, content wrapper, and page metadata.
func peerMessageSize(m peerMessage) int {
	raw, _ := json.Marshal(m)
	quoted, _ := json.Marshal(string(raw))
	return len(quoted)
}

const peerPageBudget = ipc.MaxMCPFrameBytes - 4096

// Reserve a disjoint range for opaque blind cursors, also on 32-bit builds.
const blindCursorBase = 1 << 30

func (b *peerBinding) appendPeer(ctx context.Context, in protocol.PeerSend) (any, error) {
	p := b.round
	env, ok := mintBusEnvelope(p.session, b.instance, b.seat, in.To, in.Kind, "sealed peer message")
	env.DataClass = in.DataClass
	env.ArtifactSHA256 = ""
	if !ok || env.Validate() != nil {
		return nil, ipc.ErrInvalidParams
	}
	path, c, err := p.ledger()
	if err != nil {
		return nil, err
	}
	unlock, err := acquireBusLock(path)
	if err != nil {
		return nil, err
	}
	defer unlock()
	records, seq, err := readBusRecordsStrict(path, "", 0)
	if err != nil || len(records) != seq || seq >= blindCursorBase-1 {
		return nil, errPeerBinding
	}
	msg := peerMessage{seq + 1, env.EnvelopeID, b.seat, in}
	if peerMessageSize(msg) > peerPageBudget {
		return nil, ipc.ErrFrameTooLarge
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	ciphertext, err := c.Encrypt(peerAAD(env), uint64(msg.Seq), raw)
	if err != nil {
		return nil, err
	}
	p.app.studio.mu.RLock()
	defer p.app.studio.mu.RUnlock()
	if err = b.checkLocked(ctx); err != nil {
		return nil, err
	}
	rec, err := appendBusRecordLocked(path, seq, busRecord{TaskID: p.task, Envelope: env, PeerCiphertext: ciphertext})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": env.EnvelopeID, "seq": rec.Seq}, nil
}

func (b *peerBinding) decodePeer(c *transcript.AEADCipher, r busRecord) (peerMessage, error) {
	env := r.Envelope
	var out peerMessage
	if env.Validate() != nil || r.TaskID != b.round.task || env.TaskID != b.round.session ||
		!slices.Contains(b.round.roles, env.FromSeat) {
		return out, errPeerBinding
	}
	raw, err := c.Decrypt(peerAAD(env), uint64(r.Seq), r.PeerCiphertext)
	if err != nil {
		return out, err
	}
	var in protocol.PeerSend
	if json.Unmarshal(raw, &in) != nil || in.Validate() != nil || in.Kind != env.Kind ||
		in.To != env.ToSeat || in.DataClass != env.DataClass {
		return out, errPeerBinding
	}
	return peerMessage{r.Seq, env.EnvelopeID, env.FromSeat, in}, nil
}

func (b *peerBinding) readPeer(ctx context.Context, after int) (peerPage, error) {
	page := peerPage{Messages: []peerMessage{}, Cursor: after}
	path, c, err := b.round.ledger()
	if err != nil {
		return page, err
	}
	records, _, err := readBusLedger(path, b.seat, after)
	if err != nil {
		return page, err
	}
	used := 0
	for _, r := range records {
		if err = b.Check(ctx); err != nil {
			return peerPage{}, err
		}
		// The coordinator supplies its brief directly in the trusted prompt.
		// No seat (including lead) becomes coordinator by sending kind=brief.
		if !b.round.unsealed && r.Envelope.FromSeat != b.seat {
			continue
		}
		msg, err := b.decodePeer(c, r)
		if err != nil {
			return peerPage{}, err
		}
		used += peerMessageSize(msg)
		if used > peerPageBudget {
			page.More = true
			break
		}
		page.Messages = append(page.Messages, msg)
		page.Cursor = r.Seq
	}
	if !b.round.unsealed && page.Cursor > 0 && page.Cursor < blindCursorBase {
		page.Cursor += blindCursorBase
	}
	return page, nil
}
