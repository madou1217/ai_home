package collaboration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

var memberName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

type Member struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Harness         string `json:"harness"`
	Session         string `json:"session"`
	NativeSessionID string `json:"nativeSessionId,omitempty"`
	NativeConnected bool   `json:"nativeConnected"`
}

type credential struct {
	Room  string `json:"room"`
	ID    string `json:"id"`
	Token string `json:"token"`
}

func tokenHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Enroll is an operator operation. The credential is written once and the
// MCP caller's identity is bound to it, not to model-supplied arguments.
func (s *Store) Enroll(ctx context.Context, name, harness, session string) (string, error) {
	if !memberName.MatchString(name) || !knownHarness(harness) || strings.TrimSpace(session) == "" || len(session) > 512 {
		return "", errors.New("invalid name, harness or session label")
	}
	id, token := uuid.NewString(), uuid.NewString()+uuid.NewString()
	c := credential{Room: s.room, ID: id, Token: token}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	path := filepath.Join(s.room, id+".json")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO members(id,name,harness,session,token_hash) VALUES(?,?,?,?,?)", id, name, harness, session, tokenHash(token)); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(b)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		return "", errors.Join(writeErr, closeErr)
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return path, nil
}

func Authenticate(ctx context.Context, path string) (*Store, Member, error) {
	var m Member
	info, err := os.Lstat(path)
	if err != nil {
		return nil, m, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 || !enforcePrivatePerm(info.Mode()) {
		return nil, m, errors.New("invalid private membership file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, m, err
	}
	var c credential
	if json.Unmarshal(b, &c) != nil || !filepath.IsAbs(c.Room) || c.Token == "" || c.ID == "" {
		return nil, m, errors.New("invalid membership")
	}
	s, err := Open(ctx, c.Room)
	if err != nil {
		return nil, m, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT id,name,harness,session FROM members WHERE id=? AND token_hash=?", c.ID, tokenHash(c.Token)).Scan(&m.ID, &m.Name, &m.Harness, &m.Session)
	if err != nil {
		s.Close()
		return nil, m, errors.New("membership authentication failed")
	}
	return s, m, nil
}

func (s *Store) Members(ctx context.Context) ([]Member, error) {
	rows, err := s.queries().QueryContext(ctx, "SELECT m.id,m.name,m.harness,m.session,COALESCE(b.native_session_id,''),COALESCE(b.generation<>'' AND b.lease_until_ms>?,0) FROM members m LEFT JOIN native_bindings b ON b.member_id=m.id ORDER BY m.name", time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		var m Member
		if err = rows.Scan(&m.ID, &m.Name, &m.Harness, &m.Session, &m.NativeSessionID, &m.NativeConnected); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
