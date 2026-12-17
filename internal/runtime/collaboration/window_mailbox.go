package collaboration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The window ledger is outside all discovery roots. The legacy operator ACK
// endpoint must never be able to acknowledge a window's incoming message.
const webSender = "webui"

var (
	windowKey            = regexp.MustCompile(`^native:[0-9a-f]{40}$`)
	ErrInvalidWindowNote = errors.New("invalid window message")
)

// WindowMailbox reuses the transactional local message protocol. Callers bind
// identities from a fresh host inventory, never from a supplied sender field.
type WindowMailbox struct{ store *Store }

func windowDir(home string) (string, error) {
	if !filepath.IsAbs(home) {
		return "", ErrInvalidWindowNote
	}
	return filepath.Join(home, "run", "window-mailbox"), nil
}

// Initialize privately, then publish a complete database. Concurrent first
// senders either publish or open the winner, never a partially created schema.
func OpenWindowMailbox(ctx context.Context, home string) (*WindowMailbox, error) {
	dir, err := windowDir(home)
	if err != nil {
		return nil, err
	}
	if _, err = os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err = initWindowMailbox(ctx, dir); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	s, err := Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	return &WindowMailbox{store: s}, nil
}

func initWindowMailbox(ctx context.Context, dir string) error {
	root := filepath.Dir(dir)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(root, ".window-mailbox-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	candidate := filepath.Join(staging, "ledger")
	if err := Init(ctx, candidate); err != nil {
		return err
	}
	if err := os.Rename(candidate, dir); err != nil {
		if _, statErr := os.Lstat(dir); statErr != nil {
			return err
		}
	}
	return nil
}

func (b *WindowMailbox) Close() error { return b.store.Close() }

// Internal names are protocol-safe; public addresses retain the opaque prefix.
func windowMember(key string) Member {
	name := "w_" + strings.TrimPrefix(key, "native:")
	if key == webSender {
		name = webSender
	}
	return Member{ID: name, Name: name, Harness: "window", Session: key}
}

func windowMessage(m Message, err error) (Message, error) {
	if err != nil {
		return Message{}, err
	}
	address := func(name string) string {
		if name == webSender {
			return name
		}
		return "native:" + strings.TrimPrefix(name, "w_")
	}
	m.From, m.To = address(m.From), address(m.To)
	return m, nil
}

func (b *WindowMailbox) Inbox(ctx context.Context, self string) ([]Message, error) {
	if !windowKey.MatchString(self) {
		return nil, ErrInvalidWindowNote
	}
	items, err := b.store.Inbox(ctx, windowMember(self))
	if err != nil {
		return nil, err
	}
	for i, m := range items {
		items[i], _ = windowMessage(m, nil)
	}
	return items, nil
}

func (b *WindowMailbox) Ack(ctx context.Context, self, id string) (Message, error) {
	if !windowKey.MatchString(self) {
		return Message{}, ErrInvalidWindowNote
	}
	return windowMessage(b.store.Acknowledge(ctx, windowMember(self), id))
}

func (b *WindowMailbox) Status(ctx context.Context, self, id string) (Message, error) {
	if !windowKey.MatchString(self) {
		return Message{}, ErrInvalidWindowNote
	}
	return windowMessage(b.store.Status(ctx, windowMember(self), id))
}

func validNote(body, requestID string) bool {
	return utf8.ValidString(body) && strings.TrimSpace(body) != "" && len(body) <= maxBody && memberName.MatchString(requestID)
}

func (b *WindowMailbox) Reply(ctx context.Context, self, id, body, requestID string) (Message, error) {
	if !windowKey.MatchString(self) || id == "" || !validNote(body, requestID) {
		return Message{}, ErrInvalidWindowNote
	}
	return b.write(ctx, func(s *Store) (Message, error) {
		receipt, err := s.replyAndAcknowledge(ctx, windowMember(self), id, body, requestID)
		return receipt.Reply, err
	})
}

func (b *WindowMailbox) Send(ctx context.Context, self, to, body, requestID string) (Message, error) {
	if !windowKey.MatchString(self) {
		return Message{}, ErrInvalidWindowNote
	}
	return b.send(ctx, self, to, body, requestID)
}

func (b *WindowMailbox) send(ctx context.Context, self, to, body, requestID string) (Message, error) {
	if !windowKey.MatchString(to) || self == to || !validNote(body, requestID) {
		return Message{}, ErrInvalidWindowNote
	}
	from, target := windowMember(self), windowMember(to)
	return b.write(ctx, func(s *Store) (Message, error) {
		for _, m := range []Member{from, target} {
			// No membership file or credential is issued for a window identity.
			if _, err := s.tx.ExecContext(ctx, `INSERT INTO members(id,name,harness,session,token_hash)
        VALUES(?,?,?,?,'') ON CONFLICT(id) DO NOTHING`, m.ID, m.Name, m.Harness, m.Session); err != nil {
				return Message{}, err
			}
		}
		return s.Send(ctx, from, target.Name, body, requestID, "")
	})
}

func (b *WindowMailbox) write(ctx context.Context, op func(*Store) (Message, error)) (Message, error) {
	tx, err := b.store.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()
	view := *b.store
	view.tx = tx
	m, err := op(&view)
	if err != nil {
		return Message{}, err
	}
	return windowMessage(m, tx.Commit())
}

func SendWindowNote(ctx context.Context, home, key, body, requestID string) (Message, error) {
	if !windowKey.MatchString(key) || !validNote(body, requestID) {
		return Message{}, ErrInvalidWindowNote
	}
	b, err := OpenWindowMailbox(ctx, home)
	if err != nil {
		return Message{}, err
	}
	defer b.Close()
	m, err := b.send(ctx, webSender, key, body, requestID)
	if err == nil {
		m.RequestID = requestID
	}
	return m, err
}

// ReadWindowConversation is read-only. An operator can see their own exchange
// with exactly this pane, not messages exchanged by two other participants.
func ReadWindowConversation(ctx context.Context, home, key string) ([]Message, error) {
	dir, err := windowDir(home)
	if err != nil || !windowKey.MatchString(key) {
		return nil, ErrInvalidWindowNote
	}
	// No ledger yet is normal. An existing directory with a missing or
	// incompatible database is not an empty inbox, and GET must not migrate it.
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return []Message{}, nil
	} else if err != nil {
		return nil, err
	}
	s, err := open(ctx, dir, readOnlyStore)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	const conversation = `SELECT ` + messageColumns + `,CASE WHEN m.sender=?1 THEN m.request_id ELSE '' END` + messageJoin
	rows, err := s.db.QueryContext(ctx, conversation+` WHERE (m.sender=?1 AND m.recipient=?2)
    OR (m.recipient=?1 AND m.sender=?2) ORDER BY m.seq DESC LIMIT 50`, webSender, windowMember(key).ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var requestID string
		m, err := windowMessage(scanMessage(rows, &requestID))
		if err != nil {
			return nil, err
		}
		m.RequestID = requestID
		out = append(out, m)
	}
	return out, rows.Err()
}
