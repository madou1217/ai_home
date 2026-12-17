package collaboration

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
)

const maxBody = 32768

var ErrRequestConflict = errors.New("request_id already used with different content")

type Message struct {
	RequestID      string `json:"requestId,omitempty"`
	ID             string `json:"id"`
	From           string `json:"from"`
	To             string `json:"to"`
	Body           string `json:"body"`
	ReplyTo        string `json:"replyTo,omitempty"`
	CreatedAt      string `json:"createdAt"`
	AcknowledgedAt string `json:"acknowledgedAt,omitempty"`
}

const messageColumns = `m.id,a.name,b.name,m.body,COALESCE(m.reply_to,''),m.created_at,COALESCE(m.acknowledged_at,'')`
const messageJoin = ` FROM messages m JOIN members a ON a.id=m.sender JOIN members b ON b.id=m.recipient`
const messageSelect = `SELECT ` + messageColumns + messageJoin

type scanner interface{ Scan(...any) error }

func scanMessage(row scanner, extra ...any) (Message, error) {
	var m Message
	fields := []any{&m.ID, &m.From, &m.To, &m.Body, &m.ReplyTo, &m.CreatedAt, &m.AcknowledgedAt}
	err := row.Scan(append(fields, extra...)...)
	return m, err
}

// Send atomically inserts or returns the exact prior message for a request ID.
// Reply recipients are derived from the original message, never supplied by a model.
func (s *Store) Send(ctx context.Context, from Member, to, body, request, reply string) (Message, error) {
	if strings.TrimSpace(body) == "" || len(body) > maxBody || !memberName.MatchString(request) {
		return Message{}, errors.New("body must be 1..32768 bytes; request_id must be 1..64 safe characters")
	}
	if reply == "" && !memberName.MatchString(to) {
		return Message{}, errors.New("invalid recipient")
	}
	var result sql.Result
	var err error
	id := uuid.NewString()
	if reply != "" {
		result, err = s.queries().ExecContext(ctx, `INSERT INTO messages(id,sender,recipient,request_id,body,reply_to)
   SELECT ?,?,sender,?,?,id FROM messages WHERE id=? AND recipient=?
   ON CONFLICT(sender,request_id) DO NOTHING`, id, from.ID, request, body, reply, from.ID)
	} else {
		result, err = s.queries().ExecContext(ctx, `INSERT INTO messages(id,sender,recipient,request_id,body)
   SELECT ?,?,id,?,? FROM members WHERE name=? AND id<>?
   ON CONFLICT(sender,request_id) DO NOTHING`, id, from.ID, request, body, to, from.ID)
	}
	if err != nil {
		return Message{}, err
	}
	if _, err = result.RowsAffected(); err != nil {
		return Message{}, err
	}
	m, err := scanMessage(s.queries().QueryRowContext(ctx, messageSelect+" WHERE m.sender=? AND m.request_id=?", from.ID, request))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, errors.New("recipient or original message not found")
	}
	if err != nil {
		return Message{}, err
	}
	if m.Body != body || m.ReplyTo != reply || (reply == "" && m.To != to) {
		return Message{}, ErrRequestConflict
	}
	return m, nil
}

func (s *Store) Inbox(ctx context.Context, member Member) ([]Message, error) {
	rows, err := s.queries().QueryContext(ctx, messageSelect+" WHERE m.recipient=? AND m.acknowledged_at IS NULL ORDER BY m.seq LIMIT 20", member.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, e := scanMessage(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Acknowledge means the recipient explicitly recorded receipt, not execution.
func (s *Store) Acknowledge(ctx context.Context, member Member, id string) (Message, error) {
	r, err := s.queries().ExecContext(ctx, `UPDATE messages SET acknowledged_at=COALESCE(acknowledged_at,strftime('%Y-%m-%dT%H:%M:%fZ','now')) WHERE id=? AND recipient=?`, id, member.ID)
	if err != nil {
		return Message{}, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return Message{}, err
	}
	if n != 1 {
		return Message{}, errors.New("message not found in your inbox")
	}
	return scanMessage(s.queries().QueryRowContext(ctx, messageSelect+" WHERE m.id=? AND m.recipient=?", id, member.ID))
}

// Status returns a message only to one of its two participants.
func (s *Store) Status(ctx context.Context, member Member, id string) (Message, error) {
	m, err := scanMessage(s.queries().QueryRowContext(ctx, messageSelect+" WHERE m.id=? AND (m.sender=? OR m.recipient=?)", id, member.ID, member.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, errors.New("message not found for this member")
	}
	return m, err
}

// ReplyReceipt preserves separate message and receipt identities even when
// the caller explicitly requests both mutations in one tool invocation.
type ReplyReceipt struct {
	Reply    Message `json:"reply"`
	Original Message `json:"original"`
}

// replyAndAcknowledge must run within the authorized MCP transaction, so a
// conflict or failed receipt rolls back the reply as well.
func (s *Store) replyAndAcknowledge(ctx context.Context, member Member, originalID, body, requestID string) (ReplyReceipt, error) {
	if s.tx == nil {
		return ReplyReceipt{}, errors.New("reply and acknowledgement require an authorized transaction")
	}
	reply, err := s.Send(ctx, member, "", body, requestID, originalID)
	if err != nil {
		return ReplyReceipt{}, err
	}
	original, err := s.Acknowledge(ctx, member, originalID)
	if err != nil {
		return ReplyReceipt{}, err
	}
	return ReplyReceipt{Reply: reply, Original: original}, nil
}
