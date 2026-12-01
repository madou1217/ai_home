package processpipe

import (
	"io"
	"time"
)

// Parent is the deadline-capable side of a local child standard-I/O pipe.
type Parent interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}
