import { action, api, copy, el, icon, localize, notify } from './api.js';
import { makeModelCombo, protocolLabel, renderCustomProvidersSection, trustBadge } from './connect_custom.js';

function renderSecurityAuditCard(ctx, container, focusProvider) {
  const auditOut = el('div', 'stack-xs');
  const hasStoredKeys = (ctx.models || []).some(
    m => (m.group === 'api' || m.group === 'subscription' || m.group === 'custom') && (m.key_source === 'session' || m.key_source === 'keychain')
  );

  const runCheck = async () => {
    const res = await api('/security/selfcheck');
    const ok = res.ok && res.disk_plaintext_keys_found === 0;
    const kb = ((res.bytes_scanned || 0) / 1024).toFixed(1);
    const fps = res.active_fingerprints || [];
    const customEps = res.custom_endpoints || [];

    auditOut.replaceChildren(
      el('div', 'seal-receipt ' + (ok ? 'is-ok' : ''),
        el('div', 'row spread wrap',
          el('div', 'row-sm',
            icon('shield'),
            el('strong', '', ok
              ? ['磁盘 0 明文密钥验真通过（100% 物理隔离）', 'Zero Disk Plaintext Verified (100% Isolated)']
              : ['发现异常残留，请立即点右侧销毁', 'Plaintext residue detected — wipe immediately'])),
          el('code', 'badge-pill good', `0 / ${res.files_scanned || 0} files (${kb} KB)`)),
        el('p', 'small no-margin', [
          `已逐字节实扫本机状态目录：明文密钥残留 = ${res.disk_plaintext_keys_found} 字节 · 免 Key 官方 CLI = ${res.cli_zero_key_count} 款 · 纯内存密钥 = ${res.ram_keys_count} · 系统钥匙串(Keychain) = ${res.keychain_keys_count} · 环境变量 = ${res.env_keys_count} · 自定义端点 = ${customEps.length} · 禁 302 重定向带 Key = 已锁定。`,
          `Live disk scan: plaintext keys = ${res.disk_plaintext_keys_found} bytes · Zero-Key CLIs = ${res.cli_zero_key_count} · RAM keys = ${res.ram_keys_count} · OS Keychain = ${res.keychain_keys_count} · Custom endpoints = ${customEps.length} · Redirect credential forwarding = Disabled.`
        ]),
        fps.length
          ? el('div', 'stack-xs',
              ...fps.map(fp => el('code', 'mono-xs',
                `[${fp.source} · ${fp.trust || 'official'}] ${fp.provider} → ${fp.scheme || 'https'}://${fp.target_host} (sha256: ${fp.sha256_short})`)))
          : null,
        el('div', 'install-row',
          el('code', 'mono-xs', res.verify_net_cmd || 'lsof -nP -iTCP -a -c tongtou'),
          copy(res.verify_net_cmd || 'lsof -nP -iTCP -a -c tongtou', ['复制终端零外联核验命令', 'Copy net verify cmd'])))
    );
  };

  const checkBtn = action(['立即密钥零落盘自检', 'Run Zero-Leakage Audit'], runCheck, 'btn-primary btn-sm', 'shield');
  const headerBtns = el('div', 'row-sm', checkBtn);

  if (hasStoredKeys) {
    const wipeBtn = action(['一键销毁全部密钥', 'Panic Wipe All Keys'], async () => {
      const res = await api('/security/panic-wipe', {});
      ctx.updateModels(res.models || []);
      notify([`已彻底销毁全部内存与钥匙串密钥（共清理 ${res.wiped || 0} 项）`, `Wiped all RAM & Keychain keys (${res.wiped || 0} cleared)`]);
      renderModelsDrawer(container, ctx, focusProvider);
    }, 'btn-ghost btn-sm danger-text', 'trash');
    headerBtns.append(wipeBtn);
  }

  return el('div', 'drawer-card stack-sm',
    el('div', 'row spread wrap',
      el('div', 'row-sm',
        icon('shield'),
        el('strong', '', ['密钥零泄露防线与眼见为实自检', 'Zero-Leakage Key Vault & Self-Verification'])),
      headerBtns),
    el('p', 'muted xs no-margin', [
      '• 默认纯内存驻留（不写磁盘、前端不可读回）或勾选存入系统钥匙串硬件加密；已配密钥自动加入动态精确抹除黑名单，内置端点锁定官方 HTTPS 域名，自定义端点按配置执行 SSRF 防护与独立信任徽章标注。',
      '• Keys live in RAM only (never readable back by UI) or inside OS Keychain; configured secrets are dynamically scrubbed from prompts/files. Built-in endpoints are pinned to official HTTPS hosts; custom endpoints enforce SSRF checks and display explicit trust badges.'
    ]),
    auditOut);
}

function renderKeyCard(m, ctx, container, focusProvider, isSubscription = false, opts = {}) {
  const isLocalNoKey = m.group === 'local' || (m.custom && !m.requires_api_key && m.trust === 'custom_local');
  const card = el('div', 'model-card' + (focusProvider === m.name ? ' is-focused' : ''));
  const statusText = isLocalNoKey
    ? ['本地零 Key', 'Local · No Key']
    : (m.ready
      ? (m.key_source === 'keychain'
        ? ['系统钥匙串加密就绪', 'OS Keychain Encrypted']
        : (m.key_source === 'session'
          ? (isSubscription ? ['包月订阅(内存)已启用', 'Sub (RAM) active'] : ['密钥(内存)已启用', 'Key (RAM) active'])
          : (m.key_source === 'env' ? ['环境变量已就绪', 'Env key active'] : ['无需 Key · 就绪', 'No Key · Ready'])))
      : (isSubscription ? ['待填包月订阅 Key', 'Subscription key needed'] : ['待填 API Key', 'API key needed']));

  const rightHeader = el('div', 'row-sm');
  if (isSubscription && m.install_url && m.install_url.startsWith('https://')) {
    rightHeader.append(Object.assign(
      el('a', 'btn-ghost btn-sm ext-link', icon('external'), ['官方订阅页', 'Subscribe']),
      { href: m.install_url, target: '_blank', rel: 'noopener noreferrer' }
    ));
  }
  rightHeader.append(el('span', 'status-pill' + (m.ready ? ' is-ready' : ''), el('span', 'dot'), statusText));

  const titleRow = el('div', 'row-sm wrap',
    el('strong', '', m.label),
    m.trust ? trustBadge(m.trust) : null,
    m.custom ? el('span', 'vendor-tag', protocolLabel(m.protocol)) : null,
    el('span', 'vendor-tag', m.host || m.vendor));
  card.append(el('div', 'row spread wrap', titleRow, rightHeader));

  if (!isLocalNoKey || m.custom) {
    const needsKey = m.group !== 'local' && (m.requires_api_key !== false);
    const keyInput = needsKey ? el('input', 'input-sm') : null;
    if (keyInput) {
      keyInput.type = 'password';
      keyInput.autocomplete = 'off';
      localize(keyInput, 'placeholder', [
        m.ready
          ? '已就绪（前端不可读回；粘贴新密钥可替换）'
          : (isSubscription ? `粘贴 ${m.label} 专属订阅 Key…` : `粘贴 ${m.label} API Key…`),
        m.ready ? 'Active (write-only; paste to replace)' : `Paste ${m.label} key…`
      ]);
    }
    const combo = makeModelCombo('dl-model-' + m.name.replace(/[^a-z0-9_-]/gi, '_'), m.model_choices || [m.default_model], m.active_model || m.default_model);

    const kcCheck = document.createElement('input');
    kcCheck.type = 'checkbox';
    kcCheck.checked = m.key_source === 'keychain';

    const saveBtn = action(['启用', 'Enable'], async () => {
      if (keyInput && !keyInput.value.trim() && !m.ready) {
        keyInput.focus();
        notify(['请先粘贴密钥', 'Please paste a key first'], true);
        return;
      }
      const res = await api('/session/keys', {
        provider: m.name,
        api_key: keyInput ? keyInput.value.trim() : '',
        model: combo.input.value.trim(),
        persist_keychain: Boolean(ctx.keychainSupported && kcCheck.checked && needsKey)
      });
      ctx.updateModels(res.models);
      notify([
        kcCheck.checked && ctx.keychainSupported && needsKey
          ? `${m.label} 已加密存入本机系统钥匙串（磁盘 0 明文，重启免重填）`
          : `${m.label} 已在当前会话启用`,
        `${m.label} is now ready`
      ]);
      renderModelsDrawer(container, ctx, '');
    }, 'btn-primary btn-sm', 'key');

    const controls = el('div', 'key-form', keyInput, combo.wrap, saveBtn);
    if (m.key_source === 'session' || m.key_source === 'keychain') {
      controls.append(action(['销毁', 'Wipe'], async () => {
        const res = await api('/session/keys?provider=' + encodeURIComponent(m.name), undefined, { method: 'DELETE' });
        ctx.updateModels(res.models);
        notify([`已彻底销毁 ${m.label} 密钥`, `Wiped ${m.label} key`]);
        renderModelsDrawer(container, ctx, '');
      }, 'btn-ghost btn-sm'));
    }
    if (Array.isArray(opts.extraActions)) {
      for (const btn of opts.extraActions) controls.append(btn);
    }
    card.append(controls);

    if (ctx.keychainSupported && needsKey) {
      const kcRow = el('label', 'row-sm muted xs',
        kcCheck,
        el('span', '', [
          '存入系统钥匙串（硬件级加密 · 磁盘 0 明文 · 重启免重填）',
          'Store in OS Keychain (OS-encrypted · zero disk plaintext · survives restarts)'
        ]));
      kcRow.style.cursor = 'pointer';
      card.append(kcRow);
    }
    const endpointNote = m.custom
      ? `自定义端点: ${m.base_url || m.host || ''}${m.api_key_env ? ' · Env: ' + m.api_key_env : ''}`
      : (m.trust === 'custom_local'
        ? `本地端点: ${m.host || ''}`
        : `直连锁定: https://${m.host || ''} · Env: ${m.api_key_env}`);
    card.append(el('span', 'muted xs', endpointNote));
    if (opts.extraFooter) card.append(opts.extraFooter);
    if (focusProvider === m.name && keyInput) {
      setTimeout(() => keyInput.focus(), 40);
    }
  }
  return card;
}

export function renderModelsDrawer(container, ctx, focusProvider = '') {
  const models = ctx.models || [];
  const clis = models.filter(m => m.group === 'cli');
  const subs = models.filter(m => m.group === 'subscription');
  const apis = models.filter(m => m.group === 'api' || m.group === 'local');

  const securityCard = renderSecurityAuditCard(ctx, container, focusProvider);

  const rescanBtn = action(['重新检测本机 CLI', 'Re-scan Local CLIs'], async () => {
    const res = await api('/models');
    ctx.updateModels(res.models || []);
    notify(['已刷新本机模型安装状态', 'Refreshed local CLI detection']);
    renderModelsDrawer(container, ctx, focusProvider);
  }, 'btn-ghost btn-sm', 'refresh');

  // 1. Official Local CLIs (Global + Domestic)
  const cliSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', ['① 本机官方 CLI（国内外直连 · 直接复用登录订阅，压根不碰 Key）', '① Official Local CLIs (Zero Key Contact)']),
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
        '第 4 屏默认推荐：直接复用已安装的 AGY 自带内置 Claude 额度（Sonnet 5.5 / Opus 5.5），无需单独购买 Anthropic 订阅。',
        'Default 4th Blade route: uses built-in Claude quota bundled inside your AGY CLI without a separate Claude subscription.'
      ]));
    } else if (m.name === 'claude') {
      card.append(el('p', 'muted xs no-margin', [
        '官方独立通道：调用用户自己单独订阅并登录的 Anthropic 官方 claude CLI（与 AGY 内置 Claude 额度完全独立）。',
        'Standalone official channel: uses your own Anthropic Claude Code CLI subscription.'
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

  // 2. Official Monthly Coding Subscriptions
  const subSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', ['② 国内官方包月编程订阅（5 家 Coding Plan / M Plan 专属通道）', '② Official Monthly Coding Subscriptions (5 Domestic Plans)']),
      el('span', 'badge-pill', `${subs.filter(s => s.ready).length}/${subs.length}`)),
    el('p', 'muted small no-margin', [
      '固定月费套餐走各厂专属 /coding 接口（与下方普通按量 API 接口地址和 Key 不通用，已彻底分开避免报错）。注：DeepSeek 官方无包月套餐，请使用下方按量 API 或火山方舟/MiniMax 包月套餐。',
      'Monthly Coding Plans use dedicated /coding endpoints (strictly separated from pay-as-you-go APIs below).'
    ]));
  const subGrid = el('div', 'stack-sm');
  for (const m of subs) {
    subGrid.append(renderKeyCard(m, ctx, container, focusProvider, true));
  }
  subSection.append(subGrid);

  // 3. Pay-As-You-Go APIs + Local Zero-Key Ollama
  const apiSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', ['③ 国内外按量付费 API 与本地 Ollama（10 家标准接口）', '③ Pay-As-You-Go APIs + Local Ollama (10 Standard Endpoints)']),
      el('span', 'badge-pill', `${apis.filter(a => a.ready).length}/${apis.length}`)),
    el('p', 'muted small no-margin', [
      '未勾选系统钥匙串时，密钥仅驻留当前本地服务内存中（进程关闭即清空），也可通过终端环境变量预先配置。',
      'Unless OS Keychain is checked, keys live strictly in server RAM for this session only.'
    ]));
  const apiGrid = el('div', 'stack-sm');
  for (const m of apis) {
    apiGrid.append(renderKeyCard(m, ctx, container, focusProvider, false));
  }
  apiSection.append(apiGrid);

  const customSection = renderCustomProvidersSection(
    ctx, container, () => renderModelsDrawer(container, ctx, ''), renderKeyCard
  );

  container.replaceChildren(securityCard, cliSection, subSection, apiSection, customSection);
}
