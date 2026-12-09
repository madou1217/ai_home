package agystorage

import "testing"

// TestPolicyKeepsBinLocal 是 agy run_command 阻塞的回归守卫：
// bin 必须由每个账号的投影自己持有真实目录，不能再链接宿主安装目录。
func TestPolicyKeepsBinLocal(t *testing.T) {
	policy := Policy()
	if !containsName(policy.LocalDirectories, "bin") {
		t.Fatal("agy bin must be declared as a local projection directory")
	}
	if containsName(policy.SharedEntries, "bin") {
		t.Fatal("agy bin must not be shared with the host")
	}
	if containsName(policy.PrecreatedDirectories, "bin") {
		t.Fatal("agy bin must not be precreated on the host")
	}
}

func containsName(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
