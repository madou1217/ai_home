package networkidentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// New rebased roots carry their own complete archive record in the
// independent witness. Old readers reject the extra fields on canonical
// decoding. The base commitment uses the previous authority tip, never
// the all-zero initial-baseline commitment.
func (h segmentAuthorityHead) basePrevious() string {
	if h.RepackBase != "" {
		return h.RepackFrom
	}
	return strings.Repeat("0", 64)
}
func (h segmentAuthorityHead) repackRecord() (r wire.MetadataArchiveRecord, err error) {
	if h.RepackBase == "" || len(h.RepackBase) > 4096 || !wire.ValidBackupDigest(h.RepackFrom) || h.RepackFrom == strings.Repeat("0", 64) || json.Unmarshal([]byte(h.RepackBase), &r) != nil || !boundedRolloverRecord(r) || r.Revision != h.Revision || r.Digest != h.ArchiveDigest || h.ChainDigest == h.RepackFrom {
		return r, ErrHistorySegments
	}
	canonical, e := json.Marshal(r)
	if e != nil || !bytes.Equal(canonical, []byte(h.RepackBase)) {
		return r, ErrHistorySegments
	}
	return r, nil
}
func newRepackedHead(binding string, prior segmentAuthorityHead, plan wire.HistorySegmentRepackPreview, primary, replica string) (h segmentAuthorityHead, err error) {
	if !plan.ReducesGenerations || plan.AdmissionAuthorized || plan.PreviousDigest != prior.target().Digest || plan.PreviousRevision != prior.target().Revision || len(plan.Packs) == 0 || len(plan.Packs) >= plan.PreviousGenerations {
		return h, ErrHistorySegments
	}
	var counts [5]int64
	previous := prior.target().Digest
	for i, p := range plan.Packs {
		r := p.Manifest.Source
		if !boundedRolloverRecord(r) || r.CheckpointDigest != plan.CheckpointDigest || r.Revision < p.LastRevision || !wire.ValidBackupDigest(p.DeltaDigest) || !wire.ValidBackupDigest(p.RowsDigest) {
			return h, ErrHistorySegments
		}
		header, e := repackHeader(binding, r.Revision, r.CheckpointDigest)
		if e != nil {
			return h, e
		}
		raw, e := encodeSegmentManifest(p.Manifest)
		if e != nil {
			return h, e
		}
		sum := sha256.Sum256(raw)
		g := wire.HistorySegmentGeneration{Source: r, ManifestDigest: hex.EncodeToString(sum[:]), PreviousDigest: previous, DeltaCounts: r.Counts, DeltaBytes: r.Bytes - int64(len(header)), DeltaDigest: p.DeltaDigest}
		g.Digest, e = segmentAppendCommitment(binding, g)
		if e != nil {
			return h, e
		}
		if i == 0 {
			base, e := json.Marshal(r)
			if e != nil {
				return h, e
			}
			h = segmentAuthorityHead{Revision: r.Revision, ArchiveDigest: r.Digest, ChainDigest: g.Digest, OldDirectory: prior.Primary, OldReplica: prior.Replica, Primary: primary, Replica: replica, RepackBase: string(base), RepackFrom: previous}
			if !h.valid() {
				return h, ErrHistorySegments
			}
		} else {
			h, e = h.extend(g)
			if e != nil {
				return h, e
			}
		}
		previous = g.Digest
		for j, n := range r.Counts {
			counts[j] += n
		}
	}
	if counts != plan.Counts || h.target().Revision <= prior.target().Revision || !h.valid() {
		return h, ErrHistorySegments
	}
	raw, e := json.Marshal(h)
	if e != nil || len(raw) > 32768 {
		return h, ErrHistorySegments
	}
	return h, nil
}

// A clean witness and ordinary append/recover must not consume this
// auxiliary marker. The actual repack transition also carries the old
// recognized authority marker so predecessor binaries cannot recover it.
func rejectRepackMarker(ctx context.Context, q schemaFenceQueryer) error {
	var n int
	if e := q.QueryRowContext(ctx, "SELECT count(*) FROM main.sqlite_schema WHERE lower(name)='witness_segment_repack_prior'").Scan(&n); e != nil || n != 0 {
		return ErrHistorySegments
	}
	return nil
}
