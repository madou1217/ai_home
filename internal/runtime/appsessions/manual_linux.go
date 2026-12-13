package appsessions

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Linux reports field 22 of /proc/PID/stat in USER_HZ ticks after boot.
var bootTime = sync.OnceValues(func() (time.Time, error) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			sec, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			return time.Unix(sec, 0), err
		}
	}
	return time.Time{}, errors.New("missing /proc/stat boot time")
})

func inspectProcess(pid int) (processIdentity, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return processIdentity{}, nil
	}
	if err != nil {
		return processIdentity{}, err
	}
	stat := string(raw)
	first, last := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if first < 0 || last <= first {
		return processIdentity{}, errors.New("invalid process name")
	}
	fields := strings.Fields(stat[last+1:])
	if len(fields) < 20 {
		return processIdentity{}, errors.New("invalid process stat")
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return processIdentity{}, nil
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return processIdentity{}, err
	}
	boot, err := bootTime()
	hasTerminal := fields[4] != "0" // tty_nr (field 7); fields starts at state (3).
	return processIdentity{
		start:    boot.Add(time.Duration(ticks) * 10 * time.Millisecond),
		name:     stat[first+1 : last],
		terminal: &hasTerminal,
	}, err
}
