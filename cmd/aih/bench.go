package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/telemetry"
)

const benchUsage = `AIH Bench - Real-machine filesystem and network benchmark harness

Usage:
  aih bench fs  --dir <path> [--size-mb 6] [--writers 6] [--rounds 20] [--files 200] [--json]
  aih bench net --listen <addr> [--proto both|tcp|udp]
  aih bench net --target <addr> [--proto both|tcp|udp] [--duration 10s] [--payload 1200] [--pps 50] [--json]

Notes:
  fs  runs real filesystem operations in <dir>/.aih-bench-<ts> and removes it on exit.
  net measures UDP RTT p50/p95/p99, packet loss %, RFC 3550 jitter, UDP goodput, and
      bidirectional TCP goodput between a listener and target peer.
`

func runBenchCommand(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "bench" {
		return false, nil
	}
	if len(arguments) < 2 || isRootHelp(arguments[1]) || arguments[1] == "help" {
		out, done := ofHelpOutput(runtime.stdout)
		_, _ = fmt.Fprint(out, benchUsage)
		done()
		return true, nil
	}
	benchCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch strings.ToLower(strings.TrimSpace(arguments[1])) {
	case "fs":
		return true, runBenchFS(benchCtx, arguments[2:], runtime)
	case "net":
		return true, runBenchNet(benchCtx, arguments[2:], runtime)
	default:
		return true, fmt.Errorf("unknown bench subcommand %q (expected fs or net)", arguments[1])
	}
}

type benchHostInfo struct {
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	GoVersion string `json:"goVersion"`
	NumCPU    int    `json:"numCpu"`
}

type benchResourceInfo struct {
	ElapsedMs    float64 `json:"elapsedMs"`
	HeapAllocMiB float64 `json:"heapAllocMiB"`
	SysMemMiB    float64 `json:"sysMemMiB"`
	TotalAllocMB float64 `json:"totalAllocMiB"`
	NumGC        uint32  `json:"numGc"`
}

type benchSeqResult struct {
	SizeBytes    int64   `json:"sizeBytes"`
	WriteElapsed float64 `json:"writeElapsedMs"`
	WriteMiBPerS float64 `json:"writeMiBPerSec"`
	ReadElapsed  float64 `json:"readElapsedMs"`
	ReadMiBPerS  float64 `json:"readMiBPerSec"`
	SHA256       string  `json:"sha256"`
	IntegrityOK  bool    `json:"integrityOk"`
}

type benchConcurrentResult struct {
	Writers            int     `json:"writers"`
	BytesPerWriter     int64   `json:"bytesPerWriter"`
	ExtraByteWriters   int     `json:"extraByteWriters,omitempty"`
	TotalBytes         int64   `json:"totalBytes"`
	ElapsedMs          float64 `json:"elapsedMs"`
	AggregateMiBPerSec float64 `json:"aggregateMiBPerSec"`
	VerifiedFiles      int     `json:"verifiedFiles"`
	VerifiedBytes      int64   `json:"verifiedBytes"`
	IntegrityOK        bool    `json:"integrityOk"`
	Error              string  `json:"error,omitempty"`
}

type benchFSReport struct {
	OK        bool                      `json:"ok"`
	Timestamp string                    `json:"timestamp"`
	Dir       string                    `json:"dir"`
	Host      benchHostInfo             `json:"host"`
	Config    map[string]any            `json:"config"`
	Resources benchResourceInfo         `json:"resources"`
	StatCold  telemetry.LatencySnapshot `json:"statCold"`
	StatHot   telemetry.LatencySnapshot `json:"statHot"`
	DirEnum   struct {
		Files   int                       `json:"files"`
		Latency telemetry.LatencySnapshot `json:"latency"`
	} `json:"dirEnum"`
	Write4KFSync telemetry.LatencySnapshot `json:"write4kFsync"`
	Read4K       telemetry.LatencySnapshot `json:"read4k"`
	Sequential   benchSeqResult            `json:"sequential"`
	AtomicSave   telemetry.LatencySnapshot `json:"atomicSave"`
	Concurrent   benchConcurrentResult     `json:"concurrent"`
}

func runBenchFS(ctx context.Context, arguments []string, runtime commandRuntime) error {
	fs := flag.NewFlagSet("aih bench fs", flag.ContinueOnError)
	ofFlagUsage(fs, "")
	fs.SetOutput(runtime.stderr)
	dir := fs.String("dir", "", "target directory to benchmark")
	sizeMB := fs.Int("size-mb", 6, "sequential and aggregate concurrent payload size in MiB")
	writers := fs.Int("writers", 6, "number of concurrent writers")
	rounds := fs.Int("rounds", 20, "iterations for latency micro-benchmarks")
	files := fs.Int("files", 200, "file count for directory enumeration benchmark")
	asJSON := fs.Bool("json", false, "output JSON report")
	if err := fs.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(*dir) == "" {
		return errors.New("aih bench fs requires --dir <path>")
	}
	if *sizeMB < 1 || *sizeMB > 2048 {
		return errors.New("--size-mb must be between 1 and 2048")
	}
	if *writers < 1 || *writers > 64 {
		return errors.New("--writers must be between 1 and 64")
	}
	if *rounds < 5 || *rounds > 1000 {
		return errors.New("--rounds must be between 5 and 1000")
	}
	if *files < 10 || *files > 5000 {
		return errors.New("--files must be between 10 and 5000")
	}

	absDir, err := filepath.Abs(strings.TrimSpace(*dir))
	if err != nil {
		return err
	}
	info, err := os.Stat(absDir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("benchmark target is not an accessible directory: %s", absDir)
	}

	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	scratch := filepath.Join(absDir, fmt.Sprintf(".aih-bench-%d-%s", time.Now().UnixMilli(), hex.EncodeToString(nonce[:])))
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return fmt.Errorf("create benchmark scratch directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()

	var memStart, memEnd goruntime.MemStats
	goruntime.ReadMemStats(&memStart)
	started := time.Now()

	report := benchFSReport{
		OK:        true,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Dir:       absDir,
		Host: benchHostInfo{
			GOOS:      goruntime.GOOS,
			GOARCH:    goruntime.GOARCH,
			GoVersion: goruntime.Version(),
			NumCPU:    goruntime.NumCPU(),
		},
		Config: map[string]any{
			"sizeMb":  *sizeMB,
			"writers": *writers,
			"rounds":  *rounds,
			"files":   *files,
		},
	}

	// 1. Cold & Hot stat metadata latency
	statDir := filepath.Join(scratch, "stat")
	if err := os.MkdirAll(statDir, 0o700); err != nil {
		return err
	}
	statFiles := max(*rounds, 20)
	statPaths := make([]string, 0, statFiles)
	for i := 0; i < statFiles; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p := filepath.Join(statDir, fmt.Sprintf("f-%04d.dat", i))
		if err := os.WriteFile(p, []byte("aih-stat-probe"), 0o600); err != nil {
			return err
		}
		statPaths = append(statPaths, p)
	}
	coldHist := telemetry.NewExactHistogram()
	for _, p := range statPaths {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t0 := time.Now()
		if _, err := os.Stat(p); err != nil {
			return err
		}
		coldHist.Observe(time.Since(t0))
	}
	hotHist := telemetry.NewExactHistogram()
	hotTarget := statPaths[0]
	for i := 0; i < *rounds*5; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t0 := time.Now()
		if _, err := os.Stat(hotTarget); err != nil {
			return err
		}
		hotHist.Observe(time.Since(t0))
	}
	report.StatCold = coldHist.Snapshot()
	report.StatHot = hotHist.Snapshot()

	// 2. Directory enumeration (default 200 files)
	enumDir := filepath.Join(scratch, "enum")
	if err := os.MkdirAll(enumDir, 0o700); err != nil {
		return err
	}
	for i := 0; i < *files; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p := filepath.Join(enumDir, fmt.Sprintf("entry-%04d.dat", i))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			return err
		}
	}
	enumHist := telemetry.NewExactHistogram()
	for i := 0; i < *rounds; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t0 := time.Now()
		entries, err := os.ReadDir(enumDir)
		if err != nil {
			return err
		}
		enumHist.Observe(time.Since(t0))
		if len(entries) != *files {
			return fmt.Errorf("dir enumeration returned %d entries, expected %d", len(entries), *files)
		}
	}
	report.DirEnum.Files = *files
	report.DirEnum.Latency = enumHist.Snapshot()

	// 3. 4 KiB read/write + fsync latency
	buf4K := make([]byte, 4096)
	_, _ = rand.Read(buf4K)
	read4KBuf := make([]byte, 4096)
	rwFile := filepath.Join(scratch, "rw4k.bin")
	write4KHist := telemetry.NewExactHistogram()
	read4KHist := telemetry.NewExactHistogram()
	for i := 0; i < *rounds; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		buf4K[0] = byte(i)
		t0 := time.Now()
		f, err := os.OpenFile(rwFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.Write(buf4K); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		write4KHist.Observe(time.Since(t0))

		t1 := time.Now()
		rf, err := os.Open(rwFile)
		if err != nil {
			return err
		}
		if _, err := io.ReadFull(rf, read4KBuf); err != nil {
			_ = rf.Close()
			return err
		}
		if err := rf.Close(); err != nil {
			return err
		}
		read4KHist.Observe(time.Since(t1))
	}
	report.Write4KFSync = write4KHist.Snapshot()
	report.Read4K = read4KHist.Snapshot()

	// 4. Sequential read & write throughput (sizeMB MiB)
	seqSize := int64(*sizeMB) * 1024 * 1024
	seqPath := filepath.Join(scratch, "seq.bin")
	chunk := make([]byte, 128*1024)
	_, _ = rand.Read(chunk)
	writeHash := sha256.New()
	seqWriteStart := time.Now()
	wf, err := os.OpenFile(seqPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	remaining := seqSize
	for remaining > 0 {
		if ctx.Err() != nil {
			_ = wf.Close()
			return ctx.Err()
		}
		step := int64(len(chunk))
		if remaining < step {
			step = remaining
		}
		n, wErr := wf.Write(chunk[:step])
		if wErr != nil {
			_ = wf.Close()
			return wErr
		}
		_, _ = writeHash.Write(chunk[:n])
		remaining -= int64(n)
	}
	if err := wf.Sync(); err != nil {
		_ = wf.Close()
		return err
	}
	if err := wf.Close(); err != nil {
		return err
	}
	seqWriteDur := time.Since(seqWriteStart)
	expectedSeqHex := hex.EncodeToString(writeHash.Sum(nil))

	readHash := sha256.New()
	readBuf := make([]byte, 128*1024)
	seqReadStart := time.Now()
	rf, err := os.Open(seqPath)
	if err != nil {
		return err
	}
	if _, err := io.CopyBuffer(readHash, rf, readBuf); err != nil {
		_ = rf.Close()
		return err
	}
	if err := rf.Close(); err != nil {
		return err
	}
	seqReadDur := time.Since(seqReadStart)
	actualSeqHex := hex.EncodeToString(readHash.Sum(nil))
	seqOK := actualSeqHex == expectedSeqHex
	if !seqOK {
		report.OK = false
	}
	report.Sequential = benchSeqResult{
		SizeBytes:    seqSize,
		WriteElapsed: round3(float64(seqWriteDur.Nanoseconds()) / 1e6),
		WriteMiBPerS: round3((float64(seqSize) / (1024 * 1024)) / math.Max(seqWriteDur.Seconds(), 1e-6)),
		ReadElapsed:  round3(float64(seqReadDur.Nanoseconds()) / 1e6),
		ReadMiBPerS:  round3((float64(seqSize) / (1024 * 1024)) / math.Max(seqReadDur.Seconds(), 1e-6)),
		SHA256:       actualSeqHex,
		IntegrityOK:  seqOK,
	}

	// 5. Editor atomic-save (temp write + fsync + rename)
	atomicDir := filepath.Join(scratch, "atomic")
	if err := os.MkdirAll(atomicDir, 0o700); err != nil {
		return err
	}
	atomicTarget := filepath.Join(atomicDir, "document.go")
	atomicPayload := make([]byte, 16*1024)
	_, _ = rand.Read(atomicPayload)
	atomicHist := telemetry.NewExactHistogram()
	for i := 0; i < *rounds; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		atomicPayload[0] = byte(i)
		t0 := time.Now()
		tmp, err := os.CreateTemp(atomicDir, ".document.go.tmp-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		if _, err := tmp.Write(atomicPayload); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		if err := os.Rename(tmpName, atomicTarget); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		atomicHist.Observe(time.Since(t0))
	}
	report.AtomicSave = atomicHist.Snapshot()

	// 6. Concurrent N-writer throughput & integrity SHA-256 verification
	concDir := filepath.Join(scratch, "concurrent")
	if err := os.MkdirAll(concDir, 0o700); err != nil {
		return err
	}
	bytesPerWriter := seqSize / int64(*writers)
	extraByteWriters := int(seqSize % int64(*writers))
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	var verified atomic.Int32
	var verifiedReadBytes atomic.Int64
	errCh := make(chan error, *writers)
	concStart := time.Now()
	for w := 0; w < *writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			path := filepath.Join(concDir, fmt.Sprintf("writer-%02d.bin", id))
			block := make([]byte, 64*1024)
			for i := range block {
				block[i] = byte((id*31 + i*17) & 0xff)
			}
			<-startGate
			if ctx.Err() != nil {
				errCh <- ctx.Err()
				return
			}
			wHash := sha256.New()
			f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				errCh <- err
				return
			}
			rem := bytesPerWriter
			if id < extraByteWriters {
				rem++
			}
			var seq byte
			for rem > 0 {
				step := int64(len(block))
				if rem < step {
					step = rem
				}
				block[0] = seq
				seq++
				n, wErr := f.Write(block[:step])
				if wErr != nil {
					_ = f.Close()
					errCh <- wErr
					return
				}
				_, _ = wHash.Write(block[:n])
				rem -= int64(n)
			}
			if err := f.Sync(); err != nil {
				_ = f.Close()
				errCh <- err
				return
			}
			if err := f.Close(); err != nil {
				errCh <- err
				return
			}
			expected := hex.EncodeToString(wHash.Sum(nil))
			rf, err := os.Open(path)
			if err != nil {
				errCh <- err
				return
			}
			rHash := sha256.New()
			readBytes, err := io.Copy(rHash, rf)
			if err != nil {
				_ = rf.Close()
				errCh <- err
				return
			}
			_ = rf.Close()
			if hex.EncodeToString(rHash.Sum(nil)) != expected {
				errCh <- fmt.Errorf("writer %d sha256 mismatch", id)
				return
			}
			verified.Add(1)
			verifiedReadBytes.Add(readBytes)
		}(w)
	}
	close(startGate)
	wg.Wait()
	concDur := time.Since(concStart)
	close(errCh)
	var concErr error
	for e := range errCh {
		if concErr == nil {
			concErr = e
		}
	}
	verifiedFiles := int(verified.Load())
	verifiedBytes := verifiedReadBytes.Load()
	concOK := concErr == nil && verifiedFiles == *writers && verifiedBytes == seqSize
	if !concOK {
		report.OK = false
	}
	report.Concurrent = benchConcurrentResult{
		Writers:            *writers,
		BytesPerWriter:     bytesPerWriter,
		ExtraByteWriters:   extraByteWriters,
		TotalBytes:         seqSize,
		ElapsedMs:          round3(float64(concDur.Nanoseconds()) / 1e6),
		AggregateMiBPerSec: round3((float64(verifiedBytes) / (1024 * 1024)) / math.Max(concDur.Seconds(), 1e-6)),
		VerifiedFiles:      verifiedFiles,
		VerifiedBytes:      verifiedBytes,
		IntegrityOK:        concOK,
	}
	if concErr != nil {
		report.Concurrent.Error = concErr.Error()
	}

	goruntime.ReadMemStats(&memEnd)
	report.Resources = benchResourceInfo{
		ElapsedMs:    round3(float64(time.Since(started).Nanoseconds()) / 1e6),
		HeapAllocMiB: round3(float64(memEnd.HeapAlloc) / (1024 * 1024)),
		SysMemMiB:    round3(float64(memEnd.Sys) / (1024 * 1024)),
		TotalAllocMB: round3(float64(memEnd.TotalAlloc-memStart.TotalAlloc) / (1024 * 1024)),
		NumGC:        memEnd.NumGC - memStart.NumGC,
	}

	if *asJSON {
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		writeBenchFSTable(runtime.stdout, report)
	}
	if !report.OK {
		return errors.New("filesystem benchmark integrity verification failed")
	}
	return nil
}

func writeBenchFSTable(out io.Writer, r benchFSReport) {
	if renderBenchFSHUD(out, r) {
		return
	}
	_, _ = fmt.Fprintf(out, "AIH Filesystem Benchmark (%s/%s, %d CPUs, %s)\n", r.Host.GOOS, r.Host.GOARCH, r.Host.NumCPU, r.Host.GoVersion)
	_, _ = fmt.Fprintf(out, "Target: %s\n\n", r.Dir)
	_, _ = fmt.Fprintf(out, "%-24s %8s %10s %10s %10s %10s\n", "Operation", "Count", "p50 (ms)", "p95 (ms)", "p99 (ms)", "max (ms)")
	_, _ = fmt.Fprintf(out, "%s\n", strings.Repeat("-", 78))
	row := func(name string, s telemetry.LatencySnapshot) {
		_, _ = fmt.Fprintf(out, "%-24s %8d %10.3f %10.3f %10.3f %10.3f\n", name, s.Count, s.P50Ms, s.P95Ms, s.P99Ms, s.MaxMs)
	}
	row("stat (cold)", r.StatCold)
	row("stat (hot)", r.StatHot)
	row(fmt.Sprintf("dir enum (%d files)", r.DirEnum.Files), r.DirEnum.Latency)
	row("write 4KiB + fsync", r.Write4KFSync)
	row("read 4KiB", r.Read4K)
	row("editor atomic-save", r.AtomicSave)
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintf(out, "Sequential (%d MiB): write=%.2f MiB/s (%.1f ms)  read=%.2f MiB/s (%.1f ms)  sha256_ok=%t\n",
		r.Sequential.SizeBytes/(1024*1024), r.Sequential.WriteMiBPerS, r.Sequential.WriteElapsed,
		r.Sequential.ReadMiBPerS, r.Sequential.ReadElapsed, r.Sequential.IntegrityOK)
	_, _ = fmt.Fprintf(out, "Concurrent (%d writers, %.2f MiB total): %.2f verified MiB/s (%.1f ms)  verified=%d/%d  integrity_ok=%t\n",
		r.Concurrent.Writers, float64(r.Concurrent.TotalBytes)/(1024*1024),
		r.Concurrent.AggregateMiBPerSec, r.Concurrent.ElapsedMs,
		r.Concurrent.VerifiedFiles, r.Concurrent.Writers, r.Concurrent.IntegrityOK)
	_, _ = fmt.Fprintf(out, "Resources: elapsed=%.1f ms  heap=%.2f MiB  sys=%.2f MiB  alloc=%.2f MiB  gc=%d\n",
		r.Resources.ElapsedMs, r.Resources.HeapAllocMiB, r.Resources.SysMemMiB, r.Resources.TotalAllocMB, r.Resources.NumGC)
}

// --- Network Benchmark (UDP RTT/Loss/Jitter/Goodput + Bidirectional TCP Goodput) ---

const (
	benchUDPEcho      byte = 0x01
	benchUDPFlood     byte = 0x02
	benchUDPStats     byte = 0x03
	benchTCPBidi      byte = 0x12
	benchTCPChunkSize      = 64 * 1024
)

type benchNetUDPResult struct {
	PayloadBytes     int                       `json:"payloadBytes"`
	ProbesSent       uint64                    `json:"probesSent"`
	ProbesReceived   uint64                    `json:"probesReceived"`
	PacketLossPct    float64                   `json:"packetLossPercent"`
	JitterMs         float64                   `json:"jitterMs"`
	RTT              telemetry.LatencySnapshot `json:"rtt"`
	FloodPacketsSent uint64                    `json:"floodPacketsSent"`
	FloodPacketsRecv uint64                    `json:"floodPacketsReceived"`
	FloodLossPct     float64                   `json:"floodLossPercent"`
	TxMbps           float64                   `json:"txMbps"`
	GoodputMbps      float64                   `json:"goodputMbps"`
	FloodElapsedMs   float64                   `json:"floodElapsedMs"`
}

type benchNetTCPResult struct {
	ConnectRTTMs float64 `json:"connectRttMs"`
	TxBytes      int64   `json:"txBytes"`
	RxBytes      int64   `json:"rxBytes"`
	ElapsedMs    float64 `json:"elapsedMs"`
	TxMbps       float64 `json:"txMbps"`
	RxMbps       float64 `json:"rxMbps"`
	CombinedMbps float64 `json:"combinedMbps"`
}

type benchNetReport struct {
	OK        bool               `json:"ok"`
	Timestamp string             `json:"timestamp"`
	Target    string             `json:"target"`
	Proto     string             `json:"proto"`
	Duration  string             `json:"duration"`
	Host      benchHostInfo      `json:"host"`
	UDP       *benchNetUDPResult `json:"udp,omitempty"`
	TCP       *benchNetTCPResult `json:"tcp,omitempty"`
}

func runBenchNet(ctx context.Context, arguments []string, runtime commandRuntime) error {
	fs := flag.NewFlagSet("aih bench net", flag.ContinueOnError)
	ofFlagUsage(fs, "")
	fs.SetOutput(runtime.stderr)
	listenAddr := fs.String("listen", "", "listen address (host:port) for benchmark server mode")
	targetAddr := fs.String("target", "", "target address (host:port) for benchmark client mode")
	proto := fs.String("proto", "both", "protocol: tcp, udp, or both")
	duration := fs.Duration("duration", 10*time.Second, "measurement duration")
	payload := fs.Int("payload", 1200, "UDP payload size in bytes")
	pps := fs.Int("pps", 50, "UDP RTT probe rate (packets per second)")
	asJSON := fs.Bool("json", false, "output JSON report")
	if err := fs.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	modeProto := strings.ToLower(strings.TrimSpace(*proto))
	if modeProto != "tcp" && modeProto != "udp" && modeProto != "both" {
		return errors.New("--proto must be tcp, udp, or both")
	}
	listen := strings.TrimSpace(*listenAddr)
	target := strings.TrimSpace(*targetAddr)
	if (listen == "" && target == "") || (listen != "" && target != "") {
		return errors.New("specify exactly one of --listen <addr> or --target <addr>")
	}
	if listen != "" {
		return runBenchNetServer(ctx, listen, modeProto, runtime.stdout)
	}
	if *duration < time.Second || *duration > 5*time.Minute {
		return errors.New("--duration must be between 1s and 5m")
	}
	if *payload < 24 || *payload > 65000 {
		return errors.New("--payload must be between 24 and 65000")
	}
	if *pps < 5 || *pps > 500 {
		return errors.New("--pps must be between 5 and 500")
	}
	return runBenchNetClient(ctx, target, modeProto, *duration, *payload, *pps, *asJSON, runtime.stdout)
}

type udpFloodSession struct {
	packets  uint64
	bytes    uint64
	lastSeen time.Time
}

func runBenchNetServer(ctx context.Context, addr, proto string, out io.Writer) error {
	var tcpLn net.Listener
	var udpConn net.PacketConn
	var err error

	if proto == "tcp" || proto == "both" {
		tcpLn, err = (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("listen tcp %s: %w", addr, err)
		}
		defer tcpLn.Close()
	}
	if proto == "udp" || proto == "both" {
		udpAddr := addr
		if tcpLn != nil {
			udpAddr = tcpLn.Addr().String()
		}
		udpConn, err = (&net.ListenConfig{}).ListenPacket(ctx, "udp", udpAddr)
		if err != nil {
			return fmt.Errorf("listen udp %s: %w", udpAddr, err)
		}
		defer udpConn.Close()
	}

	bound := addr
	if tcpLn != nil {
		bound = tcpLn.Addr().String()
	} else if udpConn != nil {
		bound = udpConn.LocalAddr().String()
	}
	_, _ = fmt.Fprintf(out, "[aih bench net] listening on %s (proto=%s)\n", bound, proto)

	stop := context.AfterFunc(ctx, func() {
		if tcpLn != nil {
			_ = tcpLn.Close()
		}
		if udpConn != nil {
			_ = udpConn.Close()
		}
	})
	defer stop()

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	if tcpLn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				conn, aErr := tcpLn.Accept()
				if aErr != nil {
					if ctx.Err() == nil {
						errCh <- aErr
					}
					return
				}
				go handleBenchTCPConn(ctx, conn)
			}
		}()
	}

	if udpConn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			serveBenchUDP(ctx, udpConn)
		}()
	}

	<-ctx.Done()
	wg.Wait()
	select {
	case e := <-errCh:
		return e
	default:
		return nil
	}
}

func handleBenchTCPConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hdr [5]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	if hdr[0] != benchTCPBidi {
		return
	}
	durMs := binary.BigEndian.Uint32(hdr[1:5])
	if durMs < 500 || durMs > 300000 {
		return
	}
	dur := time.Duration(durMs) * time.Millisecond
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	var wg sync.WaitGroup
	wg.Add(2)
	// Drain client upload until client closes write half.
	go func() {
		defer wg.Done()
		buf := make([]byte, benchTCPChunkSize)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()
	// Stream server download for requested duration, then half-close write.
	go func() {
		defer wg.Done()
		chunk := make([]byte, benchTCPChunkSize)
		for i := range chunk {
			chunk[i] = byte(i & 0xff)
		}
		deadline := time.Now().Add(dur)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			if _, err := conn.Write(chunk); err != nil {
				return
			}
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

func serveBenchUDP(ctx context.Context, pc net.PacketConn) {
	var mu sync.Mutex
	sessions := make(map[uint64]*udpFloodSession)
	buf := make([]byte, 65535)
	var resp [25]byte

	for ctx.Err() == nil {
		n, peer, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if n < 1 {
			continue
		}
		switch buf[0] {
		case benchUDPEcho:
			_, _ = pc.WriteTo(buf[:n], peer)
		case benchUDPFlood:
			if n < 17 {
				continue
			}
			sid := binary.BigEndian.Uint64(buf[1:9])
			now := time.Now()
			mu.Lock()
			s := sessions[sid]
			if s == nil {
				if len(sessions) > 256 {
					for k, v := range sessions {
						if now.Sub(v.lastSeen) > 2*time.Minute {
							delete(sessions, k)
						}
					}
				}
				s = &udpFloodSession{}
				sessions[sid] = s
			}
			s.packets++
			s.bytes += uint64(n)
			s.lastSeen = now
			mu.Unlock()
		case benchUDPStats:
			if n < 9 {
				continue
			}
			sid := binary.BigEndian.Uint64(buf[1:9])
			mu.Lock()
			var pkts, bytes uint64
			if s := sessions[sid]; s != nil {
				pkts = s.packets
				bytes = s.bytes
			}
			mu.Unlock()
			resp[0] = benchUDPStats
			binary.BigEndian.PutUint64(resp[1:9], sid)
			binary.BigEndian.PutUint64(resp[9:17], pkts)
			binary.BigEndian.PutUint64(resp[17:25], bytes)
			_, _ = pc.WriteTo(resp[:], peer)
		}
	}
}

func runBenchNetClient(ctx context.Context, target, proto string, duration time.Duration, payload, pps int, asJSON bool, out io.Writer) error {
	report := benchNetReport{
		OK:        true,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Target:    target,
		Proto:     proto,
		Duration:  duration.String(),
		Host: benchHostInfo{
			GOOS:      goruntime.GOOS,
			GOARCH:    goruntime.GOARCH,
			GoVersion: goruntime.Version(),
			NumCPU:    goruntime.NumCPU(),
		},
	}

	if proto == "udp" || proto == "both" {
		udpRes, err := measureBenchUDP(ctx, target, duration, payload, pps)
		if err != nil {
			return err
		}
		report.UDP = &udpRes
	}
	if proto == "tcp" || proto == "both" {
		tcpRes, err := measureBenchTCP(ctx, target, duration)
		if err != nil {
			return err
		}
		report.TCP = &tcpRes
	}

	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	writeBenchNetTable(out, report)
	return nil
}

func measureBenchUDP(ctx context.Context, target string, duration time.Duration, payload, pps int) (benchNetUDPResult, error) {
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "udp", target)
	if err != nil {
		return benchNetUDPResult{}, fmt.Errorf("dial udp %s: %w", target, err)
	}
	defer conn.Close()

	probeDur := duration / 2
	if probeDur < time.Second {
		probeDur = time.Second
	}
	if probeDur > 5*time.Second {
		probeDur = 5 * time.Second
	}
	floodDur := duration - probeDur
	if floodDur < time.Second {
		floodDur = time.Second
	}

	// Phase 1: RTT, packet loss %, and RFC 3550 inter-arrival jitter.
	probeInterval := time.Second / time.Duration(pps)
	probeCount := int(probeDur / probeInterval)
	if probeCount < 10 {
		probeCount = 10
	}

	var mu sync.Mutex
	sentAt := make(map[uint64]int64, probeCount)
	hist := telemetry.NewExactHistogram()
	var received uint64
	var prevTransit int64
	var hasPrevTransit bool
	var jitterNs float64

	rxDone := make(chan struct{})
	rxStop := make(chan struct{})
	go func() {
		defer close(rxDone)
		buf := make([]byte, 65535)
		for {
			select {
			case <-rxStop:
				return
			default:
			}
			_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
			n, rErr := conn.Read(buf)
			if rErr != nil {
				var ne net.Error
				if errors.As(rErr, &ne) && ne.Timeout() {
					continue
				}
				return
			}
			if n < 17 || buf[0] != benchUDPEcho {
				continue
			}
			recvNs := time.Now().UnixNano()
			seq := binary.BigEndian.Uint64(buf[1:9])
			sendNs := int64(binary.BigEndian.Uint64(buf[9:17]))
			mu.Lock()
			if _, exists := sentAt[seq]; exists {
				delete(sentAt, seq)
				rtt := recvNs - sendNs
				if rtt < 0 {
					rtt = 0
				}
				hist.Observe(time.Duration(rtt))
				received++
				// RFC 3550 jitter estimator over consecutive transit times.
				if hasPrevTransit {
					d := float64(rtt - prevTransit)
					if d < 0 {
						d = -d
					}
					jitterNs += (d - jitterNs) / 16.0
				}
				prevTransit = rtt
				hasPrevTransit = true
			}
			mu.Unlock()
		}
	}()

	pkt := make([]byte, payload)
	pkt[0] = benchUDPEcho
	ticker := time.NewTicker(probeInterval)
	var sent uint64
	for i := 0; i < probeCount && ctx.Err() == nil; i++ {
		seq := uint64(i + 1)
		nowNs := time.Now().UnixNano()
		binary.BigEndian.PutUint64(pkt[1:9], seq)
		binary.BigEndian.PutUint64(pkt[9:17], uint64(nowNs))
		mu.Lock()
		sentAt[seq] = nowNs
		mu.Unlock()
		if _, wErr := conn.Write(pkt); wErr == nil {
			sent++
		}
		if i+1 < probeCount {
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
	}
	ticker.Stop()
	// Drain late replies briefly.
	drainTimer := time.NewTimer(250 * time.Millisecond)
	select {
	case <-ctx.Done():
		drainTimer.Stop()
	case <-drainTimer.C:
	}
	close(rxStop)
	<-rxDone

	if ctx.Err() != nil {
		return benchNetUDPResult{}, ctx.Err()
	}

	var lossPct float64
	if sent > 0 && sent >= received {
		lossPct = round3((float64(sent-received) / float64(sent)) * 100)
	}

	// Phase 2: Sustained UDP goodput flood.
	var sidBytes [8]byte
	_, _ = rand.Read(sidBytes[:])
	sid := binary.BigEndian.Uint64(sidBytes[:])
	if sid == 0 {
		sid = uint64(time.Now().UnixNano())
	}
	floodPkt := make([]byte, payload)
	floodPkt[0] = benchUDPFlood
	binary.BigEndian.PutUint64(floodPkt[1:9], sid)
	var floodSent, floodBytesSent uint64
	floodStart := time.Now()
	floodEnd := floodStart.Add(floodDur)
	for time.Now().Before(floodEnd) && ctx.Err() == nil {
		floodSent++
		binary.BigEndian.PutUint64(floodPkt[9:17], floodSent)
		if n, wErr := conn.Write(floodPkt); wErr == nil {
			floodBytesSent += uint64(n)
		}
		// Light yield every 64 packets so kernel UDP RX buffers drain cleanly on localhost.
		if floodSent%64 == 0 {
			time.Sleep(100 * time.Microsecond)
		}
	}
	floodActual := time.Since(floodStart)
	if ctx.Err() != nil {
		return benchNetUDPResult{}, ctx.Err()
	}

	// Query server-side received counters for exact goodput & loss.
	var query [9]byte
	query[0] = benchUDPStats
	binary.BigEndian.PutUint64(query[1:9], sid)
	var reply [64]byte
	var floodRecv, floodRecvBytes uint64
	for attempt := 0; attempt < 6; attempt++ {
		_, _ = conn.Write(query[:])
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, rErr := conn.Read(reply[:])
		if rErr == nil && n >= 25 && reply[0] == benchUDPStats && binary.BigEndian.Uint64(reply[1:9]) == sid {
			floodRecv = binary.BigEndian.Uint64(reply[9:17])
			floodRecvBytes = binary.BigEndian.Uint64(reply[17:25])
			break
		}
	}
	var floodLoss float64
	if floodSent > 0 && floodSent >= floodRecv {
		floodLoss = round3((float64(floodSent-floodRecv) / float64(floodSent)) * 100)
	}
	sec := math.Max(floodActual.Seconds(), 1e-6)
	return benchNetUDPResult{
		PayloadBytes:     payload,
		ProbesSent:       sent,
		ProbesReceived:   received,
		PacketLossPct:    lossPct,
		JitterMs:         round3(jitterNs / 1e6),
		RTT:              hist.Snapshot(),
		FloodPacketsSent: floodSent,
		FloodPacketsRecv: floodRecv,
		FloodLossPct:     floodLoss,
		TxMbps:           round3((float64(floodBytesSent) * 8) / sec / 1e6),
		GoodputMbps:      round3((float64(floodRecvBytes) * 8) / sec / 1e6),
		FloodElapsedMs:   round3(float64(floodActual.Nanoseconds()) / 1e6),
	}, nil
}

func measureBenchTCP(ctx context.Context, target string, duration time.Duration) (benchNetTCPResult, error) {
	tConnect := time.Now()
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	if err != nil {
		return benchNetTCPResult{}, fmt.Errorf("dial tcp %s: %w", target, err)
	}
	connectRTT := time.Since(tConnect)
	defer conn.Close()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	var hdr [5]byte
	hdr[0] = benchTCPBidi
	binary.BigEndian.PutUint32(hdr[1:5], uint32(duration.Milliseconds()))
	if _, err := conn.Write(hdr[:]); err != nil {
		return benchNetTCPResult{}, fmt.Errorf("write tcp benchmark header: %w", err)
	}

	var txBytes, rxBytes atomic.Int64
	var wg sync.WaitGroup
	wg.Add(2)
	started := time.Now()
	// Upload goroutine
	go func() {
		defer wg.Done()
		chunk := make([]byte, benchTCPChunkSize)
		for i := range chunk {
			chunk[i] = byte((i * 13) & 0xff)
		}
		deadline := time.Now().Add(duration)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			n, wErr := conn.Write(chunk)
			if n > 0 {
				txBytes.Add(int64(n))
			}
			if wErr != nil {
				break
			}
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	// Download goroutine
	go func() {
		defer wg.Done()
		buf := make([]byte, benchTCPChunkSize)
		for {
			n, rErr := conn.Read(buf)
			if n > 0 {
				rxBytes.Add(int64(n))
			}
			if rErr != nil {
				break
			}
		}
	}()
	wg.Wait()
	elapsed := time.Since(started)
	if ctx.Err() != nil {
		return benchNetTCPResult{}, ctx.Err()
	}
	tx := txBytes.Load()
	rx := rxBytes.Load()
	sec := math.Max(elapsed.Seconds(), 1e-6)
	txMbps := round3((float64(tx) * 8) / sec / 1e6)
	rxMbps := round3((float64(rx) * 8) / sec / 1e6)
	return benchNetTCPResult{
		ConnectRTTMs: round3(float64(connectRTT.Nanoseconds()) / 1e6),
		TxBytes:      tx,
		RxBytes:      rx,
		ElapsedMs:    round3(float64(elapsed.Nanoseconds()) / 1e6),
		TxMbps:       txMbps,
		RxMbps:       rxMbps,
		CombinedMbps: round3(txMbps + rxMbps),
	}, nil
}

func writeBenchNetTable(out io.Writer, r benchNetReport) {
	if renderBenchNetHUD(out, r) {
		return
	}
	_, _ = fmt.Fprintf(out, "AIH Network Benchmark (%s/%s, target=%s, proto=%s, duration=%s)\n\n",
		r.Host.GOOS, r.Host.GOARCH, r.Target, r.Proto, r.Duration)
	if r.UDP != nil {
		u := r.UDP
		_, _ = fmt.Fprintf(out, "UDP Probes (%dB, %d/%d recv): loss=%.2f%%  jitter=%.3f ms  rtt p50=%.3f ms  p95=%.3f ms  p99=%.3f ms  max=%.3f ms\n",
			u.PayloadBytes, u.ProbesReceived, u.ProbesSent, u.PacketLossPct, u.JitterMs,
			u.RTT.P50Ms, u.RTT.P95Ms, u.RTT.P99Ms, u.RTT.MaxMs)
		_, _ = fmt.Fprintf(out, "UDP Goodput (%.1f ms): tx=%.2f Mbps  rx_goodput=%.2f Mbps  loss=%.2f%% (%d/%d pkts)\n",
			u.FloodElapsedMs, u.TxMbps, u.GoodputMbps, u.FloodLossPct, u.FloodPacketsRecv, u.FloodPacketsSent)
	}
	if r.TCP != nil {
		t := r.TCP
		_, _ = fmt.Fprintf(out, "TCP Bidirectional (connect=%.3f ms, %.1f ms): tx=%.2f Mbps  rx=%.2f Mbps  combined=%.2f Mbps\n",
			t.ConnectRTTMs, t.ElapsedMs, t.TxMbps, t.RxMbps, t.CombinedMbps)
	}
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}
