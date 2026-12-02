package clipboardruntime

import (
	"io"
	"os"
	"time"

	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// Headers retain their existing deadline. After authenticated preflight,
// payload I/O has an independent, bounded progress window. Only bytes actually
// read/written refresh the idle deadline; the absolute cap never moves.
const bulkPayloadIdle = 10 * time.Second
const bulkPayloadLimit = 60 * time.Second
const bulkPayloadStep = 16 << 10

func bulkPayloadDeadline(end time.Time) (time.Time, error) {
	now := time.Now()
	if !now.Before(end) {
		return time.Time{}, os.ErrDeadlineExceeded
	}
	deadline := now.Add(bulkPayloadIdle)
	if deadline.After(end) {
		deadline = end
	}
	return deadline, nil
}

func readBulkPayload(ch *nf.Channel, b []byte) error {
	end := time.Now().Add(bulkPayloadLimit)
	for len(b) > 0 {
		deadline, e := bulkPayloadDeadline(end)
		if e != nil {
			return e
		}
		if e = ch.SetReadDeadline(deadline); e != nil {
			return e
		}
		n, e := ch.Read(b[:min(len(b), bulkPayloadStep)])
		b = b[n:]
		if len(b) == 0 {
			return nil
		}
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return nil
}

func writeBulkPayload(ch *nf.Channel, b []byte) error {
	end := time.Now().Add(bulkPayloadLimit)
	for len(b) > 0 {
		deadline, e := bulkPayloadDeadline(end)
		if e != nil {
			return e
		}
		if e = ch.SetWriteDeadline(deadline); e != nil {
			return e
		}
		n, e := ch.Write(b[:min(len(b), bulkPayloadStep)])
		b = b[n:]
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return nil
}
