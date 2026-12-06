package collaboration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const nativeSchema = `
CREATE TABLE native_bindings (
 member_id TEXT PRIMARY KEY REFERENCES members(id),
 harness TEXT NOT NULL,
 native_session_id TEXT NOT NULL,
 generation TEXT NOT NULL DEFAULT '',
 lease_until_ms INTEGER NOT NULL DEFAULT 0,
 UNIQUE(harness,native_session_id)
);
`

const nativeLease = 8 * time.Second

func migrateNativeBindings(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 2 {
		return tx.Commit()
	}
	if version != 1 {
		return fmt.Errorf("unsupported collaboration schema %d", version)
	}
	if _, err = tx.ExecContext(ctx, nativeSchema+"PRAGMA user_version=2;"); err != nil {
		return err
	}
	return tx.Commit()
}

// NativeIdentity is supplied by the running harness adapter, never by an MCP tool.
// It is an assertion inside the same trusted OS account, not a remote attestation.
type NativeIdentity struct {
	SessionID  string `json:"nativeSessionId"`
	Generation string `json:"generation"`
}

var nativeID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func validNativeID(id string) bool { return nativeID.MatchString(id) }

func supportedNativeHarness(harness string) bool {
	switch harness {
	case "pi", "dsh", "claude", "codex",
		"agy", "opencode", "gemini", "kimi",
		"codebuddy", "codebuddycn", "kiro", "qoder", "qodercn":
		return true
	default:
		return false
	}
}

// beginNative is called only while holding the member's process lock.
// The first native session owns this enrollment permanently; switching/forking
// requires another enrollment. Generation is replaced after a crash or restart.
func (s *Store) beginNative(ctx context.Context, m Member, id string) (NativeIdentity, error) {
	harness := m.Harness
	if harness == "dsh-tui" {
		harness = "dsh" // Both profiles share the DSH session identity namespace.
	}
	if !supportedNativeHarness(harness) || !validNativeID(id) {
		return NativeIdentity{}, errors.New("invalid native session identity")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return NativeIdentity{}, err
	}
	defer tx.Rollback()
	var existing string
	err = tx.QueryRowContext(ctx, "SELECT native_session_id FROM native_bindings WHERE member_id=?", m.ID).Scan(&existing)
	if err == nil && existing != id {
		return NativeIdentity{}, errors.New("membership is bound to a different native session; use a new enrollment")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return NativeIdentity{}, err
	}
	generation := uuid.NewString()
	until := time.Now().Add(nativeLease).UnixMilli()
	if existing == "" {
		var owner string
		e := tx.QueryRowContext(ctx, "SELECT member_id FROM native_bindings WHERE harness=? AND native_session_id=?", harness, id).Scan(&owner)
		if e == nil {
			return NativeIdentity{}, errors.New("native session is already enrolled in this room")
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return NativeIdentity{}, e
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO native_bindings(member_id,harness,native_session_id,generation,lease_until_ms) VALUES(?,?,?,?,?)", m.ID, harness, id, generation, until)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE native_bindings SET generation=?,lease_until_ms=? WHERE member_id=?", generation, until, m.ID)
	}
	if err != nil {
		return NativeIdentity{}, err
	}
	if err = tx.Commit(); err != nil {
		return NativeIdentity{}, err
	}
	return NativeIdentity{SessionID: id, Generation: generation}, nil
}

func (s *Store) renewNative(ctx context.Context, m Member, n NativeIdentity) error {
	r, err := s.db.ExecContext(ctx, "UPDATE native_bindings SET lease_until_ms=? WHERE member_id=? AND native_session_id=? AND generation=?", time.Now().Add(nativeLease).UnixMilli(), m.ID, n.SessionID, n.Generation)
	if err != nil {
		return err
	}
	count, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("native session generation revoked")
	}
	return nil
}

func (s *Store) endNative(ctx context.Context, m Member, n NativeIdentity) {
	_, _ = s.db.ExecContext(ctx, "UPDATE native_bindings SET generation='',lease_until_ms=0 WHERE member_id=? AND generation=?", m.ID, n.Generation)
}

// authorizeEndpoint also runs before every tool call. A previously mounted
// unbound MCP process cannot keep using a membership after native binding.
func (s *Store) authorizeEndpoint(ctx context.Context, m Member, n *NativeIdentity) error {
	var id, generation string
	var expires int64
	err := s.queries().QueryRowContext(ctx, "SELECT native_session_id,generation,lease_until_ms FROM native_bindings WHERE member_id=?", m.ID).Scan(&id, &generation, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		if n == nil {
			return nil
		}
		return errors.New("native session not bound")
	}
	if err != nil {
		return err
	}
	if n == nil {
		return errors.New("native-bound membership requires the active harness endpoint")
	}
	if n.SessionID != id || n.Generation == "" || n.Generation != generation || expires <= time.Now().UnixMilli() {
		return errors.New("native session generation is not active")
	}
	return nil
}
