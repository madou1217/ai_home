package collaboration

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	ErrRoomNotFound    = errors.New("collaboration room not found")
	ErrMessageNotFound = errors.New("collaboration message not found")
	ErrInvalidRoomID   = errors.New("invalid collaboration room id")

	roomIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
)

// RoomSummary is a read-only overview of one discovered collaboration room.
type RoomSummary struct {
	RoomID          string `json:"roomId"`
	Path            string `json:"path"`
	MemberCount     int    `json:"memberCount"`
	TotalMessages   int    `json:"totalMessages"`
	UnackedMessages int    `json:"unackedMessages"`
	ActiveLeases    int    `json:"activeLeases"`
	LastActivityAt  string `json:"lastActivityAt,omitempty"`
}

// TopologyNode describes an enrolled member and its live native session lease health.
type TopologyNode struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Harness          string `json:"harness"`
	Session          string `json:"session"`
	Status           string `json:"status"`
	NativeSessionID  string `json:"nativeSessionId,omitempty"`
	NativeConnected  bool   `json:"nativeConnected"`
	LeaseUntilMS     int64  `json:"leaseUntilMs,omitempty"`
	LeaseRemainingMS int64  `json:"leaseRemainingMs,omitempty"`
	LastSeenAt       string `json:"lastSeenAt,omitempty"`
	SentCount        int    `json:"sentCount"`
	ReceivedCount    int    `json:"receivedCount"`
	UnackedInbox     int    `json:"unackedInbox"`
}

// TopologyEdge aggregates directed traffic and ACK latency between two members.
type TopologyEdge struct {
	From            string  `json:"from"`
	To              string  `json:"to"`
	MessageCount    int     `json:"messageCount"`
	PendingAckCount int     `json:"pendingAckCount"`
	AvgAckLatencyMS float64 `json:"avgAckLatencyMs"`
	LastMessageAt   string  `json:"lastMessageAt,omitempty"`
}

// RoomTopology captures the full member graph and summary for one room.
type RoomTopology struct {
	RoomID  string         `json:"roomId"`
	Nodes   []TopologyNode `json:"nodes"`
	Edges   []TopologyEdge `json:"edges"`
	Summary RoomSummary    `json:"summary"`
}

// LedgerMessage is an operator-visible message record including idempotency request_id.
type LedgerMessage struct {
	Seq            int64  `json:"seq"`
	ID             string `json:"id"`
	From           string `json:"from"`
	To             string `json:"to"`
	RequestID      string `json:"requestId"`
	Body           string `json:"body"`
	ReplyTo        string `json:"replyTo,omitempty"`
	CreatedAt      string `json:"createdAt"`
	AcknowledgedAt string `json:"acknowledgedAt,omitempty"`
	Status         string `json:"status"`
}

// LedgerOptions filters and paginates the room message ledger.
type LedgerOptions struct {
	Limit  int
	Offset int
	Member string
	Status string
}

// MessageLedgerPage is one page of room messages.
type MessageLedgerPage struct {
	RoomID    string          `json:"roomId"`
	Messages  []LedgerMessage `json:"messages"`
	Total     int             `json:"total"`
	Limit     int             `json:"limit"`
	Offset    int             `json:"offset"`
	Truncated bool            `json:"truncated"`
}

// ValidRoomID checks that a room identifier is a safe single path segment.
func ValidRoomID(roomID string) bool {
	trimmed := strings.TrimSpace(roomID)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	return roomIDPattern.MatchString(trimmed)
}

// DefaultRoomDirs returns the standard AIH directories scanned for collaboration rooms.
func DefaultRoomDirs(aiHomeDir string) []string {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "state", "collaboration"),
		filepath.Join(home, "collaboration"),
		filepath.Join(home, "run", "collaboration"),
	}
}

// ResolveRoomPath locates an existing collaboration room directory safely under rootDirs.
func ResolveRoomPath(rootDirs []string, roomID string) (string, error) {
	if !ValidRoomID(roomID) {
		return "", ErrInvalidRoomID
	}
	for _, root := range rootDirs {
		base := strings.TrimSpace(root)
		if base == "" {
			continue
		}
		absBase, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		candidate := filepath.Join(absBase, roomID)
		rel, err := filepath.Rel(absBase, candidate)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsAny(rel, `/\`) {
			continue
		}
		dirInfo, dirErr := os.Lstat(candidate)
		if dirErr != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			continue
		}
		dbPath := filepath.Join(candidate, dbName)
		if info, statErr := os.Lstat(dbPath); statErr == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", ErrRoomNotFound
}

// DiscoverRooms scans rootDirs for valid collaboration rooms and reads their summaries.
func DiscoverRooms(ctx context.Context, rootDirs []string) ([]RoomSummary, error) {
	seenIDs := make(map[string]struct{})
	seenPaths := make(map[string]struct{})
	rooms := make([]RoomSummary, 0)

	for _, root := range rootDirs {
		base := strings.TrimSpace(root)
		if base == "" {
			continue
		}
		absBase, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(absBase)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			roomID := entry.Name()
			if !ValidRoomID(roomID) {
				continue
			}
			if _, duplicate := seenIDs[roomID]; duplicate {
				continue
			}
			roomPath := filepath.Join(absBase, roomID)
			if _, dupPath := seenPaths[roomPath]; dupPath {
				continue
			}
			dbPath := filepath.Join(roomPath, dbName)
			info, statErr := os.Lstat(dbPath)
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			store, openErr := Open(ctx, roomPath)
			if openErr != nil {
				continue
			}
			summary, sumErr := store.Summary(ctx, roomID)
			_ = store.Close()
			if sumErr != nil {
				continue
			}
			seenIDs[roomID] = struct{}{}
			seenPaths[roomPath] = struct{}{}
			rooms = append(rooms, summary)
		}
	}

	sort.Slice(rooms, func(i, j int) bool {
		if rooms[i].LastActivityAt != rooms[j].LastActivityAt {
			return rooms[i].LastActivityAt > rooms[j].LastActivityAt
		}
		return rooms[i].RoomID < rooms[j].RoomID
	})
	return rooms, nil
}

// Summary returns aggregate member, message, unacked, and active lease counts for this room.
func (s *Store) Summary(ctx context.Context, roomID string) (RoomSummary, error) {
	nowMS := time.Now().UnixMilli()
	summary := RoomSummary{
		RoomID: roomID,
		Path:   s.room,
	}
	if err := s.queries().QueryRowContext(ctx, `SELECT COUNT(*) FROM members`).Scan(&summary.MemberCount); err != nil {
		return RoomSummary{}, err
	}
	if err := s.queries().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN acknowledged_at IS NULL THEN 1 ELSE 0 END), 0), COALESCE(MAX(created_at), '') FROM messages`).
		Scan(&summary.TotalMessages, &summary.UnackedMessages, &summary.LastActivityAt); err != nil {
		return RoomSummary{}, err
	}
	if err := s.queries().QueryRowContext(ctx, `SELECT COUNT(*) FROM native_bindings WHERE generation <> '' AND lease_until_ms > ?`, nowMS).
		Scan(&summary.ActiveLeases); err != nil {
		return RoomSummary{}, err
	}
	return summary, nil
}

// Topology returns member nodes (with native lease health) and directed message edges (with ACK latency).
func (s *Store) Topology(ctx context.Context, roomID string) (RoomTopology, error) {
	summary, err := s.Summary(ctx, roomID)
	if err != nil {
		return RoomTopology{}, err
	}
	nowMS := time.Now().UnixMilli()
	memberRows, err := s.queries().QueryContext(ctx, `
		SELECT
			m.id,
			m.name,
			m.harness,
			m.session,
			COALESCE(b.native_session_id, ''),
			COALESCE(b.generation, ''),
			COALESCE(b.lease_until_ms, 0)
		FROM members m
		LEFT JOIN native_bindings b ON b.member_id = m.id
		ORDER BY m.name
	`)
	if err != nil {
		return RoomTopology{}, err
	}
	defer memberRows.Close()

	nodes := make([]TopologyNode, 0)
	nodeIndexByName := make(map[string]int)
	for memberRows.Next() {
		var node TopologyNode
		var generation string
		if scanErr := memberRows.Scan(
			&node.ID,
			&node.Name,
			&node.Harness,
			&node.Session,
			&node.NativeSessionID,
			&generation,
			&node.LeaseUntilMS,
		); scanErr != nil {
			return RoomTopology{}, scanErr
		}
		if generation != "" && node.LeaseUntilMS > nowMS {
			node.NativeConnected = true
			node.LeaseRemainingMS = node.LeaseUntilMS - nowMS
			node.Status = "online"
			node.LastSeenAt = time.UnixMilli(nowMS).UTC().Format(time.RFC3339Nano)
		} else if node.NativeSessionID != "" {
			node.Status = "bound_expired"
			if node.LeaseUntilMS > 0 {
				node.LastSeenAt = time.UnixMilli(node.LeaseUntilMS).UTC().Format(time.RFC3339Nano)
			}
		} else {
			node.Status = "idle"
		}
		nodeIndexByName[node.Name] = len(nodes)
		nodes = append(nodes, node)
	}
	if err := memberRows.Err(); err != nil {
		return RoomTopology{}, err
	}

	msgRows, err := s.queries().QueryContext(ctx, `
		SELECT a.name, b.name, m.created_at, COALESCE(m.acknowledged_at, '')
		FROM messages m
		JOIN members a ON a.id = m.sender
		JOIN members b ON b.id = m.recipient
		ORDER BY m.seq ASC
	`)
	if err != nil {
		return RoomTopology{}, err
	}
	defer msgRows.Close()

	type edgeKey struct {
		from string
		to   string
	}
	type edgeAccum struct {
		edge       TopologyEdge
		latencySum float64
		ackedCount int
	}
	edgeMap := make(map[edgeKey]*edgeAccum)
	for msgRows.Next() {
		var fromName, toName, createdAt, ackedAt string
		if scanErr := msgRows.Scan(&fromName, &toName, &createdAt, &ackedAt); scanErr != nil {
			return RoomTopology{}, scanErr
		}
		if idx, ok := nodeIndexByName[fromName]; ok {
			nodes[idx].SentCount++
			if createdAt > nodes[idx].LastSeenAt {
				nodes[idx].LastSeenAt = createdAt
			}
		}
		if idx, ok := nodeIndexByName[toName]; ok {
			nodes[idx].ReceivedCount++
			if ackedAt == "" {
				nodes[idx].UnackedInbox++
			} else if ackedAt > nodes[idx].LastSeenAt {
				nodes[idx].LastSeenAt = ackedAt
			}
		}

		key := edgeKey{from: fromName, to: toName}
		acc, ok := edgeMap[key]
		if !ok {
			acc = &edgeAccum{edge: TopologyEdge{From: fromName, To: toName}}
			edgeMap[key] = acc
		}
		acc.edge.MessageCount++
		if createdAt > acc.edge.LastMessageAt {
			acc.edge.LastMessageAt = createdAt
		}
		if ackedAt == "" {
			acc.edge.PendingAckCount++
		} else if createdTime, okC := parseCollabTime(createdAt); okC {
			if ackedTime, okA := parseCollabTime(ackedAt); okA {
				delta := ackedTime.Sub(createdTime).Seconds() * 1000.0
				if delta < 0 {
					delta = 0
				}
				acc.latencySum += delta
				acc.ackedCount++
			}
		}
	}
	if err := msgRows.Err(); err != nil {
		return RoomTopology{}, err
	}

	edges := make([]TopologyEdge, 0, len(edgeMap))
	for _, acc := range edgeMap {
		if acc.ackedCount > 0 {
			acc.edge.AvgAckLatencyMS = math.Round((acc.latencySum/float64(acc.ackedCount))*10) / 10
		}
		edges = append(edges, acc.edge)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})

	return RoomTopology{
		RoomID:  roomID,
		Nodes:   nodes,
		Edges:   edges,
		Summary: summary,
	}, nil
}

// MessagesPage returns paginated messages from the room ledger ordered newest first.
func (s *Store) MessagesPage(ctx context.Context, roomID string, opts LedgerOptions) (MessageLedgerPage, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}

	where := make([]string, 0, 2)
	args := make([]any, 0, 4)
	if member := strings.TrimSpace(opts.Member); member != "" {
		where = append(where, "(a.name = ? OR b.name = ?)")
		args = append(args, member, member)
	}
	switch strings.ToLower(strings.TrimSpace(opts.Status)) {
	case "pending", "unacked":
		where = append(where, "m.acknowledged_at IS NULL")
	case "acked", "acknowledged":
		where = append(where, "m.acknowledged_at IS NOT NULL")
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	countSQL := `SELECT COUNT(*) FROM messages m JOIN members a ON a.id = m.sender JOIN members b ON b.id = m.recipient` + whereSQL
	if err := s.queries().QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return MessageLedgerPage{}, err
	}

	listSQL := `
		SELECT m.seq, m.id, a.name, b.name, m.request_id, m.body, COALESCE(m.reply_to, ''), m.created_at, COALESCE(m.acknowledged_at, '')
		FROM messages m
		JOIN members a ON a.id = m.sender
		JOIN members b ON b.id = m.recipient` + whereSQL + `
		ORDER BY m.seq DESC
		LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.queries().QueryContext(ctx, listSQL, queryArgs...)
	if err != nil {
		return MessageLedgerPage{}, err
	}
	defer rows.Close()

	messages := make([]LedgerMessage, 0)
	for rows.Next() {
		var msg LedgerMessage
		if scanErr := rows.Scan(
			&msg.Seq,
			&msg.ID,
			&msg.From,
			&msg.To,
			&msg.RequestID,
			&msg.Body,
			&msg.ReplyTo,
			&msg.CreatedAt,
			&msg.AcknowledgedAt,
		); scanErr != nil {
			return MessageLedgerPage{}, scanErr
		}
		if msg.AcknowledgedAt != "" {
			msg.Status = "acked"
		} else {
			msg.Status = "pending"
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return MessageLedgerPage{}, err
	}

	return MessageLedgerPage{
		RoomID:    roomID,
		Messages:  messages,
		Total:     total,
		Limit:     limit,
		Offset:    offset,
		Truncated: offset+len(messages) < total,
	}, nil
}

// OperatorAcknowledge records an operator-level acknowledgement for a message by ID.
// This is strictly for authenticated management endpoints and never exposed to MCP tools.
func (s *Store) OperatorAcknowledge(ctx context.Context, messageID string) (LedgerMessage, error) {
	id := strings.TrimSpace(messageID)
	if id == "" {
		return LedgerMessage{}, ErrMessageNotFound
	}
	result, err := s.queries().ExecContext(
		ctx,
		`UPDATE messages SET acknowledged_at = COALESCE(acknowledged_at, strftime('%Y-%m-%dT%H:%M:%fZ','now')) WHERE id = ?`,
		id,
	)
	if err != nil {
		return LedgerMessage{}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return LedgerMessage{}, err
	}
	if affected == 0 {
		return LedgerMessage{}, ErrMessageNotFound
	}
	var msg LedgerMessage
	err = s.queries().QueryRowContext(ctx, `
		SELECT m.seq, m.id, a.name, b.name, m.request_id, m.body, COALESCE(m.reply_to, ''), m.created_at, COALESCE(m.acknowledged_at, '')
		FROM messages m
		JOIN members a ON a.id = m.sender
		JOIN members b ON b.id = m.recipient
		WHERE m.id = ?`, id,
	).Scan(
		&msg.Seq,
		&msg.ID,
		&msg.From,
		&msg.To,
		&msg.RequestID,
		&msg.Body,
		&msg.ReplyTo,
		&msg.CreatedAt,
		&msg.AcknowledgedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LedgerMessage{}, ErrMessageNotFound
	}
	if err != nil {
		return LedgerMessage{}, err
	}
	if msg.AcknowledgedAt != "" {
		msg.Status = "acked"
	} else {
		msg.Status = "pending"
	}
	s.signalInboxChange()
	return msg, nil
}

func parseCollabTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z", time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}
