(() => {
  'use strict';
  const data = window.__AIH_MANUAL__ || { entries: [], notes: {}, meta: {} };
  const entries = Array.isArray(data.entries) ? data.entries : [];
  const notes = data.notes || {};
  const meta = data.meta || {};

  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const norm = (s) => String(s == null ? '' : s).toLowerCase();

  const groups = [];
  const byGroup = new Map();
  for (const entry of entries) {
    const key = entry.group || '其它';
    if (!byGroup.has(key)) { byGroup.set(key, []); groups.push(key); }
    byGroup.get(key).push(entry);
  }

  function classifyDomain(group) {
    const g = String(group || '');
    if (g.startsWith('Provider')) return 'provider';
    if (/^(aih server|aih remote|aih edge|aih workspace|aih claim|aih desktop)/.test(g)) return 'server';
    if (/^(aih clip|aih ssh-clipboard|aih collab|aih backup)/.test(g)) return 'collab';
    if (/^(aih native|aih plugin|aih mcp|aih skill|aih provider|aih harness)/.test(g)) return 'ext';
    if (/^(启动语法|代理用法|aih proxy)/.test(g)) return 'syntax';
    return 'core';
  }

  const DOMAINS = [
    { id: 'all', label: '全部' },
    { id: 'core', label: '核心与账号' },
    { id: 'provider', label: 'Provider' },
    { id: 'server', label: 'Server & 工作区' },
    { id: 'collab', label: '剪贴板 & 协作' },
    { id: 'ext', label: '插件 & MCP' },
    { id: 'syntax', label: '启动与代理' }
  ];

  const MODES = {
    pool: {
      cmd: 'aih codex',
      caption: '账号池模式：经所选 AIH Server 的账号池路由并转发至上游，适合日常池化调度。'
    },
    relay: {
      cmd: 'aih codex relay 1',
      caption: '固定 Relay 模式：经目标 AIH Server 锁定指定账号 #1 转发，失败不自动切换。'
    },
    direct: {
      cmd: 'aih codex 1',
      caption: 'Native Direct 模式：读取本地原生账号 #1 直连上游，绕过 AIH Server Relay。'
    }
  };

  const state = { query: '', domain: 'all', active: '', focusIndex: -1, cards: [] };

  const sidebar = $('#sideNav');
  const main = $('#groups');
  const domainBar = $('#domainBar');
  const searchInput = $('#searchInput');
  const searchBox = $('#searchBox');
  const countEl = $('#count');
  const progress = $('#progress');
  const toast = $('#toast');

  const reducedMotion = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  const finePointer = window.matchMedia && window.matchMedia('(hover: hover) and (pointer: fine)').matches;

  const svgIcon = (paths, size = 15) => '<svg width="' + size + '" height="' + size + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + paths + '</svg>';
  const ICON_COPY = svgIcon('<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/>');
  const ICON_CHECK = svgIcon('<path d="M4 12.5l5 5L20 6.5"/>');

  function highlight(text) {
    const raw = esc(text);
    const q = state.query.trim();
    if (!q) return raw;
    const lower = norm(text);
    const needle = norm(q);
    if (!needle || lower.indexOf(needle) < 0) return raw;
    let out = '';
    let from = 0;
    let at = lower.indexOf(needle, from);
    while (at >= 0) {
      out += esc(text.slice(from, at)) + '<mark>' + esc(text.slice(at, at + needle.length)) + '</mark>';
      from = at + needle.length;
      at = lower.indexOf(needle, from);
    }
    return out + esc(text.slice(from));
  }

  async function copyText(value) {
    let copied = false;
    try {
      if (navigator.clipboard && window.isSecureContext) {
        copied = await Promise.race([
          navigator.clipboard.writeText(value).then(() => true).catch(() => false),
          new Promise((resolve) => setTimeout(() => resolve(false), 400))
        ]);
      }
    } catch (_) { copied = false; }
    if (!copied) {
      const area = document.createElement('textarea');
      area.value = value; area.style.position = 'fixed'; area.style.opacity = '0';
      document.body.appendChild(area); area.select();
      try { copied = document.execCommand('copy'); } catch (_) { copied = false; }
      area.remove();
    }
    return copied;
  }

  function renderDomainBar() {
    if (!domainBar) return;
    const counts = { all: entries.length };
    for (const entry of entries) {
      const d = classifyDomain(entry.group);
      counts[d] = (counts[d] || 0) + 1;
    }
    domainBar.innerHTML = '';
    for (const dom of DOMAINS) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'domain-chip' + (state.domain === dom.id ? ' active' : '');
      btn.setAttribute('role', 'tab');
      btn.setAttribute('aria-selected', String(state.domain === dom.id));
      btn.dataset.domain = dom.id;
      btn.innerHTML = esc(dom.label) + ' <span>' + (counts[dom.id] || 0) + '</span>';
      btn.addEventListener('click', () => {
        state.domain = dom.id;
        state.focusIndex = -1;
        for (const el of $$('.domain-chip', domainBar)) {
          const active = el.dataset.domain === state.domain;
          el.classList.toggle('active', active);
          el.setAttribute('aria-selected', String(active));
        }
        applyFilter();
      });
      domainBar.appendChild(btn);
    }
  }

  function renderSidebar() {
    sidebar.innerHTML = '';
    groups.forEach((group, index) => {
      const link = document.createElement('a');
      link.className = 'side-link';
      link.href = '#g-' + (index + 1);
      link.dataset.group = group;
      link.dataset.domain = classifyDomain(group);
      link.innerHTML = '<span class="dot"></span><span class="name">' + esc(group) + '</span><span class="n">' + byGroup.get(group).length + '</span>';
      link.addEventListener('click', (event) => {
        event.preventDefault();
        if (state.domain !== 'all' && link.dataset.domain !== state.domain) {
          state.domain = 'all';
          for (const el of $$('.domain-chip', domainBar)) {
            const active = el.dataset.domain === 'all';
            el.classList.toggle('active', active);
            el.setAttribute('aria-selected', String(active));
          }
          applyFilter();
        }
        const target = document.getElementById('g-' + (index + 1));
        if (target) target.scrollIntoView({ behavior: 'smooth', block: 'start' });
      });
      sidebar.appendChild(link);
    });
  }

  function cardTemplate(entry) {
    const flags = (entry.flags || []).slice(0, 12);
    const aliases = entry.alias || [];
    const metaBits = [];
    for (const flag of flags) metaBits.push('<span class="chip flag">' + esc(flag) + '</span>');
    for (const alias of aliases) metaBits.push('<span class="chip alias">' + esc(alias) + '</span>');
    const usage = entry.usage ? '<div class="usage"><b>用法</b>' + highlight(entry.usage) + '</div>' : '';
    const details = (entry.detail || []).length
      ? '<ul class="details">' + entry.detail.map((item) => '<li>' + highlight(item) + '</li>').join('') + '</ul>'
      : '';
    const example = entry.example
      ? '<div class="example"><div class="example-head"><span class="dots"><i></i><i></i><i></i></span><span class="label">example</span><button type="button" class="example-copy" data-copy="' + esc(entry.example) + '" aria-label="复制示例">复制示例</button></div><code><span class="prompt">$ </span>' + highlight(entry.example) + '</code></div>'
      : '';
    const search = norm([entry.path, entry.description, entry.usage, entry.example, (entry.detail || []).join(' '), entry.group, (entry.flags || []).join(' '), (entry.alias || []).join(' ')].join(' '));
    return '<article class="card" data-path="' + esc(entry.path) + '" data-search="' + esc(search) + '" tabindex="-1">' +
      '<div class="card-head"><div class="cmd"><div class="cmd-path">' + highlight(entry.path) + '</div>' +
      '<div class="cmd-desc">' + highlight(entry.description) + '</div></div>' +
      '<button class="copy" type="button" title="复制命令" aria-label="复制 ' + esc(entry.path) + '" data-copy="' + esc(entry.path) + '">' +
      '<span class="copy-icon">' + ICON_COPY + '</span><span class="check">' + ICON_CHECK + '</span></button></div>' +
      (metaBits.length ? '<div class="meta-row">' + metaBits.join('') + '</div>' : '') +
      usage + details + example + '</article>';
  }

  function renderSections() {
    main.innerHTML = '';
    let index = 0;
    for (const group of groups) {
      index += 1;
      const section = document.createElement('section');
      section.className = 'group';
      section.id = 'g-' + index;
      section.dataset.group = group;
      section.dataset.domain = classifyDomain(group);
      const note = notes[group];
      section.innerHTML = '<div class="group-head"><span class="group-index">' + String(index).padStart(2, '0') + '</span>' +
        '<h2 class="group-title">' + esc(group) + '</h2>' +
        '<span class="group-count" data-count-for="' + esc(group) + '">' + byGroup.get(group).length + ' 条</span></div>' +
        (note ? '<p class="group-note"><b>解读</b> · ' + esc(note) + '</p>' : '') +
        '<div class="cards">' + byGroup.get(group).map(cardTemplate).join('') + '</div>';
      main.appendChild(section);
    }
    state.cards = $$('.card', main);
    bindCopy();
    bindSpotlight();
  }

  function applyFilter() {
    const q = norm(state.query.trim());
    let total = 0;
    for (const section of $$('.group', main)) {
      const domainMatch = state.domain === 'all' || section.dataset.domain === state.domain;
      let visible = 0;
      for (const card of $$('.card', section)) {
        const hit = domainMatch && (!q || card.dataset.search.indexOf(q) >= 0);
        card.style.display = hit ? '' : 'none';
        if (hit) visible += 1;
      }
      section.style.display = visible ? '' : 'none';
      const counter = $('[data-count-for]', section);
      if (counter) counter.textContent = visible + ' 条';
      const link = sidebar.querySelector('[data-group="' + CSS.escape(section.dataset.group) + '"]');
      if (link) {
        link.style.display = visible ? '' : 'none';
        const num = link.querySelector('.n');
        if (num) num.textContent = visible;
      }
      total += visible;
    }
    const empty = $('#empty');
    if (empty) empty.style.display = total ? 'none' : '';
    if (q) countEl.textContent = '匹配 ' + total + ' 条';
    else if (state.domain !== 'all') countEl.textContent = '筛选 ' + total + ' 条';
    else countEl.textContent = total + ' 条';
  }

  function bindCopy() {
    for (const button of $$('.copy', main)) {
      button.addEventListener('click', async () => {
        const value = button.dataset.copy || '';
        const copied = await copyText(value);
        if (copied) {
          button.classList.add('done');
          showToast('已复制 ' + value);
          setTimeout(() => button.classList.remove('done'), 1100);
        } else {
          showToast('复制失败，请手动选择');
        }
      });
    }
    for (const button of $$('.example-copy', main)) {
      button.addEventListener('click', async () => {
        const value = button.dataset.copy || '';
        const copied = await copyText(value);
        if (copied) {
          button.classList.add('done');
          button.textContent = '已复制';
          showToast('已复制示例');
          setTimeout(() => { button.classList.remove('done'); button.textContent = '复制示例'; }, 1200);
        } else {
          showToast('复制失败，请手动选择');
        }
      });
    }
  }

  let spotlightBound = false;
  function bindSpotlight() {
    if (reducedMotion || !finePointer || spotlightBound) return;
    spotlightBound = true;
    let activeCard = null;
    let rafId = 0;
    let nextX = 0;
    let nextY = 0;
    main.addEventListener('pointermove', (event) => {
      const card = event.target.closest('.card');
      if (card !== activeCard) {
        if (activeCard) activeCard.removeAttribute('data-spot');
        activeCard = card;
        if (activeCard) activeCard.setAttribute('data-spot', 'on');
      }
      if (!activeCard) return;
      nextX = event.clientX;
      nextY = event.clientY;
      if (rafId) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = 0;
        if (!activeCard) return;
        const rect = activeCard.getBoundingClientRect();
        activeCard.style.setProperty('--mx', (nextX - rect.left) + 'px');
        activeCard.style.setProperty('--my', (nextY - rect.top) + 'px');
      });
    }, { passive: true });
    main.addEventListener('pointerleave', () => {
      if (activeCard) activeCard.removeAttribute('data-spot');
      activeCard = null;
    });
  }

  function bindModeSwitcher() {
    const switcher = $('#modeSwitcher');
    const flow = $('#heroFlow');
    const syntaxCode = $('#modeSyntaxCode');
    const syntaxCopy = $('#modeSyntaxCopy');
    const caption = $('#modeCaption');
    if (!switcher || !flow) return;
    for (const btn of $$('.mode-btn', switcher)) {
      btn.addEventListener('click', () => {
        const mode = btn.dataset.mode;
        const spec = MODES[mode];
        if (!spec) return;
        flow.setAttribute('data-active-mode', mode);
        for (const b of $$('.mode-btn', switcher)) {
          const active = b === btn;
          b.classList.toggle('active', active);
          b.setAttribute('aria-pressed', String(active));
        }
        if (syntaxCode) syntaxCode.textContent = '$ ' + spec.cmd;
        if (syntaxCopy) syntaxCopy.dataset.copy = spec.cmd;
        if (caption) caption.textContent = spec.caption;
      });
    }
    if (syntaxCopy) {
      syntaxCopy.addEventListener('click', async () => {
        const value = syntaxCopy.dataset.copy || '';
        const copied = await copyText(value);
        if (copied) {
          syntaxCopy.textContent = '已复制';
          showToast('已复制 ' + value);
          setTimeout(() => { syntaxCopy.textContent = '复制'; }, 1200);
        }
      });
    }
  }

  let toastTimer = 0;
  function showToast(text) {
    toast.textContent = text;
    toast.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => toast.classList.remove('show'), 1600);
  }

  function setFocus(index) {
    const cards = state.cards.filter((card) => card.style.display !== 'none');
    if (!cards.length) return;
    state.focusIndex = Math.max(0, Math.min(index, cards.length - 1));
    for (const card of state.cards) card.classList.remove('focus');
    const card = cards[state.focusIndex];
    card.classList.add('focus');
    card.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', block: 'center' });
  }

  function currentFocusCard() {
    const cards = state.cards.filter((card) => card.style.display !== 'none');
    return cards[state.focusIndex] || null;
  }

  function bindKeys() {
    document.addEventListener('keydown', (event) => {
      const typing = event.target && (event.target.tagName === 'INPUT' || event.target.tagName === 'TEXTAREA');
      if (event.key === '/' && !typing) { event.preventDefault(); searchInput.focus(); return; }
      if (event.key === 'Escape' && typing) {
        searchInput.value = ''; state.query = ''; searchBox.dataset.filled = '0'; renderSections(); applyFilter(); searchInput.blur(); return;
      }
      if (typing) return;
      if (event.key === 'j' || event.key === 'ArrowDown') { event.preventDefault(); setFocus(state.focusIndex + 1); }
      else if (event.key === 'k' || event.key === 'ArrowUp') { event.preventDefault(); setFocus(state.focusIndex - 1); }
      else if (event.key === 'Enter') {
        const card = currentFocusCard();
        if (card) { const button = $('.copy', card); if (button) button.click(); }
      } else if (event.key === 'g') { window.scrollTo({ top: 0, behavior: reducedMotion ? 'auto' : 'smooth' }); }
      else if (event.key === 't') { cycleTheme(); }
    });
  }

  function bindScroll() {
    const update = () => {
      const doc = document.documentElement;
      const max = doc.scrollHeight - window.innerHeight;
      progress.style.width = (max > 0 ? Math.min(100, (window.scrollY / max) * 100) : 0) + '%';
      $('#toTop').classList.toggle('show', window.scrollY > 600);
    };
    window.addEventListener('scroll', update, { passive: true });
    update();
    if (window.IntersectionObserver) {
      const observer = new IntersectionObserver((items) => {
        for (const item of items) {
          if (!item.isIntersecting) continue;
          const group = item.target.dataset.group;
          for (const link of $$('.side-link', sidebar)) link.classList.toggle('active', link.dataset.group === group);
        }
      }, { rootMargin: '-28% 0px -60% 0px', threshold: 0 });
      for (const section of $$('.group', main)) observer.observe(section);
    }
  }

  const themes = ['dark', 'light', 'auto'];
  function applyTheme(theme) {
    const root = document.documentElement;
    if (theme === 'auto') root.removeAttribute('data-theme');
    else root.setAttribute('data-theme', theme);
    const metaTheme = $('meta[name="theme-color"]');
    if (metaTheme) metaTheme.setAttribute('content', theme === 'light' ? '#eef3f7' : '#05080e');
    const icon = $('#themeIcon');
    if (icon) icon.innerHTML = theme === 'light'
      ? '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M19.1 4.9l-1.4 1.4M6.3 17.7l-1.4 1.4"/>'
      : theme === 'auto'
        ? '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/>'
        : '<path d="M20 14.5A8.5 8.5 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5Z"/>';
    const btn = $('#themeBtn');
    if (btn) btn.title = '切换主题（当前：' + (theme === 'dark' ? '深色 HUD' : theme === 'light' ? '日光 HUD' : '跟随系统') + '，快捷键 t）';
    localStorage.setItem('aih-manual-theme', theme);
  }
  function cycleTheme() {
    const now = localStorage.getItem('aih-manual-theme') || 'dark';
    const next = themes[(themes.indexOf(now) + 1) % themes.length];
    applyTheme(next);
    showToast('主题：' + (next === 'dark' ? '深色 HUD' : next === 'light' ? '日光 HUD' : '跟随系统'));
  }

  function init() {
    const metaModel = $('#meta-model');
    if (metaModel) metaModel.textContent = meta.model || '—';
    const metaServer = $('#meta-server');
    if (metaServer) metaServer.textContent = meta.server || '—';
    const metaBuilt = $('#meta-built');
    if (metaBuilt) metaBuilt.textContent = meta.generatedAt || '—';
    countEl.textContent = entries.length + ' 条';
    $('#stat-commands').textContent = entries.length;
    $('#stat-groups').textContent = groups.length;
    const providerCount = groups.filter((g) => g.startsWith('Provider · ')).length || (byGroup.get('Provider') || []).length || 16;
    const statProviders = $('#stat-providers');
    if (statProviders) statProviders.textContent = providerCount;
    $('#groupCount').textContent = groups.length + ' 组';
    renderDomainBar();
    renderSidebar();
    renderSections();
    applyFilter();
    bindModeSwitcher();

    let filterTimer = 0;
    searchInput.addEventListener('input', () => {
      state.query = searchInput.value;
      searchBox.dataset.filled = searchInput.value ? '1' : '0';
      clearTimeout(filterTimer);
      filterTimer = setTimeout(() => {
        renderSections();
        applyFilter();
      }, 90);
    });
    $('#clearSearch').addEventListener('click', () => {
      searchInput.value = ''; state.query = ''; searchBox.dataset.filled = '0'; renderSections(); applyFilter(); searchInput.focus();
    });
    $('#themeBtn').addEventListener('click', cycleTheme);
    $('#toTop').addEventListener('click', () => window.scrollTo({ top: 0, behavior: reducedMotion ? 'auto' : 'smooth' }));

    const savedTheme = localStorage.getItem('aih-manual-theme') || 'dark';
    applyTheme(savedTheme);
    bindKeys();
    bindScroll();
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
