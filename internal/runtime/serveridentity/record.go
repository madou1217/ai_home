// Package serveridentity publishes the public Go daemon's non-secret runtime identity.
package serveridentity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Instance identifies the daemon that published the listener record for a home.
// The enclosing record's version is the schema version, not a product version.
type Instance struct {
	PID        int    `json:"pid"`
	AIHomeDir  string `json:"aiHomeDir"`
	Executable string `json:"executable"`
	SHA256     string `json:"binarySha256"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	StartedAt  string `json:"startedAt"`
	StartID    string `json:"processStartId"`
}

// Read accepts listener hints from older records without treating them as proof of ownership.
func Read(home string) (Instance, error) {
	var record Instance
	const sizeLimit = 64 << 10
	path := filepath.Join(home, "run", "go-server-runtime.json")
	info, err := os.Lstat(path)
	if err != nil {
		return record, err
	}
	if !info.Mode().IsRegular() || info.Size() > sizeLimit {
		return record, errors.New("invalid server runtime record")
	}
	f, err := os.Open(path)
	if err != nil {
		return record, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, sizeLimit+1))
	if err != nil {
		return record, err
	}
	if len(raw) > sizeLimit {
		return record, errors.New("server runtime record too large")
	}
	if err = json.Unmarshal(raw, &record); err != nil {
		return Instance{}, err
	}
	return record, nil
}

// Verify checks the selected directory and the OS process instance, including PID reuse.
func (record Instance) Verify(ctx context.Context, home string) error {
	if record.PID <= 0 || record.StartID == "" || !filepath.IsAbs(record.AIHomeDir) {
		return errors.New("runtime record has no complete process identity")
	}
	wanted, err := os.Stat(home)
	if err != nil {
		return err
	}
	actual, err := os.Stat(record.AIHomeDir)
	if err != nil {
		return err
	}
	if !os.SameFile(wanted, actual) {
		return errors.New("runtime record belongs to a different AIH_HOME")
	}
	start, err := processStartID(ctx, record.PID)
	if err != nil {
		return fmt.Errorf("cannot verify daemon PID %d: %w", record.PID, err)
	}
	if start != record.StartID {
		return errors.New("daemon process start identity has changed")
	}
	return nil
}

// Publish is called only by the listening daemon, never MCP/remote helper modes.
// Cleanup removes only this process's unchanged record; a successor's record wins.
func Publish(aiHomeDir string, address net.Addr) (func(), error) {
	home, err := filepath.Abs(aiHomeDir)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(binary); err == nil {
		binary = resolved
	}
	file, err := os.Open(binary)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	file.Close()
	if copyErr != nil {
		return nil, copyErr
	}
	host, portText, err := net.SplitHostPort(address.String())
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid public daemon port")
	}
	startID, err := processStartID(context.Background(), os.Getpid())
	if err != nil {
		return nil, err
	}
	record := struct {
		Version int `json:"version"`
		Instance
	}{Version: 1, Instance: Instance{
		PID:        os.Getpid(),
		AIHomeDir:  home,
		Executable: binary,
		SHA256:     hex.EncodeToString(hash.Sum(nil)),
		Host:       host,
		Port:       port,
		StartedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		StartID:    startID,
	}}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	target := filepath.Join(dir, "go-server-runtime.json")
	temp, err := os.CreateTemp(dir, ".go-server-runtime-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(encoded); err != nil {
		temp.Close()
		return nil, err
	}
	if err := temp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(temp.Name(), target); err != nil {
		return nil, err
	}
	return func() {
		if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, encoded) {
			_ = os.Remove(target)
		}
	}, nil
}
