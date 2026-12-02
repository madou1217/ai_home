package networkidentity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const clipboardServiceTokenPerPeer = 64
const clipboardServiceTokenTotal = 4096

func clipboardServiceTokenDigest(token string) ([32]byte, error) {
	var zero [32]byte
	if len(token) != len(network.ClipboardServiceTokenPrefix)+43 || !strings.HasPrefix(token, network.ClipboardServiceTokenPrefix) {
		return zero, network.ErrClipboardServiceToken
	}
	s := token[len(network.ClipboardServiceTokenPrefix):]
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != 32 {
		return zero, network.ErrClipboardServiceToken
	}
	defer clear(b)
	return sha256.Sum256([]byte(token)), nil
}
func clipboardServiceTrust(ctx context.Context, tx *sql.Tx, peer network.NodeID, epoch uint64) error {
	r, err := queryTrust(ctx, tx, peer)
	if err != nil {
		return err
	}
	if r.State == network.Revoked {
		return network.ErrRevoked
	}
	if r.State != network.Trusted {
		return network.ErrTrust
	}
	if !r.AllowedServices[network.ClipboardE2EESyncService] {
		return network.ErrService
	}
	if r.Epoch != epoch {
		return network.ErrEpoch
	}
	return nil
}

// IssueClipboardServiceToken is a local store port for authenticated runtime
// issuance. Persist only the digest, issuer, subject, epoch, exact operation
// and deadline. The returned token is a bearer secret; never log it.
func (s *Store) IssueClipboardServiceToken(ctx context.Context, issuer, peer network.NodeID, epoch uint64, op network.ClipboardSyncOperation) (token string, grant network.ClipboardServiceGrant, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			token = ""
			grant = network.ClipboardServiceGrant{}
		}
	}()
	if !op.Valid() || issuer == "" || issuer == peer {
		return "", grant, network.ErrClipboardServiceToken
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", grant, err
	}
	defer tx.Rollback()
	if err = clipboardServiceTrust(ctx, tx, peer, epoch); err != nil {
		return "", grant, err
	}
	now := time.Now()
	if _, err = tx.ExecContext(ctx, "DELETE FROM clipboard_service_tokens WHERE expires_at<=?", now.Unix()); err != nil {
		return "", grant, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_service_tokens WHERE subject=?", peer).Scan(&count); err != nil {
		return "", grant, err
	}
	if count >= clipboardServiceTokenPerPeer {
		return "", grant, network.ErrClipboardServiceTokenCapacity
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM clipboard_service_tokens").Scan(&count); err != nil {
		return "", grant, err
	}
	if count >= clipboardServiceTokenTotal {
		return "", grant, network.ErrClipboardServiceTokenCapacity
	}
	var random [32]byte
	defer clear(random[:])
	if _, err = rand.Read(random[:]); err != nil {
		return "", grant, err
	}
	token = network.ClipboardServiceTokenPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	digest, err := clipboardServiceTokenDigest(token)
	if err != nil {
		return "", grant, err
	}
	grant = network.ClipboardServiceGrant{Issuer: issuer, Subject: peer, Epoch: epoch, Operation: op, ExpiresAt: now.Add(network.ClipboardServiceTokenTTL).Unix()}
	_, err = tx.ExecContext(ctx, "INSERT INTO clipboard_service_tokens(digest,issuer,subject,epoch,operation,expires_at) VALUES(?,?,?,?,?,?)", digest[:], issuer, peer, epoch, op, grant.ExpiresAt)
	if err != nil {
		return "", grant, err
	}
	if err = tx.Commit(); err != nil {
		return "", grant, err
	}
	if grant.ExpiresAt <= time.Now().Unix() {
		return "", grant, network.ErrClipboardServiceToken
	}
	return token, grant, nil
}

// ConsumeClipboardServiceToken checks the authenticated subject, issuer,
// operation, current durable trust and expiry, then deletes the exact token
// in one writer transaction. Failed checks do not consume a valid token.
// A successful consumption is one-time even across store restarts; callers
// must obtain a fresh token for retries. This is not application idempotency.
func (s *Store) ConsumeClipboardServiceToken(ctx context.Context, issuer, subject network.NodeID, token string, op network.ClipboardSyncOperation) (grant network.ClipboardServiceGrant, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			grant = network.ClipboardServiceGrant{}
		}
	}()
	if !op.Valid() || issuer == "" || subject == "" || issuer == subject {
		return grant, network.ErrClipboardServiceToken
	}
	digest, err := clipboardServiceTokenDigest(token)
	if err != nil {
		return grant, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return grant, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, "SELECT issuer,subject,epoch,operation,expires_at FROM clipboard_service_tokens WHERE digest=?", digest[:]).Scan(&grant.Issuer, &grant.Subject, &grant.Epoch, &grant.Operation, &grant.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return grant, network.ErrClipboardServiceToken
	}
	if err != nil {
		return grant, err
	}
	if grant.Issuer != issuer || grant.Subject != subject || grant.Operation != op || grant.ExpiresAt <= time.Now().Unix() {
		return grant, network.ErrClipboardServiceToken
	}
	if err = clipboardServiceTrust(ctx, tx, subject, grant.Epoch); err != nil {
		return grant, err
	}
	r, err := tx.ExecContext(ctx, "DELETE FROM clipboard_service_tokens WHERE digest=?", digest[:])
	if err != nil {
		return grant, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return grant, err
	}
	if n != 1 {
		return grant, network.ErrClipboardServiceToken
	}
	if err = tx.Commit(); err != nil {
		return grant, err
	}
	if grant.ExpiresAt <= time.Now().Unix() {
		return grant, network.ErrClipboardServiceToken
	}
	return grant, nil
}
