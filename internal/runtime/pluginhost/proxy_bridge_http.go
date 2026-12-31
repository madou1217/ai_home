package pluginhost

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const processBridgeHeaderLimit = 64 << 10

var errBridgeRequest = errors.New("proxy bridge request rejected")

type processBridgeTarget struct {
	host string
	port int
}

type processBridgeRequest struct {
	target        processBridgeTarget
	connect       bool
	contentLength int64
	chunked       bool
	upgrade       string
	header, body  []byte // Slices of this original client's finite arrays.
}

func bridgeTarget(host, port string, defaultPort int) (processBridgeTarget, error) {
	t := processBridgeTarget{host: strings.ToLower(host), port: defaultPort}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return t, errBridgeRequest
		}
		t.port = n
	}
	if addr, err := netip.ParseAddr(t.host); err == nil {
		if addr.Zone() != "" || addr.Is4In6() || addr.IsUnspecified() || addr.IsMulticast() {
			return t, errBridgeRequest
		}
		t.host = addr.String()
	}
	if t.host == "" || len(t.host) > 253 || t.port < 1 || t.port > 65535 {
		return t, errBridgeRequest
	}
	return t, nil
}

func bridgeAuthority(raw string, defaultPort int) (processBridgeTarget, error) {
	if raw == "" || strings.ContainsAny(raw, "\r\n\x00 /?#@\\") {
		return processBridgeTarget{}, errBridgeRequest
	}
	if host, port, err := net.SplitHostPort(raw); err == nil {
		if port == "" {
			return processBridgeTarget{}, errBridgeRequest
		}
		if strings.HasPrefix(raw, "[") {
			if _, err := netip.ParseAddr(host); err != nil {
				return processBridgeTarget{}, errBridgeRequest
			}
		}
		return bridgeTarget(host, port, defaultPort)
	}
	if defaultPort > 0 && strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		host := raw[1 : len(raw)-1]
		if _, err := netip.ParseAddr(host); err == nil {
			return bridgeTarget(host, "", defaultPort)
		}
	}
	if defaultPort == 0 || strings.Contains(raw, ":") {
		return processBridgeTarget{}, errBridgeRequest
	}
	return bridgeTarget(raw, "", defaultPort)
}

// Parse one finite proxy request. All tunnel/body bytes are then streamed to
// the one authorized TCP target; never a direct connection or TLS terminator.
func parseProcessBridgeRequest(raw, output []byte) (processBridgeRequest, error) {
	var request processBridgeRequest
	end := bytes.Index(raw, []byte("\r\n\r\n"))
	if end < 0 || end+4 > processBridgeHeaderLimit || bytes.Count(raw[:end], []byte("\r\n")) > 128 {
		return request, errBridgeRequest
	}
	lines := bytes.Split(raw[:end], []byte("\r\n"))
	if len(lines) == 0 || len(lines) > 129 || len(lines[0]) > 8192 {
		return request, errBridgeRequest
	}
	method, tail, firstSpace := strings.Cut(string(lines[0]), " ")
	uriText, version, secondSpace := strings.Cut(tail, " ")
	parts := [3]string{method, uriText, version}
	if !firstSpace || !secondSpace || !bridgeHTTPToken(method) || (version != "HTTP/1.1" && version != "HTTP/1.0") {
		return request, errBridgeRequest
	}
	request.connect = parts[0] == "CONNECT"
	if request.connect {
		var err error
		request.target, err = bridgeAuthority(parts[1], 0)
		if err != nil {
			return request, err
		}
	} else {
		uri, err := url.ParseRequestURI(parts[1])
		if err != nil || uri.Scheme != "http" || uri.Host == "" || uri.User != nil || uri.Fragment != "" || uri.Opaque != "" {
			return request, errBridgeRequest
		}
		request.target, err = bridgeAuthority(uri.Host, 80)
		if err != nil {
			return request, err
		}
		line := parts[0] + " " + uri.RequestURI() + " " + parts[2] + "\r\n"
		if len(line) > len(output) {
			return request, errBridgeRequest
		}
		output = append(output[:0], line...)
	}
	seenHost, seenLength, seenTransfer, seenUpgrade, connectionUpgrade := false, false, false, false, false
	for _, line := range lines[1:] {
		colon := bytes.IndexByte(line, ':')
		if colon < 1 || !bridgeHTTPToken(string(line[:colon])) || !bridgeHTTPValue(line[colon+1:]) {
			return request, errBridgeRequest
		}
		name := strings.ToLower(string(line[:colon]))
		value := strings.TrimSpace(string(line[colon+1:]))
		switch name {
		case "content-length":
			if seenLength || seenTransfer || value == "" || len(value) > 20 {
				return request, errBridgeRequest
			}
			for _, c := range value {
				if c < '0' || c > '9' {
					return request, errBridgeRequest
				}
			}
			length, err := strconv.ParseInt(value, 10, 64)
			if err != nil || length < 0 {
				return request, errBridgeRequest
			}
			request.contentLength = length
			seenLength = true
		case "transfer-encoding":
			if seenTransfer || seenLength || !strings.EqualFold(value, "chunked") {
				return request, errBridgeRequest
			}
			seenTransfer, request.chunked = true, true
		case "upgrade":
			if seenUpgrade || !bridgeUpgradeProtocol(value) {
				return request, errBridgeRequest
			}
			seenUpgrade, request.upgrade = true, value
		case "connection":
			for remaining := value; remaining != ""; {
				token, rest, _ := strings.Cut(remaining, ",")
				remaining = rest
				switch strings.ToLower(strings.TrimSpace(token)) {
				case "close", "keep-alive":
				case "upgrade":
					connectionUpgrade = true
				default:
					return request, errBridgeRequest
				}
			}
		}

		if name == "host" {
			if seenHost {
				return request, errBridgeRequest
			}
			seenHost = true
			defaultPort := 80
			if request.connect {
				defaultPort = 0
			}
			host, err := bridgeAuthority(strings.TrimSpace(string(line[colon+1:])), defaultPort)
			if err != nil || host != request.target {
				return request, errBridgeRequest
			}
		}
		if name == "trailer" {
			// Advertise only the same allowed trailers that the bounded body
			// forwarder will actually emit. Never a proxy-credential trailer.
			value, err := bridgeTrailerDeclaration(value)
			if err != nil {
				return request, err
			}
			if value == "" {
				continue
			}
			line = []byte("Trailer: " + value)
		}
		if request.connect || name == "proxy-authorization" || name == "proxy-connection" || name == "connection" {
			continue
		}
		if len(output)+len(line)+2+len("Connection: Upgrade\r\n\r\n") > cap(output) {
			return request, errBridgeRequest
		}
		output = append(output, line...)
		output = append(output, '\r', '\n')
	}
	if !request.connect {
		if !seenHost {
			if version == "HTTP/1.1" {
				return request, errBridgeRequest
			}
			hostLine := "Host: " + net.JoinHostPort(request.target.host, strconv.Itoa(request.target.port)) + "\r\n"
			if len(output)+len(hostLine)+len("Connection: Upgrade\r\n\r\n") > cap(output) {
				return request, errBridgeRequest
			}
			output = append(output, hostLine...)
		}
		if seenUpgrade != connectionUpgrade {
			return request, errBridgeRequest
		}
		if connectionUpgrade {
			output = append(output, "Connection: Upgrade\r\n\r\n"...)
		} else {
			output = append(output, "Connection: close\r\n\r\n"...)
		}
		request.header = output
	}
	request.body = raw[end+4:]
	return request, nil
}

func bridgeHTTPToken(value string) bool {
	if value == "" {
		return false
	}
	for _, c := range value {
		if c < 33 || c > 126 || strings.ContainsRune("()<>@,;:\\\"/[]?={} ", c) {
			return false
		}
	}
	return true
}

func bridgeHTTPValue(value []byte) bool {
	for _, c := range value {
		if (c < 32 && c != '\t') || c == 127 {
			return false
		}
	}
	return true
}

func bridgeUpgradeProtocol(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	name, version, slash := strings.Cut(value, "/")
	return bridgeHTTPToken(name) && (!slash || bridgeHTTPToken(version))
}

func bridgeTrailerAllowed(name string) bool {
	switch strings.ToLower(name) {
	case "proxy-authorization", "proxy-authenticate", "proxy-connection", "connection", "host", "content-length", "transfer-encoding", "trailer", "upgrade":
		return false
	}
	return true
}

func bridgeTrailerDeclaration(value string) (string, error) {
	var clean strings.Builder
	for remaining := value; remaining != ""; {
		name, rest, _ := strings.Cut(remaining, ",")
		remaining = rest
		name = strings.TrimSpace(name)
		if !bridgeHTTPToken(name) {
			return "", errBridgeRequest
		}
		if bridgeTrailerAllowed(name) {
			if clean.Len() > 0 {
				clean.WriteString(", ")
			}
			clean.WriteString(name)
		}
	}
	return clean.String(), nil
}
