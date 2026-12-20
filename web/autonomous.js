(() => {
  const BTN_ID = 'autonomous-toggle-btn';
  const MODAL_ID = 'autonomous-confirm-modal';
  const TAB_WORKTREE_KEY = 'tongtou.tab_worktree';
  let reqSeq = 0;
  const state = {
    known: false,
    enabled: false,
    worktree: '',
    guardrails: {
      claude_key: '1',
      codex_key: 'y+Enter',
      max_restarts: 2,
      deny_summary: ['rm -rf', 'sudo', 'git push', 'git commit', 'trust folder', 'login/billing']
    },
    busy: false
  };

  const isZH = () => (document.documentElement.lang || '').toLowerCase().startsWith('zh');
  const t = (zh, en) => (isZH() ? zh : en);

  function readToken() {
    try {
      const saved = sessionStorage.getItem('tongtou.capability');
      if (/^[a-f0-9]{64}$/.test(saved || '')) return saved;
    } catch { /* ignore */ }
    const hashTok = new URLSearchParams(location.hash.slice(1)).get('token');
    return /^[a-f0-9]{64}$/.test(hashTok || '') ? hashTok : '';
  }

  async function authedJSON(url, body) {
    const tok = readToken();
    if (!tok) throw new Error('missing_token');
    const opts = { method: body !== undefined ? 'POST' : 'GET', credentials: 'same-origin', headers: { 'X-Tongtou-Token': tok } };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const resp = await fetch(url, opts);
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
    return data;
  }

  function readActiveTabWorktree() {
    const inp = document.querySelector('#worktree-input, [data-worktree-input]');
    if (inp && typeof inp.value === 'string' && inp.value.trim()) return inp.value.trim();
    try {
      const saved = sessionStorage.getItem(TAB_WORKTREE_KEY) || '';
      if (saved.trim()) return saved.trim();
    } catch { /* ignore */ }
    return '';
  }

  async function resolveWorktree() {
    const active = readActiveTabWorktree();
    try {
      const ws = await authedJSON('/api/v1/workspace' + (active ? '?worktree=' + encodeURIComponent(active) : ''));
      if (ws && typeof ws.path === 'string' && ws.path) return ws.path;
    } catch { /* fallback to active tab worktree */ }
    return active || state.worktree || '';
  }

  function renderButton() {
    const btn = document.getElementById(BTN_ID);
    if (!btn) return;
    btn.disabled = state.busy;
    btn.classList.toggle('is-on', state.known && state.enabled);
    btn.classList.toggle('is-unknown', !state.known);
    const dot = document.createElement('span');
    dot.className = 'auto-dot';
    dot.setAttribute('aria-hidden', 'true');
    if (!state.known) {
      btn.replaceChildren(dot, t('未知', 'Unknown'));
      btn.title = t('尚未连接到本地守望服务', 'Disconnected from local watchdog service');
      btn.setAttribute('aria-pressed', 'false');
      return;
    }
    if (state.enabled) {
      btn.replaceChildren(dot, t('自主: 开', 'Auto: On'));
      btn.title = t(`仅绑定当前目录（${state.worktree}）；点击立即撤回自主模式`, `Scoped to current worktree (${state.worktree}); click to revoke immediately`);
      btn.setAttribute('aria-pressed', 'true');
      return;
    }
    btn.replaceChildren(dot, t('自主: 关', 'Auto: Off'));
    btn.title = t(`当前为只读守望模式（${state.worktree || '当前工作区'}）；点击确认后开启受控自主模式`, `Read-only watching mode (${state.worktree || 'current worktree'}); click to opt in with guardrails`);
    btn.setAttribute('aria-pressed', 'false');
  }

  async function refreshState() {
    const seq = ++reqSeq;
    try {
      const wt = await resolveWorktree();
      if (seq !== reqSeq) return;
      const data = await authedJSON('/api/autonomous' + (wt ? '?worktree=' + encodeURIComponent(wt) : ''));
      if (seq !== reqSeq) return;
      state.known = true;
      state.enabled = Boolean(data.enabled);
      state.worktree = data.worktree || wt || '';
      if (data.guardrails) state.guardrails = data.guardrails;
    } catch {
      if (seq !== reqSeq) return;
      state.known = false;
      state.enabled = false;
    }
    renderButton();
  }

  const closeConfirmModal = () => {
    const existing = document.getElementById(MODAL_ID);
    if (existing) existing.remove();
  };

  async function submitToggle(enabled, confirmed) {
    const seq = ++reqSeq;
    state.busy = true;
    renderButton();
    try {
      const wt = await resolveWorktree();
      const data = await authedJSON('/api/autonomous', { worktree: wt, enabled, confirmed });
      if (seq !== reqSeq) return;
      state.known = true;
      state.enabled = Boolean(data.enabled);
      state.worktree = data.worktree || wt;
      if (data.guardrails) state.guardrails = data.guardrails;
    } catch {
      if (seq !== reqSeq) return;
      state.known = false;
    } finally {
      if (seq === reqSeq) {
        state.busy = false;
        renderButton();
      }
    }
  }

  async function openConfirmModal() {
    closeConfirmModal();
    const g = state.guardrails;
    const deny = (g.deny_summary || []).join(', ');
    const wt = (await resolveWorktree()) || state.worktree || t('当前工作区', 'current worktree');
    const backdrop = document.createElement('div');
    backdrop.id = MODAL_ID;
    backdrop.className = 'auto-modal-backdrop';
    backdrop.setAttribute('role', 'dialog');
    backdrop.setAttribute('aria-modal', 'true');

    const box = document.createElement('div');
    box.className = 'auto-modal';
    const title = document.createElement('h3');
    title.textContent = t('开启受控自主模式（仅限当前工作区）', 'Enable Guardrailed Autonomous Mode');

    const list = document.createElement('ul');
    list.className = 'auto-modal-list';
    const items = [
      t(`绑定范围：仅对当前工作区生效（${wt}）`, `Scope: bound strictly to current worktree (${wt})`),
      t(`放行策略：AGY / Grok 走工作区受控模式；本地只读与单测单次确认按对应 CLI 快捷键自动放行（Codex ${g.codex_key}、Claude ${g.claude_key}），严禁永久授权`,
        `Approval policy: AGY / Grok run workspace-scoped; safe local read/test single-prompts auto-approve per CLI (Codex ${g.codex_key}, Claude ${g.claude_key}), never "2"/always`),
      t(`硬拒绝黑名单：${deny}`, `Hard deny-list: ${deny}`),
      t(`崩溃自愈上限：最多重启 ${g.max_restarts} 次，超限转人工`, `Max crash restarts: ${g.max_restarts}, then escalate to human`)
    ];
    for (const line of items) {
      const li = document.createElement('li');
      li.textContent = line;
      list.appendChild(li);
    }

    const actions = document.createElement('div');
    actions.className = 'auto-modal-actions';
    const cancelBtn = document.createElement('button');
    cancelBtn.type = 'button';
    cancelBtn.className = 'pill-btn';
    cancelBtn.textContent = t('取消', 'Cancel');
    cancelBtn.onclick = closeConfirmModal;

    const okBtn = document.createElement('button');
    okBtn.type = 'button';
    okBtn.className = 'pill-btn auto-modal-confirm';
    okBtn.textContent = t('确认开启自主模式', 'Confirm & Enable');
    okBtn.onclick = async () => {
      closeConfirmModal();
      await submitToggle(true, true);
    };

    actions.append(cancelBtn, okBtn);
    box.append(title, list, actions);
    backdrop.appendChild(box);
    backdrop.addEventListener('click', (e) => { if (e.target === backdrop) closeConfirmModal(); });
    document.body.appendChild(backdrop);
  }

  function ensureButtonMounted() {
    const right = document.querySelector('#toolbar .toolbar-right');
    if (!right || document.getElementById(BTN_ID)) return;
    const btn = document.createElement('button');
    btn.id = BTN_ID;
    btn.type = 'button';
    btn.className = 'pill-btn auto-pill';
    btn.addEventListener('click', () => {
      if (state.busy) return;
      if (!state.known) return refreshState();
      if (state.enabled) submitToggle(false, false);
      else openConfirmModal();
    });
    right.prepend(btn);
    renderButton();
  }

  function boot() {
    ensureButtonMounted();
    const toolbar = document.getElementById('toolbar');
    if (toolbar) new MutationObserver(ensureButtonMounted).observe(toolbar, { childList: true, subtree: true });
    new MutationObserver(renderButton).observe(document.documentElement, { attributes: true, attributeFilter: ['lang'] });
    document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshState(); });
    window.addEventListener('tongtou:worktree-changed', () => refreshState());
    window.addEventListener('storage', (e) => { if (!e.key || e.key === TAB_WORKTREE_KEY) refreshState(); });
    setTimeout(refreshState, 120);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot, { once: true });
  else boot();
})();
