package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const nativeEnrollmentReceiptName = "native-enrollment-v1.json"

type nativeEnrollmentReceipt struct {
	Version      int    `json:"version"`
	Profile      string `json:"profile"`
	Endpoint     string `json:"endpoint"`
	Root         string `json:"root"`
	RootIdentity string `json:"rootIdentity"`
	State        string `json:"state"`
	CodeHash     string `json:"codeHash"`
	Token        string `json:"token"`
}

func receiptDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func readEnrollmentReceipt(name string) (nativeEnrollmentReceipt, error) {
	var r nativeEnrollmentReceipt
	if err := journal.ValidatePrivateFile(name); err != nil {
		return r, err
	}
	before, err := os.Lstat(name)
	if err != nil {
		return r, err
	}
	f, err := os.Open(name)
	if err != nil {
		return r, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || after.Size() < 1 || after.Size() > 16384 {
		return r, errors.New("invalid native enrollment receipt")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(raw) > 16384 || int64(len(raw)) != after.Size() || json.Unmarshal(raw, &r) != nil {
		return nativeEnrollmentReceipt{}, errors.New("invalid native enrollment receipt")
	}
	digest, err := hex.DecodeString(r.CodeHash)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != r.CodeHash || r.Version != 1 || !p.ValidEnrollmentToken(r.Token) {
		return nativeEnrollmentReceipt{}, errors.New("invalid native enrollment receipt identity")
	}
	return r, nil
}
func nativeEnrollmentReceiptFor(ctx context.Context, profile, endpoint, root, state, code string) (nativeEnrollmentReceipt, error) {
	var out nativeEnrollmentReceipt
	if err := journal.ValidatePrivateDirectory(state); err != nil {
		return out, err
	}
	a, err := remotefs.NewAuthority(root)
	if err != nil {
		return out, err
	}
	defer a.Close()
	raw, _ := json.Marshal(p.MountPathRequest{Path: "."})
	value, err := a.Execute(ctx, p.OperationMountLookup, raw)
	md, ok := value.(p.MountMetadata)
	if err != nil || !ok || md.Kind != "directory" || md.Identity == "" {
		return out, errors.New("native enrollment root identity unavailable")
	}
	name := filepath.Join(state, nativeEnrollmentReceiptName)
	validate := func(r nativeEnrollmentReceipt) (nativeEnrollmentReceipt, error) {
		if r.Profile != profile || !equalWorkspaceEndpoint(r.Endpoint, endpoint) || r.Root != root || r.RootIdentity != md.Identity || r.State != state || (code != "" && r.CodeHash != receiptDigest(code)) {
			return nativeEnrollmentReceipt{}, errors.New("native enrollment receipt scope differs; do not reuse state for a different enrollment")
		}
		if err := syncNativeEnrollmentReceipt(state, name); err != nil {
			return nativeEnrollmentReceipt{}, err
		}
		return r, nil
	}
	out, err = readEnrollmentReceipt(name)
	if err == nil {
		return validate(out)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nativeEnrollmentReceipt{}, err
	}
	if code == "" {
		return nativeEnrollmentReceipt{}, errors.New("native enrollment requires original --code or an existing enrollment receipt")
	}
	if !p.ValidEnrollmentToken(code) {
		return nativeEnrollmentReceipt{}, errors.New("invalid native enrollment code")
	}
	// An older bound authority with a missing local credential must not
	// accidentally claim a second workspace merely by changing state.
	for _, file := range []string{"operations.sqlite3", "namespace-retained"} {
		if _, e := os.Lstat(filepath.Join(state, file)); e == nil {
			return nativeEnrollmentReceipt{}, errors.New("existing authority state requires its original connector identity")
		} else if !errors.Is(e, os.ErrNotExist) {
			return nativeEnrollmentReceipt{}, e
		}
	}
	var entropy [32]byte
	if _, err = rand.Read(entropy[:]); err != nil {
		return out, err
	}
	out = nativeEnrollmentReceipt{Version: 1, Profile: profile, Endpoint: endpoint, Root: root, RootIdentity: md.Identity, State: state, CodeHash: receiptDigest(code), Token: base64.RawURLEncoding.EncodeToString(entropy[:])}
	data, err := json.Marshal(out)
	if err != nil {
		return nativeEnrollmentReceipt{}, err
	}
	f, err := os.CreateTemp(state, ".native-enrollment-")
	if err != nil {
		return nativeEnrollmentReceipt{}, err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return nativeEnrollmentReceipt{}, err
	}
	n, e := f.Write(data)
	if e != nil || n != len(data) {
		f.Close()
		return nativeEnrollmentReceipt{}, errors.New("cannot persist native enrollment receipt")
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return nativeEnrollmentReceipt{}, err
	}
	if err = journal.ValidatePrivateFile(temp); err != nil {
		return nativeEnrollmentReceipt{}, err
	}
	if err = publishNativeEnrollmentReceipt(temp, name); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return nativeEnrollmentReceipt{}, err
		}
	}
	actual, err := readEnrollmentReceipt(name)
	if err != nil {
		return nativeEnrollmentReceipt{}, err
	}
	return validate(actual)
}
