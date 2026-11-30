//go:build linux

package remoteworkspace

import (
	"encoding/binary"
	"errors"
	"io"
	"strings"
)

const maxClientHello = 64 * 1024

var errEgressTLS = errors.New("unapproved or unobservable TLS server name")

// Capture exactly the original TLS records (including fragmented
// ClientHello). Parse only the first handshake; never terminate or modify
// TLS. A subsequent HTTP Host inside encryption remains outside this
// network policy; it is not an application-level content filter.
func approvedClientHello(r io.Reader, host string) ([]byte, error) {
	raw := make([]byte, 0, 4096)
	handshake := make([]byte, 0, 4096)
	need := 4
	for records := 0; records < 32; records++ {
		var header [5]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, errEgressTLS
		}
		n := int(binary.BigEndian.Uint16(header[3:]))
		if header[0] != 22 || header[1] != 3 || header[2] > 4 || n < 1 || n > 16384 || len(raw)+5+n > maxClientHello+5*32 {
			return nil, errEgressTLS
		}
		fragment := make([]byte, n)
		if _, err := io.ReadFull(r, fragment); err != nil {
			return nil, errEgressTLS
		}
		raw = append(raw, header[:]...)
		raw = append(raw, fragment...)
		handshake = append(handshake, fragment...)
		if len(handshake) >= 4 {
			if handshake[0] != 1 {
				return nil, errEgressTLS
			}
			need = 4 + (int(handshake[1]) << 16) + (int(handshake[2]) << 8) + int(handshake[3])
			if need < 42 || need > maxClientHello {
				return nil, errEgressTLS
			}
		}
		if len(handshake) >= need && need > 4 {
			name, err := clientHelloName(handshake[4:need])
			if err != nil || name != strings.ToLower(host) {
				return nil, errEgressTLS
			}
			return raw, nil
		}
	}
	return nil, errEgressTLS
}

type helloCursor struct{ b []byte }

func (c *helloCursor) take(n int) ([]byte, bool) {
	if n < 0 || n > len(c.b) {
		return nil, false
	}
	out := c.b[:n]
	c.b = c.b[n:]
	return out, true
}
func (c *helloCursor) vector8() ([]byte, bool) {
	b, ok := c.take(1)
	if !ok {
		return nil, false
	}
	return c.take(int(b[0]))
}
func (c *helloCursor) u16() (uint16, bool) {
	b, ok := c.take(2)
	if !ok {
		return 0, false
	}
	return binary.BigEndian.Uint16(b), true
}
func (c *helloCursor) vector16() ([]byte, bool) {
	n, ok := c.u16()
	if !ok {
		return nil, false
	}
	return c.take(int(n))
}
func clientHelloName(body []byte) (string, error) {
	c := helloCursor{b: body}
	base, ok := c.take(34)
	if !ok || base[0] != 3 {
		return "", errEgressTLS
	}
	session, ok := c.vector8()
	if !ok || len(session) > 32 {
		return "", errEgressTLS
	}
	suites, ok := c.vector16()
	if !ok || len(suites) < 2 || len(suites)%2 != 0 {
		return "", errEgressTLS
	}
	compression, ok := c.vector8()
	if !ok || len(compression) == 0 {
		return "", errEgressTLS
	}
	ext, ok := c.vector16()
	if !ok || len(c.b) != 0 {
		return "", errEgressTLS
	}
	e := helloCursor{b: ext}
	name := ""
	seen := make(map[uint16]bool)
	for len(e.b) > 0 {
		kind, ok := e.u16()
		if !ok || seen[kind] {
			return "", errEgressTLS
		}
		seen[kind] = true
		data, ok := e.vector16()
		if !ok {
			return "", errEgressTLS
		}
		// Encrypted ClientHello's outer name is not proof of the intended
		// destination. No downgrade to trusting it as the inner name.
		if kind == 0xfe0d {
			return "", errEgressTLS
		}
		if kind != 0 {
			continue
		}
		s := helloCursor{b: data}
		list, ok := s.vector16()
		if !ok || len(s.b) != 0 || len(list) == 0 {
			return "", errEgressTLS
		}
		names := helloCursor{b: list}
		typ, ok := names.take(1)
		if !ok || typ[0] != 0 {
			return "", errEgressTLS
		}
		raw, ok := names.vector16()
		if !ok || len(names.b) != 0 || len(raw) == 0 || len(raw) > 253 {
			return "", errEgressTLS
		}
		name = strings.ToLower(string(raw))
		if _, err := allowedEgressHosts([]string{name}); err != nil {
			return "", errEgressTLS
		}
		if strings.TrimSpace(name) != name {
			return "", errEgressTLS
		}
	}
	if name == "" {
		return "", errEgressTLS
	}
	return name, nil
}
