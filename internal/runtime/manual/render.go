package manual

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/completion"
)

//go:embed assets/page.css
var pageCSS string

//go:embed assets/page.js
var pageJS string

// Meta 是页头/页脚展示的构建来源。
type Meta struct {
	Model       string
	Server      string
	Version     string
	GeneratedAt string
}

// payload 是注入页面的唯一数据源：命令条目 + 分组解读 + 构建来源。
type payload struct {
	Entries []completion.DocEntry `json:"entries"`
	Notes   map[string]string     `json:"notes"`
	Meta    Meta                  `json:"meta"`
}

// pageTemplate 是编译期生成的页面骨架；所有命令内容都来自运行时数据。
const pageTemplate = `<!DOCTYPE html>
<html lang="zh-CN" data-theme="dark">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<meta name="color-scheme" content="dark light">
<meta name="theme-color" content="#05080e">
<title>aih 命令手册 · Cyber HUD Offline Reference</title>
<script>(function(){try{var t=localStorage.getItem('aih-manual-theme')||'dark';var r=document.documentElement;if(t==='auto'){r.removeAttribute('data-theme');}else{r.setAttribute('data-theme',t);}}catch(_){}})();</script>
<style>{{.CSS}}</style>
</head>
<body>
<div class="progress" id="progress"></div>
<div class="bg" aria-hidden="true">
  <span class="grid-plane"></span>
  <span class="prism-shaft shaft-a"></span>
  <span class="prism-shaft shaft-b"></span>
  <span class="orb orb-a"></span>
  <span class="orb orb-b"></span>
  <span class="orb orb-c"></span>
</div>

<header class="topbar">
  <div class="brand">
    <svg class="brand-mark" viewBox="0 0 40 40" aria-hidden="true">
      <defs><linearGradient id="brandGrad" x1="0" y1="0" x2="1" y2="1">
        <stop offset="0" stop-color="#00f0ff"/><stop offset=".55" stop-color="#a855f7"/><stop offset="1" stop-color="#10b981"/>
      </linearGradient></defs>
      <circle class="ring" cx="20" cy="20" r="17" fill="none" stroke-width="1.4" opacity=".68"/>
      <circle cx="20" cy="3" r="1.8" fill="#00f0ff"/>
      <path class="core" d="M20 6l11 6.2v13.6L20 32l-11-6.2V12.2z" opacity=".92"/>
      <path d="M15 24l5-9 5 9" fill="none" stroke="#05080e" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>
    </svg>
    <div><div class="brand-title">aih 命令手册</div><div class="brand-sub">cyber hud · offline</div></div>
  </div>
  <div class="search" id="searchBox">
    <span class="search-beam" aria-hidden="true"></span>
    <div class="search-inner">
      <svg class="icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.2-3.2"/></svg>
      <input id="searchInput" type="search" autocomplete="off" spellcheck="false" aria-label="搜索命令、描述、分组或参数" placeholder="搜索命令、描述、分组或参数（/ 聚焦）">
      <kbd>/</kbd>
      <button class="clear" id="clearSearch" type="button" aria-label="清空搜索">×</button>
    </div>
  </div>
  <div class="tools">
    <span class="count-pill"><b id="count">0 条</b></span>
    <button class="icon-btn" id="themeBtn" type="button" aria-label="切换主题" title="切换主题：深色 / 日光 / 跟随系统（t）"><svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><g id="themeIcon"><path d="M20 14.5A8.5 8.5 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5Z"/></g></svg></button>
  </div>
</header>

<div class="shell">
  <aside class="sidebar">
    <div class="side-head"><b>命令分组</b><span id="groupCount"></span></div>
    <nav class="side-nav" id="sideNav" aria-label="命令分组导航"></nav>
    <div class="side-foot">
      <div class="side-foot-row"><span class="live-dot" aria-hidden="true"></span><span>TAB 补全同源 · 完全离线</span></div>
      <div><code>/</code> 搜索 · <code>j/k</code> 漫游 · <code>Enter</code> 复制 · <code>t</code> 主题</div>
      <div class="side-meta"><span id="meta-model">—</span> · <span id="meta-server">—</span><br><span id="meta-built">—</span></div>
    </div>
  </aside>

  <main class="main" id="main">
    <section class="hero">
      <div class="hero-top">
        <span class="eyebrow"><span class="eyebrow-dot" aria-hidden="true"></span>AIH · OFFLINE COMMAND REFERENCE</span>
        <span class="hud-badge">BRAILLE &amp; PRISM HUD</span>
      </div>
      <h1 class="hero-title">一条命令，<span class="grad">三种启动形态</span>，<br>全部可 TAB 抵达。</h1>
      <p class="hero-sub">把 <code>aih</code> 全量命令面按“顶层入口 → 子命令 → Provider 动作 → 启动语法”展开。每条命令都带解读与示例，支持实时高亮、域名筛选、键盘漫游与一键复制。</p>
      <div class="hero-meta">
        <span class="stat"><b id="stat-commands">0</b> 条命令</span>
        <span class="stat"><b id="stat-groups">0</b> 个分组</span>
        <span class="stat"><b id="stat-providers">16</b> 个 Provider</span>
        <span class="stat"><b>TAB</b> 同源</span>
        <span class="stat wave-stat" aria-hidden="true"><span class="braille-wave">⣀⣤⣶⣿⣶⣤⣀</span> HUD</span>
      </div>

      <div class="topology-card">
        <div class="topology-head">
          <div class="mode-switcher" id="modeSwitcher" role="group" aria-label="切换启动形态路径高亮">
            <button type="button" class="mode-btn active" data-mode="pool" aria-pressed="true">Gateway 账号池</button>
            <button type="button" class="mode-btn" data-mode="relay" aria-pressed="false">固定账号 Relay</button>
            <button type="button" class="mode-btn" data-mode="direct" aria-pressed="false">Native 原生直连</button>
          </div>
          <div class="mode-syntax" id="modeSyntax">
            <code id="modeSyntaxCode">$ aih codex</code>
            <button type="button" class="syntax-copy" id="modeSyntaxCopy" data-copy="aih codex" aria-label="复制当前启动形态示例">复制</button>
          </div>
        </div>
        <svg class="hero-flow" id="heroFlow" data-active-mode="pool" viewBox="0 0 920 128" role="img" aria-label="shell 到 aih，再到 Provider 或 Server 的调用链">
          <defs>
            <linearGradient id="flowCyan" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#00f0ff"/><stop offset="1" stop-color="#a855f7"/></linearGradient>
            <linearGradient id="flowViolet" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#a855f7"/><stop offset="1" stop-color="#f43f5e"/></linearGradient>
            <linearGradient id="flowEmerald" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#10b981"/><stop offset="1" stop-color="#00f0ff"/></linearGradient>
          </defs>
          <!-- Base trunk -->
          <path class="flow flow-base" d="M126 64 H238"/>
          <!-- Pool path -->
          <path class="flow flow-pool" d="M332 64 H456 C474 64 474 36 496 36 H678 C700 36 700 64 720 64 H838"/>
          <!-- Relay path -->
          <path class="flow flow-relay" d="M332 64 H496 H678 H720 H838"/>
          <!-- Direct path -->
          <path class="flow flow-direct" d="M332 64 H456 C474 64 474 96 496 96 H838"/>

          <circle class="pulse pulse-a" cx="126" cy="64" r="3.5"/>
          <circle class="pulse pulse-b" cx="332" cy="64" r="3.5"/>
          <circle class="pulse pulse-c" cx="838" cy="64" r="3.5"/>

          <rect class="node" x="18" y="39" width="108" height="50" rx="12"/>
          <text x="72" y="61" text-anchor="middle" class="node-title">shell</text>
          <text x="72" y="77" text-anchor="middle" class="node-sub">TAB completion</text>

          <rect class="node node-accent" x="238" y="30" width="94" height="68" rx="14"/>
          <text x="285" y="61" text-anchor="middle" class="node-title node-title-lg">aih</text>
          <text x="285" y="79" text-anchor="middle" class="node-sub">cli router</text>

          <rect class="node node-pool" x="496" y="18" width="128" height="32" rx="9"/>
          <text x="560" y="38" text-anchor="middle" class="node-label">pool router</text>

          <rect class="node node-relay" x="496" y="50" width="128" height="32" rx="9"/>
          <text x="560" y="70" text-anchor="middle" class="node-label">pinned relay #1</text>

          <rect class="node node-direct" x="496" y="82" width="128" height="32" rx="9"/>
          <text x="560" y="102" text-anchor="middle" class="node-label">native direct #1</text>

          <rect class="node node-server" x="678" y="30" width="114" height="50" rx="12"/>
          <text x="735" y="53" text-anchor="middle" class="node-title">AIH Server</text>
          <text x="735" y="69" text-anchor="middle" class="node-sub">gateway</text>

          <rect class="node" x="838" y="39" width="68" height="50" rx="12"/>
          <text x="872" y="61" text-anchor="middle" class="node-title">API</text>
          <text x="872" y="77" text-anchor="middle" class="node-sub">upstream</text>
        </svg>
        <p class="mode-caption" id="modeCaption">账号池模式：经所选 AIH Server 的账号池路由并转发至上游，适合日常调用。</p>
      </div>
    </section>

    <div class="domain-bar" id="domainBar" role="tablist" aria-label="按命令域筛选"></div>

    <div id="empty" class="empty" style="display:none"><b>没有匹配的命令</b>试试更短的关键词、切换命令域，或按 Esc 清空搜索。</div>
    <div id="groups"></div>
  </main>
</div>

<div class="toast" id="toast" role="status" aria-live="polite"></div>
<button class="to-top" id="toTop" type="button" aria-label="回到顶部">↑</button>

<script>window.__AIH_MANUAL__ = {{.Data}};</script>
<script>{{.JS}}</script>
</body>
</html>`

// Render 把条目与解读注入编译期模板，产出可直接打开的离线页面。
func Render(entries []completion.DocEntry, notes map[string]string, meta Meta) ([]byte, error) {
	if entries == nil {
		entries = []completion.DocEntry{}
	}
	if notes == nil {
		notes = map[string]string{}
	}
	encoded, err := json.Marshal(payload{Entries: entries, Notes: notes, Meta: meta})
	if err != nil {
		return nil, fmt.Errorf("manual_manifest_encode: %w", err)
	}
	tmpl, err := template.New("manual").Parse(pageTemplate)
	if err != nil {
		return nil, fmt.Errorf("manual_template_parse: %w", err)
	}
	var output bytes.Buffer
	data := struct {
		CSS  template.CSS
		JS   template.JS
		Data template.JS
	}{CSS: template.CSS(pageCSS), JS: template.JS(pageJS), Data: template.JS(encoded)}
	if err := tmpl.Execute(&output, data); err != nil {
		return nil, fmt.Errorf("manual_template_render: %w", err)
	}
	for _, placeholder := range []string{"__AIH_MANIFEST__", "__AIH_MODEL__", "__AIH_SERVER__"} {
		if strings.Contains(output.String(), placeholder) {
			return nil, errors.New("manual_template_placeholder_leaked")
		}
	}
	return output.Bytes(), nil
}
