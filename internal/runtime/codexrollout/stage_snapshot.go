package codexrollout

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
)

// Read one bounded, stable snapshot for both settlement and held projections.
// Inspect scanner and file errors even when parsing rejected a partial record:
// an I/O failure or concurrent change is not a durable identity conflict.
func (t HistoricalTurn) readStageSnapshot(ctx context.Context, file *os.File, parse func(*bufio.Scanner) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.ThreadID == "" || t.TurnID == "" || t.Cwd == "" || t.NotBefore <= 0 || t.NotAfter < t.NotBefore {
		return ErrStageContext
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > stageSnapshotMaxBytes {
		return ErrStageContext
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err != nil {
		return err
	}
	scan := bufio.NewScanner(io.NewSectionReader(file, 0, info.Size()))
	scan.Buffer(make([]byte, 4096), 1<<20)
	ok := last[0] == '\n' && parse(scan)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := scan.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return err
	}
	if err := verifySnapshot(file.Name(), file, info); err != nil {
		return err
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return io.ErrUnexpectedEOF
	}
	if !ok || scan.Err() != nil {
		return ErrStageContext
	}
	return ctx.Err()
}
