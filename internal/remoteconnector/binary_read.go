package remoteconnector

import (
	"encoding/binary"
	"encoding/json"
	"errors"
)

const CapabilityMountBinaryRead = "workspace.remotefs.binary_read.v1"
const binaryReadMagic = "RFS1"
const binaryReadHeaderLimit = 2048

type binaryReadHeader struct {
	ID       string           `json:"id"`
	EOF      bool             `json:"eof"`
	Metadata RemoteFSMetadata `json:"metadata"`
	Length   int              `json:"length"`
}

// BinaryReadAllowed binds the wire format to the operation of a pending RPC.
// Positional reads and native mount handle reads negotiate it independently.
func BinaryReadAllowed(op string, rangeRead, mountRead bool) bool {
	switch op {
	case OperationRemoteFSRead:
		return rangeRead
	case OperationMountRead, OperationMountWriteRead:
		return mountRead
	default:
		return false
	}
}

// EncodeBinaryRead transmits bounded raw file bytes, with a small metadata
// header. The frame is only legal on an explicitly negotiated session.
func EncodeBinaryRead(id string, r RemoteFSReadResult) ([]byte, error) {
	if len(id) == 0 || len(id) > 128 || len(r.Data) > RemoteFSMaxRead {
		return nil, errors.New("invalid binary read response")
	}
	header, err := json.Marshal(binaryReadHeader{ID: id, EOF: r.EOF, Metadata: r.Metadata, Length: len(r.Data)})
	if err != nil || len(header) > binaryReadHeaderLimit {
		return nil, errors.New("invalid binary read header")
	}
	raw := make([]byte, 6+len(header)+len(r.Data))
	copy(raw, binaryReadMagic)
	binary.BigEndian.PutUint16(raw[4:6], uint16(len(header)))
	copy(raw[6:], header)
	copy(raw[6+len(header):], r.Data)
	return raw, nil
}
func DecodeBinaryRead(raw []byte) (Message, error) {
	if len(raw) < 6 || string(raw[:4]) != binaryReadMagic {
		return Message{}, errors.New("invalid binary read frame")
	}
	size := int(binary.BigEndian.Uint16(raw[4:6]))
	if size <= 0 || size > binaryReadHeaderLimit || len(raw) < 6+size {
		return Message{}, errors.New("invalid binary read header size")
	}
	var h binaryReadHeader
	if err := json.Unmarshal(raw[6:6+size], &h); err != nil {
		return Message{}, err
	}
	data := raw[6+size:]
	if h.ID == "" || len(h.ID) > 128 || h.Length != len(data) || len(data) > RemoteFSMaxRead || h.Metadata.Kind != "file" || h.Metadata.Size < 0 {
		return Message{}, errors.New("invalid binary read payload")
	}
	return Message{Type: MessageResponse, ID: h.ID, BinaryRead: &RemoteFSReadResult{Data: data, EOF: h.EOF, Metadata: h.Metadata}}, nil
}
