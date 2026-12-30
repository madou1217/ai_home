#!/usr/bin/env node
'use strict';

// Dependency-free publication builder. Validates evidence references; it does
// not turn source availability or a historical report into a live acceptance.
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '..');
const site = path.join(root, 'site');
const read = (relative) => fs.readFileSync(path.join(root, relative), 'utf8');
const checkOnly = process.argv.includes('--check');
// Only these former generated pages are retired. Source reports remain in Git.
const retiredGuides = ['desktop', 'lumen', 'writing', 'requirements', 'history'];
for (const slug of retiredGuides) {
  const target = path.join(site, 'guides', `${slug}.html`);
  if (!fs.existsSync(target)) continue;
  if (checkOnly) throw new Error(`Retired product guide is still published: ${slug}`);
  fs.unlinkSync(target);
}
const outputs = new Map();
const write = (relative, value) => {
  outputs.set(relative, value);
  if (checkOnly) {
    if (!fs.existsSync(path.join(root, relative)) || read(relative) !== value)
      fail(`Generated documentation is stale or missing: ${relative}`);
    return;
  }
  fs.mkdirSync(path.dirname(path.join(root, relative)), { recursive: true });
  fs.writeFileSync(path.join(root, relative), value);
};
const escape = (value) =>
  String(value).replace(
    /[&<>"']/g,
    (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[char]
  );
const fail = (message) => {
  throw new Error(message);
};
const manifest = JSON.parse(read('docs/capabilities.json'));
const flows = require('../site/flows.js');
const repo = 'https://github.com/madou1217/ai_home';
const guideList = [
  ['docs/README.md', 'index', '文档目录'],
  ['docs/guides/quick-start.md', 'quick-start', '开始使用'],
  ['docs/guides/accounts.md', 'accounts', '账号与推理'],
  ['docs/guides/server.md', 'server', 'Server 与连接'],
  ['docs/guides/plugins.md', 'plugins', '插件管理'],
  ['docs/guides/workspaces.md', 'workspaces', '会话与工作区'],
  ['docs/guides/operations.md', 'operations', '运行管理'],
  ['docs/guides/troubleshooting.md', 'troubleshooting', '故障处理'],
  ['docs/capabilities.md', 'capabilities', '支持范围'],
  ['docs/guides/verification.md', 'verification', '验证说明']
];
const guideMap = new Map(guideList.map(([source, slug]) => [source, slug]));
const guideFor = (id) =>
  ({
    server: 'server',
    accounts: 'accounts',
    gateway: 'accounts',
    work: 'workspaces',
    operations: 'operations',
    plugins: 'plugins'
  })[id];
const statusLabels = { available: '实现提供', verified: '真机实测' };
const assertLocal = (relative) => {
  const resolved = path.resolve(root, relative);
  if (!resolved.startsWith(root + path.sep) || !fs.existsSync(resolved))
    fail(`Missing or invalid local source: ${relative}`);
};
if (
  manifest.schemaVersion !== 1 ||
  !/^\d{4}-\d{2}-\d{2}$/.test(manifest.verifiedAt) ||
  !/^[a-f0-9]{40}$/.test(manifest.baseline)
)
  fail('Invalid documentation baseline');
const ids = new Set();
for (const capability of manifest.capabilities) {
  if (ids.has(capability.id) || !statusLabels[capability.status] || !guideFor(capability.id))
    fail(`Invalid capability: ${capability.id}`);
  ids.add(capability.id);
  for (const required of ['title', 'description', 'entry', 'scope'])
    if (!capability[required]) fail(`Missing ${required}: ${capability.id}`);
  if (
    !capability.sources?.length ||
    (capability.status === 'verified' && !capability.evidence?.length)
  )
    fail(`Missing provenance: ${capability.id}`);
  [...capability.sources, ...(capability.evidence || [])].forEach(assertLocal);
}
for (const route of manifest.routes) {
  assertLocal(route.evidence);
  if (typeof route.windowsToMac !== 'boolean' || typeof route.macToWindows !== 'boolean')
    fail(`Invalid route result: ${route.id}`);
}
for (const flow of Object.values(flows)) {
  assertLocal(flow.guide);
  for (const scenario of Object.values(flow.scenarios)) {
    if (!scenario.label || !scenario.result || scenario.steps.length < 2)
      fail('Incomplete workflow');
    for (const step of scenario.steps)
      if (!step.title || !step.body || !step.check) fail('Incomplete workflow step');
  }
}

const capTable = manifest.capabilities
  .map((cap) => `| ${cap.title} | ${statusLabels[cap.status]} | ${cap.entry} | ${cap.scope} |`)
  .join('\n');
const routeTable = manifest.routes
  .map(
    (route) =>
      `| ${route.label} | ${route.family} | ${route.windowsToMac ? '通过' : '未通过'} | ${route.macToWindows ? '通过' : '未通过'} | ${route.condition} |`
  )
  .join('\n');
const provenance = manifest.capabilities
  .map(
    (cap) =>
      `- **${cap.title}**：${cap.sources.map((source) => `[${source}](../${source})`).join('、')}${cap.evidence?.length ? `；[验收记录](${cap.evidence[0].replace(/^docs\//, '')})` : '。本轮核对实现，未逐平台重验。'}`
  )
  .join('\n');
write(
  'docs/capabilities.md',
  `# AIH Server 支持范围\n\n本文件由 \`node scripts/build-docs-site.cjs\` 从 [capabilities.json](capabilities.json) 生成。核对日期：${manifest.verifiedAt}；实现基线：\`${manifest.baseline}\`。\n\n${manifest.releaseBoundary}\n\n## 核心能力\n\n“实现提供”表示对应入口与实现已存在。使用前仍需完成自己的账号、模型、设备和任务验收。\n\n| 能力 | 核对层级 | 入口 | 使用前提与限制 |\n| --- | --- | --- | --- |\n${capTable}\n\n## 使用范围\n\n${manifest.limitations.map((item) => `- **${item.title}**（${item.status}）：${item.detail}`).join('\n')}\n\n## 实现来源\n\n${provenance}\n\n核对方法见[验证说明](guides/verification.md)。本清单描述 CLI、AIH Server 与 Server 附带的 Web 工作台。\n`
);

const iconPaths = [
  '<circle cx="10" cy="8" r="4"/><path d="M2 24v-3a8 8 0 0 1 16 0v3M22 4a4 4 0 0 1 0 8m1 5a6 6 0 0 1 5 6"/>',
  '<path d="m3 16 6-10h14l6 10-6 10H9zM9 6l7 10-7 10m14-20-7 10 7 10M3 16h26"/>',
  '<rect x="3" y="4" width="26" height="20" rx="3"/><path d="m10 10 4 4-4 4m8 0h5M10 29h12m-6-5v5"/>',
  '<rect x="2" y="4" width="28" height="20" rx="3"/><path d="M10 29h12m-6-5v5m-3-19 7 4-7 4z"/>',
  '<path d="M9 5H5a3 3 0 0 0-3 3v18a3 3 0 0 0 3 3h15a3 3 0 0 0 3-3v-3M10 3h16a3 3 0 0 1 3 3v14H10zM15 9h9m-9 5h6"/>',
  '<path d="M5 5h8a4 4 0 1 1 6 0h8v8a4 4 0 1 0 0 6v8h-8a4 4 0 1 0-6 0H5v-8a4 4 0 1 1 0-6z"/>',
  '<path d="M4 6h18v22H4zM9 12h8m-8 5h6M20 19l8-12 3 2-8 12-4 2z"/>'
];
const capCards = manifest.capabilities
  .map(
    (cap, index) =>
      `<article class="cap-card" data-prism-card><div class="card-top"><svg class="cap-icon" viewBox="0 0 34 34" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${iconPaths[index]}</svg><span class="tag ${cap.status}">${statusLabels[cap.status]}</span></div><h3>${escape(cap.title)}</h3><p>${escape(cap.description)}</p><p class="card-scope">${escape(cap.scope)}</p><div class="cap-entry">入口 · ${escape(cap.entry)}</div><a class="card-link" href="guides/${guideFor(cap.id)}.html">使用步骤与条件 <span aria-hidden="true">↗</span></a></article>`
  )
  .join('\n');
const routes = manifest.routes
  .map(
    (route) =>
      `<tr><td>${escape(route.label)}</td><td>${escape(route.family)}</td><td><span class="tag ${route.windowsToMac && route.macToWindows ? 'verified' : ''}">${route.windowsToMac && route.macToWindows ? '双向通过' : '待网络条件'}</span></td><td>${escape(route.condition)}</td></tr>`
  )
  .join('\n');
const limitations = manifest.limitations
  .map(
    (item) =>
      `<article class="limit-item" data-prism-card><span class="limit-state">${escape(item.status)}</span><h4>${escape(item.title)}</h4><p>${escape(item.detail)}</p></article>`
  )
  .join('\n');
const staticFlows = Object.values(flows)
  .map(
    (flow) =>
      `<article><h3>${escape(flow.title)}</h3>${Object.values(flow.scenarios)
        .map(
          (scenario) =>
            `<h4>${escape(scenario.label)}</h4><ol>${scenario.steps.map((step) => `<li><strong>${escape(step.title)}</strong>：${escape(step.body)} ${escape(step.check)}</li>`).join('')}</ol><p class="scenario-end">${escape(scenario.result)}</p>`
        )
        .join('')}</article>`
  )
  .join('\n');
let home = read('site/page.template.html');
for (const [key, value] of Object.entries({
  CAPABILITIES: capCards,
  STATIC_FLOWS: staticFlows,
  ROUTES: routes,
  LIMITATIONS: limitations,
  BASELINE: manifest.baseline,
  BASELINE_SHORT: manifest.baseline.slice(0, 9),
  VERIFIED_AT: manifest.verifiedAt
}))
  home = home.replaceAll(`{{${key}}}`, value);
if (/\{\{[A-Z_]+\}\}/.test(home)) fail('Unresolved homepage template token');
write('site/index.html', home);

// Small renderer for this bounded authoring subset: headings, tables, lists,
// links, diagrams and code. Raw HTML and active URL schemes are not accepted.
const linkFor = (href, source, isImage = false) => {
  if (/^(https?:|mailto:|#)/.test(href)) return href;
  if (/^[a-z][a-z0-9+.-]*:/i.test(href)) fail(`Unsupported link scheme: ${href}`);
  const [file, fragment] = href.split('#');
  const target = path.posix.normalize(path.posix.join(path.posix.dirname(source), file));
  assertLocal(target);
  if (isImage) {
    if (!target.startsWith('site/assets/'))
      fail(`Guide diagram must live in site/assets: ${target}`);
    return `../assets/${target.slice('site/assets/'.length)}`;
  }
  if (guideMap.has(target)) return `${guideMap.get(target)}.html${fragment ? '#' + fragment : ''}`;
  if (target === 'docs/capabilities.json') return '../capabilities.json';
  const kind = fs.statSync(path.join(root, target)).isDirectory() ? 'tree' : 'blob';
  const revision = target.endsWith('/README.md') ? 'main' : manifest.baseline;
  return `${repo}/${kind}/${revision}/${target}${fragment ? '#' + fragment : ''}`;
};
const inline = (text, source) => {
  const tokens = [];
  const hold = (html) => `\u0000${tokens.push(html) - 1}\u0000`;
  let value = text.replace(/`([^`]+)`/g, (_, code) => hold(`<code>${escape(code)}</code>`));
  value = value.replace(/\[([^\]]+)\]\(([^\s)]+)\)/g, (_, label, href) =>
    hold(`<a href="${escape(linkFor(href, source))}">${escape(label)}</a>`)
  );
  value = escape(value).replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  return value.replace(/\u0000(\d+)\u0000/g, (_, index) => tokens[Number(index)]);
};
const renderMarkdown = (markdown, source) => {
  const lines = markdown.replace(/\r\n/g, '\n').split('\n');
  const html = [];
  let i = 0;
  const special = (line) => !line.trim() || /^(#{1,4} |```|!\[|\| |[-*] |\d+\. )/.test(line);
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i += 1;
      continue;
    }
    if (line.startsWith('```')) {
      const language = line.slice(3).trim();
      const code = [];
      i += 1;
      while (i < lines.length && !lines[i].startsWith('```')) code.push(lines[i++]);
      if (i === lines.length) fail(`Unclosed code fence: ${source}`);
      html.push(
        `<pre><code${language ? ` class="language-${escape(language)}"` : ''}>${escape(code.join('\n'))}</code></pre>`
      );
      i += 1;
    } else if (/^#{1,4} /.test(line)) {
      const match = line.match(/^(#{1,4}) (.+)$/);
      const level = match[1].length;
      const id = match[2]
        .toLowerCase()
        .replace(/[^\p{L}\p{N}\s-]/gu, '')
        .replace(/\s+/g, '-');
      html.push(`<h${level} id="${escape(id)}">${inline(match[2], source)}</h${level}>`);
      i += 1;
    } else if (line.startsWith('![')) {
      const match = line.match(/^!\[([^\]]*)\]\(([^)]+)\)$/);
      if (!match) fail(`Unsupported diagram syntax: ${source}`);
      html.push(
        `<figure><a href="${escape(linkFor(match[2], source, true))}"><img src="${escape(linkFor(match[2], source, true))}" alt="${escape(match[1])}" loading="lazy"></a><figcaption>${escape(match[1])} · 业务示意图，可打开查看</figcaption></figure>`
      );
      i += 1;
    } else if (line.startsWith('| ')) {
      const rows = [];
      while (i < lines.length && lines[i].startsWith('| ')) rows.push(lines[i++]);
      const cells = (row) =>
        row
          .replace(/^\|\s*/, '')
          .replace(/\s*\|$/, '')
          .split(/\s*\|\s*/);
      if (!rows[1] || !/^\|[\s:|-]+\|$/.test(rows[1])) fail(`Invalid table: ${source}`);
      html.push(
        `<div class="table-scroll" tabindex="0" role="region" aria-label="${escape(cells(rows[0]).join('、'))}"><table><thead><tr>${cells(
          rows[0]
        )
          .map((cell) => `<th scope="col">${inline(cell, source)}</th>`)
          .join('')}</tr></thead><tbody>${rows
          .slice(2)
          .map(
            (row) =>
              `<tr>${cells(row)
                .map((cell) => `<td>${inline(cell, source)}</td>`)
                .join('')}</tr>`
          )
          .join('')}</tbody></table></div>`
      );
    } else if (/^[-*] |^\d+\. /.test(line)) {
      const ordered = /^\d+\. /.test(line);
      const items = [];
      const pattern = ordered ? /^\d+\. / : /^[-*] /;
      while (i < lines.length && pattern.test(lines[i]))
        items.push(`<li>${inline(lines[i++].replace(pattern, ''), source)}</li>`);
      html.push(`<${ordered ? 'ol' : 'ul'}>${items.join('')}</${ordered ? 'ol' : 'ul'}>`);
    } else {
      const paragraph = [line];
      i += 1;
      while (i < lines.length && !special(lines[i])) paragraph.push(lines[i++]);
      html.push(`<p>${inline(paragraph.join(' '), source)}</p>`);
    }
  }
  return html.join('\n');
};

for (const [source, slug, label] of guideList) {
  const navigation = guideList
    .map(
      ([, itemSlug, itemLabel]) =>
        `<a href="${itemSlug}.html"${itemSlug === slug ? ' aria-current="page"' : ''}>${escape(itemLabel)}</a>`
    )
    .join('');
  const markdown = read(source);
  const themeBoot = `<script>(function(){try{var t=localStorage.getItem('aih-site-theme')||'dark';document.documentElement.setAttribute('data-theme',t==='light'?'light':'dark');var m=document.querySelector('meta[name="theme-color"]');if(m)m.setAttribute('content',t==='light'?'#eef3f7':'#05080e');}catch(_){}})();</script>`;
  const guideOrb = `<span class="brand-orb" aria-hidden="true"><svg viewBox="0 0 40 40" width="32" height="32"><defs><linearGradient id="guideBrandGrad" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#00f0ff"/><stop offset=".55" stop-color="#a855f7"/><stop offset="1" stop-color="#10b981"/></linearGradient></defs><circle class="orb-ring" cx="20" cy="20" r="17" fill="none" stroke="url(#guideBrandGrad)" stroke-width="1.4" stroke-dasharray="7 5"/><polygon points="20,6 32,13 32,27 20,34 8,27 8,13" fill="rgba(11,18,32,0.9)" stroke="url(#guideBrandGrad)" stroke-width="1.6"/><path d="M14.5 25 L20 13.5 L25.5 25 M16.8 21 H23.2" fill="none" stroke="#f8fafc" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg></span>`;
  const themeBtn = `<button type="button" class="theme-toggle" data-theme-toggle aria-label="切换深色 / 日光 HUD 主题"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path class="icon-moon" d="M20 14.5A8.5 8.5 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5Z"/><g class="icon-sun"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M19.1 4.9l-1.4 1.4M6.3 17.7l-1.4 1.4"/></g></svg><span data-theme-label>日光</span></button>`;
  const page = `<!doctype html>\n<html lang="zh-CN" data-theme="dark"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="description" content="AI Home 使用指南：${escape(label)}。操作步骤、实际范围与证据。"><meta name="theme-color" content="#05080e"><title>${escape(label)} · AI Home</title><link rel="icon" href="../assets/mark.png" type="image/png">${themeBoot}<link rel="stylesheet" href="../style.css"><script src="../app.js" defer></script></head><body><a class="skip-link" href="#main">跳到正文</a><div class="ambient-hud" aria-hidden="true"><div class="hud-grid-plane"></div><div class="prism-shaft shaft-main"></div><div class="ambient-well well-cyan"></div></div><header class="site-header guide-header"><div class="nav-shell"><a class="brand" href="../">${guideOrb}<span class="brand-text"><span class="brand-name">AI Home</span><span class="brand-caption">CYBER HUD · GUIDE</span></span></a><nav aria-label="主导航"><a href="../#capabilities">能力矩阵</a><a href="../#flows">核心流程</a><a href="index.html">使用指南</a><a href="../#verified">验证与边界</a></nav><div class="header-actions">${themeBtn}<a class="repo-link" href="${repo}">GitHub ↗</a></div></div></header><div class="section-shell guide-shell"><aside class="guide-sidebar"><span class="eyebrow">AI HOME / FIELD GUIDE</span><nav aria-label="文档导航">${navigation}</nav><a class="guide-back" href="../">← 返回产品首页</a></aside><main id="main" class="guide-content"><div class="guide-meta">内容核对 ${manifest.verifiedAt} · 源码基线 <code>${manifest.baseline.slice(0, 9)}</code> · <a href="${repo}/blob/main/${source}">Markdown 原文 ↗</a></div>${renderMarkdown(markdown, source)}<div class="guide-finish"><a href="index.html">← 全部指南</a><a href="../#flows">交互流程与验证范围 →</a></div></main></div><footer class="section-shell site-footer"><a class="brand" href="../"><img src="../assets/mark.png" width="28" height="28" alt=""><span class="brand-name">AI Home</span></a><p>Cyber HUD Control Plane · 核对基线 <code>${manifest.baseline.slice(0, 9)}</code>（${manifest.verifiedAt}）</p><nav aria-label="页脚"><a href="index.html">全部指南</a><a href="capabilities.html">支持清单</a><a href="verification.html">验证说明</a><a href="${repo}">源码 ↗</a></nav></footer></body></html>\n`;
  write(`site/guides/${slug}.html`, page);
}
write('site/capabilities.json', JSON.stringify(manifest, null, 2) + '\n');
write('site/.nojekyll', '');
write(
  'site/robots.txt',
  'User-agent: *\nAllow: /\nSitemap: https://madou1217.github.io/ai_home/sitemap.xml\n'
);
write(
  'site/sitemap.xml',
  `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://madou1217.github.io/ai_home/</loc></url>${guideList.map(([, slug]) => `<url><loc>https://madou1217.github.io/ai_home/guides/${slug}.html</loc></url>`).join('')}</urlset>\n`
);
let localLinks = 0;
for (const [source, html] of outputs) {
  if (!source.endsWith('.html')) continue;
  if ((html.match(/<h1[ >]/g) || []).length !== 1)
    fail(`Expected exactly one primary heading: ${source}`);
  for (const [, href] of html.matchAll(/(?:href|src)="([^"]+)"/g)) {
    if (/^(https?:|mailto:)/.test(href)) continue;
    const [file, fragment] = href.split('#');
    let target = file
      ? path.posix.normalize(path.posix.join(path.posix.dirname(source), file))
      : source;
    if (file && file.endsWith('/')) target = path.posix.join(target, 'index.html');
    if (!target.startsWith('site/')) fail(`Link leaves publication root: ${source} -> ${href}`);
    if (!outputs.has(target)) assertLocal(target);
    if (fragment) {
      const destination = outputs.has(target) ? outputs.get(target) : read(target);
      if (!destination.includes(`id="${fragment}"`)) fail(`Missing anchor: ${source} -> ${href}`);
    }
    localLinks += 1;
  }
}
console.log(
  `${checkOnly ? 'Verified' : 'Published'} ${manifest.capabilities.length} capabilities, ${manifest.routes.length} routes, ${Object.keys(flows).length} interactive flows, ${guideList.length} guides and ${localLinks} local links.`
);
