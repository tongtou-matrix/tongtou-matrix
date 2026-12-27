(() => {
  'use strict';

  const fallbackLabel = () => (document.documentElement.lang === 'zh-CN' ? '思考/执行中' : 'Thinking / running');
  const clip = s => (s.length > 96 ? s.slice(0, 95) + '…' : s);

  const extractStepText = stream => {
    const active = stream.querySelector('article.msg-assistant .md-body.is-streaming')?.closest('article.msg-assistant')
      || (stream.lastElementChild?.classList?.contains('msg-assistant') ? stream.lastElementChild : null);
    const trace = active?.querySelector('.terminal-trace');
    if (!trace || trace.hidden) return fallbackLabel();
    const rows = trace.querySelectorAll('.trace-row');
    if (rows.length) {
      const row = rows[rows.length - 1];
      const q = sel => row.querySelector(sel)?.textContent?.trim() || '';
      const txt = q('.trace-verb')
        ? (q('.trace-verb') + (row.querySelector('.trace-rest')?.textContent || '')).trim()
        : q('.trace-mesh-text') ? '⇄ ' + q('.trace-mesh-text')
        : q('.trace-mesh-ok-text') ? '✓ ' + q('.trace-mesh-ok-text')
        : q('.trace-mesh-warn-text') ? '⚠ ' + q('.trace-mesh-warn-text')
        : q('.trace-thought-text') || (row.textContent || '').replace(/^[●○]\s*/, '').trim();
      if (txt) return clip(txt);
    }
    const sums = trace.querySelectorAll('summary.thought-inline-sum');
    const lastSum = sums.length ? (sums[sums.length - 1].textContent || '').trim() : '';
    return lastSum ? clip(lastSum) : fallbackLabel();
  };

  const bindPane = pane => {
    if (!pane || pane.dataset.activityBound === '1') return;
    const stopBtn = pane.querySelector('.btn-stop-seat');
    const stream = pane.querySelector('.pane-stream');
    const inputRow = pane.querySelector('.pane-input-row');
    if (!stopBtn || !stream || !inputRow?.parentNode) return;
    pane.dataset.activityBound = '1';

    const strip = document.createElement('div');
    strip.className = 'pane-activity-strip';
    strip.hidden = true;
    const dot = Object.assign(document.createElement('span'), { className: 'pane-activity-dot', textContent: '●' });
    const textEl = Object.assign(document.createElement('span'), { className: 'pane-activity-text' });
    const elapsedEl = Object.assign(document.createElement('span'), { className: 'pane-activity-elapsed' });
    strip.append(dot, textEl, elapsedEl);
    inputRow.parentNode.insertBefore(strip, inputRow);

    let startedAt = 0;
    let timer = 0;
    const render = () => {
      if (stopBtn.hidden) return;
      textEl.textContent = extractStepText(stream);
      elapsedEl.textContent = `· ${Math.max(0, Math.floor((Date.now() - startedAt) / 1000))}s`;
    };
    const sync = () => {
      const running = !stopBtn.hidden;
      if (running && !timer) {
        startedAt = Date.now();
        strip.hidden = false;
        render();
        timer = window.setInterval(render, 1000);
      } else if (!running && (timer || !strip.hidden)) {
        if (timer) { clearInterval(timer); timer = 0; }
        startedAt = 0;
        strip.hidden = true;
      }
    };

    new MutationObserver(sync).observe(stopBtn, { attributes: true, attributeFilter: ['hidden'] });
    new MutationObserver(() => { if (!stopBtn.hidden) render(); }).observe(stream, { childList: true, subtree: true, characterData: true });
    sync();
  };

  const scan = () => document.querySelectorAll('section.pane, .pane-card').forEach(bindPane);
  const init = () => {
    scan();
    const root = document.getElementById('workbench') || document.body;
    if (root) new MutationObserver(scan).observe(root, { childList: true, subtree: true });
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init, { once: true });
  else init();
})();

export {};
