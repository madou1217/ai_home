package journal

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Compressed values start with a non-JSON byte, versioned magic, original
// length and digest. Exact original JSON bytes are restored on every read.
// The scope format becomes v2 in the same transaction as the first change;
// older writers refuse that scope. Uncertain outcomes are never compressed.
var compressedMagic = []byte{0, 'A', 'I', 'H', 'Z', 1}

const compressedHeader = 6 + 4 + 32

func decodeValue(raw []byte, limit int) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty journal value")
	}
	if raw[0] != 0 {
		if len(raw) > limit || !json.Valid(raw) {
			return nil, errors.New("invalid journal JSON")
		}
		return raw, nil
	}
	if len(raw) <= compressedHeader || len(raw) > limit || !bytes.Equal(raw[:6], compressedMagic) {
		return nil, errors.New("invalid compressed journal header")
	}
	n := int(binary.BigEndian.Uint32(raw[6:10]))
	if n < 1 || n > limit {
		return nil, errors.New("compressed journal size out of bounds")
	}
	source := bytes.NewReader(raw[compressedHeader:])
	z, err := zlib.NewReader(source)
	if err != nil {
		return nil, err
	}
	out, e := io.ReadAll(io.LimitReader(z, int64(n)+1))
	if err = errors.Join(e, z.Close()); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(out)
	if len(out) != n || source.Len() != 0 || !bytes.Equal(sum[:], raw[10:42]) || !json.Valid(out) {
		return nil, errors.New("compressed journal integrity mismatch")
	}
	return out, nil
}
func decodeOutcome(out *Outcome) error {
	r, err := decodeValue(out.Result, maxResult)
	if err != nil {
		return err
	}
	e, err := decodeValue(out.Evidence, maxEvidence)
	if err != nil {
		return err
	}
	out.Result, out.Evidence = r, e
	return nil
}
func compactValue(raw []byte, limit int) ([]byte, bool, error) {
	if _, err := decodeValue(raw, limit); err != nil {
		return nil, false, err
	}
	if raw[0] == 0 || len(raw) < 128 {
		return raw, false, nil
	}
	var b bytes.Buffer
	b.Write(compressedMagic)
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(raw)))
	b.Write(n[:])
	sum := sha256.Sum256(raw)
	b.Write(sum[:])
	z, err := zlib.NewWriterLevel(&b, zlib.BestCompression)
	if err != nil {
		return nil, false, err
	}
	if _, err = z.Write(raw); err != nil {
		z.Close()
		return nil, false, err
	}
	if err = z.Close(); err != nil {
		return nil, false, err
	}
	if b.Len()+32 >= len(raw) {
		return raw, false, nil
	}
	candidate := b.Bytes()
	restored, err := decodeValue(candidate, limit)
	if err != nil || !bytes.Equal(restored, raw) {
		return nil, false, errors.New("journal compression roundtrip mismatch")
	}
	return candidate, true, nil
}

type CompactRequest struct {
	BeforeNS int64
	After    string
	Limit    int
	Note     string
}
type CompactResult struct {
	BatchID    string `json:"batchId"`
	Scanned    int    `json:"scanned"`
	Compressed int    `json:"compressed"`
	SavedBytes int64  `json:"savedBytes"`
	NextAfter  string `json:"nextAfter,omitempty"`
	More       bool   `json:"more"`
}
type StorageStats struct {
	Operations         int64 `json:"operations"`
	Terminal           int64 `json:"terminal"`
	Uncertain          int64 `json:"uncertain"`
	CompressedValues   int64 `json:"compressedValues"`
	StoredPayloadBytes int64 `json:"storedPayloadBytes"`
	PageSize           int64 `json:"pageSize"`
	Pages              int64 `json:"pages"`
	FreePages          int64 `json:"freePages"`
}

func (j *Journal) StorageStats(ctx context.Context) (StorageStats, error) {
	var s StorageStats
	err := j.db.QueryRowContext(ctx, "SELECT count(*),COALESCE(sum(state IN ('committed','rejected')),0),COALESCE(sum(state IN ('intent','ambiguous')),0),COALESCE(sum(substr(result,1,1)=X'00'),0),COALESCE(sum(length(result)),0) FROM operations").Scan(&s.Operations, &s.Terminal, &s.Uncertain, &s.CompressedValues, &s.StoredPayloadBytes)
	if err != nil {
		return s, err
	}
	var n, b int64
	if err = j.db.QueryRowContext(ctx, "SELECT COALESCE(sum(substr(evidence,1,1)=X'00'),0),COALESCE(sum(length(evidence)),0) FROM operation_evidence").Scan(&n, &b); err != nil {
		return s, err
	}
	s.CompressedValues += n
	s.StoredPayloadBytes += b
	for _, v := range []struct {
		sql    string
		target *int64
	}{{"PRAGMA page_size", &s.PageSize}, {"PRAGMA page_count", &s.Pages}, {"PRAGMA freelist_count", &s.FreePages}} {
		if err = j.db.QueryRowContext(ctx, v.sql).Scan(v.target); err != nil {
			return s, err
		}
	}
	return s, nil
}

// CompactTerminal runs one bounded offline batch under the authority lease.
// Keep every UUID, fingerprint, original state, original result and evidence.
// Never remove or compress unresolved history, reconciliation or phase rows.
func (j *Journal) CompactTerminal(ctx context.Context, r CompactRequest) (CompactResult, error) {
	var out CompactResult
	r.Note = strings.TrimSpace(r.Note)
	if r.BeforeNS <= 0 || r.BeforeNS > time.Now().UnixNano() || r.Limit < 1 || r.Limit > 256 || r.Note == "" || len(r.Note) > 1024 || strings.ContainsRune(r.Note, 0) {
		return out, errors.New("invalid journal compaction request")
	}
	if r.After != "" {
		u, e := uuid.Parse(r.After)
		if e != nil || u == uuid.Nil || u.String() != r.After {
			return out, errors.New("invalid compaction cursor")
		}
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT o.id,o.result,e.evidence FROM operations o JOIN operation_evidence e ON e.id=o.id WHERE o.state IN ('committed','rejected') AND o.updated_ns<=? AND o.id>? ORDER BY o.id LIMIT ?", r.BeforeNS, r.After, r.Limit+1)
	if err != nil {
		return out, err
	}
	type record struct {
		id               string
		result, evidence []byte
	}
	list := make([]record, 0, r.Limit)
	for rows.Next() {
		var v record
		if err = rows.Scan(&v.id, &v.result, &v.evidence); err != nil {
			rows.Close()
			return out, err
		}
		if len(list) == r.Limit {
			out.More = true
			break
		}
		list = append(list, v)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	for _, v := range list {
		if err = ctx.Err(); err != nil {
			return CompactResult{}, err
		}
		out.Scanned++
		out.NextAfter = v.id
		result, rc, e := compactValue(v.result, maxResult)
		if e != nil {
			return CompactResult{}, e
		}
		evidence, ec, e := compactValue(v.evidence, maxEvidence)
		if e != nil {
			return CompactResult{}, e
		}
		if !rc && !ec {
			continue
		}
		if rc {
			if _, err = tx.ExecContext(ctx, "UPDATE operations SET result=? WHERE id=? AND state IN ('committed','rejected')", result, v.id); err != nil {
				return CompactResult{}, err
			}
		}
		if ec {
			if _, err = tx.ExecContext(ctx, "UPDATE operation_evidence SET evidence=? WHERE id=?", evidence, v.id); err != nil {
				return CompactResult{}, err
			}
		}
		out.Compressed++
		out.SavedBytes += int64(len(v.result) + len(v.evidence) - len(result) - len(evidence))
	}
	if out.Compressed > 0 {
		if _, err = tx.ExecContext(ctx, "UPDATE journal_scope SET version=2 WHERE singleton=1 AND version=1"); err != nil {
			return CompactResult{}, err
		}
	}
	out.BatchID = uuid.NewString()
	if _, err = tx.ExecContext(ctx, "INSERT INTO journal_compaction(id,cutoff_ns,after_id,next_after,scanned,compressed,saved_bytes,note,recorded_ns) VALUES(?,?,?,?,?,?,?,?,?)", out.BatchID, r.BeforeNS, r.After, out.NextAfter, out.Scanned, out.Compressed, out.SavedBytes, r.Note, time.Now().UnixNano()); err != nil {
		return CompactResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return CompactResult{}, err
	}
	return out, nil
}

// ReclaimSpace is separate from logical compaction. SQLite VACUUM rewrites
// the database in place transactionally, requiring temporary disk space.
// The caller must verify the bound database identity afterwards.
func (j *Journal) ReclaimSpace(ctx context.Context) error {
	checkpoint := func() error {
		var busy, log, done int
		if err := j.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &done); err != nil {
			return err
		}
		if busy != 0 || log != done {
			return errors.New("journal checkpoint incomplete")
		}
		return nil
	}
	if err := checkpoint(); err != nil {
		return err
	}
	if _, err := j.db.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	return checkpoint()
}
