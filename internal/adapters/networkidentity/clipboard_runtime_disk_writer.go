package networkidentity

import (
	"context"
	"errors"
	"io"
)

// Only complete, individually authenticated records enter this write buffer.
// Completed runs release it; no read is ever served from these bytes.
const runtimeDiskWriteBufferBytes = (32 << 10) / runtimeDiskRecordBytes * runtimeDiskRecordBytes

type runtimeDiskWriter struct {
	ctx     context.Context
	pending [runtimeDiskWriteBufferBytes]byte
	used    int
	offset  int64
}

// The first write, flush or construction-context failure poisons this run.
// In particular, cleanup must never retry a partially written batch.
func (d *runtimeHistoryDisk) failWrite(err error) error {
	if d.writeErr == nil {
		d.writeErr = err
	}
	return d.writeErr
}

func (d *runtimeHistoryDisk) bufferRecord(ctx context.Context, record *[runtimeDiskRecordBytes]byte) error {
	if e := ctx.Err(); e != nil {
		return d.failWrite(e)
	}
	if d.writer == nil {
		// Each existing builder uses one construction context. Retain it
		// until completion so close cannot flush after its cancellation.
		d.writer = &runtimeDiskWriter{ctx: ctx, offset: d.count * runtimeDiskRecordBytes}
	}
	w := d.writer
	if e := w.ctx.Err(); e != nil {
		return d.failWrite(e)
	}
	if w.used+len(record) > len(w.pending) {
		if e := d.flushWrites(ctx); e != nil {
			return e
		}
	}
	copy(w.pending[w.used:], record[:])
	w.used += len(record)
	return nil
}

func (d *runtimeHistoryDisk) flushWrites(ctx context.Context) error {
	if d.writeErr != nil {
		return d.writeErr
	}
	if e := ctx.Err(); e != nil {
		if d.writer != nil {
			return d.failWrite(e)
		}
		return e
	}
	w := d.writer
	if w == nil {
		return nil
	}
	if e := w.ctx.Err(); e != nil {
		return d.failWrite(e)
	}
	if w.used == 0 {
		return nil
	}
	n, e := d.file.WriteAt(w.pending[:w.used], w.offset)
	if n != w.used {
		e = errors.Join(e, io.ErrShortWrite)
	}
	if e != nil {
		return d.failWrite(e)
	}
	w.offset += int64(w.used)
	clear(w.pending[:w.used])
	w.used = 0
	if e = ctx.Err(); e != nil {
		return d.failWrite(e)
	}
	if e = w.ctx.Err(); e != nil {
		return d.failWrite(e)
	}
	return nil
}

// Flush before the existing verification reads and any completed-run return
// or publication. Keeping buffers off completed inputs bounds all live runs,
// not just the currently produced output.
func (d *runtimeHistoryDisk) finishWrites(ctx context.Context) error {
	if e := d.flushWrites(ctx); e != nil {
		return e
	}
	d.clearWriter()
	return nil
}

func (d *runtimeHistoryDisk) clearWriter() {
	if d.writer != nil {
		clear(d.writer.pending[:])
		d.writer.ctx = nil
		d.writer = nil
	}
}
