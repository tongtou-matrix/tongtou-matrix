import { action, api, copy, el, icon, localize, notify } from './api.js';

export function renderModelsDrawer(container, ctx, focusProvider = '') {
  const models = ctx.models || [];
  const clis = models.filter(m => m.group === 'cli');
  const apis = models.filter(m => m.group === 'api' || m.group === 'local');

  const rescanBtn = action(['重新检测本机 CLI', 'Re-scan Local CLIs'], async () => {
    const res = await api('/models');
    ctx.updateModels(res.models || []);
    notify(['已刷新本机模型安装状态', 'Refreshed local CLI detection']);
    renderModelsDrawer(container, ctx, focusProvider);
  }, 'btn-ghost btn-sm', 'refresh');

  const cliSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', ['本机官方 CLI（直接复用现有订阅，免 API Key）', 'Official Local CLIs (Zero Extra Key)']),
      el('div', 'row-sm',
        el('span', 'badge-pill good', `${clis.filter(c => c.installed).length}/${clis.length}`),
        rescanBtn)));

  const cliGrid = el('div', 'stack-sm');
  for (const m of clis) {
    const badge = m.installed
      ? el('span', 'status-pill is-ready', el('span', 'dot'), ['已安装 · 直接可用', 'Installed · Ready'])
      : el('span', 'status-pill', el('span', 'dot'), ['未安装 · 可一键装', 'Not installed']);
    const card = el('div', 'model-card' + (focusProvider === m.name ? ' is-focused' : ''),
      el('div', 'row spread',
        el('div', 'row-sm', el('strong', '', m.label), el('span', 'vendor-tag', m.vendor)),
        badge));
    if (m.name === 'agy-claude') {
      card.append(el('p', 'muted xs no-margin', [
        '第 4 屏默认推荐：直接复用已安装的 AGY 自带内置 Claude 额度（Sonnet 5.5 / Opus 5.5），无需单独购买 Anthropic Claude 订阅。',
        'Default 4th Blade route: uses built-in Claude quota bundled inside your AGY CLI without a separate Claude subscription.'
      ]));
    } else if (m.name === 'claude') {
      card.append(el('p', 'muted xs no-margin', [
        '官方独立通道：调用用户自己单独订阅并登录的 Anthropic 官方 claude CLI（与 AGY 内置 Claude 额度完全独立）。',
        'Standalone official channel: uses your own Anthropic Claude Code CLI subscription (separate from AGY built-in Claude).'
      ]));
    }
    if (!m.installed && m.install_command) {
      const link = (m.install_url && m.install_url.startsWith('https://'))
        ? Object.assign(el('a', 'btn-ghost btn-sm ext-link', icon('external'), ['官方文档', 'Docs']), {
            href: m.install_url, target: '_blank', rel: 'noopener noreferrer'
          })
        : null;
      card.append(
        el('p', 'muted xs no-margin', [
          '在终端运行下方官方安装命令并完成登录，回来点右上角“重新检测本机 CLI”即可点亮：',
          'Run the official install command in your terminal, sign in, then click Re-scan above:'
        ]),
        el('div', 'install-row',
          el('code', 'mono-xs', m.install_command),
          el('div', 'row-sm', copy(m.install_command, ['复制安装命令', 'Copy install']), link)));
    }
    cliGrid.append(card);
  }
  cliSection.append(cliGrid);

  const apiSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', ['国内外主流 API 与本地 Ollama（10 家内置）', 'Global & Domestic APIs + Ollama (10 Built-in)']),
      el('span', 'badge-pill', `${apis.filter(a => a.ready).length}/${apis.length}`)),
    el('p', 'muted small no-margin', [
      '密钥仅保存在当前本地服务内存中（关闭即清空，绝不写入硬盘或 Git），也可通过终端环境变量预先配置。',
      'Keys live strictly in server RAM for this session only (never written to disk or git), or via scoped env vars.'
    ]));

  const apiGrid = el('div', 'stack-sm');
  for (const m of apis) {
    const isOllama = m.group === 'local';
    const card = el('div', 'model-card' + (focusProvider === m.name ? ' is-focused' : ''));
    const statusText = isOllama
      ? ['本地零 Key', 'Local · No Key']
      : (m.ready
        ? (m.key_source === 'session' ? ['会话密钥已启用', 'Session key active'] : ['环境变量已就绪', 'Env key active'])
        : ['未配置密钥', 'Key needed']);
    card.append(el('div', 'row spread',
      el('div', 'row-sm', el('strong', '', m.label), el('span', 'vendor-tag', m.host || m.vendor)),
      el('span', 'status-pill' + (m.ready ? ' is-ready' : ''), el('span', 'dot'), statusText)));

    if (!isOllama) {
      const keyInput = el('input', 'input-sm');
      keyInput.type = 'password';
      keyInput.autocomplete = 'off';
      localize(keyInput, 'placeholder', [
        m.ready ? '已配置（粘贴新密钥可替换）' : `粘贴 ${m.label} API Key…`,
        m.ready ? 'Configured (paste to replace)' : `Paste ${m.label} API key…`
      ]);
      const modelSel = el('select', 'select-sm', ...(m.model_choices || [m.default_model]).map(ch => {
        const opt = el('option', '', ch);
        opt.value = ch;
        if (ch === m.active_model) opt.selected = true;
        return opt;
      }));
      const saveBtn = action(['启用', 'Enable'], async () => {
        if (!keyInput.value.trim() && !m.ready) {
          keyInput.focus();
          notify(['请先粘贴 API Key', 'Please paste an API key first'], true);
          return;
        }
        const res = await api('/session/keys', {
          provider: m.name,
          api_key: keyInput.value.trim(),
          model: modelSel.value
        });
        ctx.updateModels(res.models);
        notify([`${m.label} 已就绪，可直接在任意席位选用`, `${m.label} is now ready in all seat pickers`]);
        renderModelsDrawer(container, ctx, '');
      }, 'btn-primary btn-sm', 'key');

      const controls = el('div', 'key-form', keyInput, modelSel, saveBtn);
      if (m.key_source === 'session') {
        controls.append(action(['清除', 'Clear'], async () => {
          const res = await api('/session/keys?provider=' + encodeURIComponent(m.name), undefined, { method: 'DELETE' });
          ctx.updateModels(res.models);
          notify([`已清除 ${m.label} 会话密钥`, `Cleared ${m.label} session key`]);
          renderModelsDrawer(container, ctx, '');
        }, 'btn-ghost btn-sm'));
      }
      card.append(controls, el('span', 'muted xs', `${m.api_key_env}`));
      if (focusProvider === m.name) {
        setTimeout(() => keyInput.focus(), 60);
      }
    } else {
      card.append(el('span', 'muted xs', ['确保本机已运行 ollama serve (127.0.0.1:11434)', 'Requires local ollama serve on 127.0.0.1:11434']));
    }
    apiGrid.append(card);
  }
  apiSection.append(apiGrid);

  container.replaceChildren(cliSection, apiSection);
}
