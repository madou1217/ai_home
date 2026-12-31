package completion

// operationalCommandNodes keeps standalone operational tools discoverable in
// the same root help, manual and completion registry as the main command tree.
func operationalCommandNodes() []commandNode {
	jsonFlag := f("--json", "以 JSON 输出")
	return []commandNode{
		n("doctor", "宿主、数据库与运行时诊断").withOptions(vf("--home", "数据目录", kindFile), f("--strict", "警告也返回非零"), f("--timeout", "诊断时限"), jsonFlag),
		n("launch", "本机启动器与应用清单").withChildren(n("status", "查看启动器状态"), n("apps", "列出本机应用")),
		n("bench", "真实文件系统与网络基准").withChildren(
			n("fs", "文件系统读写、延迟与完整性").withOptions(vf("--dir", "目标目录", kindFile), f("--size-mb", "数据大小 MiB"), f("--writers", "并发写入数"), f("--rounds", "采样轮数"), f("--files", "枚举文件数"), jsonFlag),
			n("net", "TCP/UDP 吞吐与往返延迟").withOptions(f("--listen", "监听地址"), f("--target", "目标地址"), vf("--proto", "协议", kindEnum, "both", "tcp", "udp"), f("--duration", "测量时长"), f("--payload", "UDP 载荷字节"), f("--pps", "每秒探针数"), jsonFlag),
		),
		n("network", "实验性节点身份、配对与候选路径").withPositionals(pr(kindFree)).withChildren(n("identity", "本机节点身份").withOptions(jsonFlag), n("peers", "登记的对端与授权范围").withOptions(jsonFlag), n("paths", "登记的候选路径，非连通性证明").withOptions(jsonFlag)),
		n("toolkit", "工具安装来源与残留清理").withChildren(
			n("source", "查看或选择工具安装来源").withPositionals(p(kindFree)).withOptions(f("--method", "安装方式"), vf("--path", "已扫描安装路径", kindFile), jsonFlag),
			n("cleanup-residue", "清理已卸载工具的受管残留").withOptions(vf("--provider", "限定 Provider", kindProvider), jsonFlag),
		),
	}
}
