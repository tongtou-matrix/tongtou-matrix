package transcript

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type diskRecord struct {
	SessionID     string `json:"session_id"`
	Seq           uint64 `json:"seq"`
	CreatedAtUnix int64  `json:"created_at_unix"`
	Mode          Mode   `json:"mode"`
	Preview       string `json:"preview"`
	Incomplete    bool   `json:"incomplete"`
	Encrypted     bool   `json:"encrypted"`
	Payload       string `json:"payload"`
}

func parseDisk(data []byte) ([]diskRecord, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, ErrCorruptTranscriptRecord
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	result := make([]diskRecord, 0, len(lines))
	for i, line := range lines {
		var rec diskRecord
		if json.Unmarshal([]byte(line), &rec) != nil || !validID(rec.SessionID) || rec.Seq != uint64(i+1) || rec.CreatedAtUnix <= 0 || !validMode(rec.Mode) || rec.Payload == "" {
			return nil, ErrCorruptTranscriptRecord
		}
		result = append(result, rec)
	}
	return result, nil
}

func nextRecordTime(all []diskRecord) int64 {
	now := time.Now().Unix()
	if len(all) > 0 && now < all[len(all)-1].CreatedAtUnix {
		return all[len(all)-1].CreatedAtUnix
	}
	return now
}

func sortRecentEntries(entries []EntrySummary) {
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.CreatedAtUnix != b.CreatedAtUnix {
			return a.CreatedAtUnix < b.CreatedAtUnix
		}
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		return a.SessionID < b.SessionID
	})
}

func (s *Store) decode(rec diskRecord) (Record, error) {
	if rec.Encrypted != s.opts.Cipher.Encrypted() {
		return Record{}, ErrCipherAuthFailed
	}
	b, err := base64.StdEncoding.DecodeString(rec.Payload)
	if err != nil {
		return Record{}, ErrCorruptTranscriptRecord
	}
	b, err = s.opts.Cipher.Decrypt(rec.SessionID, rec.Seq, b)
	if err != nil {
		return Record{}, err
	}
	var plain Record
	if json.Unmarshal(b, &plain) != nil || plain.SessionID != rec.SessionID || plain.Seq != rec.Seq || plain.CreatedAtUnix != rec.CreatedAtUnix || plain.Mode != rec.Mode || plain.Incomplete != rec.Incomplete || plain.Encrypted != rec.Encrypted || (!rec.Encrypted && plain.Preview != rec.Preview) || (rec.Encrypted && rec.Preview != "") {
		return Record{}, ErrCorruptTranscriptRecord
	}
	if err = redact.VerifyCleanFinalBytes(b); err != nil {
		cleanBytes, rerr := redact.RedactFinalBytes(b)
		if rerr != nil {
			return Record{}, rerr
		}
		if rerr = redact.VerifyCleanFinalBytes(cleanBytes); rerr != nil {
			return Record{}, rerr
		}
		if json.Unmarshal(cleanBytes, &plain) != nil {
			return Record{}, redact.ErrRedactionFailed
		}
	}
	return plain, nil
}

func (s *Store) Show(session string) ([]Record, error) {
	rows, _, _, err := s.readSessions(session, false)
	return rows, err
}

func (s *Store) readSessions(session string, quarantineUnredactable bool) ([]Record, int64, int, error) {
	if session != "" && !validID(session) {
		return nil, 0, 0, fmt.Errorf("invalid session ID")
	}
	fd, err := s.openDir(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, 0, nil
	}
	if err != nil {
		return nil, 0, 0, err
	}
	defer closeDir(fd)
	if _, err = s.readConfig(fd); err != nil {
		return nil, 0, 0, err
	}
	sessions, err := openChildDir(fd, "sessions", false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, 0, nil
	}
	if err != nil {
		return nil, 0, 0, err
	}
	defer closeDir(sessions)
	names, err := listNamesAt(sessions)
	if err != nil {
		return nil, 0, 0, err
	}
	sort.Strings(names)
	var result []Record
	var total int64
	var quarantined int
	for _, name := range names {
		if !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		id := strings.TrimSuffix(name, ".ndjson")
		if !validID(id) {
			return nil, 0, 0, ErrCorruptTranscriptRecord
		}
		if session != "" && session != id {
			continue
		}
		data, err := readAt(sessions, name)
		if err != nil {
			return nil, 0, 0, err
		}
		total += int64(len(data))
		disk, err := parseDisk(data)
		if err != nil {
			return nil, 0, 0, err
		}
		for _, d := range disk {
			if d.SessionID != id {
				return nil, 0, 0, ErrCorruptTranscriptRecord
			}
			r, err := s.decode(d)
			if err != nil {
				if quarantineUnredactable && errors.Is(err, redact.ErrRedactionFailed) {
					quarantined++
					continue
				}
				return nil, 0, 0, err
			}
			result = append(result, r)
		}
	}
	return result, total, quarantined, nil
}
