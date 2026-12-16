package sshremote

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"os"
	"time"

	"golang.org/x/crypto/ssh"
)

// LoginBinding supplements the caller's static connection digest with the
// effective username and dynamic identities for one hop. Never retain signers.
type LoginBinding [sha256.Size]byte

// LoginBinding uses the same resolution as the handshake. The caller's
// configuration already covers passwords, inline keys and the jump chain.
func (config Config) LoginBinding(ctx context.Context) (LoginBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	user, err := config.userName()
	if err != nil {
		return LoginBinding{}, err
	}
	h := config.loginHash(user)
	_, closers, err := config.authMethods(ctx, h)
	closeAll(closers)
	if err != nil {
		return LoginBinding{}, err
	}
	if err := ctx.Err(); err != nil {
		return LoginBinding{}, err
	}
	return LoginBinding(h.Sum(nil)), nil
}

func (config Config) loginHash(user string) hash.Hash {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q\n", user, config.authType())
	return h
}

func recordSigners(h hash.Hash, source string, keys []ssh.Signer) {
	fmt.Fprintf(h, "%s %d\n", source, len(keys))
	for _, signer := range keys {
		key := sha256.Sum256(signer.PublicKey().Marshal())
		h.Write(key[:])
	}
}

// Verify the actual signer set before opening any network connection. The
// lookup must not be repeated between this check and authentication.
func (config Config) dialAuth(ctx context.Context, user string) ([]ssh.AuthMethod, []io.Closer, error) {
	if config.ExpectedLogin == nil {
		return config.authMethods(ctx, nil)
	}
	h := config.loginHash(user)
	methods, closers, err := config.authMethods(ctx, h)
	if err == nil && LoginBinding(h.Sum(nil)) != *config.ExpectedLogin {
		closeAll(closers)
		return nil, nil, newError(CodeInvalidConfig, "SSH 登录身份已变化，请重新连接", nil)
	}
	return methods, closers, err
}

func readIdentityFile(path string, bounded bool) ([]byte, error) {
	if !bounded {
		return os.ReadFile(path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil, newError(CodeKeyInvalid, "SSH 身份文件无效", err)
	}
	return data, nil
}
