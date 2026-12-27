(async () => {
  const { api, notify, t } = await import('./api.js');
  const BTN_ID = 'autonomous-toggle-btn';
  const MODAL_ID = 'autonomous-confirm-modal';
  const TAB_WORKTREE_KEY = 'tongtou.tab_worktree_id';
  let reqSeq = 0;
  let busy = false;
  let status;
  let bannerDismissed = false;
  const banner = document.createElement('div');
  const bannerText = document.createElement('span');
  const bannerClose = document.createElement('button');

  const scope = () => t(
    '屏幕文本绝不自动批准写盘/命令，仅限观察、告警与自有空壳进程有限重启（最多 2 次）。',
    'Screen text never authorizes writes or commands. Only monitoring, alerts and up to two restarts of our own idle shell are allowed.'
  );

  function readActiveTabWorktree() {
    /** @type {HTMLInputElement | null} */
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
      const ws = await api('/workspace' + (active ? '?path_id=' + encodeURIComponent(active) : ''));
      if (ws && typeof ws.path_id === 'string' && ws.path_id) return ws.path_id;
    } catch { /* fallback to active tab worktree */ }
    return active;
  }

  function renderButton() {
    const showBanner = !bannerDismissed && Boolean(status?.legacy_downgraded || status?.migration_notice);
    banner.hidden = !showBanner;
    bannerText.textContent = !showBanner ? '' : t(
      '升级至 v0.8.0 后已自动关闭旧版自动审批；屏幕提示均需手动确认（如需自有空壳进程有限重启，请重新确认开启）。',
      'Upgraded to v0.8.0: legacy screen-text approvals are off and manual-only. Re-confirm to opt into bounded own-shell restarts.'
    );
    bannerClose.setAttribute('aria-label', t('关闭提示', 'Dismiss notice'));

    const btn = /** @type {HTMLButtonElement | null} */ (document.getElementById(BTN_ID));
    if (!btn) return;
    const enabled = Boolean(status?.enabled && !status.privileged_disabled);
    btn.disabled = busy || Boolean(status?.privileged_disabled_env);
    btn.classList.toggle('is-on', enabled);
    btn.classList.toggle('is-unknown', !status);
    btn.setAttribute('aria-pressed', String(enabled));
    const dot = document.createElement('span');
    dot.className = 'auto-dot';
    dot.setAttribute('aria-hidden', 'true');
    if (!status) {
      btn.replaceChildren(dot, t('未知', 'Unknown'));
      btn.title = t('点击刷新守望状态', 'Click to refresh watchdog status');
      return;
    }
    const label = status.privileged_disabled
      ? t('特权已停', 'Privileges Off')
      : enabled ? t('自主: 开', 'Auto: On') : t('自主: 关', 'Auto: Off');
    btn.replaceChildren(dot, label);
    const action = status.privileged_disabled_env
      ? t('环境变量已禁用全部特权', 'Privileges disabled by environment')
      : enabled ? t('点击撤回有限重启权限', 'Click to revoke bounded restarts')
                : t('点击确认开启有限重启', 'Click to opt into bounded restarts');
    btn.title = `${action} (${status.worktree})\n${scope()}`;
  }

  async function refreshState() {
    if (busy) return; // Each write refreshes the active tab when done.
    const seq = ++reqSeq;
    try {
      const wt = await resolveWorktree();
      if (seq !== reqSeq) return;
      const data = await api('/autonomous' + (wt ? '?worktree=' + encodeURIComponent(wt) : ''));
      if (seq !== reqSeq) return;
      status = data;
    } catch {
      if (seq !== reqSeq) return;
      status = undefined;
    }
    renderButton();
  }

  const closeConfirmModal = () => {
    const existing = document.getElementById(MODAL_ID);
    if (existing) existing.remove();
  };

  async function updatePrivileges(change) {
    if (busy) return;
    closeConfirmModal();
    const seq = ++reqSeq;
    busy = true;
    renderButton();
    try {
      if (change) {
        const data = await api('/autonomous', change);
        if (seq === reqSeq) status = data;
      } else {
        notify(['正在关闭所有工作区的特权…', 'Disabling privileges for all worktrees…']);
        // POST /api/v1/autonomous/kill-all is global, independent of the active tab.
        const data = await api('/autonomous/kill-all', {});
        if (!data.privileged_disabled || data.enabled) throw Error('kill_all_unconfirmed');
        if (status) status = { ...status, enabled: false, privileged_disabled: true };
        notify(['已关闭所有工作区的全部特权。', 'All privileges disabled for every worktree.']);
      }
    } catch {
      status = undefined;
      notify(change ? ['更改特权失败。', 'Failed to change privileges.']
                    : ['未能确认全部特权已关闭，请重试。', 'Could not confirm shutdown. Retry.'], true);
    } finally {
      busy = false;
      renderButton();
      await refreshState();
    }
  }

  function openConfirmModal() {
    closeConfirmModal();
    const wt = status.worktree;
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
      t(`仅对当前工作区生效（${wt}）`, `Current worktree only (${wt})`),
      scope(),
      t('如已关闭全部特权，确认开启将解除全局停用。其他工作区仍保持关闭。',
        'Confirming lifts the global stop. Other worktrees disabled by the stop remain off.')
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

    const killBtn = document.createElement('button');
    killBtn.type = 'button';
    killBtn.id = 'autonomous-kill-all';
    killBtn.className = 'pill-btn proc-stop';
    killBtn.disabled = busy;
    killBtn.textContent = t('一键关闭全部特权', 'Disable All Privileges');
    killBtn.onclick = () => updatePrivileges();

    const okBtn = document.createElement('button');
    okBtn.type = 'button';
    okBtn.className = 'pill-btn auto-modal-confirm';
    okBtn.textContent = t('确认开启自主模式', 'Confirm & Enable');
    okBtn.onclick = () => updatePrivileges({ worktree: wt, enabled: true, confirmed: true });

    actions.append(killBtn, cancelBtn, okBtn);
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
      if (busy) return;
      if (!status?.worktree) return refreshState();
      if (status.enabled) updatePrivileges({ worktree: status.worktree, enabled: false, confirmed: false });
      else openConfirmModal();
    });
    right.prepend(btn);
    renderButton();
  }

  function boot() {
    banner.className = 'brief-callout auto-migration-banner';
    banner.setAttribute('role', 'status');
    banner.hidden = true;
    bannerClose.type = 'button';
    bannerClose.className = 'icon-btn';
    bannerClose.textContent = '×';
    bannerClose.onclick = () => { bannerDismissed = true; banner.hidden = true; };
    banner.replaceChildren(bannerText, bannerClose);
    document.getElementById('toolbar')?.after(banner);
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && document.getElementById(MODAL_ID)) closeConfirmModal();
    });
    ensureButtonMounted();
    const toolbar = document.getElementById('toolbar');
    if (toolbar) new MutationObserver(ensureButtonMounted).observe(toolbar, { childList: true, subtree: true });
    new MutationObserver(renderButton).observe(document.documentElement, { attributes: true, attributeFilter: ['lang'] });
    document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshState(); });
    function worktreeChanged() {
      ++reqSeq;
      bannerDismissed = false;
      closeConfirmModal();
      status = undefined;
      renderButton();
      refreshState();
    }
    window.addEventListener('tongtou:worktree-changed', worktreeChanged);
    window.addEventListener('storage', e => { if (!e.key || e.key === TAB_WORKTREE_KEY) worktreeChanged(); });
    setTimeout(refreshState, 120);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot, { once: true });
  else boot();
})();

export {};
