package oauthloopback

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountauth"
	"github.com/madou1217/ai_home/assets"
	"github.com/madou1217/ai_home/core/providers"
)

// pageKind 区分回调结果页的四种真实业务状态。
type pageKind string

const (
	pageSuccess  pageKind = "success"
	pageFailed   pageKind = "failed"
	pageMissing  pageKind = "missing"
	pageNotFound pageKind = "notfound"
)

const (
	// detailMaxRunes 限制展示给浏览器的错误详情长度，按 rune 截断避免切断 UTF-8。
	detailMaxRunes = 220
	// faviconFallbackSVG 是无 Provider 图标时使用的内联棱镜立方体标签图标。
	faviconFallbackSVG = "data:image/svg+xml;utf8," +
		"%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E" +
		"%3Crect width='32' height='32' rx='8' fill='%2305080e'/%3E" +
		"%3Cpath d='M16 6l8 4.5v9L16 24l-8-4.5v-9L16 6z' fill='none' stroke='%2300f0ff' stroke-width='2' stroke-linejoin='round'/%3E" +
		"%3Cpath d='M8 10.5l8 4.5 8-4.5M16 15v9' fill='none' stroke='%2300f0ff' stroke-width='2' stroke-linejoin='round'/%3E%3C/svg%3E"
)

var (
	catalogOnce sync.Once
	catalogInst *providers.Catalog
	pageTmpl    = template.Must(template.New("oauth-callback").Parse(pageTemplate))

	secretQueryRe  = regexp.MustCompile(`(?i)(code|access_token|refresh_token|id_token|token)=([^&\s"'<>]+)`)
	secretBearerRe = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
)

type pageInput struct {
	Kind         pageKind
	ProviderID   string
	Purpose      string
	ReturnURL    string
	CallbackPath string
	CallbackPort int
	ErrorCode    string
	ErrorDesc    string
	Err          error
}

type pageView struct {
	Nonce            string
	Tone             string
	IconKind         string
	PillText         string
	Title            string
	Message          string
	HasProvider      bool
	ProviderID       string
	ProviderLabel    string
	ProviderIcon     template.URL
	ProviderIconDark string
	FaviconURL       template.URL
	SceneLabel       string
	EndpointLabel    string
	ProcessedAt      string
	Details          []string
	NextStep         string
	ReturnURL        string
	Footnote         string
}

func renderPage(input pageInput, nonce string) ([]byte, error) {
	data := buildPageView(input, nonce)
	var buf strings.Builder
	if err := pageTmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return []byte(buf.String()), nil
}

func newNonce() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "aih-callback"
	}
	return hex.EncodeToString(raw[:])
}

func buildPageView(input pageInput, nonce string) pageView {
	view := pageView{
		Nonce:       nonce,
		FaviconURL:  template.URL(faviconFallbackSVG),
		ProcessedAt: time.Now().Format("15:04:05"),
		ReturnURL:   safeReturnURL(input.ReturnURL),
	}
	if input.CallbackPath != "" {
		view.EndpointLabel = "localhost:" + itoa(input.CallbackPort) + input.CallbackPath
	}

	switch input.Kind {
	case pageSuccess:
		view.Tone = "ok"
		view.IconKind = "check"
		view.PillText = "AUTHORIZED · OK"
		view.Title = "授权完成"
		switch strings.TrimSpace(input.Purpose) {
		case string(accountauth.PurposeReauth):
			view.Message = "账号已重新授权，最新凭据已安全更新到 AI Home。"
		case accountauth.LoopbackPurposeCLI:
			view.Message = "凭据已安全写入本机 AI Home，可以回到终端继续使用了。"
		default:
			view.Message = "账号授权已成功写入 AI Home，凭据现已生效。"
		}
		view.Footnote = "本次本地回调监听已关闭，刷新此页面不会重复写入账号。"
	case pageFailed:
		view.Tone = "err"
		view.IconKind = "cross"
		view.PillText = "AUTHORIZATION FAILED"
		view.Title = "授权回调处理失败"
		if strings.TrimSpace(input.ErrorCode) != "" {
			view.Message = "本次授权未获通过，账号凭据未发生变更。"
		} else {
			view.Message = "回调已送达本机，但换码或账号写入未完成，本次监听已关闭。"
		}
		view.Details = failureDetails(input.ErrorCode, input.ErrorDesc, input.Err)
		view.NextStep = "请回到 AI Home 账号页查看作业详情或重新发起授权；若已在控制台手动粘贴过回调，请以控制台结果为准。"
		view.Footnote = "本次本地回调监听已关闭，不会重复消费同一个授权码。"
	case pageMissing:
		view.Tone = "warn"
		view.IconKind = "alert"
		view.PillText = "MISSING PARAMETERS"
		view.Title = "缺少授权参数"
		view.Message = "没有收到 code 或 error 参数。请从 AI Home 点击授权链接进入，不要直接打开本地回调地址。"
		view.NextStep = "本地监听仍在等待有效回调；你可以直接关闭此页，回到 AI Home 重新点击「浏览器授权」。"
		view.Footnote = "本次监听仍在运行，收到带 code 的有效回调后才会关闭。"
	default:
		view.Tone = "info"
		view.IconKind = "compass"
		view.PillText = "INVALID ENDPOINT"
		view.Title = "页面不存在"
		view.Message = "这个本地地址只用于接收当前 OAuth 授权回调，请确认浏览器地址栏路径与授权回调地址一致。"
		view.NextStep = "如果你正在授权过程中，请勿刷新或手动修改地址；完成授权后会自动跳转回此端口的结果页。"
		if input.CallbackPath != "" {
			view.Footnote = "本次监听仍在运行，仅响应 " + input.CallbackPath + " 路径的回调请求。"
		} else {
			view.Footnote = "本次本地回调监听仅接收授权路径下的请求。"
		}
	}

	view.SceneLabel = sceneLabel(input.Purpose)
	label, icon, treatment, ok := resolveProviderPresentation(input.ProviderID)
	if ok {
		view.HasProvider = true
		view.ProviderID = canonicalProviderID(input.ProviderID)
		view.ProviderLabel = label
		if icon != "" {
			view.ProviderIcon = template.URL(icon)
			view.ProviderIconDark = treatment
			view.FaviconURL = view.ProviderIcon
		}
	}
	return view
}

func sceneLabel(purpose string) string {
	switch strings.TrimSpace(purpose) {
	case string(accountauth.PurposeRegister):
		return "新增账号授权"
	case string(accountauth.PurposeReauth):
		return "重新授权认证"
	case accountauth.LoopbackPurposeCLI:
		return "命令行授权登录"
	default:
		return "账号 OAuth 授权"
	}
}

func failureDetails(errCode, errDesc string, completeErr error) []string {
	lines := make([]string, 0, 2)
	errCode = strings.TrimSpace(errCode)
	errDesc = cleanDetail(errDesc)
	if errCode != "" {
		line := errCode
		if errDesc != "" {
			line += " · " + errDesc
		}
		lines = append(lines, line)
	} else if errDesc != "" {
		lines = append(lines, errDesc)
	}
	if completeErr != nil {
		if detail := cleanDetail(completeErr.Error()); detail != "" {
			lines = append(lines, detail)
		}
	}
	return lines
}

// cleanDetail 去掉控制字符、遮蔽可能的凭据片段，并按 rune 截断保持 UTF-8 完整。
func cleanDetail(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range text {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	text = secretQueryRe.ReplaceAllString(b.String(), "$1=***")
	text = secretBearerRe.ReplaceAllString(text, "Bearer ***")
	runes := []rune(text)
	if len(runes) > detailMaxRunes {
		text = string(runes[:detailMaxRunes]) + "…"
	}
	return text
}

func safeReturnURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return ""
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}

func canonicalProviderID(raw string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	if id == "" {
		return ""
	}
	catalog := sharedCatalog()
	if catalog != nil {
		if canonical, ok := catalog.CanonicalID(id); ok && canonical != "" {
			return canonical
		}
		if def, ok := catalog.Get(id); ok {
			return def.ID
		}
	}
	return id
}

func resolveProviderPresentation(raw string) (label, iconDataURI, darkTreatment string, ok bool) {
	id := canonicalProviderID(raw)
	if id == "" {
		return "", "", "", false
	}
	catalog := sharedCatalog()
	if catalog == nil {
		return id, "", "", true
	}
	def, found := catalog.Get(id)
	if !found {
		return id, "", "", false
	}
	label = strings.TrimSpace(def.Presentation.Label)
	if label == "" {
		label = id
	}
	if png, exists := assets.ProviderIcon(def.ID); exists {
		iconDataURI = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	}
	// 与 WebUI ProviderIcon 同源规则的 PNG 版本：纯黑字形深色反相，自带深底图标加深色描边。
	switch def.ID {
	case "grok", "cline":
		darkTreatment = "invert"
	case "codex", "kimi", "zcode", "codebuddy", "codebuddycn", "workbuddy", "workbuddycn":
		darkTreatment = "tile"
	}
	return label, iconDataURI, darkTreatment, true
}

func sharedCatalog() *providers.Catalog {
	catalogOnce.Do(func() {
		catalogInst, _ = providers.NewCatalog(providers.BuiltinManifest())
	})
	return catalogInst
}

func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	var digits [6]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

// writePageHTML 执行模板并写出完整 HTML 与安全响应头。
func writePageHTML(response http.ResponseWriter, status int, input pageInput) {
	nonce := newNonce()
	body, err := renderPage(input, nonce)
	header := response.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	header.Set("Pragma", "no-cache")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Frame-Options", "DENY")
	if err != nil {
		body = []byte("<!doctype html><html lang=\"zh-CN\"><meta charset=\"utf-8\"><title>AI Home</title><body><p>页面渲染失败，请回到 AI Home 查看账号页结果。</p></body></html>")
	} else {
		header.Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'nonce-"+nonce+"'; script-src 'nonce-"+nonce+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	}
	response.WriteHeader(status)
	_, _ = response.Write(body)
}

const pageTemplate = `
<!doctype html>
<html lang="zh-CN" data-theme="dark">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta name="color-scheme" content="dark light" />
  <meta name="referrer" content="no-referrer" />
  <title>{{.Title}} · AI Home</title>
  <link rel="icon" href="{{.FaviconURL}}" />
  <script nonce="{{.Nonce}}">
    (function () {
      var theme = '';
      try { theme = localStorage.getItem('aih.oauth-callback.theme') || ''; } catch (e) {}
      if (theme !== 'light' && theme !== 'dark') {
        theme = (window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches) ? 'light' : 'dark';
      }
      document.documentElement.setAttribute('data-theme', theme);
    })();
  </script>
  <style nonce="{{.Nonce}}">
    :root {
      color-scheme: dark;
      --bg: #05080e;
      --surface: #0a101a;
      --surface-raised: #0c1524;
      --surface-sunken: #03060b;
      --border: #15263d;
      --border-strong: #23405f;
      --heading: #f2fbff;
      --text: #e2f1f8;
      --muted: #7f9bb3;
      --accent: #00f0ff;
      --accent-hover: #6ff7ff;
      --accent-soft: rgba(0, 240, 255, 0.12);
      --on-accent: #05080e;
      --primary-bg: #00f0ff;
      --primary-hover: #6ff7ff;
      --primary-fg: #05080e;
      --grid-line: rgba(0, 240, 255, 0.045);
      --ambient-a: rgba(0, 240, 255, 0.10);
      --ambient-b: rgba(124, 58, 237, 0.10);
      --card-shadow: 0 28px 72px rgba(0, 0, 0, 0.48), 0 0 0 1px rgba(0, 240, 255, 0.05);
      --ring-focus: 0 0 0 2px #05080e, 0 0 0 4px rgba(0, 240, 255, 0.55);
      --hud-violet: #a855f7;
    }
    [data-theme='light'] {
      color-scheme: light;
      --bg: #eef3f7;
      --surface: #ffffff;
      --surface-raised: #f7fafc;
      --surface-sunken: #eef3f7;
      --border: #cbd8e3;
      --border-strong: #aabdcd;
      --heading: #07121f;
      --text: #13233a;
      --muted: #4f6a83;
      --accent: #0086a0;
      --accent-hover: #006d83;
      --accent-soft: rgba(0, 134, 160, 0.10);
      --on-accent: #ffffff;
      --primary-bg: #006d83;
      --primary-hover: #005a6b;
      --primary-fg: #ffffff;
      --grid-line: rgba(0, 134, 160, 0.065);
      --ambient-a: rgba(0, 134, 160, 0.12);
      --ambient-b: rgba(124, 58, 237, 0.08);
      --card-shadow: 0 24px 64px rgba(7, 18, 31, 0.10), 0 0 0 1px rgba(0, 134, 160, 0.05);
      --ring-focus: 0 0 0 2px #ffffff, 0 0 0 4px rgba(0, 134, 160, 0.38);
      --hud-violet: #7c3aed;
    }

    [data-tone='ok'] {
      --tone-ink: #7dffb0;
      --tone-tint: rgba(0, 255, 102, 0.10);
      --tone-bd: rgba(0, 255, 102, 0.32);
      --tone-glow: rgba(0, 255, 102, 0.14);
    }
    [data-tone='err'] {
      --tone-ink: #ff6b9a;
      --tone-tint: rgba(255, 0, 85, 0.12);
      --tone-bd: rgba(255, 0, 85, 0.32);
      --tone-glow: rgba(255, 0, 85, 0.14);
    }
    [data-tone='warn'] {
      --tone-ink: #ffc95c;
      --tone-tint: rgba(255, 170, 0, 0.12);
      --tone-bd: rgba(255, 170, 0, 0.32);
      --tone-glow: rgba(255, 170, 0, 0.12);
    }
    [data-tone='info'] {
      --tone-ink: #7ff8ff;
      --tone-tint: rgba(0, 240, 255, 0.10);
      --tone-bd: rgba(0, 240, 255, 0.30);
      --tone-glow: rgba(0, 240, 255, 0.14);
    }
    [data-theme='light'] [data-tone='ok'] {
      --tone-ink: #00703c;
      --tone-tint: #e2f7ec;
      --tone-bd: #9fdcbc;
      --tone-glow: rgba(0, 135, 74, 0.10);
    }
    [data-theme='light'] [data-tone='err'] {
      --tone-ink: #a8003a;
      --tone-tint: #fde6ee;
      --tone-bd: #f3b3c8;
      --tone-glow: rgba(194, 0, 66, 0.08);
    }
    [data-theme='light'] [data-tone='warn'] {
      --tone-ink: #8f5500;
      --tone-tint: #fdf1dc;
      --tone-bd: #e8c78a;
      --tone-glow: rgba(184, 110, 0, 0.10);
    }
    [data-theme='light'] [data-tone='info'] {
      --tone-ink: #006d83;
      --tone-tint: #e3f6fa;
      --tone-bd: #9fd3df;
      --tone-glow: rgba(0, 134, 160, 0.10);
    }

    .chip[data-provider='codex'] { --pc: #10a37f; }
    .chip[data-provider='claude'] { --pc: #d97757; }
    .chip[data-provider='gemini'] { --pc: #4285f4; }
    .chip[data-provider='agy'] { --pc: #8b5cf6; }
    .chip[data-provider='opencode'] { --pc: #7f96aa; }
    .chip[data-provider='grok'] { --pc: #00a3b8; }
    .chip[data-provider='qoder'] { --pc: #6366f1; }
    .chip[data-provider='qodercn'] { --pc: #8b5cf6; }
    .chip[data-provider='kimi'] { --pc: #1a73e8; }
    .chip[data-provider='kiro'] { --pc: #f59e0b; }
    .chip[data-provider='zcode'] { --pc: #3b6ef5; }
    .chip[data-provider='codebuddy'] { --pc: #0052d9; }
    .chip[data-provider='codebuddycn'] { --pc: #7a3ff2; }

    * { box-sizing: border-box; }
    html, body { margin: 0; padding: 0; }
    body {
      min-height: 100vh;
      min-height: 100dvh;
      font-family: 'JetBrains Mono', 'Sarasa Mono SC', 'Noto Sans Mono CJK SC', 'PingFang SC', 'HarmonyOS Sans SC', 'Microsoft YaHei', ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
      color: var(--text);
      background-color: var(--bg);
      background-image:
        radial-gradient(640px 360px at 12% 8%, var(--ambient-a) 0%, transparent 72%),
        radial-gradient(640px 420px at 88% 92%, var(--ambient-b) 0%, transparent 72%),
        linear-gradient(var(--grid-line) 1px, transparent 1px),
        linear-gradient(90deg, var(--grid-line) 1px, transparent 1px);
      background-size: auto, auto, 32px 32px, 32px 32px;
      background-position: center center;
      -webkit-font-smoothing: antialiased;
      text-rendering: optimizeLegibility;
    }

    .shell {
      min-height: 100vh;
      min-height: 100dvh;
      display: grid;
      place-items: center;
      padding: 24px 20px;
    }

    .card {
      width: 100%;
      max-width: 520px;
      padding: 24px;
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: 12px;
      box-shadow: var(--card-shadow);
      animation: cardIn 320ms cubic-bezier(0.2, 0, 0, 1) both;
    }

    .topbar { display: flex; align-items: center; justify-content: space-between; gap: 16px; }
    .brand { display: flex; align-items: center; gap: 10px; min-width: 0; }
    .brand-copy { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
    .brand-title { font-size: 14px; font-weight: 600; letter-spacing: 0.08em; color: var(--heading); line-height: 1.3; }
    .brand-sub { font-size: 11px; letter-spacing: 0.1em; color: var(--muted); line-height: 1.4; }

    .theme-btn {
      height: 32px;
      padding: 0 12px;
      display: inline-flex;
      align-items: center;
      gap: 6px;
      border-radius: 10px;
      border: 1px solid var(--border-strong);
      background: var(--surface-raised);
      color: var(--text);
      font-family: inherit;
      font-size: 12px;
      line-height: 1;
      cursor: pointer;
      flex: none;
      transition: border-color 120ms ease, background-color 120ms ease, color 120ms ease;
    }
    .theme-btn:hover { border-color: var(--accent); background: var(--accent-soft); color: var(--heading); }
    .theme-btn svg { width: 14px; height: 14px; display: block; }
    .theme-btn .icon-sun { display: none; }
    [data-theme='light'] .theme-btn .icon-sun { display: block; }
    [data-theme='light'] .theme-btn .icon-moon { display: none; }

    .cube {
      --cube-size: 32px;
      --cube-half: 16px;
      --cube-primary: var(--accent);
      --cube-secondary: var(--hud-violet);
      position: relative;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 44px;
      height: 44px;
      flex: 0 0 auto;
      user-select: none;
    }
    .cube-pad {
      position: absolute;
      left: 50%;
      bottom: 8%;
      width: 30px;
      height: 9px;
      border-radius: 50%;
      transform: translate3d(-50%, 0, 0);
      background: radial-gradient(ellipse at center, rgba(0, 240, 255, 0.45) 0%, rgba(168, 85, 247, 0.20) 52%, transparent 76%);
      opacity: 0.78;
      pointer-events: none;
    }
    [data-theme='light'] .cube-pad {
      background: radial-gradient(ellipse at center, rgba(0, 134, 160, 0.35) 0%, rgba(124, 58, 237, 0.16) 52%, transparent 76%);
    }
    .cube-jelly {
      position: relative;
      display: flex;
      align-items: center;
      justify-content: center;
      width: var(--cube-size);
      height: var(--cube-size);
      transform-origin: 50% 84%;
      animation: cubeDropLand 640ms cubic-bezier(0.2, 0, 0, 1);
    }
    .cube-scene {
      display: block;
      width: var(--cube-size);
      height: var(--cube-size);
      perspective: 140px;
      pointer-events: none;
    }
    .cube-rotor {
      position: relative;
      display: block;
      width: 100%;
      height: 100%;
      transform-style: preserve-3d;
      transform: rotateX(-24deg) rotateY(38deg);
      transition: transform 520ms cubic-bezier(0.2, 0, 0, 1);
    }
    .brand:hover .cube-rotor { transform: rotateX(-20deg) rotateY(68deg) rotateZ(-3deg); }
    .cube-face {
      position: absolute;
      display: block;
      inset: 0;
      border: 1px solid rgba(0, 240, 255, 0.64);
      box-shadow: inset 0 0 7px rgba(0, 240, 255, 0.20), 0 0 5px rgba(0, 240, 255, 0.14);
    }
    .cube-face::after {
      content: '';
      position: absolute;
      inset: 18%;
      border: 1px solid rgba(0, 240, 255, 0.30);
    }
    .f-front { transform: rotateY(0deg) translateZ(var(--cube-half)); background: linear-gradient(145deg, rgba(0, 240, 255, 0.30) 0%, rgba(124, 58, 237, 0.20) 100%); }
    .f-right { transform: rotateY(90deg) translateZ(var(--cube-half)); border-color: rgba(168, 85, 247, 0.62); background: linear-gradient(145deg, rgba(168, 85, 247, 0.32) 0%, rgba(0, 240, 255, 0.14) 100%); }
    .f-back { transform: rotateY(180deg) translateZ(var(--cube-half)); border-color: rgba(168, 85, 247, 0.40); background: rgba(20, 20, 50, 0.35); }
    .f-left { transform: rotateY(-90deg) translateZ(var(--cube-half)); background: linear-gradient(145deg, rgba(0, 240, 255, 0.22) 0%, rgba(124, 58, 237, 0.16) 100%); }
    .f-top { transform: rotateX(90deg) translateZ(var(--cube-half)); border-color: rgba(180, 250, 255, 0.65); background: linear-gradient(135deg, rgba(160, 250, 255, 0.42) 0%, rgba(0, 240, 255, 0.24) 100%); }
    .f-bottom { transform: rotateX(-90deg) translateZ(var(--cube-half)); background: rgba(6, 12, 22, 0.55); }
    .cube-core-a, .cube-core-b {
      position: absolute;
      display: block;
      inset: 27%;
      border: 1px solid rgba(255, 255, 255, 0.6);
      background: radial-gradient(circle at center, rgba(255, 255, 255, 0.85) 0%, rgba(0, 240, 255, 0.6) 56%, rgba(168, 85, 247, 0.35) 100%);
      box-shadow: 0 0 9px var(--cube-primary);
    }
    .cube-core-a { transform: rotateX(45deg) rotateY(45deg); }
    .cube-core-b { transform: rotateX(-45deg) rotateY(45deg); }
    [data-theme='light'] .cube-face { border-color: rgba(0, 134, 160, 0.55); box-shadow: inset 0 0 6px rgba(0, 134, 160, 0.12); }
    [data-theme='light'] .cube-face::after { border-color: rgba(0, 134, 160, 0.26); }
    [data-theme='light'] .f-front { background: linear-gradient(145deg, rgba(0, 163, 194, 0.24) 0%, rgba(124, 58, 237, 0.14) 100%); }
    [data-theme='light'] .f-right { border-color: rgba(124, 58, 237, 0.45); background: linear-gradient(145deg, rgba(124, 58, 237, 0.22) 0%, rgba(0, 163, 194, 0.14) 100%); }
    [data-theme='light'] .f-back, [data-theme='light'] .f-left { background: rgba(224, 242, 250, 0.65); }
    [data-theme='light'] .f-top { background: linear-gradient(135deg, rgba(255, 255, 255, 0.92) 0%, rgba(0, 163, 194, 0.24) 100%); }
    [data-theme='light'] .f-bottom { background: rgba(203, 216, 227, 0.55); }

    .divider { height: 1px; background: var(--border); margin-top: 16px; }

    .hero { text-align: center; padding-top: 28px; }
    .emblem {
      width: 68px;
      height: 68px;
      margin: 0 auto;
      display: grid;
      place-items: center;
      border-radius: 12px;
      color: var(--tone-ink);
      background: radial-gradient(circle at 50% 35%, var(--tone-tint), transparent 95%), var(--surface-raised);
      border: 1px solid var(--tone-bd);
      box-shadow: 0 0 32px var(--tone-glow);
      animation: emblemPop 420ms cubic-bezier(0.2, 0, 0, 1) both;
    }
    .emblem svg { width: 34px; height: 34px; display: block; }

    .pill {
      margin-top: 16px;
      display: inline-flex;
      align-items: center;
      gap: 8px;
      height: 24px;
      padding: 0 10px;
      border-radius: 999px;
      font-size: 11px;
      font-weight: 500;
      letter-spacing: 0.08em;
      line-height: 1;
      color: var(--tone-ink);
      background: var(--tone-tint);
      border: 1px solid var(--tone-bd);
    }
    .led { width: 6px; height: 6px; border-radius: 50%; background: currentColor; box-shadow: 0 0 8px currentColor; flex: none; }

    h1 { margin: 12px 0 0; font-size: 22px; font-weight: 600; line-height: 1.3; letter-spacing: -0.01em; color: var(--heading); }
    .lead { margin: 10px auto 0; font-size: 14px; line-height: 1.7; color: var(--muted); max-width: 420px; }

    .meta {
      margin-top: 24px;
      padding: 16px;
      border-radius: 12px;
      border: 1px solid var(--border);
      background: var(--surface-raised);
      display: grid;
      gap: 12px;
    }
    .meta-row { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px 16px; min-height: 28px; }
    .meta-k { font-size: 13px; color: var(--muted); flex: none; }
    .meta-v { font-size: 13px; color: var(--text); text-align: right; min-width: 0; overflow-wrap: anywhere; }
    .mono { font-family: 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; }

    .chip {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      height: 28px;
      padding: 0 12px;
      border-radius: 999px;
      max-width: 100%;
      background: color-mix(in srgb, var(--pc, var(--accent)) 12%, transparent);
      border: 1px solid color-mix(in srgb, var(--pc, var(--accent)) 38%, var(--border));
      color: var(--text);
      font-size: 12px;
      font-weight: 500;
      line-height: 1;
    }
    .chip-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--pc, var(--accent)); flex: none; }
    .provider-icon { width: 20px; height: 20px; display: block; object-fit: contain; flex: none; border-radius: 8px; }
    .chip-label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    [data-theme='dark'] .provider-icon[data-dark-treatment='invert'] { filter: invert(1); }
    [data-theme='dark'] .provider-icon[data-dark-treatment='tile'] {
      border-radius: 8px;
      box-shadow: 0 0 0 1px var(--border-strong);
    }

    .error-box {
      margin-top: 16px;
      padding: 12px;
      border-radius: 10px;
      border: 1px solid var(--border);
      background: var(--surface-sunken);
    }
    .error-title { font-size: 12px; color: var(--muted); line-height: 1.4; }
    .error-line {
      margin: 6px 0 0;
      font-family: 'JetBrains Mono', ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
      font-size: 12px;
      line-height: 1.6;
      color: var(--text);
      overflow-wrap: anywhere;
      word-break: break-word;
      max-height: 132px;
      overflow-y: auto;
    }

    .next-step {
      margin: 16px 0 0;
      font-size: 12px;
      line-height: 1.7;
      color: var(--muted);
    }

    .actions {
      margin-top: 24px;
      padding-top: 20px;
      border-top: 1px solid var(--border);
    }
    .btn-row { display: flex; gap: 12px; align-items: stretch; }
    .btn {
      height: 40px;
      padding: 0 20px;
      border-radius: 10px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      gap: 8px;
      font-family: inherit;
      font-size: 14px;
      font-weight: 600;
      line-height: 1;
      text-decoration: none;
      cursor: pointer;
      border: 1px solid transparent;
      transition: background-color 120ms ease, border-color 120ms ease, transform 120ms ease, box-shadow 120ms ease;
    }
    .btn:active { transform: translateY(1px); }
    .btn:focus-visible, .theme-btn:focus-visible { outline: none; box-shadow: var(--ring-focus); }
    .btn-primary {
      flex: 1 1 auto;
      background: var(--primary-bg);
      color: var(--primary-fg);
      border-color: var(--primary-bg);
      box-shadow: 0 0 20px var(--tone-glow);
    }
    .btn-primary:hover { background: var(--primary-hover); border-color: var(--primary-hover); color: var(--primary-fg); }
    .btn-secondary {
      flex: 0 0 auto;
      background: var(--surface-raised);
      color: var(--text);
      border-color: var(--border-strong);
    }
    .btn-secondary:hover { border-color: var(--accent); color: var(--heading); background: var(--accent-soft); }
    .btn svg { width: 16px; height: 16px; flex: none; }

    .close-hint {
      margin: 12px 0 0;
      padding: 10px 12px;
      border-radius: 10px;
      border: 1px solid var(--tone-bd);
      background: var(--tone-tint);
      color: var(--text);
      font-size: 12px;
      line-height: 1.6;
    }
    .close-hint[hidden] { display: none; }

    .footnote {
      margin: 12px 0 0;
      text-align: center;
      font-size: 12px;
      line-height: 1.6;
      color: var(--muted);
    }

    @keyframes cardIn {
      from { opacity: 0; transform: translate3d(0, 10px, 0); }
      to { opacity: 1; transform: translate3d(0, 0, 0); }
    }
    @keyframes emblemPop {
      0% { opacity: 0; transform: scale(0.86); }
      60% { opacity: 1; transform: scale(1.04); }
      100% { opacity: 1; transform: scale(1); }
    }
    @keyframes cubeDropLand {
      0% { opacity: 0; transform: translate3d(0, -24%, 0) scale3d(0.88, 1.15, 0.88); }
      34% { opacity: 1; transform: translate3d(0, 6%, 0) scale3d(1.22, 0.74, 1.22); }
      58% { transform: translate3d(0, -13%, 0) scale3d(0.89, 1.14, 0.89); }
      76% { transform: translate3d(0, 3%, 0) scale3d(1.09, 0.91, 1.09); }
      90% { transform: translate3d(0, -2%, 0) scale3d(0.98, 1.03, 0.98); }
      100% { opacity: 1; transform: none; }
    }

    @media (max-width: 520px) {
      .shell { padding: 24px 16px 16px; align-items: start; }
      .card { padding: 20px 16px; }
      .hero { padding-top: 24px; }
      h1 { font-size: 20px; }
      .btn-row { flex-direction: column; }
      .btn { width: 100%; }
      .theme-label { display: none; }
      .theme-btn { width: 32px; padding: 0; justify-content: center; }
      .meta-row { align-items: flex-start; }
      .meta-v { max-width: 100%; }
    }

    @media (prefers-reduced-motion: reduce) {
      *, *::before, *::after {
        animation: none !important;
        transition: none !important;
      }
    }
  </style>
</head>
<body>
  <div class="shell">
    <main class="card" data-tone="{{.Tone}}" aria-labelledby="page-title">
      <header class="topbar">
        <div class="brand" aria-label="AI Home">
          <span class="cube" aria-hidden="true">
            <span class="cube-pad"></span>
            <span class="cube-jelly">
              <span class="cube-scene">
                <span class="cube-rotor">
                  <span class="cube-core-a"></span>
                  <span class="cube-core-b"></span>
                  <span class="cube-face f-front"></span>
                  <span class="cube-face f-right"></span>
                  <span class="cube-face f-back"></span>
                  <span class="cube-face f-left"></span>
                  <span class="cube-face f-top"></span>
                  <span class="cube-face f-bottom"></span>
                </span>
              </span>
            </span>
          </span>
          <span class="brand-copy">
            <span class="brand-title">AI_HOME</span>
            <span class="brand-sub">ACCOUNTS · GATEWAY</span>
          </span>
        </div>
        <button type="button" class="theme-btn" id="themeToggle" aria-label="切换深浅色主题" title="切换深浅色主题">
          <svg class="icon-moon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/></svg>
          <svg class="icon-sun" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>
          <span class="theme-label" id="themeLabel">深色 HUD</span>
        </button>
      </header>

      <div class="divider"></div>

      <section class="hero">
        <div class="emblem" aria-hidden="true">
          {{if eq .IconKind "check"}}
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><path d="m9 12 2 2 4-4"/></svg>
          {{else if eq .IconKind "cross"}}
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="m15 9-6 6"/><path d="m9 9 6 6"/></svg>
          {{else if eq .IconKind "alert"}}
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"/><path d="M12 9v4"/><path d="M12 17h.01"/></svg>
          {{else}}
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="m16 8-2.5 5.5L8 16l2.5-5.5L16 8z"/></svg>
          {{end}}
        </div>
        <div>
          <span class="pill"><span class="led" aria-hidden="true"></span>{{.PillText}}</span>
        </div>
        <h1 id="page-title">{{.Title}}</h1>
        <p class="lead">{{.Message}}</p>
      </section>

      <section class="meta" aria-label="授权信息">
        {{if .HasProvider}}
        <div class="meta-row">
          <span class="meta-k">授权平台</span>
          <span class="meta-v">
            <span class="chip" data-provider="{{.ProviderID}}">
              {{if .ProviderIcon}}
              <img class="provider-icon" src="{{.ProviderIcon}}" alt="" data-dark-treatment="{{.ProviderIconDark}}" />
              {{else}}
              <span class="chip-dot" aria-hidden="true"></span>
              {{end}}
              <span class="chip-label">{{.ProviderLabel}}</span>
            </span>
          </span>
        </div>
        {{end}}
        <div class="meta-row">
          <span class="meta-k">授权场景</span>
          <span class="meta-v">{{.SceneLabel}}</span>
        </div>
        {{if .EndpointLabel}}
        <div class="meta-row">
          <span class="meta-k">回调入口</span>
          <span class="meta-v mono">{{.EndpointLabel}}</span>
        </div>
        {{end}}
        <div class="meta-row">
          <span class="meta-k">处理时间</span>
          <span class="meta-v mono">{{.ProcessedAt}}</span>
        </div>
      </section>

      {{if .Details}}
      <div class="error-box" role="region" aria-label="错误详情">
        <div class="error-title">错误详情（已脱敏）</div>
        {{range .Details}}
        <p class="error-line">{{.}}</p>
        {{end}}
      </div>
      {{end}}

      {{if .NextStep}}
      <p class="next-step">{{.NextStep}}</p>
      {{end}}

      <footer class="actions">
        <div class="btn-row">
          {{if .ReturnURL}}
          <a class="btn btn-primary" href="{{.ReturnURL}}">
            <span>返回 AI Home</span>
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h14"/><path d="m13 6 6 6-6 6"/></svg>
          </a>
          <button type="button" class="btn btn-secondary" data-close-page>关闭此页</button>
          {{else}}
          <button type="button" class="btn btn-primary" data-close-page>关闭此页面</button>
          {{end}}
        </div>
        <p class="close-hint" id="closeHint" role="status" tabindex="-1" hidden>
          浏览器安全策略限制了脚本直接关闭标签页，请按 <strong id="closeShortcut">Ctrl+W</strong>（或点击浏览器标签页关闭按钮）关闭本页。
        </p>
        <p class="footnote">{{.Footnote}}</p>
      </footer>
    </main>
  </div>
  <script nonce="{{.Nonce}}">
    (function () {
      var root = document.documentElement;
      var label = document.getElementById('themeLabel');
      var toggle = document.getElementById('themeToggle');
      function syncThemeLabel() {
        var current = root.getAttribute('data-theme');
        label.textContent = current === 'light' ? '日光 HUD' : '深色 HUD';
      }
      syncThemeLabel();
      if (toggle) {
        toggle.addEventListener('click', function () {
          var next = root.getAttribute('data-theme') === 'light' ? 'dark' : 'light';
          root.setAttribute('data-theme', next);
          try { localStorage.setItem('aih.oauth-callback.theme', next); } catch (e) {}
          syncThemeLabel();
        });
      }
      var nav = navigator.userAgent || '';
      var isMac = /Mac|iPhone|iPad/i.test(nav);
      var shortcut = document.getElementById('closeShortcut');
      if (shortcut) shortcut.textContent = isMac ? '⌘W' : 'Ctrl+W';

      var closeButtons = document.querySelectorAll('[data-close-page]');
      for (var i = 0; i < closeButtons.length; i++) {
        closeButtons[i].addEventListener('click', function () {
          window.close();
          window.setTimeout(function () {
            if (!window.closed) {
              var hint = document.getElementById('closeHint');
              if (hint) {
                hint.hidden = false;
                hint.focus();
              }
            }
          }, 250);
        });
      }
    })();
  </script>
</body>
</html>
`
