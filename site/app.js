'use strict';

(function () {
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
    let flowId = 'desktop';
    let scenarioId = 'success';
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

  document.querySelectorAll('[data-copy]').forEach((button) => {
    button.disabled = !navigator.clipboard || !window.isSecureContext;
    if (button.disabled) button.textContent = '可手动选择';
    button.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(button.dataset.copy);
        button.textContent = '已复制';
        window.setTimeout(() => {
          button.textContent = '复制';
        }, 2000);
      } catch {
        button.textContent = '请手动选择';
      }
    });
  });
})();
