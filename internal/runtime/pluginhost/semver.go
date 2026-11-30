package pluginhost

import "github.com/madou1217/ai_home/internal/semver"

// 版本语义只有一份实现（internal/semver），这里保留插件宿主的历史函数名，
// 避免调用方与既有用例各自复制比较逻辑。

// ValidSemver 检查严格的三段式 semver。
func ValidSemver(raw string) bool {
	return semver.Valid(raw)
}

// CompareSemver 比较两个合法 semver 版本大小（a<b 返回 -1，a==b 返回 0，a>b 返回 1）。
func CompareSemver(aRaw, bRaw string) (int, bool) {
	return semver.Compare(aRaw, bRaw)
}

// ValidSemverRange 检查是否为可解析的 semver range。
func ValidSemverRange(raw string) bool {
	return semver.ValidRange(raw)
}

// SatisfiesSemverRange 判断 version 是否满足 rangeExpr。
func SatisfiesSemverRange(version string, rangeExpr string) bool {
	return semver.Satisfies(version, rangeExpr)
}