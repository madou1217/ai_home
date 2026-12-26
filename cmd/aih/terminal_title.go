package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// providerTitleOptions addresses one foreground provider session. The title
// runtime only reads host read models; it never mutates the session.
type providerTitleOptions struct {
	Home        string
	HostHome    string
	Socket      string
	Session     string
	Provider    string
	ProjectPath string
	AccountRef  string
	AccountID   string
	Model       string
	Gateway     bool
	Arguments   []string
	Stdout      io.Writer
}

// providerTerminalTitleEnabled mirrors the historical suppression rules: a
// real terminal and the user's usage-title switch. Login/headless paths never
// reach this function.
func providerTerminalTitleEnabled(runtime commandRuntime) bool {
	if !terminaltitle.IsTerminal(runtime.stdout) {
		return false
	}
	raw, _ := runtime.lookupEnv(terminaltitle.RuntimeUsageEnv)
	return terminaltitle.UsageTitleEnabled(raw)
}

// startProviderTerminalTitle keeps the outer terminal title in sync with the
// session while the provider TUI runs. It must run in the process that owns
// the real terminal: inside tmux a pane's OSC title is intercepted by tmux.
func startProviderTerminalTitle(ctx context.Context, opts providerTitleOptions) func() {
	if !terminaltitle.IsTerminal(opts.Stdout) {
		return func() {}
	}
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		return func() {}
	}
	if strings.TrimSpace(opts.ProjectPath) == "" {
		if cwd, err := os.Getwd(); err == nil {
			opts.ProjectPath = cwd
		}
	}
	if strings.TrimSpace(opts.HostHome) == "" {
		opts.HostHome, _ = os.UserHomeDir()
	}
	facts := &providerTitleFacts{opts: opts, hostname: localHostname()}
	runCtx, cancel := context.WithCancel(ctx)
	stop := make(chan struct{})
	var once sync.Once
	done := make(chan struct{})

	go func() {
		defer close(done)
		rotator := terminaltitle.NewRotator()
		ticker := time.NewTicker(rotator.Interval())
		defer ticker.Stop()
		lastWritten := ""
		render := func() {
			titleCtx, titleCancel := context.WithTimeout(runCtx, 2*time.Second)
			frames := terminaltitle.Build(facts.context(titleCtx))
			titleCancel()
			title := rotator.Next(frames, time.Now())
			if title == "" || title == lastWritten {
				return
			}
			if terminaltitle.Write(opts.Stdout, title) {
				lastWritten = title
			}
		}
		render()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				render()
			}
		}
	}()

	return func() {
		once.Do(func() {
			close(stop)
			cancel()
			<-done
		})
	}
}

type providerTitleFacts struct {
	opts     providerTitleOptions
	hostname string

	nativeID      string
	nativeIDAt    time.Time
	paneTitle     string
	paneTitleAt   time.Time
	state         sessionevents.SessionState
	stateAt       time.Time
	usage         terminaltitle.UsageSnapshot
	usageAt       time.Time
	nativeTitle   string
	nativeTitleAt time.Time
	nativeTitleID string
}

const (
	titlePaneInterval   = 2 * time.Second
	titleBindInterval   = 4 * time.Second
	titleStateInterval  = 10 * time.Second
	titleUsageInterval  = 30 * time.Second
	titleNativeInterval = 2 * time.Minute
)

func (facts *providerTitleFacts) context(ctx context.Context) terminaltitle.Context {
	provider := strings.ToLower(strings.TrimSpace(facts.opts.Provider))
	now := time.Now()
	nativeID := facts.boundNativeID(ctx, now)
	paneTitle := facts.readPaneTitle(ctx, now)
	state := facts.readState(ctx, now, provider, nativeID)

	project := ""
	if strings.TrimSpace(facts.opts.ProjectPath) != "" {
		project = filepath.Base(filepath.Clean(facts.opts.ProjectPath))
	}
	realTitle := terminaltitle.NormalizeObservedTitle(paneTitle, facts.hostname, project)
	if realTitle == "" && nativeID != "" {
		realTitle = facts.readNativeTitle(ctx, now, provider, nativeID)
	}
	sessionLabel := realTitle
	if sessionLabel == "" {
		sessionLabel = humanizeTmuxSession(facts.opts.Session)
	}
	if sessionLabel == "" {
		sessionLabel = project
	}
	shortID := titleShortID(nativeID)
	if realTitle == "" {
		switch {
		case project != "" && shortID != "":
			sessionLabel = project + " · #" + shortID
		case project != "":
			sessionLabel = project
		case shortID != "":
			sessionLabel = "#" + shortID
		}
	}

	model := titleFirstNonEmpty(facts.opts.Model, modelFromArgs(facts.opts.Arguments))
	result := terminaltitle.Context{
		Provider:      provider,
		ProviderLabel: terminaltitle.ProviderLabel(provider),
		AccountID:     strings.TrimSpace(facts.opts.AccountID),
		Model:         model,
		SessionLabel:  sessionLabel,
		Question:      stateQuestion(state),
		TurnState:     state.TurnState,
		ErrorMessage:  stateError(state),
		RetryAttempt:  stateRetryAttempt(state),
		RetryMax:      stateRetryMax(state),
		ContextPct:    stateContextPct(state),
		Tokens:        stateTokens(state),
	}
	if facts.opts.Gateway && nativeID != "" {
		if route := facts.readRoute(ctx, nativeID); route != nil {
			result.RouteAccountID = route.displayAccount()
			result.RouteModel = route.Model
		}
	}
	if accountRef := strings.TrimSpace(facts.opts.AccountRef); accountRef != "" {
		snapshot := facts.readUsage(ctx, now, accountRef)
		result.Usage = snapshot.Frames
		raw, _ := os.LookupEnv(terminaltitle.RuntimeUsageEnv)
		if terminaltitle.IdentityTitleEnabled(raw) {
			result.ShowAccountIdentity = true
			result.AccountEmail = snapshot.Email
			result.AccountPlan = snapshot.Plan
		}
	}
	return result
}

func (facts *providerTitleFacts) boundNativeID(ctx context.Context, now time.Time) string {
	if !facts.nativeIDAt.IsZero() && now.Sub(facts.nativeIDAt) < titleBindInterval {
		return facts.nativeID
	}
	facts.nativeIDAt = now
	facts.nativeID = ""
	socket := strings.TrimSpace(facts.opts.Socket)
	session := strings.TrimSpace(facts.opts.Session)
	if socket == "" || session == "" {
		return ""
	}
	registry, err := persistent.NewRegistry(filepath.Join(facts.opts.Home, "run"))
	if err != nil {
		return ""
	}
	entries, err := registry.List(ctx)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.Socket == socket && entry.Session == session {
			facts.nativeID = strings.TrimSpace(entry.NativeID)
			break
		}
	}
	return facts.nativeID
}

func (facts *providerTitleFacts) readPaneTitle(ctx context.Context, now time.Time) string {
	if !facts.paneTitleAt.IsZero() && now.Sub(facts.paneTitleAt) < titlePaneInterval {
		return facts.paneTitle
	}
	facts.paneTitleAt = now
	socket := strings.TrimSpace(facts.opts.Socket)
	session := strings.TrimSpace(facts.opts.Session)
	if socket == "" || session == "" {
		facts.paneTitle = ""
		return ""
	}
	commandCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// display-message needs a pane target; list-panes accepts the session target
	// and returns the same provider-written title.
	command := exec.CommandContext(commandCtx, "tmux", "-L", socket, "list-panes", "-t", "="+session, "-F", "#{pane_title}")
	output, err := command.Output()
	if err != nil {
		facts.paneTitle = ""
		return ""
	}
	title, _, _ := strings.Cut(string(output), "\n")
	facts.paneTitle = strings.TrimSpace(title)
	return facts.paneTitle
}

func (facts *providerTitleFacts) readState(ctx context.Context, now time.Time, provider, nativeID string) sessionevents.SessionState {
	if !facts.stateAt.IsZero() && now.Sub(facts.stateAt) < titleStateInterval {
		return facts.state
	}
	facts.stateAt = now
	facts.state = sessionevents.SessionState{}
	if provider == "" || nativeID == "" {
		return facts.state
	}
	dir := filepath.Join(filepath.Clean(facts.opts.Home), "run", "provider-session-state")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return facts.state
	}
	var best sessionevents.SessionState
	var bestAt int64
	for _, entry := range entries {
		if ctx.Err() != nil {
			return facts.state
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, readErr := regularnativefile.ReadLimited(filepath.Join(dir, entry.Name()), 1<<20)
		if readErr != nil {
			continue
		}
		var state sessionevents.SessionState
		if json.Unmarshal(raw, &state) != nil || state.Version != sessionevents.StateVersion {
			continue
		}
		if strings.ToLower(strings.TrimSpace(state.Session.Provider)) != provider ||
			strings.TrimSpace(state.Session.SessionID) != nativeID {
			continue
		}
		if state.LastEventAt >= bestAt {
			best, bestAt = state, state.LastEventAt
		}
	}
	facts.state = best
	return facts.state
}

func (facts *providerTitleFacts) readUsage(ctx context.Context, now time.Time, accountRef string) terminaltitle.UsageSnapshot {
	if !facts.usageAt.IsZero() && now.Sub(facts.usageAt) < titleUsageInterval {
		return facts.usage
	}
	facts.usageAt = now
	snapshot, err := terminaltitle.ReadUsageSnapshot(ctx, facts.opts.Home, accountRef)
	if err == nil {
		facts.usage = snapshot
	}
	return facts.usage
}

// readNativeTitle covers providers whose TUI does not publish an OSC title
// (AGY). The scan is bounded: it only runs while the pane title is noise, at
// most once per native session per cache window.
func (facts *providerTitleFacts) readNativeTitle(ctx context.Context, now time.Time, provider, nativeID string) string {
	if facts.nativeTitleID == nativeID && !facts.nativeTitleAt.IsZero() && now.Sub(facts.nativeTitleAt) < titleNativeInterval {
		return facts.nativeTitle
	}
	facts.nativeTitleID = nativeID
	facts.nativeTitleAt = now
	facts.nativeTitle = ""
	projects, err := sessionread.ListProjects(ctx, sessionread.Options{
		AIHomeDir:   facts.opts.Home,
		HostHomeDir: facts.opts.HostHome,
	}, provider)
	if err != nil {
		return ""
	}
	for _, project := range projects {
		for _, session := range project.Sessions {
			if strings.TrimSpace(session.ID) != nativeID {
				continue
			}
			title := strings.TrimSpace(session.Title)
			if title == "" || strings.EqualFold(title, "Warmup") {
				continue
			}
			facts.nativeTitle = terminaltitle.Clean(title, terminaltitle.SessionLabelRunes)
			return facts.nativeTitle
		}
	}
	return ""
}

type routeObservation struct {
	AccountRef string `json:"accountRef"`
	AccountID  string `json:"accountId"`
	Model      string `json:"model"`
	At         int64  `json:"at"`
}

func (route *routeObservation) displayAccount() string {
	if route == nil {
		return ""
	}
	if id := strings.TrimSpace(route.AccountID); id != "" {
		return id
	}
	ref := strings.TrimSpace(route.AccountRef)
	if len(ref) > 6 {
		return ref[len(ref)-6:]
	}
	return ref
}

func (facts *providerTitleFacts) readRoute(ctx context.Context, nativeID string) *routeObservation {
	if ctx.Err() != nil || strings.TrimSpace(nativeID) == "" {
		return nil
	}
	path := filepath.Join(filepath.Clean(facts.opts.Home), "run", "route-observation", nativeID+".json")
	raw, err := regularnativefile.ReadLimited(path, 64<<10)
	if err != nil {
		return nil
	}
	var route routeObservation
	if json.Unmarshal(raw, &route) != nil || route.At <= 0 {
		return nil
	}
	if time.Now().UnixMilli()-route.At > 30*60*1000 {
		return nil
	}
	return &route
}

func stateQuestion(state sessionevents.SessionState) string {
	if state.Question == nil {
		return ""
	}
	return strings.TrimSpace(state.Question.Question)
}

func stateError(state sessionevents.SessionState) string {
	if state.Error == nil {
		return ""
	}
	return strings.TrimSpace(state.Error.Message)
}

func stateRetryAttempt(state sessionevents.SessionState) int {
	if state.Retry == nil {
		return 0
	}
	value, _ := state.Retry["attempt"].(float64)
	return int(value)
}

func stateRetryMax(state sessionevents.SessionState) int {
	if state.Retry == nil {
		return 0
	}
	value, _ := state.Retry["maxAttempts"].(float64)
	return int(value)
}

func stateContextPct(state sessionevents.SessionState) *float64 {
	if state.Statusline == nil {
		return nil
	}
	value, ok := state.Statusline["contextPct"].(float64)
	if !ok {
		return nil
	}
	return &value
}

func stateTokens(state sessionevents.SessionState) int64 {
	if state.Statusline == nil {
		return 0
	}
	value, _ := state.Statusline["tokens"].(float64)
	return int64(value)
}

var (
	titleHashTail    = regexp.MustCompile(`-[a-z0-9]{6,}$`)
	titleHashSegment = regexp.MustCompile(`-[a-z0-9]{6}$`)
	titleMachineTail = regexp.MustCompile(`-[a-z0-9]{1,9}$`)
)

// humanizeTmuxSession recovers the project name from the managed session name.
func humanizeTmuxSession(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "s-") {
		return terminaltitle.Clean(raw[2:], terminaltitle.SessionLabelRunes)
	}
	if !strings.HasPrefix(raw, "p-") {
		return ""
	}
	body := raw[2:]
	if titleHashTail.MatchString(body) {
		body = strings.TrimSuffix(body, titleHashTail.FindString(body))
		return terminaltitle.Clean(body, terminaltitle.SessionLabelRunes)
	}
	for !titleHashSegment.MatchString(body) {
		stripped := titleMachineTail.ReplaceAllString(body, "")
		if stripped == "" || stripped == body {
			break
		}
		body = stripped
	}
	project := titleHashSegment.ReplaceAllString(body, "")
	return terminaltitle.Clean(project, terminaltitle.SessionLabelRunes)
}

func titleShortID(value string) string {
	text := strings.TrimSpace(value)
	cleaned := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, text)
	if len(cleaned) > 6 {
		cleaned = cleaned[:6]
	}
	return cleaned
}

func modelFromArgs(arguments []string) string {
	for index := 0; index < len(arguments); index++ {
		token := strings.TrimSpace(arguments[index])
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, "--model=") {
			return terminaltitle.Clean(token[len("--model="):], 48)
		}
		if strings.HasPrefix(token, "-m=") {
			return terminaltitle.Clean(token[len("-m="):], 48)
		}
		if token == "--model" || token == "-m" {
			if index+1 < len(arguments) {
				value := strings.TrimSpace(arguments[index+1])
				if value != "" && !strings.HasPrefix(value, "-") {
					return terminaltitle.Clean(value, 48)
				}
			}
		}
	}
	return ""
}

func titleFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func localHostname() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}
