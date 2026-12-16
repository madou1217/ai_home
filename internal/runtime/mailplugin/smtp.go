package mailplugin

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"time"
)

type letter struct{ to, subject, body string }

func (l letter) encode(from, id string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Date: %s\r\nMessage-ID: <%s@aih.local>\r\nFrom: %s\r\nTo: %s\r\nSubject: %s\r\n", time.Now().Format(time.RFC1123Z), id, from, l.to, mime.BEncoding.Encode("UTF-8", l.subject))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	qp := quotedprintable.NewWriter(&b)
	_, _ = qp.Write([]byte(l.body))
	_ = qp.Close()
	return b.Bytes()
}

// Never return arbitrary SMTP responses: they may echo usernames, AUTH or DATA.
func failure(stage string, err error) (string, string) {
	var status *textproto.Error
	if errors.As(err, &status) {
		stage += fmt.Sprintf("（SMTP %d）", status.Code)
	}
	return "failed", stage
}

func deliver(parent context.Context, a Account, password, id string, l letter) (string, string) {
	ctx, cancel := context.WithTimeout(parent, 18*time.Second)
	defer cancel()
	d := net.Dialer{Timeout: 6 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return failure("无法连接 SMTP 主机，请检查地址和端口", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	security := &tls.Config{ServerName: a.Host, MinVersion: tls.VersionTLS12}
	var wire net.Conn = conn
	if a.Security == "tls" {
		secure := tls.Client(conn, security)
		if err = secure.HandshakeContext(ctx); err != nil {
			return failure("TLS 握手失败，请检查加密方式与证书", err)
		}
		wire = secure
	}
	c, err := smtp.NewClient(wire, a.Host)
	if err != nil {
		return failure("SMTP 服务未就绪", err)
	}
	defer c.Close()
	if a.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return "failed", "邮件服务器不支持 STARTTLS，已拒绝明文发送"
		}
		if err = c.StartTLS(security); err != nil {
			return failure("STARTTLS 握手失败，请检查证书", err)
		}
	}
	if _, ok := c.TLSConnectionState(); !ok {
		return "failed", "连接未加密，已停止发送"
	}
	if a.Username != "" {
		if err = c.Auth(smtp.PlainAuth("", a.Username, password, a.Host)); err != nil {
			return failure("SMTP 认证失败，请检查登录名、授权码与 AUTH PLAIN 支持", err)
		}
	}
	if err = c.Mail(a.From); err != nil {
		return failure("未接受发件地址", err)
	}
	if err = c.Rcpt(l.to); err != nil {
		return failure("未接受收件地址", err)
	}
	w, err := c.Data()
	if err != nil {
		return failure("服务器拒绝接收正文", err)
	}
	if _, err = w.Write(l.encode(a.From, id)); err != nil {
		return failure("传输正文失败", err)
	}
	// A disconnect after the DATA terminator is ambiguous. Do not silently
	// retry a possibly delivered message, or treat QUIT as a second verdict.
	if err = w.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) {
			return failure("邮件服务器拒收", err)
		}
		return "unknown", "未收到最终确认，请先核对收件箱，不会自动重发"
	}
	return "accepted", ""
}
