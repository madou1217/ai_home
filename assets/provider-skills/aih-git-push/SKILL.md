---
name: aih-git-push
description: Push or pull Git when SSH to GitHub fails (port 22 blocked, proxy down, or direct push times out). Run Git through aih's per-command managed proxy instead of changing SSH/git/system proxy config.
---

# 用 aih 解决 Git SSH 推送失败

当直接 `git push` / `git pull` 报 SSH 连接失败（例如
`Connection closed by ... port 22`、GitHub 不可达、旧 SOCKS 端口无监听）时，
不要修改 `~/.ssh/config`、`git config`、系统代理或停用主机密钥校验。
让 aih 只为这一条命令申请临时受管出口：

```bash
aih exec --proxy=auto -- git push origin main
```

简写同样可用：

```bash
aih git push origin main
```

## 为什么这样能通

- `aih exec` 通过本机 aih 服务按代理池自动取得**本次命令专用**的代理租约，
  命令结束（成功或失败）即释放，不写入任何全局配置。
- 对 `git` 子进程，aih 在环境里临时配置 HTTP(S) 代理和 OpenSSH
  `ProxyCommand`；由于受管出口只放行公网 80/443，内置
  `aih __proxy-connect` 会把 `github.com:22` 自动改连
  `ssh.github.com:443`，主机密钥校验仍由 OpenSSH 正常执行。
- 不会把凭据放进命令参数或 URL；不要预先设置 `GIT_SSH` /
  `GIT_SSH_COMMAND`（aih 会拒绝合并自定义 SSH 命令，必要时在同一条命令前
  用 `env -u GIT_SSH_COMMAND -u GIT_SSH aih exec ...` 清掉）。
- 不要改用全局 Git/SSH/系统代理，也不要另起常驻代理。

## 推送后核验

```bash
aih exec --proxy=auto -- git ls-remote origin refs/heads/main
git rev-parse HEAD
```

确认远端 `refs/heads/main` 与本地 `HEAD` 一致（共享 main 上有其他会话提交时，
远端可能比本地更新；此时按正常流程先 `git pull --rebase` 再推送，不要强推）。

## 常见情况

- 输出 `[aih] 代理出口：当前代理池（仅本次命令）` 后推送成功，说明走的是
  命令级受管出口；租约已随命令退出释放。
- 若 `aih exec` 报代理不可用，先检查本机 aih 服务/管理配置是否正常，
  或换可用选择器（如 `--proxy=jp`）；不要把临时办法改写成系统代理。
