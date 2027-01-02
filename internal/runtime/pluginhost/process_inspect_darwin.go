//go:build darwin

package pluginhost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"time"
	"unicode/utf8"
)

// Darwin-only implementation. No fork/network/file privilege is granted to
// Python. The two declared queries are sequential, not replacement probes.
func collectProcessSnapshot(a *snapshotAttempt, w *snapshotArena) error {
	uid := os.Geteuid()
	if uid != os.Getuid() {
		return brokerError("plugin_host_permission_unsupported")
	}
	who := strconv.Itoa(uid)
	metrics := []string{"-ww", "-U", who, "-o", "uid=,pid=,ppid=,pcpu=,rss=,etime=,time=,args="}
	n, err := runSnapshotQuery(a, 0, metrics, w.raw[:snapshotMetricsLimit], w)
	if err != nil {
		return snapshotBudget(err)
	}
	if err := parseSnapshotMetrics(w, w.raw[:n], uid); err != nil {
		return err
	}
	// No empty or unparseable snapshot is upgraded into a successful inventory.
	if w.count == 0 {
		return brokerError("plugin_host_process_query_failed")
	}
	for i := 0; i < w.count; i++ {
		w.index[i] = snapshotIndex{pid: int64(w.rows[i].pid), row: uint32(i)}
	}
	slices.SortFunc(w.index[:w.count], func(a, b snapshotIndex) int {
		if a.pid < b.pid {
			return -1
		}
		if a.pid > b.pid {
			return 1
		}
		return 0
	})
	for i := 1; i < w.count; i++ {
		if w.index[i-1].pid == w.index[i].pid {
			return brokerError("plugin_host_process_query_failed")
		}
	}
	if !a.proc.brokerParentValid(a) {
		return brokerError("plugin_host_parent_expired")
	}
	// The next phase is not allowed to substitute for an unconfirmed receipt.
	if err := a.collectorReceiptError(); err != nil {
		return err
	}
	images := []string{"-ww", "-U", who, "-o", "uid=,pid=,comm="}
	n, err = runSnapshotQuery(a, 1, images, w.raw[snapshotMetricsLimit:], w)
	if err != nil {
		return snapshotBudget(err)
	}
	return parseSnapshotImages(w, w.raw[snapshotMetricsLimit:snapshotMetricsLimit+n], uid)
}

// All acquired native resources stay in a.children. A returned UNKNOWN is not
// permission to replace this Cmd, retry a query, or infer Wait from a PID scan.
func runSnapshotQuery(a *snapshotAttempt, phase int, argv []string, dst []byte, w *snapshotArena) (int, error) {
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	r := &a.children[phase]
	r.ioDone = true // No reader goroutine acquired yet. No-launch needs no Wait.
	cmd := exec.CommandContext(ctx, "/bin/ps", argv...)
	cmd.Env = []string{"LC_ALL=C", "LANG=C", "PATH=/usr/bin:/bin"}
	r.cmd = cmd
	// Preserve every endpoint as soon as Pipe acquires it, including the child
	// writer. Start failure does not erase an already-acquired close obligation.
	stdout, err := cmd.StdoutPipe()
	r.endpoints[0].end = stdout
	if child, ok := cmd.Stdout.(io.Closer); ok {
		r.endpoints[2].end = child
	}
	if err != nil {
		return 0, r.closeBeforeLaunch()
	}
	stderr, err := cmd.StderrPipe()
	r.endpoints[1].end = stderr
	if child, ok := cmd.Stderr.(io.Closer); ok {
		r.endpoints[3].end = child
	}
	if err != nil {
		return 0, r.closeBeforeLaunch()
	}
	if phase == 0 {
		// Actual collection window, not the later encoding or requested sleep.
		// /bin/ps enumerates non-atomically somewhere within these boundaries.
		w.metricsObservedAt = time.Now()
		w.metricsStartNS = w.metricsObservedAt.Sub(snapshotClockOrigin).Nanoseconds()
	}
	if err := cmd.Start(); err != nil {
		if cmd.Process != nil {
			// Unexpected acquired child: kill/reap only this original Cmd, once.
			r.acquired = true
			_ = cmd.Process.Kill()
			r.waitCalled = true
			r.waitErr = cmd.Wait()
			r.waitKnown = cmd.ProcessState != nil
		}
		return 0, r.closeBeforeLaunch()
	}
	r.acquired = true
	// os/exec closes its copies at Start. Checking those same original objects
	// (including ErrClosed) confirms our own endpoint receipts, not a new pipe.
	r.endpoints[2].closeOriginal()
	r.endpoints[3].closeOriginal()
	r.ioDone = false
	type captured struct {
		n           int
		err         error
		completedNS int64
	}
	outDone, errDone := make(chan captured, 1), make(chan captured, 1)
	// Only the callback mutates these two endpoint receipts while it can run.
	// Join it before final closes / receipt inspection; no concurrent re-close.
	closeDone := make(chan struct{})
	stopClose := context.AfterFunc(ctx, func() {
		r.endpoints[0].closeOriginal()
		r.endpoints[1].closeOriginal()
		close(closeDone)
	})
	go func() {
		n, e := readSnapshotBounded(stdout, dst, w.readOut[:], cancel)
		outDone <- captured{n, e, time.Since(snapshotClockOrigin).Nanoseconds()}
	}()
	go func() {
		n, e := readSnapshotBounded(stderr, w.stderr[w.stderrUsed:], w.readErr[:], cancel)
		errDone <- captured{n: n, err: e}
	}()
	out, er := <-outDone, <-errDone
	if !stopClose() {
		<-closeDone
	}
	if phase == 0 {
		w.metricsEndNS = out.completedNS // Captured by actual stdout reader, not its consumer.
	}
	w.stderrUsed += er.n
	r.ioDone = true // Both original readers and any cancellation-close callback joined.
	r.waitCalled = true
	r.waitErr = cmd.Wait() // Original Cmd, exactly once. Never repeated by recollection.
	r.waitKnown = cmd.ProcessState != nil
	for i := range r.endpoints {
		r.endpoints[i].closeOriginal()
	}
	if err := a.collectorReceiptError(); err != nil {
		return 0, err // UNKNOWN cannot advance phase or encode success.
	}
	if out.err != nil || er.err != nil || r.waitErr != nil || ctx.Err() != nil || r.hadCloseError() {
		// Known nonzero/signal/report errors remain failures, not owner UNKNOWN.
		reportErr := errors.Join(out.err, er.err, r.waitErr, ctx.Err())
		if r.hadCloseError() {
			reportErr = errors.Join(reportErr, brokerError("plugin_host_process_query_failed"))
		}
		return 0, reportErr
	}
	// Darwin ru_maxrss is bytes (unlike Linux's KiB). This is only the original
	// Wait's kernel high-water accounting, NOT a live sampler or hard RSS limit.
	usage, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok || usage == nil || usage.Maxrss <= 0 {
		return 0, brokerError("plugin_host_permission_unsupported")
	}
	r.maxRSS = uint64(usage.Maxrss)
	if r.maxRSS > snapshotRSSObservationLimit {
		return 0, brokerError("plugin_host_broker_budget")
	}
	return out.n, nil
}

// These helpers operate on the original receipt only. Before a.done the runner
// owns it; afterwards only the serialized recollector may touch its endpoints.
func (r *snapshotCollectorReceipt) closeBeforeLaunch() error {
	for i := range r.endpoints {
		r.endpoints[i].closeOriginal()
	}
	if !r.confirmed() {
		return brokerError("plugin_host_broker_retirement_unknown")
	}
	return brokerError("plugin_host_process_query_failed")
}
func (r *snapshotCollectorReceipt) hadCloseError() bool {
	for i := range r.endpoints {
		if r.endpoints[i].firstErr != nil {
			return true
		}
	}
	return false
}
func readSnapshotBounded(r io.Reader, dst, window []byte, cancel context.CancelFunc) (int, error) {
	used, line := 0, 0
	for {
		remaining := len(dst) - used
		if remaining == 0 {
			cancel()
			return used, brokerError("plugin_host_broker_budget")
		}
		size := min(remaining, len(window))
		n, err := r.Read(window[:size])
		if n > 0 {
			for _, c := range window[:n] {
				if c == '\n' {
					line = 0
				} else {
					line++
					if line > 65536 {
						cancel()
						return used, brokerError("plugin_host_broker_budget")
					}
				}
			}
			copy(dst[used:], window[:n])
			used += n
		}
		if errors.Is(err, io.EOF) {
			return used, nil
		}
		if err != nil {
			cancel()
			return used, brokerError("plugin_host_process_query_failed")
		}
	}
}

func snapshotToken(line []byte, pos *int) []byte {
	for *pos < len(line) && (line[*pos] == ' ' || line[*pos] == '\t') {
		*pos++
	}
	start := *pos
	for *pos < len(line) && line[*pos] != ' ' && line[*pos] != '\t' {
		*pos++
	}
	return line[start:*pos]
}
func snapshotNumber(b []byte) (uint64, error) {
	if len(b) == 0 || len(b) > 20 {
		return 0, brokerError("plugin_host_process_query_failed")
	}
	var value uint64
	for _, c := range b {
		if c < '0' || c > '9' || value > (^uint64(0)-uint64(c-'0'))/10 {
			return 0, brokerError("plugin_host_process_query_failed")
		}
		value = value*10 + uint64(c-'0')
	}
	return value, nil
}
func parseSnapshotMetrics(w *snapshotArena, raw []byte, uid int) error {
	for len(raw) > 0 {
		n := bytes.IndexByte(raw, '\n')
		if n < 0 {
			n = len(raw)
		}
		line := raw[:n]
		if n < len(raw) {
			raw = raw[n+1:]
		} else {
			raw = nil
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		pos := 0
		u, e := snapshotNumber(snapshotToken(line, &pos))
		if e != nil {
			return e
		}
		if u != uint64(uid) {
			continue
		} // Returned UID must match too, not just -U.
		pid, e := snapshotNumber(snapshotToken(line, &pos))
		if e != nil || pid == 0 || pid > math.MaxInt32 {
			return brokerError("plugin_host_process_query_failed")
		}
		ppid, e := snapshotNumber(snapshotToken(line, &pos))
		if e != nil || ppid > math.MaxInt32 {
			return brokerError("plugin_host_process_query_failed")
		}
		cpuBytes := snapshotToken(line, &pos)
		if len(cpuBytes) == 0 || len(cpuBytes) > 32 {
			return brokerError("plugin_host_process_query_failed")
		}
		cpu, e := strconv.ParseFloat(string(cpuBytes), 64)
		if e != nil || math.IsNaN(cpu) || math.IsInf(cpu, 0) || cpu < 0 || cpu > 1000000 {
			return brokerError("plugin_host_process_query_failed")
		}
		rss, e := snapshotNumber(snapshotToken(line, &pos))
		if e != nil {
			return e
		}
		elapsed := snapshotToken(line, &pos)
		if len(elapsed) == 0 || len(elapsed) > 32 {
			return brokerError("plugin_host_process_query_failed")
		}
		cpuTime, e := snapshotCPUTime(snapshotToken(line, &pos))
		if e != nil {
			return e
		}
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
			pos++
		}
		if !utf8.Valid(line[pos:]) || w.count == len(w.rows) {
			return brokerError("plugin_host_broker_budget")
		}
		elapsedSpan, e := w.textSpan(elapsed)
		if e != nil {
			return e
		}
		redacted, e := snapshotRedact(line[pos:], w.redact[:0])
		if e != nil {
			return e
		}
		args, e := w.textSpan(redacted)
		if e != nil {
			return e
		}
		w.rows[w.count] = snapshotRow{pid: int32(pid), ppid: int32(ppid), rss: rss, cpu: cpu, cpuTime: cpuTime, elapsed: elapsedSpan, args: args}
		w.count++
	}
	return nil
}
func snapshotCPUTime(b []byte) (float64, error) {
	if len(b) == 0 || len(b) > 32 {
		return 0, brokerError("plugin_host_process_query_failed")
	}
	total := float64(0)
	for len(b) > 0 {
		n := bytes.IndexByte(b, ':')
		if n < 0 {
			n = len(b)
		}
		value, e := strconv.ParseFloat(string(b[:n]), 64)
		if e != nil || math.IsInf(value, 0) || math.IsNaN(value) || value < 0 {
			return 0, brokerError("plugin_host_process_query_failed")
		}
		total = total*60 + value
		if total > 1e12 || math.IsInf(total, 0) {
			return 0, brokerError("plugin_host_process_query_failed")
		}
		if n == len(b) {
			break
		}
		b = b[n+1:]
	}
	return total, nil
}
func parseSnapshotImages(w *snapshotArena, raw []byte, uid int) error {
	for len(raw) > 0 {
		n := bytes.IndexByte(raw, '\n')
		if n < 0 {
			n = len(raw)
		}
		line := raw[:n]
		if n < len(raw) {
			raw = raw[n+1:]
		} else {
			raw = nil
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		pos := 0
		u, e := snapshotNumber(snapshotToken(line, &pos))
		if e != nil {
			return e
		}
		if u != uint64(uid) {
			continue
		}
		pid, e := snapshotNumber(snapshotToken(line, &pos))
		if e != nil {
			return e
		}
		index, ok := slices.BinarySearchFunc(w.index[:w.count], int64(pid), func(a snapshotIndex, b int64) int {
			if a.pid < b {
				return -1
			}
			if a.pid > b {
				return 1
			}
			return 0
		})
		if !ok {
			continue
		}
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
			pos++
		}
		image := line[pos:]
		if j := bytes.LastIndexByte(image, '/'); j >= 0 {
			image = image[j+1:]
		}
		if len(image) > 255 || !utf8.Valid(image) {
			continue
		} // Unknown, not guessed from argv.
		span, e := w.textSpan(image)
		if e != nil {
			return e
		}
		w.rows[w.index[index].row].image = span
	}
	return nil
}

func asciiEqualFold(a []byte, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i, c := range a {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != b[i] {
			return false
		}
	}
	return true
}
func snapshotSensitive(b []byte) bool {
	for _, key := range [...]string{"token", "secret", "password", "passwd", "authorization", "api-key", "api_key", "apikey", "management-key"} {
		for i := 0; i+len(key) <= len(b); i++ {
			if asciiEqualFold(b[i:i+len(key)], key) {
				return true
			}
		}
	}
	return false
}

// This is bounded best-effort redaction, not a proof that every possible secret
// shape is eliminated. Actual permission confirmation explicitly discloses it.
func snapshotRedact(src, dst []byte) ([]byte, error) {
	hideNext := false
	for pos := 0; pos < len(src); {
		start := pos
		if src[pos] == ' ' || src[pos] == '\t' {
			if len(dst) == 1024 {
				return nil, brokerError("plugin_host_broker_budget")
			}
			dst = append(dst, src[pos])
			pos++
			continue
		}
		quote := byte(0)
		for pos < len(src) {
			c := src[pos]
			if c == '\\' && pos+1 < len(src) {
				pos += 2
				continue
			}
			if c == '\'' || c == '"' {
				if quote == 0 {
					quote = c
				} else if quote == c {
					quote = 0
				}
			}
			if quote == 0 && (c == ' ' || c == '\t') {
				break
			}
			pos++
		}
		token := src[start:pos]
		secret := snapshotSensitive(token)
		urlSecret := bytes.Contains(token, []byte("://")) && (bytes.ContainsRune(token, '@') || bytes.ContainsRune(token, '?'))
		redact := hideNext || secret || urlSecret || asciiEqualFold(token, "bearer") || asciiEqualFold(token, "basic")
		hideNext = (secret && !bytes.ContainsRune(token, '=')) || asciiEqualFold(token, "bearer") || asciiEqualFold(token, "basic")
		if redact {
			token = []byte("[redacted]")
		}
		if len(token) > 1024-len(dst) {
			return nil, brokerError("plugin_host_broker_budget")
		}
		dst = append(dst, token...)
	}
	return dst, nil
}
