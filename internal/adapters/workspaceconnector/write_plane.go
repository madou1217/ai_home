package workspaceconnector

import (
	"context"
	"errors"
	"io/fs"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type writePlane interface {
	Close() error
	ValidateAuthority(string) error
	ResetSession() error
	WriteReady(context.Context) error
	WriteFeatures() []string
	MutationOutcome(context.Context, p.MountMutationOutcomeRequest) (p.MutationResult, error)
	Execute(context.Context, p.MutationRequest) (p.MutationResult, error)
	OpenWritable(context.Context, p.MountWriteOpenRequest) (p.MountOpenResult, error)
	WriteHandle(context.Context, p.MountWriteHandleRequest) (p.MutationResult, error)
	ReadWriteHandle(context.Context, p.MountReadRequest) (p.RemoteFSReadResult, error)
	StatWriteHandle(context.Context, p.MountHandleRequest) (p.MountMetadata, error)
	ReleaseWriteHandle(p.MountHandleRequest) error
}

func dispatchWritePlane(ctx context.Context, w writePlane, r p.Message) (any, error) {
	var out any
	var err error
	switch r.Operation {
	case p.OperationMountMutationOutcome:
		var in p.MountMutationOutcomeRequest
		if err = decodePayload(r.Payload, &in); err != nil {
			return nil, err
		}
		out, err = w.MutationOutcome(ctx, in)
	case p.OperationMountWriteStatus:
		out = p.MountWriteStatus{Ready: true, Features: w.WriteFeatures()}
		err = w.WriteReady(ctx)
	case p.OperationMountMutate:
		var in p.MutationRequest
		if err = decodePayload(r.Payload, &in); err != nil {
			return nil, err
		}
		out, err = w.Execute(ctx, in)
	case p.OperationMountWriteOpen:
		var in p.MountWriteOpenRequest
		if err = decodePayload(r.Payload, &in); err != nil {
			return nil, err
		}
		if remotefs.WriteScope(ctx) == "" {
			ctx = remotefs.WithWriteScope(ctx, "unscoped:"+uuid.NewString())
		}
		out, err = w.OpenWritable(ctx, in)
	case p.OperationMountWriteHandle:
		if r.BinaryWrite != nil {
			out, err = w.WriteHandle(ctx, r.BinaryWrite.MountWriteHandleRequest)
		} else {
			var in p.MountWriteHandleRequest
			if err = decodePayload(r.Payload, &in); err != nil {
				return nil, err
			}
			out, err = w.WriteHandle(ctx, in)
		}
	case p.OperationMountWriteRead:
		var in p.MountReadRequest
		if err = decodePayload(r.Payload, &in); err != nil {
			return nil, err
		}
		out, err = w.ReadWriteHandle(ctx, in)
	case p.OperationMountWriteStat, p.OperationMountWriteRelease:
		var in p.MountHandleRequest
		if err = decodePayload(r.Payload, &in); err != nil {
			return nil, err
		}
		if r.Operation == p.OperationMountWriteStat {
			out, err = w.StatWriteHandle(ctx, in)
		} else {
			out = struct{}{}
			err = w.ReleaseWriteHandle(in)
		}
	default:
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "unsupported experimental write operation")
	}
	switch {
	case errors.Is(err, journal.ErrUnresolved):
		return nil, p.NewProtocolError(p.CodeMutationUnresolved, "unresolved mutation; write admission blocked")
	case errors.Is(err, journal.ErrIdentityConflict):
		return nil, p.NewProtocolError(p.CodeVersionConflict, "operation ID payload mismatch")
	case errors.Is(err, fs.ErrInvalid):
		return nil, p.NewProtocolError(p.CodeInvalidPayload, "invalid write request")
	default:
		return out, remoteFSError(err)
	}
}
