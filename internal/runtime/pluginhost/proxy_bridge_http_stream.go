package pluginhost

import (
	"bufio"
	"bytes"
	"io"
	"strconv"
	"strings"
	"time"
)

// One ordinary HTTP message, never an unframed second request. Buffered input
// beyond Content-Length/chunk termination stays private and is not forwarded.
// Only a validated upstream101 permits a subsequent application byte stream.
func (a *processBridgeClient) serveOrdinaryHTTP(request processBridgeRequest) error {
	source := bufio.NewReaderSize(io.MultiReader(bytes.NewReader(request.body), a.input.conn), 32768)
	joined := make(chan struct{})
	decision := make(chan bool, 1)
	go func() {
		if request.upgrade == "" {
			defer close(joined)
			direction := make(chan struct{})
			a.pump(a.output.conn, a.input.conn, a.relay[1][:], &a.bytesDown, direction)
			// Response EOF is terminal for this one non-upgrade request; do
			// not strand a half-upload after an early final origin response.
			a.finishOrdinaryResponse()
			return
		}
		a.forwardUpgradeResponse(request.upgrade, decision, joined)
	}()
	var err error
	if request.chunked {
		err = a.forwardChunkedRequest(source)
	} else {
		err = a.forwardBodyBytes(source, request.contentLength)
	}
	if err != nil {
		a.recordError(brokerError("plugin_proxy_bridge_request_failed"))
		a.stop()
		<-joined
		return brokerError("plugin_proxy_bridge_request_failed")
	}
	upgraded := false
	if request.upgrade != "" {
		select {
		case upgraded = <-decision:
		case <-a.ctx.Done():
			a.stop()
			<-joined
			return brokerError("plugin_host_parent_expired")
		}
	}
	if upgraded {
		// This is actual negotiated protocol data, not HTTP pipelining. The
		// buffered reader preserves any early protocol bytes without loss.
		upDone := make(chan struct{})
		a.pump(source, a.output.conn, a.relay[0][:], &a.bytesUp, upDone)
	} else if closer, ok := a.output.conn.(interface{ CloseWrite() error }); !ok || closer.CloseWrite() != nil {
		a.recordError(brokerError("plugin_proxy_bridge_relay_failed"))
		a.stop()
	}
	<-joined // Original downstream direction, including response headers/body.
	return nil
}

func (a *processBridgeClient) forwardBodyBytes(source io.Reader, count int64) error {
	for count > 0 {
		next := int64(len(a.relay[0]))
		if count < next {
			next = count
		}
		n, err := io.ReadFull(source, a.relay[0][:int(next)])
		if err != nil {
			return err
		}
		if a.ctx.Err() != nil || !a.admitted() || writeBridgeBytes(a.output.conn, a.relay[0][:n]) != nil {
			return errBridgeRequest
		}
		a.bytesUp.Add(uint64(n))
		count -= int64(n)
	}
	return nil
}

// Chunk payload is streamed, never buffered in full. Metadata/trailers use the
// original finite header array. Extensions are validated and stripped, and
// allowed trailer fields are individually filtered just like initial headers.
func (a *processBridgeClient) forwardChunkedRequest(source *bufio.Reader) error {
	lineBuffer := a.header[:4096]
	for {
		line, err := readBridgeCRLF(source, lineBuffer)
		if err != nil {
			return err
		}
		sizeText, extension, hasExtension := strings.Cut(string(line[:len(line)-2]), ";")
		if len(sizeText) == 0 || len(sizeText) > 16 || (hasExtension && !bridgeHTTPValue([]byte(extension))) {
			return errBridgeRequest
		}
		for _, c := range sizeText {
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return errBridgeRequest
			}
		}
		size, parseErr := strconv.ParseInt(sizeText, 16, 64)
		if parseErr != nil || size < 0 {
			return errBridgeRequest
		}
		if writeBridgeBytes(a.output.conn, []byte(strconv.FormatInt(size, 16)+"\r\n")) != nil {
			return errBridgeRequest
		}
		if size == 0 {
			break
		}
		if err := a.forwardBodyBytes(source, size); err != nil {
			return err
		}
		if _, err := io.ReadFull(source, lineBuffer[:2]); err != nil || !bytes.Equal(lineBuffer[:2], []byte("\r\n")) || writeBridgeBytes(a.output.conn, lineBuffer[:2]) != nil {
			return errBridgeRequest
		}
	}
	used := 0
	for fields := 0; fields <= 128; fields++ {
		line, err := readBridgeCRLF(source, lineBuffer)
		used += len(line)
		if err != nil || used > processBridgeHeaderLimit {
			return errBridgeRequest
		}
		if len(line) == 2 {
			return writeBridgeBytes(a.output.conn, []byte("\r\n"))
		}
		field := line[:len(line)-2]
		colon := bytes.IndexByte(field, ':')
		if colon < 1 || !bridgeHTTPToken(string(field[:colon])) || !bridgeHTTPValue(field[colon+1:]) {
			return errBridgeRequest
		}
		if bridgeTrailerAllowed(string(field[:colon])) && writeBridgeBytes(a.output.conn, line) != nil {
			return errBridgeRequest
		}
	}
	return errBridgeRequest
}

func readBridgeCRLF(source *bufio.Reader, arena []byte) ([]byte, error) {
	for n := 0; n < len(arena); n++ {
		b, err := source.ReadByte()
		if err != nil {
			return nil, err
		}
		arena[n] = b
		if b == '\n' {
			if n == 0 || arena[n-1] != '\r' {
				return nil, errBridgeRequest
			}
			return arena[:n+1], nil
		}
	}
	return nil, errBridgeRequest
}

func (a *processBridgeClient) forwardUpgradeResponse(protocol string, decision chan<- bool, joined chan struct{}) {
	decided := false
	defer func() {
		if !decided {
			decision <- false
		}
		close(joined)
	}()
	source := bufio.NewReaderSize(a.output.conn, 32768)
	for interim := 0; interim < 9; interim++ {
		used := 0
		for used < len(a.responseHeader) {
			line, err := readBridgeCRLF(source, a.responseHeader[used:])
			if err != nil {
				a.recordError(brokerError("plugin_proxy_bridge_response_failed"))
				a.stop()
				return
			}
			used += len(line)
			if len(line) == 2 {
				break
			}
		}
		header := a.responseHeader[:used]
		status, upgraded, err := validateBridgeUpgradeResponse(header, protocol)
		if err != nil || writeBridgeBytes(a.input.conn, header) != nil {
			a.recordError(brokerError("plugin_proxy_bridge_response_failed"))
			a.stop()
			return
		}
		a.bytesDown.Add(uint64(len(header)))
		if status >= 100 && status < 200 && status != 101 {
			continue
		}
		decision <- upgraded
		decided = true
		// Downstream body/protocol uses the same original reader so buffered
		// bytes behind101 are not lost. No second downstream task is adopted.
		done := make(chan struct{})
		a.pump(source, a.input.conn, a.relay[1][:], &a.bytesDown, done)
		if !upgraded {
			a.finishOrdinaryResponse()
		}
		return
	}
	a.recordError(brokerError("plugin_proxy_bridge_response_failed"))
	a.stop()
}

func validateBridgeUpgradeResponse(header []byte, protocol string) (int, bool, error) {
	if !bytes.HasSuffix(header, []byte("\r\n\r\n")) || bytes.Count(header, []byte("\r\n")) > 130 {
		return 0, false, errBridgeRequest
	}
	lines := bytes.Split(header[:len(header)-4], []byte("\r\n"))
	version, tail, ok := strings.Cut(string(lines[0]), " ")
	statusText, _, _ := strings.Cut(tail, " ")
	status, err := strconv.Atoi(statusText)
	if !ok || (version != "HTTP/1.0" && version != "HTTP/1.1") || err != nil || len(statusText) != 3 || status < 100 || status > 599 {
		return 0, false, errBridgeRequest
	}
	selected, connectionUpgrade := "", false
	for _, line := range lines[1:] {
		colon := bytes.IndexByte(line, ':')
		if colon < 1 || !bridgeHTTPToken(string(line[:colon])) || !bridgeHTTPValue(line[colon+1:]) {
			return 0, false, errBridgeRequest
		}
		name, value := strings.ToLower(string(line[:colon])), strings.TrimSpace(string(line[colon+1:]))
		switch name {
		case "upgrade":
			if status == 101 {
				if selected != "" || !bridgeUpgradeProtocol(value) {
					return 0, false, errBridgeRequest
				}
				selected = value
			}
			// Non101 may legitimately advertise multiple alternatives or
			// repeated Upgrade fields. Wire syntax is bounded/checked above;
			// none of these responses enables unrestricted uplink forwarding.
		case "connection":
			for rest := value; rest != ""; {
				token, tail, _ := strings.Cut(rest, ",")
				rest = tail
				if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
					connectionUpgrade = true
				}
			}
		case "content-length", "transfer-encoding":
			if status == 101 {
				return 0, false, errBridgeRequest
			}
		}
	}
	if status == 101 {
		if !connectionUpgrade || !strings.EqualFold(selected, protocol) {
			return 0, false, errBridgeRequest
		}
		return status, true, nil
	}
	return status, false, nil
}

// Only an ordinary terminal response or a non101 Upgrade fallback calls this.
// Unblock both upload directions on the same originals. These actions finish
// before the downstream goroutine's join receipt; negotiated tunnels do not
// acquire a short lifetime or this terminal-response cancellation policy.
func (a *processBridgeClient) finishOrdinaryResponse() {
	now := time.Now()
	if a.input.conn.SetReadDeadline(now) != nil {
		a.input.beginClose() // Same original Close receipt, once.
	}
	if a.output.conn.SetWriteDeadline(now) != nil {
		a.output.beginClose()
	}
}
