// Package remotefs implements the authority-side, non-mirroring filesystem primitives.
package remotefs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/madou1217/ai_home/internal/remoteconnector"
)

func validPath(path string) bool {
	return fs.ValidPath(path) && !strings.ContainsAny(path, "\\\x00") && platformPathValid(path)
}

func metadata(info fs.FileInfo) remoteconnector.RemoteFSMetadata {
	kind := "other"
	switch {
	case info.IsDir():
		kind = "directory"
	case info.Mode().IsRegular():
		kind = "file"
	case info.Mode()&fs.ModeSymlink != 0:
		kind = "symlink"
	}
	return remoteconnector.RemoteFSMetadata{
		Mode: uint32(info.Mode()), Size: info.Size(),
		ModifiedNS: info.ModTime().UnixNano(), Kind: kind,
	}
}

func Stat(ctx context.Context, rootPath, path string) (remoteconnector.RemoteFSMetadata, error) {
	if err := ctx.Err(); err != nil {
		return remoteconnector.RemoteFSMetadata{}, err
	}
	if !validPath(path) {
		return remoteconnector.RemoteFSMetadata{}, fs.ErrInvalid
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return remoteconnector.RemoteFSMetadata{}, err
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if err != nil {
		return remoteconnector.RemoteFSMetadata{}, err
	}
	return metadata(info), nil
}

func Read(ctx context.Context, rootPath string, request remoteconnector.RemoteFSReadRequest) (remoteconnector.RemoteFSReadResult, error) {
	var result remoteconnector.RemoteFSReadResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !validPath(request.Path) || request.Offset < 0 || request.Length <= 0 || request.Length > remoteconnector.RemoteFSMaxRead {
		return result, fs.ErrInvalid
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return result, err
	}
	defer root.Close()
	// Stat before opening, and verify the opened descriptor again. Root
	// prevents path traversal even if a directory or symlink is replaced.
	info, err := root.Stat(request.Path)
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, fs.ErrInvalid
	}
	file, err := openRegular(root, request.Path)
	if err != nil {
		return result, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, fs.ErrInvalid
	}
	data := make([]byte, request.Length)
	n, err := file.ReadAt(data, request.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	after, err := file.Stat()
	if err != nil {
		return result, err
	}
	if mountMetadata(info) != mountMetadata(after) {
		return result, remoteconnector.NewProtocolError(remoteconnector.CodeVersionConflict, "file changed during positional read")
	}
	result.Data = data[:n]
	result.EOF = n < request.Length || request.Offset >= info.Size() || int64(n) >= info.Size()-request.Offset
	result.Metadata = metadata(after)
	return result, nil
}
