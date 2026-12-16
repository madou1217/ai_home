package sshremote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
)

// authMethods 按认证方式构造 ssh.AuthMethod；agent 会多返回一个需要随客户端关闭的连接。
func (config Config) authMethods(ctx context.Context, binding hash.Hash) ([]ssh.AuthMethod, []io.Closer, error) {
	switch config.authType() {
	case AuthPassword:
		// 同时支持 password 与 keyboard-interactive：远端 sshd 常把口令放在后者。
		password := ssh.Password(config.Password)
		keyboard := ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for index := range answers {
				answers[index] = config.Password
			}
			return answers, nil
		})
		return []ssh.AuthMethod{password, keyboard}, nil, nil
	case AuthKey:
		signer, err := parsePrivateKey([]byte(config.PrivateKey), config.Passphrase, "内联私钥")
		if err != nil {
			return nil, nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil, nil
	case AuthKeyFile:
		signer, err := config.identityFileSigner(binding)
		if err != nil {
			return nil, nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil, nil
	case AuthAgent:
		// 与 OpenSSH 一致：先试 agent，再试 ~/.ssh 下的默认私钥。
		// systemd 拉起的服务常带着一个空的 SSH_AUTH_SOCK（登录会话的 agent
		// 已重启），这时只认 agent 会让「测试连接」（ssh CLI）成功、浏览失败。
		var methods []ssh.AuthMethod
		var closers []io.Closer
		method, closer, agentErr := agentMethod(ctx, binding)
		if ctx.Err() != nil {
			if closer != nil {
				_ = closer.Close()
			}
			return nil, nil, classifyDialError(ctx, ctx.Err())
		}
		if method != nil {
			methods = append(methods, method)
			closers = append(closers, closer)
		}
		defaults := config.defaultIdentitySigners(binding != nil)
		if binding != nil {
			recordSigners(binding, "default", defaults)
		}
		if len(defaults) != 0 {
			methods = append(methods, ssh.PublicKeys(defaults...))
		}
		if len(methods) == 0 {
			if agentErr != nil {
				return nil, nil, agentErr
			}
			return nil, nil, newError(CodeAuthFailed, "ssh-agent 没有可用身份，且未找到可用的默认私钥", nil)
		}
		return methods, closers, nil
	default:
		return nil, nil, newError(CodeInvalidConfig, "不支持的 SSH 认证方式: "+config.authType(), nil)
	}
}

// identityFileSigner 读取 key-file 认证的私钥文件。
//
// 路径规则（必须在 ~/.ssh 内、必须是普通文件、权限不得对组或其他用户开放）
// 直接复用 sshhost.ResolveIdentityFilePath，与 Node 的 ssh-identity-file.js 一致。
func (config Config) identityFileSigner(binding hash.Hash) (ssh.Signer, error) {
	home, err := config.homeDir()
	if err != nil {
		return nil, err
	}
	resolved, err := sshhost.ResolveIdentityFilePath(config.IdentityFile, sshhost.IdentityOptions{HomeDir: home})
	if err != nil {
		var identityErr *sshhost.IdentityFileError
		if errors.As(err, &identityErr) {
			return nil, newError(CodeKeyInvalid, identityFileMessage(identityErr.Code), err)
		}
		return nil, newError(CodeKeyInvalid, "SSH 身份文件不可用", err)
	}
	body, err := readIdentityFile(resolved, binding != nil)
	if err != nil {
		return nil, newError(CodeKeyInvalid, "SSH 身份文件无法读取", err)
	}
	if binding != nil {
		// Preserve the exact file and resolved path check, including key rotation.
		fmt.Fprintf(binding, "%q %x\n", resolved, sha256.Sum256(body))
	}
	return parsePrivateKey(body, config.Passphrase, "身份文件")
}

// identityFileMessage 把身份文件错误码翻成可执行的中文提示。
func identityFileMessage(code string) string {
	switch code {
	case sshhost.IdentityFileRequired:
		return "SSH 身份文件路径不能为空"
	case sshhost.IdentityFileMustBeAbsolute:
		return "SSH 身份文件路径必须是绝对路径或以 ~/ 开头"
	case sshhost.IdentityFileOutsideSSHDir:
		return "SSH 身份文件必须位于当前用户的 ~/.ssh 目录内"
	case sshhost.IdentityFileNotFound:
		return "SSH 身份文件不存在"
	case sshhost.IdentityFileNotRegularFile:
		return "SSH 身份文件必须是普通文件"
	case sshhost.IdentityFilePermissionsTooOpen:
		return "SSH 身份文件权限过宽，不允许组或其他用户访问"
	default:
		return "SSH 身份文件无效"
	}
}

// parsePrivateKey 解析私钥；当私钥已加密且提供 Passphrase 时使用
// ssh.ParsePrivateKeyWithPassphrase 解密，否则返回明确提示。
func parsePrivateKey(body []byte, passphrase, source string) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(body)
	if err == nil {
		return signer, nil
	}
	var passphraseMissing *ssh.PassphraseMissingError
	if errors.As(err, &passphraseMissing) {
		if passphrase != "" {
			decrypted, decryptErr := ssh.ParsePrivateKeyWithPassphrase(body, []byte(passphrase))
			if decryptErr != nil {
				return nil, newError(CodeKeyInvalid, source+"私钥口令错误或无法解密", decryptErr)
			}
			return decrypted, nil
		}
		return nil, newError(CodeKeyInvalid, source+"已加密，请提供私钥口令（Passphrase）或改用 ssh-agent", err)
	}
	return nil, newError(CodeKeyInvalid, source+"无法解析", err)
}

// defaultIdentitySigners 返回 ~/.ssh 下可用的 OpenSSH 默认身份。
//
// 仅在 agent 认证之后追加：agent 没有身份或身份被远端拒绝时，行为与
// ssh CLI 的默认身份文件回退一致。缺失、权限不合格或加密的私钥直接跳过。
func (config Config) defaultIdentitySigners(bounded bool) []ssh.Signer {
	home, err := config.homeDir()
	if err != nil {
		return nil
	}
	signers := make([]ssh.Signer, 0, 3)
	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
		resolved, err := sshhost.ResolveIdentityFilePath("~/.ssh/"+name, sshhost.IdentityOptions{HomeDir: home})
		if err != nil {
			continue
		}
		body, err := readIdentityFile(resolved, bounded)
		if err != nil {
			continue
		}
		signer, err := ssh.ParsePrivateKey(body)
		if err != nil {
			continue
		}
		signers = append(signers, signer)
	}
	return signers
}

// agentMethod 跳过空 agent；有身份时由调用方关闭连接。
func agentMethod(ctx context.Context, binding hash.Hash) (ssh.AuthMethod, io.Closer, error) {
	conn, err := dialSSHAgent()
	if err != nil {
		return nil, nil, err
	}
	// Listing identities and signing can block independently of the network
	// handshake. Apply the caller's deadline to this per-dial socket only.
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := closeOnCancel(ctx, func() { _ = conn.Close() })
	client := agent.NewClient(conn)
	signers, err := client.Signers()
	if !stop() {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return nil, nil, newError(CodeAgentUnavailable, "ssh-agent 无法列出身份", err)
	}
	if len(signers) == 0 {
		_ = conn.Close()
		return nil, nil, nil
	}
	if binding == nil {
		return ssh.PublicKeysCallback(client.Signers), conn, nil
	}
	// A bound dial must use exactly the signers observed above. A second
	// call to client.Signers could return a different set.
	recordSigners(binding, "agent", signers)
	return ssh.PublicKeys(signers...), conn, nil
}
