package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

// Only cumulative rollover uses this scheduler. Each quota starts with
// the verified predecessor's permanent membership, then counts the actual
// moved rows. Confirmations share the exchange quota and follow its moves.
type rolloverPrincipalGroup struct {
	node  network.NodeID
	count int64
}
type rolloverPrincipalQuota struct {
	counts              map[string]int64
	limit               int64
	groups              []rolloverPrincipalGroup
	candidates, skipped int64
	nextIndex           int
}
type rolloverPrincipalQuery struct {
	column, predicate  string
	limit, activeLimit int64
	args               []any
}

func rolloverPrincipalQueries(at time.Time) [5]rolloverPrincipalQuery {
	return [5]rolloverPrincipalQuery{
		{"d.issuer", dispositionCandidates, dispositionArchivePerIssuer, inboxDispositionsTotal, []any{at.Add(-wire.MaxLifetime).Unix()}},
		{"h.node_id", exchangeArchiveCandidates, exchangeArchivePerPeer, clipboardExchangeHistoryTotal, nil},
		{"h.node_id", confirmedArchiveCandidates, exchangeArchivePerPeer, clipboardExchangeHistoryTotal, nil},
		{"r.sender", receiptArchiveCandidates, receiptArchivePerSender, inboxReceiptsTotal, nil},
		{"r.issuer", outboxArchiveCandidates, outboxArchivePerIssuer, outboxRows, nil},
	}
}

// All SQL fragments come from the fixed five-class query list above. Bound
// the principal projection before driver allocation; do not silently skip
// malformed groups or materialize more than the local active ledger limit.
func (q rolloverPrincipalQuery) groups(ctx context.Context, tx *sql.Tx) (groups []rolloverPrincipalGroup, total int64, err error) {
	rows, e := tx.QueryContext(ctx, "SELECT CASE WHEN typeof("+q.column+")='text' AND octet_length("+q.column+")=71 THEN "+q.column+" ELSE '' END,count(*)"+q.predicate+" GROUP BY "+q.column+" COLLATE BINARY ORDER BY "+q.column+" COLLATE BINARY LIMIT ?", append(append([]any(nil), q.args...), q.activeLimit+1)...)
	if e != nil {
		return nil, 0, e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var last network.NodeID
	for rows.Next() {
		var g rolloverPrincipalGroup
		if e = rows.Scan(&g.node, &g.count); e != nil {
			return nil, 0, e
		}
		if !network.ValidNodeID(g.node) || g.node <= last || g.count <= 0 || g.count > q.activeLimit-total {
			return nil, 0, ErrHistoryIndex
		}
		last = g.node
		total += g.count
		groups = append(groups, g)
	}
	if e = rows.Err(); e != nil {
		return nil, 0, e
	}
	return groups, total, ctx.Err()
}
func newRolloverPrincipalQuota(ctx context.Context, tx *sql.Tx, prior rolloverRows, kind int, q rolloverPrincipalQuery) (*rolloverPrincipalQuota, error) {
	s := &rolloverPrincipalQuota{counts: make(map[string]int64), limit: q.limit}
	for _, r := range prior.rows {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if r.kind != kind {
			continue
		}
		s.counts[r.node]++
		if s.counts[r.node] > q.limit {
			return nil, ErrHistoryIndex
		}
	}
	var e error
	s.groups, s.candidates, e = q.groups(ctx, tx)
	if e != nil {
		return nil, e
	}
	return s, nil
}
func (s *rolloverPrincipalQuota) next() (network.NodeID, int64, error) {
	for s.nextIndex < len(s.groups) {
		g := s.groups[s.nextIndex]
		s.nextIndex++
		used := s.counts[string(g.node)]
		if used == s.limit {
			s.skipped += g.count
			continue
		}
		if used < 0 || used > s.limit {
			return "", 0, ErrHistoryIndex
		}
		return g.node, used, nil
	}
	return "", 0, sql.ErrNoRows
}
func (s *rolloverPrincipalQuota) blockedAfter(ctx context.Context, tx *sql.Tx, q rolloverPrincipalQuery) (int64, error) {
	groups, _, e := q.groups(ctx, tx)
	if e != nil {
		return 0, e
	}
	var n int64
	for _, g := range groups {
		used := s.counts[string(g.node)]
		if used > s.limit {
			return 0, ErrHistoryIndex
		}
		if used == s.limit {
			n += g.count
		}
	}
	return n, nil
}
func classifyRollover(ctx context.Context, tx *sql.Tx, at time.Time, prior rolloverRows) (blocked [5]int64, err error) {
	queries := rolloverPrincipalQueries(at)
	// Each classifier still uses the original per-record validation and
	// before/after count checks. Only principal selection and remaining
	// per-principal room differ from legacy offline classification.
	d, e := newRolloverPrincipalQuota(ctx, tx, prior, 0, queries[0])
	if e != nil {
		return blocked, e
	}
	if e = classifyDispositionBatchWithQuota(ctx, tx, &wire.DispositionArchiveResult{}, true, func() time.Time { return at }, d); e != nil {
		return blocked, e
	}
	x, e := newRolloverPrincipalQuota(ctx, tx, prior, 1, queries[1])
	if e != nil {
		return blocked, e
	}
	before, e := exchangeArchiveSnapshot(ctx, tx)
	if e != nil {
		return blocked, e
	}
	if _, e = archiveExchangeBatchWithQuota(ctx, tx, before, before.Candidates, exchangeArchiveCandidates, x); e != nil {
		return blocked, e
	}
	if _, e = confirmedArchiveSnapshot(ctx, tx); e != nil {
		return blocked, e
	}
	r, e := newRolloverPrincipalQuota(ctx, tx, prior, 3, queries[3])
	if e != nil {
		return blocked, e
	}
	if e = classifyReceiptBatchWithQuota(ctx, tx, &wire.ReceiptArchiveResult{}, r); e != nil {
		return blocked, e
	}
	o, e := newRolloverPrincipalQuota(ctx, tx, prior, 4, queries[4])
	if e != nil {
		return blocked, e
	}
	if e = classifyOutboxBatchWithQuota(ctx, tx, &wire.OutboxArchiveResult{}, o); e != nil {
		return blocked, e
	}
	for i, s := range []*rolloverPrincipalQuota{d, x, x, r, o} {
		blocked[i], e = s.blockedAfter(ctx, tx, queries[i])
		if e != nil {
			return blocked, e
		}
	}
	return blocked, nil
}
