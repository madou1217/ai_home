package mailplugin

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

var eventLabels = map[string]string{"completed": "回合完成", "failed": "回合失败", "waiting": "等待输入"}

// Event deliberately excludes the native payload, prompt, output and paths.
// Session and turn identifiers are only used locally for duplicate suppression.
type Event struct{ Kind, Provider, Session, Turn, ID, Interaction string }

type Message struct {
	Revision  int64  `json:"revision"`
	RequestID string `json:"requestId"`
	AccountID string `json:"accountId"`
	To        string `json:"to"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
}

type Receipt struct {
	ID               string `json:"id"`
	AccountID        string `json:"accountId"`
	Event            string `json:"event"`
	Status           string `json:"status"`
	Detail           string `json:"detail,omitempty"`
	At               int64  `json:"at"`
	key, fingerprint [32]byte
}

type Snapshot struct {
	Config   Config    `json:"config"`
	Receipts []Receipt `json:"receipts"`
	Dropped  int       `json:"dropped"`
}

type job struct {
	id, accountID string
	revision      int64
	letter        letter
}

// The host owns exactly one worker. The SMTP connection is never opened by
// a request handler, provider hook, chat callback or while holding a lock.
type Service struct {
	mu          sync.Mutex
	writer      sync.Mutex
	path        string
	current     settings
	unavailable bool
	receipts    []Receipt
	dropped     int
	queue       chan job
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
}

func New(ctx context.Context, home string) *Service {
	ctx, cancel := context.WithCancel(ctx)
	path, err := appstate.DatabasePath(home)
	s := &Service{path: path, ctx: ctx, cancel: cancel, queue: make(chan job, 24), done: make(chan struct{})}
	if err == nil {
		s.current, err = readSettings(ctx, path)
	}
	s.unavailable = err != nil
	go s.run()
	return s
}

func (s *Service) Close() error { s.cancel(); <-s.done; return nil }

func (s *Service) Snapshot() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return Snapshot{}, ErrUnavailable
	}
	return Snapshot{Config: s.current.Config, Receipts: append([]Receipt{}, s.receipts...), Dropped: s.dropped}, nil
}

func (s *Service) Save(ctx context.Context, u Update) (Snapshot, error) {
	if !s.writer.TryLock() {
		return Snapshot{}, ErrConflict
	}
	defer s.writer.Unlock()
	s.mu.Lock()
	old, unavailable := s.current, s.unavailable
	s.mu.Unlock()
	if unavailable || s.ctx.Err() != nil {
		return Snapshot{}, ErrUnavailable
	}
	next, err := newSettings(old, u)
	if err != nil {
		return Snapshot{}, err
	}
	if err = storeSettings(ctx, s.path, next); err != nil {
		if err == ErrConflict {
			// Another process changed this Server. Never keep dispatching to the old recipient.
			latest, readErr := readSettings(ctx, s.path)
			s.mu.Lock()
			s.current, s.unavailable = latest, readErr != nil
			s.mu.Unlock()
		}
		return Snapshot{}, err
	}
	s.mu.Lock()
	s.current = next
	s.mu.Unlock()
	return s.Snapshot()
}

func (s *Service) Send(m Message) (Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable || s.ctx.Err() != nil {
		return Receipt{}, ErrUnavailable
	}
	if m.Revision != s.current.Revision {
		return Receipt{}, ErrConflict
	}
	if !s.current.Enabled {
		return Receipt{}, errors.New("请先启用邮箱插件")
	}
	if _, ok := s.current.account(m.AccountID); !ok {
		return Receipt{}, errors.New("请选择发件账号")
	}
	if !idPattern.MatchString(m.RequestID) || !validAddress(m.To) || !validMessage(m.Subject, m.Body) {
		return Receipt{}, errors.New("请填写单个收件地址、主题（最多 240 字节）和正文（最多 32 KiB）")
	}
	return s.enqueue("manual:"+m.RequestID, "manual", m.AccountID, letter{m.To, m.Subject, m.Body})
}

func (s *Service) Observe(e Event) {
	label := eventLabels[e.Kind]
	if label == "" || e.Session == "" || e.ID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.current.Config
	h := c.Hook
	if s.unavailable || s.ctx.Err() != nil || !c.Enabled || !slices.Contains(h.Events, e.Kind) {
		return
	}
	identity := e.ID
	if e.Turn != "" && e.Kind != "waiting" {
		identity = e.Turn
	}
	if !idPattern.MatchString(e.Provider) {
		e.Provider = "aih"
	}
	key := strings.Join([]string{"hook", e.Provider, e.Session, e.Kind, identity}, "\x00")
	if e.Kind == "waiting" && e.Interaction != "" {
		key = strings.Join([]string{"interaction", e.Session, e.Interaction}, "\x00")
	}
	t := Template{Subject: "AIH · {{event}}", Body: "{{provider}} · {{event}}\n{{time}}"}
	for _, item := range c.Templates {
		if item.ID == h.TemplateID {
			t = item
			break
		}
	}
	render := strings.NewReplacer("{{event}}", label, "{{provider}}", e.Provider, "{{time}}", time.Now().Format(time.RFC3339))
	_, err := s.enqueue(key, e.Kind, h.AccountID, letter{h.To, render.Replace(t.Subject), render.Replace(t.Body)})
	if err != nil {
		s.dropped++
	}
}

// Under s.mu. Only a bounded, metadata-only history is exposed. Active
// receipts stay visible even while many later operations finish.
func (s *Service) enqueue(key, kind, account string, l letter) (Receipt, error) {
	k := sha256.Sum256([]byte(key))
	fp := sha256.Sum256([]byte(strings.Join([]string{account, l.to, l.subject, l.body}, "\x00")))
	for _, r := range s.receipts {
		if r.key == k {
			if kind == "manual" && fp != r.fingerprint {
				return Receipt{}, errors.New("发件请求标识已用于其他邮件")
			}
			return r, nil
		}
	}
	if !validMessage(l.subject, l.body) {
		return Receipt{}, errors.New("模板替换后主题或正文超长")
	}
	r := Receipt{ID: uuid.NewString(), AccountID: account, Event: kind, Status: "queued", At: time.Now().UnixMilli(), key: k, fingerprint: fp}
	select {
	case s.queue <- job{r.ID, account, s.current.Revision, l}:
		if len(s.receipts) >= 60 {
			for i := len(s.receipts) - 1; i >= 0; i-- {
				if v := s.receipts[i].Status; v != "queued" && v != "sending" {
					s.receipts = slices.Delete(s.receipts, i, i+1)
					break
				}
			}
		}
		s.receipts = append([]Receipt{r}, s.receipts...)
		return r, nil
	default:
		return Receipt{}, ErrBusy
	}
}

func (s *Service) mark(id, status, detail string) {
	for i := range s.receipts {
		if s.receipts[i].ID == id {
			s.receipts[i].Status = status
			s.receipts[i].Detail = detail
			return
		}
	}
}

func (s *Service) run() {
	defer close(s.done)
	for {
		select {
		case <-s.ctx.Done():
			return
		case j := <-s.queue:
			s.mu.Lock()
			a, ok := s.current.account(j.accountID)
			if !ok || s.current.Revision != j.revision || !s.current.Enabled {
				s.mark(j.id, "cancelled", "邮箱配置已变更，未发送")
				s.mu.Unlock()
				continue
			}
			secret := s.current.Secrets[j.accountID]
			s.mark(j.id, "sending", "")
			s.mu.Unlock()
			status, detail := deliver(s.ctx, a, secret, j.id, j.letter)
			s.mu.Lock()
			s.mark(j.id, status, detail)
			s.mu.Unlock()
		}
	}
}
