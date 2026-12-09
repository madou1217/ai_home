package agystorage

import "testing"

// TestPolicyKeepsBinSharedAndAnchored 是产品底线守卫：bin 必须继续跨账号/宿主
// 共享，同时锚定到 AIH 数据根下的稳定目录，避免 agy 升级删除安装根后投影悬空。
func TestPolicyKeepsBinSharedAndAnchored(t *testing.T) {
	policy := Policy()
	if !containsName(policy.SharedEntries, "bin") {
		t.Fatal("agy bin must stay a shared entry")
	}
	if !containsName(policy.PrecreatedDirectories, "bin") {
		t.Fatal("agy bin must stay a precreated shared directory")
	}
	found := false
	for _, anchor := range policy.SharedAnchors {
		if anchor.Entry != "bin" {
			continue
		}
		found = true
		if len(anchor.Path) == 0 {
			t.Fatal("agy bin anchor path is empty")
		}
	}
	if !found {
		t.Fatal("agy bin must declare a stable shared anchor")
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
