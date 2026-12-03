package sshbridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"regexp"
	"sync"
	"time"

	"github.com/madou1217/ai_home/contracts/chatattachments"
	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
)

const PaneEndpointEnv = "AIH_TMUX_ATTACHMENT_ENDPOINT"
const paneRequestLimit = 15 << 20
const paneIOTimeout = 10 * time.Second

var ErrPaneUnavailable = errors.New("attachment_pane_unavailable")
var paneIDPattern = regexp.MustCompile(`^%[0-9]+$`)
var endpointIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// PaneEndpointID is stable across attachments to the same persistent session,
// not across different session names or AIH homes.
func PaneEndpointID(home, socket, session string) string {
	sum := sha256.Sum256([]byte(home + "\x00" + socket + "\x00" + session))
	return hex.EncodeToString(sum[:16])
}

type paneRequest struct {
	Action string `json:"action"`
	Token  string `json:"token,omitempty"`
	MIME   string `json:"mime,omitempty"`
	Digest string `json:"sha256,omitempty"`
	Data   []byte `json:"data,omitempty"`
}
type paneResponse struct {
	OK    bool   `json:"ok"`
	Token string `json:"token,omitempty"`
	Pane  string `json:"pane,omitempty"`
	Error string `json:"error,omitempty"`
}

type PaneBinding struct{ Token, Pane string }

// PaneInput owns the live provider's PTY input and private attachment store.
// It does not write to a tmux paste buffer or resolve a mutable active pane.
type PaneInput struct {
	ctx                   context.Context
	endpoint, pane, token string
	adapter               attachmentruntime.ImageInputAdapter
	store                 *attachmentruntime.SessionStore
	diagnostic            func(error)
	target                io.Writer
	mu                    sync.Mutex
	listener              net.Listener
	wg                    sync.WaitGroup
	connMu                sync.Mutex
	conn                  net.Conn
	closed                bool
}

func NewPaneInput(ctx context.Context, endpoint, pane string, adapter attachmentruntime.ImageInputAdapter, diagnostic func(error)) *PaneInput {
	return &PaneInput{ctx: ctx, endpoint: endpoint, pane: pane, adapter: adapter, store: attachmentruntime.NewSessionStore("aih-tmux-image-"), diagnostic: diagnostic}
}

func (p *PaneInput) Wrap(target io.Writer) io.Writer {
	p.target = target
	if !endpointIDPattern.MatchString(p.endpoint) || !paneIDPattern.MatchString(p.pane) || p.adapter == nil {
		p.report(ErrPaneUnavailable)
		return p
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		p.report(err)
		return p
	}
	p.token = hex.EncodeToString(token[:])
	listener, err := listenPaneEndpoint(p.endpoint)
	if err != nil {
		p.report(err)
		return p
	}
	p.listener = listener
	p.wg.Add(1)
	go p.serve()
	return p
}
func (p *PaneInput) report(err error) {
	if p.diagnostic != nil {
		p.diagnostic(err)
	}
}
func (p *PaneInput) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.target.Write(data)
}
func (p *PaneInput) Close() error {
	p.connMu.Lock()
	p.closed = true
	if p.listener != nil {
		_ = p.listener.Close()
	}
	if p.conn != nil {
		_ = p.conn.Close()
	}
	p.connMu.Unlock()
	p.wg.Wait()
	return p.store.Close()
}
func (p *PaneInput) serve() {
	defer p.wg.Done()
	for {
		c, err := p.listener.Accept()
		if err != nil {
			return
		}
		p.connMu.Lock()
		if p.closed {
			p.connMu.Unlock()
			_ = c.Close()
			return
		}
		p.conn = c
		p.connMu.Unlock()
		p.handle(c)
		p.connMu.Lock()
		p.conn = nil
		p.connMu.Unlock()
	}
}
func (p *PaneInput) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(paneIOTimeout))
	var req paneRequest
	dec := json.NewDecoder(io.LimitReader(c, paneRequestLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return
	}
	res := paneResponse{Error: "attachment_pane_request_rejected"}
	p.connMu.Lock()
	closed := p.closed
	p.connMu.Unlock()
	if !closed && p.ctx.Err() == nil {
		switch req.Action {
		case "probe":
			res = paneResponse{OK: true, Token: p.token, Pane: p.pane}
		case "paste":
			if req.Token == p.token {
				if err := p.attach(req); err != nil {
					p.report(err)
					res.Error = "attachment_pane_paste_failed"
				} else {
					res = paneResponse{OK: true}
				}
			}
		}
	}
	_ = json.NewEncoder(c).Encode(res)
}
func (p *PaneInput) attach(req paneRequest) error {
	if len(req.Data) > chatattachments.MaxImageBytes {
		return attachmentruntime.ErrImageTooLarge
	}
	img, err := ValidateImage(req.Data, req.MIME, chatattachments.MaxImageBytes)
	if err != nil {
		return err
	}
	if img.SHA256 != req.Digest {
		return errors.New("attachment_pane_digest_mismatch")
	}
	path, err := p.store.PutImage(img.Buffer, img.MimeType)
	if err != nil {
		return err
	}
	payload, ok := p.adapter.EncodeImagePath(path)
	if !ok || len(payload) == 0 {
		return errors.New("attachment_input_unsupported")
	}
	n, err := p.Write(payload)
	if err == nil && n != len(payload) {
		err = io.ErrShortWrite
	}
	return err
}

func paneExchange(ctx context.Context, id string, req paneRequest) (paneResponse, error) {
	var res paneResponse
	c, err := dialPaneEndpoint(ctx, id)
	if err != nil {
		return res, ErrPaneUnavailable
	}
	defer c.Close()
	deadline := time.Now().Add(paneIOTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.SetDeadline(deadline)
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return res, err
	}
	if err := json.NewDecoder(io.LimitReader(c, 4096)).Decode(&res); err != nil {
		return res, err
	}
	if !res.OK {
		return res, ErrPaneUnavailable
	}
	return res, nil
}
func ProbePane(ctx context.Context, id string) (PaneBinding, error) {
	res, err := paneExchange(ctx, id, paneRequest{Action: "probe"})
	if err != nil || !endpointIDPattern.MatchString(res.Token) || !paneIDPattern.MatchString(res.Pane) {
		return PaneBinding{}, ErrPaneUnavailable
	}
	return PaneBinding{Token: res.Token, Pane: res.Pane}, nil
}
func PastePane(ctx context.Context, id string, binding PaneBinding, img ParsedImage) error {
	if !endpointIDPattern.MatchString(binding.Token) || !paneIDPattern.MatchString(binding.Pane) {
		return ErrPaneUnavailable
	}
	if img.Action != "paste" || len(img.Buffer) > chatattachments.MaxImageBytes {
		return ErrPaneUnavailable
	}
	_, err := paneExchange(ctx, id, paneRequest{Action: "paste", Token: binding.Token, MIME: img.MimeType, Digest: img.SHA256, Data: img.Buffer})
	return err
}

// PaneRelay intercepts transport bytes before they reach tmux. An unconfirmed
// receiver or changed client focus drops the image; it never falls back to
// sending frames through the terminal.
type PaneRelay struct {
	Context    context.Context
	Endpoint   string
	Active     func(PaneBinding) bool
	Diagnostic func(error)
	parser     *FrameParser
	target     io.Writer
	bindingMu  sync.Mutex
	binding    PaneBinding
}

func (r *PaneRelay) Wrap(target io.Writer) io.Writer {
	r.target = target
	r.parser = NewFrameParser(chatattachments.MaxImageBytes, 0, 0, 0)
	return r
}
func (r *PaneRelay) SetBinding(binding PaneBinding) {
	r.bindingMu.Lock()
	r.binding = binding
	r.bindingMu.Unlock()
}
func (r *PaneRelay) getBinding() PaneBinding {
	r.bindingMu.Lock()
	defer r.bindingMu.Unlock()
	return r.binding
}
func (r *PaneRelay) report(err error) {
	if r.Diagnostic != nil {
		r.Diagnostic(err)
	}
}
func (r *PaneRelay) forward(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	n, err := r.target.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
func (r *PaneRelay) FlushInputIdle() error { return r.forward(r.parser.TakeIdlePrefix()) }
func (r *PaneRelay) Write(data []byte) (int, error) {
	result := r.parser.Consume(data)
	for _, err := range result.Errors {
		r.report(err)
	}
	for _, event := range result.Events {
		if event.Image == nil {
			if err := r.forward(event.Bytes); err != nil {
				return 0, err
			}
			continue
		}
		if event.Image.Action != "paste" {
			continue
		}
		binding := r.getBinding()
		if binding.Token == "" || r.Active == nil || !r.Active(binding) {
			r.report(ErrPaneUnavailable)
			continue
		}
		if err := PastePane(r.Context, r.Endpoint, binding, *event.Image); err != nil {
			r.report(err)
		}
	}
	return len(data), nil
}
