//go:build windows

package processpipe

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"runtime"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// New returns a deadline-capable parent handle and a synchronous child
// standard-I/O handle. Anonymous Windows pipes do not support deadlines.
// Both ends are local, private, single-instance and created by this process.
func New(parentReads bool) (parent Parent, child *os.File, err error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, nil, err
	}
	name, err := windows.UTF16PtrFromString(`\\.\pipe\aih-process-stream-` + hex.EncodeToString(nonce[:]))
	if err != nil {
		return nil, nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;GA;;;" + sid + ")(A;;GA;;;SY)")
	if err != nil {
		return nil, nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	access, childAccess := uint32(windows.PIPE_ACCESS_OUTBOUND), uint32(windows.GENERIC_READ)
	if parentReads {
		access, childAccess = windows.PIPE_ACCESS_INBOUND, windows.GENERIC_WRITE
	}
	server, err := windows.CreateNamedPipe(name,
		access|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1, 65536, 65536, 0, &sa)
	runtime.KeepAlive(sd)
	if err != nil {
		return nil, nil, err
	}
	// Transfer handle ownership only after connecting both ends.
	keepServer := false
	defer func() {
		if !keepServer {
			_ = windows.CloseHandle(server)
		}
	}()
	client, err := windows.CreateFile(name, childAccess, 0, nil, windows.OPEN_EXISTING,
		windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return nil, nil, err
	}
	keepClient := false
	defer func() {
		if !keepClient {
			_ = windows.CloseHandle(client)
		}
	}()
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, nil, err
	}
	defer windows.CloseHandle(event)
	overlapped := windows.Overlapped{HEvent: event}
	// The client is already connected. ERROR_PIPE_CONNECTED is success.
	// An unexpected pending operation is cancelled and drained before
	// returning, so the OVERLAPPED and event cannot outlive their storage.
	err = windows.ConnectNamedPipe(server, &overlapped)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		_ = windows.CancelIoEx(server, &overlapped)
		var transferred uint32
		_ = windows.GetOverlappedResult(server, &overlapped, &transferred, true)
		return nil, nil, err
	}
	if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil, nil, err
	}
	// Use the existing Windows overlapped-I/O adapter. os.NewFile does not
	// reliably expose pipe deadlines on the supported Go runtimes.
	raw, err := winio.NewOpenFile(server)
	if err != nil {
		return nil, nil, err
	}
	keepServer = true
	p, ok := raw.(Parent)
	if !ok {
		_ = raw.Close()
		return nil, nil, os.ErrInvalid
	}
	parent = &windowsParent{Parent: p}
	child = os.NewFile(uintptr(client), "aih-process-child")
	if child == nil {
		_ = parent.Close()
		return nil, nil, os.ErrInvalid
	}
	keepClient = true
	return parent, child, nil
}

type windowsParent struct{ Parent }

func pipeError(err error) error {
	switch {
	case errors.Is(err, winio.ErrTimeout):
		return os.ErrDeadlineExceeded
	case errors.Is(err, winio.ErrFileClosed):
		return os.ErrClosed
	default:
		return err
	}
}

func (p *windowsParent) Read(b []byte) (int, error) {
	n, err := p.Parent.Read(b)
	return n, pipeError(err)
}

func (p *windowsParent) Write(b []byte) (int, error) {
	n, err := p.Parent.Write(b)
	return n, pipeError(err)
}

var _ Parent = (*windowsParent)(nil)
