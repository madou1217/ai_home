// Package nativeagentrun records native launch-to-session associations.
// These receipts are metadata only: they never establish billable usage,
// or claim that every observation in a resumed session belongs to a launch.
package nativeagentrun

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

const Env = "AIH_NATIVE_AGENT_RUN_ID"
const directory = "native-agent-runs"
const maxSessions = 100

var accountPattern = regexp.MustCompile(`^acct_[a-f0-9]{20}$`)
var ErrInvalid = errors.New("invalid_native_run")
var errLimit = errors.New("native_run_session_limit")
var bindMu sync.Mutex

type Launch struct {
	RunID       string `json:"run_id"`
	Provider    string `json:"provider"`
	AccountRef  string `json:"account_ref"`
	StartedAtMS int64  `json:"started_at_ms"`
}

type Report struct {
	Launch    Launch   `json:"launch"`
	Sessions  []string `json:"sessions"`
	Truncated bool     `json:"truncated"`
}

func (l Launch) valid() bool {
	return usageledger.ValidAgentRunID(l.RunID) &&
		(l.Provider == "codex" || l.Provider == "claude") &&
		accountPattern.MatchString(l.AccountRef) && l.StartedAtMS > 0
}

func base(home string) string { return filepath.Join(home, "run", directory) }

// open confines reads/writes to the registry; only the launcher creates it.
// The local data directory is a same-user trust boundary, not an ACL for
// mutually hostile processes running under that user.
func open(home string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(home) {
		return nil, ErrInvalid
	}
	path := base(home)
	if create {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, ErrInvalid
	}
	return os.OpenRoot(path)
}

// Register creates a fresh launch receipt before the native child is started.
// Registration is not proof that the child actually started or made a request.
func Register(home, id, provider, account string, at time.Time) error {
	l := Launch{id, provider, account, at.UnixMilli()}
	if !l.valid() {
		return ErrInvalid
	}
	root, err := open(home, true)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.Mkdir(id, 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	f, err := root.OpenFile(filepath.Join(id, "launch.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		noteHistoryLaunch(home, id)
	}
	return err
}

func read(root *os.Root, id string) (Launch, error) {
	if !usageledger.ValidAgentRunID(id) {
		return Launch{}, ErrInvalid
	}
	st, err := root.Lstat(id)
	if err != nil {
		return Launch{}, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return Launch{}, ErrInvalid
	}
	path := filepath.Join(id, "launch.json")
	st, err = root.Lstat(path)
	if err != nil {
		return Launch{}, err
	}
	if !st.Mode().IsRegular() || st.Size() > 4096 {
		return Launch{}, ErrInvalid
	}
	f, err := root.Open(path)
	if err != nil {
		return Launch{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return Launch{}, err
	}
	var l Launch
	if len(b) > 4096 || json.Unmarshal(b, &l) != nil || !l.valid() || l.RunID != id {
		return Launch{}, ErrInvalid
	}
	return l, nil
}

// Bind records an authenticated hook's session identity, checking the existing
// registration rather than accepting an arbitrary caller-created run.
// Marker creation is atomic/idempotent and never changes a prior association.
func Bind(home, id, provider, session, account string) error {
	if !usageledger.ValidAgentRunID(id) || !usageledger.ValidNativeSession(provider, session) {
		return ErrInvalid
	}
	root, err := open(home, false)
	if err != nil {
		return err
	}
	defer root.Close()
	l, err := read(root, id)
	if err != nil {
		return err
	}
	if l.Provider != provider || l.AccountRef != account {
		return ErrInvalid
	}
	path := filepath.Join(id, "session-"+session)
	// Keep per-launch writes bounded in the ordinary single-server topology.
	// Independent servers sharing a root can race; lookup remains bounded.
	bindMu.Lock()
	defer bindMu.Unlock()
	if st, e := root.Lstat(path); e == nil {
		if st.Mode().IsRegular() && st.Size() == 0 {
			return nil
		}
		return ErrInvalid
	} else if !errors.Is(e, fs.ErrNotExist) {
		return e
	}
	dir, e := root.Open(id)
	if e != nil {
		return e
	}
	entries, e := dir.ReadDir(maxSessions + 1)
	_ = dir.Close()
	if e != nil && !errors.Is(e, io.EOF) {
		return e
	}
	if len(entries) >= maxSessions+1 {
		return errLimit
	}

	f, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		st, e := root.Lstat(path)
		if e == nil && st.Mode().IsRegular() && st.Size() == 0 {
			return nil
		}
		return ErrInvalid
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// Lookup returns associations, never session-wide Token totals. A resume can
// legitimately bind the same session to multiple launches.
func Lookup(home, id string) (Report, error) {
	if !usageledger.ValidAgentRunID(id) {
		return Report{}, ErrInvalid
	}
	root, err := open(home, false)
	if err != nil {
		return Report{}, err
	}
	defer root.Close()
	l, err := read(root, id)
	if err != nil {
		return Report{}, err
	}
	f, err := root.Open(id)
	if err != nil {
		return Report{}, err
	}
	defer f.Close()
	r := Report{Launch: l, Sessions: make([]string, 0)}
	// Bound disk reads even if the local directory contains unexpected entries.
	entries, err := f.ReadDir(maxSessions + 2)
	if err != nil && !errors.Is(err, io.EOF) {
		return Report{}, err
	}
	if len(entries) > maxSessions+1 {
		r.Truncated = true
	}
	for _, e := range entries {
		sid, ok := strings.CutPrefix(e.Name(), "session-")
		if !ok || !usageledger.ValidNativeSession(l.Provider, sid) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			continue
		}
		if len(r.Sessions) == maxSessions {
			r.Truncated = true
			break
		}
		r.Sessions = append(r.Sessions, sid)
	}
	sort.Strings(r.Sessions)
	return r, nil
}
