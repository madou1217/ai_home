package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/remoteconnector"
)

func (fsys *filesystem) remoteFSRead(ctx context.Context, operation string, raw json.RawMessage) (any, error) {
	if operation == remoteconnector.OperationRemoteFSStat {
		var request remoteconnector.RemoteFSStatRequest
		if err := decodePayload(raw, &request); err != nil {
			return nil, err
		}
		result, err := remotefs.Stat(ctx, fsys.sandbox.root, request.Path)
		return result, remoteFSError(err)
	}
	var request remoteconnector.RemoteFSReadRequest
	if err := decodePayload(raw, &request); err != nil {
		return nil, err
	}
	result, err := remotefs.Read(ctx, fsys.sandbox.root, request)
	return result, remoteFSError(err)
}

func remoteFSError(err error) error {
	if err == nil {
		return nil
	}
	var protocolErr *remoteconnector.ProtocolError
	if errors.As(err, &protocolErr) {
		return err
	}
	if errors.Is(err, fs.ErrInvalid) {
		return remoteconnector.NewProtocolError(remoteconnector.CodeInvalidPayload, "invalid remote filesystem path or read range")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return remoteconnector.NewProtocolError(remoteconnector.CodeRequestTimeout, "remote filesystem request canceled or timed out")
	}
	return fileError(err)
}
