package clipboardruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

const FabricTextService network.ServiceID = "clipboard-text"
const fabricTextMax = 64 * 1024
const fabricTextWireMax = 400 * 1024

type fabricTextMessage struct {
	SHA  string `json:"sha256"`
	Text string `json:"text"`
}

func writeTextFrame(w io.Writer, data []byte) error {
	if len(data) == 0 || len(data) > fabricTextWireMax {
		return clipboard.ErrItemTooLarge
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(data)))
	if _, e := io.Copy(w, bytes.NewReader(size[:])); e != nil {
		return e
	}
	_, e := io.Copy(w, bytes.NewReader(data))
	return e
}
func readTextFrame(r io.Reader) ([]byte, error) {
	var size [4]byte
	if _, e := io.ReadFull(r, size[:]); e != nil {
		return nil, e
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > fabricTextWireMax {
		return nil, clipboard.ErrItemTooLarge
	}
	data := make([]byte, int(n))
	_, e := io.ReadFull(r, data)
	return data, e
}
func decodeFabricText(data []byte) (fabricTextMessage, error) {
	var v fabricTextMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if e := dec.Decode(&v); e != nil {
		return v, e
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return v, clipboard.ErrInvalidInput
	}
	if len(v.Text) == 0 || len(v.Text) > fabricTextMax || !utf8.ValidString(v.Text) || clipboard.NormalizeText(v.Text) != v.Text {
		return v, clipboard.ErrInvalidInput
	}
	hash := sha256.Sum256([]byte(v.Text))
	if hex.EncodeToString(hash[:]) != v.SHA {
		return v, ErrSyncSHAMismatch
	}
	return v, nil
}

// SendFabricText sends exactly one explicitly selected, materialized text item.
// No automatic retry, no remote management key, no read or paste capability.
func SendFabricText(ctx context.Context, s *clipboard.Service, d *networkfabric.Dialer, req network.Request, itemID string) error {
	if s == nil || d == nil || req.Service != FabricTextService {
		return network.ErrService
	}
	item, e := s.Get(ctx, itemID)
	if e != nil {
		return e
	}
	if item.Deleted || !item.Materialized || item.Kind != clipboard.KindText || item.ByteSize <= 0 || item.ByteSize > fabricTextMax {
		return clipboard.ErrInvalidInput
	}
	payload, e := BuildSyncPayload(ctx, s, item)
	if e != nil {
		return e
	}
	msg := fabricTextMessage{SHA: item.SHA256, Text: payload.Text}
	raw, e := json.Marshal(msg)
	if e != nil {
		return e
	}
	if _, e = decodeFabricText(raw); e != nil {
		return e
	}
	ch, e := d.DialPath(ctx, req)
	if e != nil {
		return e
	}
	defer ch.Close()
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	if e = ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return e
	}
	if e = writeTextFrame(ch, raw); e != nil {
		return e
	}
	// Receiver returns the exact content digest only after successful ingest.
	ack, e := readTextFrame(ch)
	if e != nil {
		return e
	}
	if string(ack) != msg.SHA {
		return errors.New("clipboard_fabric_receipt_mismatch")
	}
	return nil
}

// ServeFabricText accepts only the service-specific TLS ALPN and peer scope.
// It stores history via the existing application service; never pastes.
func ServeFabricText(ctx context.Context, l net.Listener, m *networkfabric.Manager, s *clipboard.Service) error {
	if l == nil || m == nil || s == nil {
		return network.ErrService
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer func() { stop(); l.Close(); wg.Wait() }()
	for {
		raw, e := l.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		wg.Add(1)
		go func(raw net.Conn) {
			defer wg.Done()
			defer func() { <-slots }()
			defer raw.Close()
			stop := context.AfterFunc(ctx, func() { raw.Close() })
			defer stop()
			ch, e := m.Accept(ctx, raw, FabricTextService)
			if e != nil {
				return
			}
			defer ch.Close()
			if e = ch.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
				return
			}
			data, e := readTextFrame(ch)
			if e != nil {
				return
			}
			msg, e := decodeFabricText(data)
			if e != nil {
				return
			}
			// No supplied source metadata or remote ID is trusted. Derive from mTLS.
			now := time.Now().UnixMilli()
			input, e := VerifyAndDecodePayload(msg.SHA, SyncPayload{Kind: clipboard.KindText, Text: msg.Text}, now)
			if e != nil {
				return
			}
			input.SourceDevice = string(ch.Peer())
			input.SourceApp = "aih-fabric"
			input.SyncedAtMs = now
			ingestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if _, e = s.Ingest(ingestCtx, input); e != nil {
				return
			}
			_ = writeTextFrame(ch, []byte(msg.SHA))
		}(raw)
	}
}
