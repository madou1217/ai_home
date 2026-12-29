package managementproxy

import (
	"testing"
	"time"
)

func TestLeaseProbeBudgetGuards(t *testing.T) {
	// 实测真实远端代理出口 CONNECT 建隧道耗时 1.16–2.42s，加上 TLS+HTTP 往返约 2.5–4s，
	// 单候选预算必须留出充足余量，不能回落到 24s/8=3s 均摊。
	if leaseCandidateBudget < 8*time.Second {
		t.Fatalf("leaseCandidateBudget = %s, want >= 8s for realistic tunnel + TLS + HTTP probe", leaseCandidateBudget)
	}
	if got := leaseCandidateTimeout(30 * time.Second); got != leaseCandidateBudget {
		t.Fatalf("leaseCandidateTimeout(30s) = %s, want %s", got, leaseCandidateBudget)
	}
	if got := leaseCandidateTimeout(2 * time.Second); got != 2*time.Second {
		t.Fatalf("leaseCandidateTimeout must respect smaller remaining budget: got %s", got)
	}
	if got := leaseCandidateTimeout(0); got != 0 {
		t.Fatalf("leaseCandidateTimeout(0) = %s, want 0", got)
	}

	// 剩余 6s 时首个目标必须拿到接近完整的探测窗口，不能被 /2 压成 3s；剩余 1.5s 时不超过剩余。
	if got := probeAttemptTimeout(probeLeaseBudget); got != probeTargetMaxDuration {
		t.Fatalf("probeAttemptTimeout(8s) = %s, want %s (must NOT halve per-target budget)", got, probeTargetMaxDuration)
	}
	if got := probeAttemptTimeout(1500 * time.Millisecond); got != 1500*time.Millisecond {
		t.Fatalf("probeAttemptTimeout(1.5s) = %s, want 1.5s", got)
	}
}
