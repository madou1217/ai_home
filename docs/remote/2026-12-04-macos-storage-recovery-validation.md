# macOS 工作区存储与恢复入口验收

2026-12-04 · R04 / R17 / R18 · Mac mini M4 · APFS

## 用户需要知道什么

`aih workspace storage --root DIR --state-dir PRIVATE_DIR` 用于检查本机权威目录及其私有状态目录；两个目录必须真实存在，状态目录必须在共享目录之外。普通文件不能作为工作区根目录。修复前 macOS 将这种错误误报为跨卷；现在明确提示 `authority root must be a directory`。

## 真实验收

基线 `f5f9b9fe844c0f777299a4474faf52d83966b774`；在独立 worktree 执行 `go build -p 2 -o <output> ./cmd/aih`，退出码 0。直接执行新编译的 CLI，使用独立临时 APFS 目录，不连接生产服务器。

| 场景 | 结果 |
|---|---|
| 正常私有状态目录 / 规范化根目录符号链接 | 两项通过，识别 APFS |
| 普通文件根目录 / 缺失根目录 | 两项正确拒绝，普通文件诊断已修正 |
| 状态目录位于共享根内 / 状态目录符号链接 / 公开权限 / 缺失 | 四项正确拒绝 |
| 无 Journal 的恢复检查 / 无明确接受的恢复确认 | 两项正确拒绝 |

10/10 通过；原始文件 SHA-256 不变，未创建 Journal。安装版本的十项基线操作也均得到预期的成功/失败退出码，但普通文件报错语义不准确。

- 实际执行记录：`.test-artifacts/remote-closure-20261204-local-storage/fixed-cli-acceptance.json`，SHA-256 `c6ed5697ad14e673c1a2c287f14af32fc9579dfb443a6760e29fe833e28e64b5`。
- 新构建二进制 SHA-256 `7abdf49b49c98f7a7880eca591aa3d1641e54d8c1f6ee332cca8cc807325203f`。
- 变更仅拆分 macOS 存储诊断的目录、身份和卷错误，不放宽原有拒绝规则。
- 审查：本次为限定范围自审（diff、编译和真实 CLI 对照），未取得独立 reviewer；不将其计为生产安全独立审查。

## 不在本轮通过范围

跨机持有文件句柄的断线恢复、租约退休、Journal 真实未决写入、Windows/WSL2、生产部署与掉电恢复均未因本次验收而闭环。
