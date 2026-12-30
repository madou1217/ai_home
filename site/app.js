'use strict';

(function () {
  const reducedMotion = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  const finePointer = window.matchMedia && window.matchMedia('(hover: hover) and (pointer: fine)').matches;

  // 1. Dark / Daylight HUD 主题切换（首页与全部指南页共享）
  const themeBtn = document.querySelector('[data-theme-toggle]');
  const syncThemeUI = (theme) => {
    document.documentElement.setAttribute('data-theme', theme);
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute('content', theme === 'light' ? '#eef3f7' : '#05080e');
    const label = themeBtn && themeBtn.querySelector('[data-theme-label]');
    if (label) label.textContent = theme === 'light' ? '深色' : '日光';
    if (themeBtn) themeBtn.setAttribute('aria-pressed', String(theme === 'light'));
  };
  if (themeBtn) {
    let current = 'dark';
    try { current = localStorage.getItem('aih-site-theme') === 'light' ? 'light' : 'dark'; } catch (_) {}
    syncThemeUI(current);
    themeBtn.addEventListener('click', () => {
      current = document.documentElement.getAttribute('data-theme') === 'light' ? 'dark' : 'light';
      try { localStorage.setItem('aih-site-theme', current); } catch (_) {}
      syncThemeUI(current);
    });
  }

  // 2. Hero CLI Adaptive HUD 终端预览（Liquid 滑块 Tab 切换）
  const showcase = document.querySelector('[data-cli-showcase]');
  if (showcase) {
    const tabWrap = showcase.querySelector('[data-cli-tabs]');
    const thumb = showcase.querySelector('[data-cli-thumb]');
    const tabs = Array.from(showcase.querySelectorAll('[data-cli-tab]'));
    const panels = Array.from(showcase.querySelectorAll('[data-cli-panel]'));
    const copyBtn = showcase.querySelector('[data-cli-copy]');
    const cmds = {
      usage: 'aih usage',
      doctor: 'aih doctor',
      ss: 'aih ss',
      help: 'aih --help'
    };
    const moveThumb = (activeTab) => {
      if (!thumb || !tabWrap || !activeTab) return;
      const wrapRect = tabWrap.getBoundingClientRect();
      const tabRect = activeTab.getBoundingClientRect();
      const x = tabRect.left - wrapRect.left + tabWrap.scrollLeft;
      thumb.style.width = tabRect.width + 'px';
      thumb.style.transform = 'translateX(' + x + 'px)';
    };
    const activateTab = (name) => {
      let activeBtn = null;
      tabs.forEach((btn) => {
        const hit = btn.dataset.cliTab === name;
        btn.classList.toggle('active', hit);
        btn.setAttribute('aria-selected', String(hit));
        if (hit) activeBtn = btn;
      });
      panels.forEach((panel) => {
        const hit = panel.dataset.cliPanel === name;
        panel.classList.toggle('active', hit);
        panel.hidden = !hit;
      });
      if (copyBtn && cmds[name]) copyBtn.dataset.copy = cmds[name];
      moveThumb(activeBtn);
    };
    tabs.forEach((btn) => {
      btn.addEventListener('click', () => activateTab(btn.dataset.cliTab));
    });
    const initial = tabs.find((b) => b.classList.contains('active')) || tabs[0];
    if (initial) {
      window.requestAnimationFrame(() => moveThumb(initial));
      window.addEventListener('resize', () => {
        const cur = tabs.find((b) => b.classList.contains('active'));
        if (cur) moveThumb(cur);
      });
    }
  }

  // 3. 光标跟踪光纤棱镜边缘环（OpenBot prism rim）
  if (!reducedMotion && finePointer) {
    const cards = Array.from(document.querySelectorAll('[data-prism-card]'));
    cards.forEach((card) => {
      let rafId = 0;
      let px = 0;
      let py = 0;
      card.addEventListener('pointerenter', () => card.setAttribute('data-spot', 'on'), { passive: true });
      card.addEventListener('pointerleave', () => card.removeAttribute('data-spot'), { passive: true });
      card.addEventListener('pointermove', (event) => {
        px = event.clientX;
        py = event.clientY;
        if (rafId) return;
        rafId = window.requestAnimationFrame(() => {
          rafId = 0;
          const rect = card.getBoundingClientRect();
          card.style.setProperty('--mx', (px - rect.left) + 'px');
          card.style.setProperty('--my', (py - rect.top) + 'px');
        });
      }, { passive: true });
    });
  }

  // 4. 交互式业务流程工作台
  const player = document.querySelector('[data-flow-player]');
  if (player && window.AIH_FLOWS) {
    const flows = window.AIH_FLOWS;
    const select = player.querySelector('[data-flow-scenario]');
    const track = player.querySelector('[data-flow-track]');
    const status = player.querySelector('[data-flow-status]');
    const play = player.querySelector('[data-flow-play]');
    const next = player.querySelector('[data-flow-next]');
    const reset = player.querySelector('[data-flow-reset]');
    const motion = window.matchMedia('(prefers-reduced-motion: reduce)');
    let flowId = 'gateway';
    let scenarioId = 'pool';
    let index = 0;
    let timer = null;
    const scenario = () => flows[flowId].scenarios[scenarioId];
    const stop = () => {
      if (timer !== null) window.clearTimeout(timer);
      timer = null;
      player.dataset.playing = 'false';
    };
    const render = () => {
      const current = scenario();
      const item = current.steps[index];
      const last = index === current.steps.length - 1;
      const playing = timer !== null;
      player.querySelector('[data-flow-title]').textContent = flows[flowId].title;
      player.querySelector('[data-flow-intro]').textContent = flows[flowId].intro;
      player.querySelector('[data-flow-number]').textContent = String(index + 1).padStart(2, '0');
      player.querySelector('[data-flow-phase]').textContent =
        `步骤 ${index + 1} / ${current.steps.length} · ${current.label}`;
      player.querySelector('[data-step-title]').textContent = item.title;
      player.querySelector('[data-step-body]').textContent = item.body;
      player.querySelector('[data-step-check]').textContent = item.check;
      player.querySelector('.flow-detail').dataset.tone = item.tone;
      track.replaceChildren(
        ...current.steps.map((entry, stepIndex) => {
          const li = document.createElement('li');
          li.dataset.state =
            stepIndex < index ? 'done' : stepIndex === index ? entry.tone : 'waiting';
          const button = document.createElement('button');
          button.type = 'button';
          button.className = 'step-button';
          button.textContent = entry.title;
          button.setAttribute('aria-label', `查看步骤 ${stepIndex + 1}：${entry.title}`);
          if (stepIndex === index) button.setAttribute('aria-current', 'step');
          button.addEventListener('click', () => {
            stop();
            index = stepIndex;
            render();
            track.children[stepIndex]?.querySelector('button')?.focus({ preventScroll: true });
          });
          li.append(button);
          return li;
        })
      );
      player
        .querySelectorAll('[data-flow]')
        .forEach((button) =>
          button.setAttribute('aria-pressed', String(button.dataset.flow === flowId))
        );
      play.disabled = false;
      play.textContent = motion.matches
        ? last
          ? '从头查看'
          : '逐步查看'
        : playing
          ? '暂停'
          : last
            ? '重新播放'
            : index === 0
              ? '播放流程'
              : '继续播放';
      next.disabled = last;
      reset.disabled = index === 0 && !playing;
      status.textContent = last
        ? current.result
        : `${playing ? '正在播放' : '待操作'} · 步骤 ${index + 1} / ${current.steps.length}。可点击步骤、单步查看或切换场景。`;
      player.querySelector('[data-motion-note]').textContent = motion.matches
        ? '已遵循系统“减少动画”偏好：不定时自动推进，使用按钮逐步查看。'
        : '';
      player.dataset.playing = String(playing);
    };
    const schedule = () => {
      timer = window.setTimeout(() => {
        timer = null;
        index += 1;
        if (index < scenario().steps.length - 1) schedule();
        render();
      }, 2600);
      player.dataset.playing = 'true';
    };
    const choose = (id) => {
      stop();
      flowId = id;
      scenarioId = Object.keys(flows[id].scenarios)[0];
      index = 0;
      select.replaceChildren(
        ...Object.entries(flows[id].scenarios).map(([key, value]) => {
          const option = document.createElement('option');
          option.value = key;
          option.textContent = value.label;
          return option;
        })
      );
      select.value = scenarioId;
      render();
    };
    player
      .querySelectorAll('[data-flow]')
      .forEach((button) => button.addEventListener('click', () => choose(button.dataset.flow)));
    select.addEventListener('change', () => {
      stop();
      scenarioId = select.value;
      index = 0;
      render();
    });
    play.addEventListener('click', () => {
      if (timer !== null) {
        stop();
        render();
        return;
      }
      const atEnd = index === scenario().steps.length - 1;
      if (atEnd) index = 0;
      if (motion.matches) {
        if (!atEnd) index = Math.min(index + 1, scenario().steps.length - 1);
        render();
        return;
      }
      schedule();
      render();
    });
    next.addEventListener('click', () => {
      stop();
      index = Math.min(index + 1, scenario().steps.length - 1);
      render();
    });
    reset.addEventListener('click', () => {
      stop();
      index = 0;
      render();
    });
    document.addEventListener('visibilitychange', () => {
      if (document.hidden && timer !== null) {
        stop();
        render();
      }
    });
    motion.addEventListener('change', () => {
      stop();
      render();
    });
    choose(flowId);
  }

  // 5. 通用复制按钮（支持 clipboard API + execCommand 降级）
  const copyText = async (text) => {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (_) {}
    try {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      const ok = document.execCommand('copy');
      ta.remove();
      return ok;
    } catch (_) {
      return false;
    }
  };

  document.querySelectorAll('[data-copy]').forEach((button) => {
    button.disabled = false;
    button.addEventListener('click', async () => {
      const ok = await copyText(button.dataset.copy || '');
      const prev = button.textContent;
      button.textContent = ok ? '已复制' : '请手动选择';
      window.setTimeout(() => { button.textContent = prev && prev !== '已复制' && prev !== '请手动选择' ? prev : '复制'; }, 1600);
    });
  });

  // 6. 指南页代码块一键复制按钮
  document.querySelectorAll('.guide-content pre').forEach((pre) => {
    const code = pre.querySelector('code');
    if (!code) return;
    const wrap = document.createElement('div');
    wrap.className = 'guide-pre-wrap';
    pre.parentNode.insertBefore(wrap, pre);
    wrap.appendChild(pre);
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'guide-copy-btn';
    btn.textContent = '复制';
    btn.addEventListener('click', async () => {
      const ok = await copyText(code.textContent || '');
      btn.textContent = ok ? '已复制' : '失败';
      window.setTimeout(() => { btn.textContent = '复制'; }, 1500);
    });
    wrap.appendChild(btn);
  });
})();
