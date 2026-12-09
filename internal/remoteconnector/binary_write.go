package remoteconnector

import (
	"encoding/binary"
	"encoding/json"
	"errors"
)

const (
	binaryWriteMagic       = "RFS2"
	binaryWriteHeaderLimit = 4096

	BinaryReadMediaType  = "application/vnd.aih.rfs1+octet-stream"
	BinaryWriteMediaType = "application/vnd.aih.rfs2+octet-stream"
)

// BinaryWriteRequest carries a leased MountWriteHandleRequest without
// base64-encoding raw file bytes across WebSocket or loopback HTTP hops.
// Embedding MountLeaseRef and MountWriteHandleRequest keeps JSON serialization
// identical to the legacy map payload for mock clients and older peers.
type BinaryWriteRequest struct {
	MountLeaseRef
	MountWriteHandleRequest
}

type binaryWriteHeader struct {
	MessageID string `json:"messageId,omitempty"`
	RPCOp     string `json:"rpcOp"`
	Lease     string `json:"mountLease,omitempty"`
	ID        string `json:"id"`
	Handle    string `json:"handle"`
	Operation string `json:"operation"`
	Offset    int64  `json:"offset,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Length    int    `json:"length"`
}

// BinaryWriteAllowed reports whether an operation may use raw RFS2 binary
// framing over a negotiated connector WebSocket session.
func BinaryWriteAllowed(op string, mountBinaryWrite bool) bool {
	return mountBinaryWrite && op == OperationMountWriteHandle
}

// CanEncodeBinaryWrite reports whether req is eligible for RFS2 binary framing.
func CanEncodeBinaryWrite(req BinaryWriteRequest) bool {
	if req.ID == "" || req.Handle == "" || len(req.Data) == 0 || len(req.Data) > MaxMutationData {
		return false
	}
	return req.Operation == MutationWrite || req.Operation == MutationAppend
}

// EncodeBinaryWrite encodes a mount write handle RPC with raw payload bytes.
// msgID may be empty when framing over loopback HTTP (before the Hub assigns a
// WebSocket request ID) and must be non-empty on connector WebSocket frames.
func EncodeBinaryWrite(msgID, rpcOp string, req BinaryWriteRequest) ([]byte, error) {
	if len(msgID) > 128 || rpcOp != OperationMountWriteHandle || !CanEncodeBinaryWrite(req) {
		return nil, errors.New("invalid binary write request")
	}
	header, err := json.Marshal(binaryWriteHeader{
		MessageID: msgID,
		RPCOp:     rpcOp,
		Lease:     req.Lease,
		ID:        req.ID,
		Handle:    req.Handle,
		Operation: req.Operation,
		Offset:    req.Offset,
		Size:      req.Size,
		Length:    len(req.Data),
	})
	if err != nil || len(header) == 0 || len(header) > binaryWriteHeaderLimit {
		return nil, errors.New("invalid binary write header")
	}
	raw := make([]byte, 6+len(header)+len(req.Data))
	copy(raw, binaryWriteMagic)
	binary.BigEndian.PutUint16(raw[4:6], uint16(len(header)))
	copy(raw[6:], header)
	copy(raw[6+len(header):], req.Data)
	return raw, nil
}

// DecodeBinaryWrite decodes an RFS2 binary write frame into a Message whose
// BinaryWrite field carries the decoded request without JSON/base64 copies.
func DecodeBinaryWrite(raw []byte, requireMessageID bool) (Message, error) {
	if len(raw) < 6 || string(raw[:4]) != binaryWriteMagic {
		return Message{}, errors.New("invalid binary write frame")
	}
	size := int(binary.BigEndian.Uint16(raw[4:6]))
	if size <= 0 || size > binaryWriteHeaderLimit || len(raw) < 6+size {
		return Message{}, errors.New("invalid binary write header size")
	}
	var h binaryWriteHeader
	if err := json.Unmarshal(raw[6:6+size], &h); err != nil {
		return Message{}, err
	}
	data := raw[6+size:]
	if (requireMessageID && h.MessageID == "") || len(h.MessageID) > 128 || h.RPCOp != OperationMountWriteHandle {
		return Message{}, errors.New("invalid binary write routing")
	}
	if h.ID == "" || h.Handle == "" || (h.Operation != MutationWrite && h.Operation != MutationAppend) ||
		h.Length != len(data) || h.Length == 0 || h.Length > MaxMutationData {
		return Message{}, errors.New("invalid binary write payload")
	}
	req := &BinaryWriteRequest{
		MountLeaseRef: MountLeaseRef{Lease: h.Lease},
		MountWriteHandleRequest: MountWriteHandleRequest{
			ID:        h.ID,
			Handle:    h.Handle,
			Operation: h.Operation,
			Offset:    h.Offset,
			Size:      h.Size,
			Data:      data,
		},
	}
	return Message{
		Type:        MessageRequest,
		ID:          h.MessageID,
		Operation:   h.RPCOp,
		BinaryWrite: req,
	}, nil
}
