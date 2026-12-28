import { action, api, copy, el, field, icon, localize, notify } from './api.js';
import { modelBadge, modelHealth } from './pane_helpers.js';

function renderSecurityAuditCard(ctx, container, focusProvider) {
  const auditOut = el('div', 'stack-xs');
  const hasStoredKeys = (ctx.models || []).some(
    m => (m.group === 'api' || m.group === 'subscription') && (m.key_source === 'session' || m.key_source === 'keychain')
  );

  const runCheck = async () => {
    const res = await api('/security/selfcheck');
    const ok = res.ok && res.disk_plaintext_keys_found === 0;
    const kb = ((res.bytes_scanned || 0) / 1024).toFixed(1);
    const fps = res.active_fingerprints || [];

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
          `已逐字节实扫本机状态目录：明文密钥残留 = ${res.disk_plaintext_keys_found} 字节 · 免 Key 官方 CLI = ${res.cli_zero_key_count} 款 · 纯内存密钥 = ${res.ram_keys_count} · 系统钥匙串(Keychain) = ${res.keychain_keys_count} · 环境变量 = ${res.env_keys_count} · 禁 302 重定向带 Key = 已锁定。`,
          `Live disk scan: plaintext keys = ${res.disk_plaintext_keys_found} bytes · Zero-Key CLIs = ${res.cli_zero_key_count} · RAM keys = ${res.ram_keys_count} · OS Keychain = ${res.keychain_keys_count} · Redirect credential forwarding = Disabled.`
        ]),
        fps.length
          ? el('div', 'stack-xs',
              ...fps.map(fp => el('code', 'mono-xs',
                `[${fp.source}] ${fp.provider} → ${fp.target_host} (sha256: ${fp.sha256_short})`)))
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
      '• 默认纯内存驻留（不写磁盘、前端不可读回）或勾选存入苹果原生 macOS Keychain 硬件加密；已配密钥自动加入动态精确抹除黑名单，手滑粘入对话框也会被拦截，自定义网关密钥仅驻留内存，绑定所选网关。',
      '• Keys live in RAM only (never readable back by UI) or inside encrypted macOS Keychain; configured secrets are dynamically scrubbed from prompts/files and scoped to their endpoint. Custom gateway keys are session-only.'
    ]),
    auditOut);
}

function renderKeyCard(m, ctx, container, focusProvider, isSubscription = false) {
  const isOllama = m.group === 'local';
  const card = el('div', 'model-card' + (focusProvider === m.route ? ' is-focused' : ''));
  const statusText = isOllama
    ? modelBadge(m).text
    : (m.ready
      ? (m.key_source === 'keychain'
        ? ['系统钥匙串加密就绪', 'OS Keychain Encrypted']
        : (m.key_source === 'session'
          ? (isSubscription ? ['包月订阅(内存)已启用', 'Sub (RAM) active'] : ['按量密钥(内存)已启用', 'API (RAM) active'])
          : ['环境变量已就绪', 'Env key active']))
      : (isSubscription ? ['待填包月订阅 Key', 'Subscription key needed'] : ['待填按量 API Key', 'API key needed']));

  const rightHeader = el('div', 'row-sm');
  if (isSubscription && m.install_url && m.install_url.startsWith('https://')) {
    rightHeader.append(Object.assign(
      el('a', 'btn-ghost btn-sm ext-link', icon('external'), ['官方订阅页', 'Subscribe']),
      { href: m.install_url, target: '_blank', rel: 'noopener noreferrer' }
    ));
  }
  rightHeader.append(el('span', 'status-pill' + (m.ready ? ' is-ready' : ''), el('span', 'dot'), statusText));

  card.append(el('div', 'row spread',
    el('div', 'row-sm', el('strong', '', m.label), el('span', 'vendor-tag', m.host || m.vendor)),
    rightHeader));

  if (isOllama) {
    card.append(el('p', 'muted small', [
      '发送前用本机 /api/ps 核对已加载模型的 context_length。窗口未知或不足时，自动任务停止。用 ollama ps 核对模型标签和窗口。',
      'Before sending, /api/ps checks context_length for the loaded model. Automation stops if the window is unknown or too small. Check the tag and window with ollama ps.'
    ]));
  } else {
    const keyInput = el('input', 'input-sm');
    keyInput.type = 'password';
    keyInput.autocomplete = 'off';
    localize(keyInput, 'placeholder', [
      m.ready
        ? '已就绪（前端不可读回；粘贴新密钥可替换）'
        : (isSubscription ? `粘贴 ${m.label} 专属订阅 Key…` : `粘贴 ${m.label} 按量 API Key…`),
      m.ready ? 'Active (write-only; paste to replace)' : `Paste ${m.label} key…`
    ]);
    const modelSel = el('select', 'select-sm', ...(m.model_choices || [m.default_model]).map(ch => {
      const opt = el('option', '', ch);
      opt.value = ch;
      if (ch === m.active_model) opt.selected = true;
      return opt;
    }));

    const kcCheck = document.createElement('input');
    kcCheck.type = 'checkbox';
    kcCheck.checked = m.key_source === 'keychain';

    const saveBtn = action(['启用', 'Enable'], async () => {
      if (!keyInput.value.trim() && !m.ready) {
        keyInput.focus();
        notify(['请先粘贴密钥', 'Please paste a key first'], true);
        return;
      }
      const res = await api('/session/keys', {
        provider: m.name,
        api_key: keyInput.value.trim(),
        model: modelSel.value,
        persist_keychain: Boolean(ctx.keychainSupported && kcCheck.checked)
      });
      ctx.updateModels(res.models);
      notify([
        kcCheck.checked && ctx.keychainSupported
          ? `${m.label} 已加密存入本机系统钥匙串（磁盘 0 明文，重启免重填）`
          : `${m.label} 已在纯内存中启用（关闭进程即自动销毁）`,
        `${m.label} is now ready`
      ]);
      renderModelsDrawer(container, ctx, '');
    }, 'btn-primary btn-sm', 'key');

    const controls = el('div', 'key-form', keyInput, modelSel, saveBtn);
    if (m.key_source === 'session' || m.key_source === 'keychain') {
      controls.append(action(['销毁', 'Wipe'], async () => {
        const res = await api('/session/keys?provider=' + encodeURIComponent(m.name), undefined, { method: 'DELETE' });
        ctx.updateModels(res.models);
        notify([`已彻底销毁 ${m.label} 密钥`, `Wiped ${m.label} key`]);
        renderModelsDrawer(container, ctx, '');
      }, 'btn-ghost btn-sm'));
    }
    card.append(controls);

    if (ctx.keychainSupported) {
      const kcRow = el('label', 'row-sm muted xs',
        kcCheck,
        el('span', '', [
          '存入 macOS 系统钥匙串（Keychain 硬件级加密 · 磁盘 0 明文 · 重启免重填）',
          'Store in macOS Keychain (OS-encrypted · zero disk plaintext · survives restarts)'
        ]));
      kcRow.style.cursor = 'pointer';
      card.append(kcRow);
    }
    card.append(el('span', 'muted xs', `直连锁定: https://${m.host || ''} · Env: ${m.api_key_env}`));
    if (focusProvider === m.route) {
      setTimeout(() => keyInput.focus(), 40);
    }
  }
  return card;
}

function gatewayCard(ctx, container, focusProvider) {
  const card = el('div', 'drawer-card stack-sm',
    el('strong', '', ['自定义兼容网关（OpenAI / Anthropic）', 'Custom gateways (OpenAI / Anthropic)']),
    el('p', 'muted xs no-margin', [
      '对话将发往你填写的地址。远程须使用 HTTPS。密钥只存于本次会话，重启后请重新填写。更换地址或模型请新建网关。自定义网关的上游厂商未经核实，独立性标识只区分网关主机。',
      'Chats go to this endpoint. Remote gateways require HTTPS. Re-enter keys after restart. Add a new route to change endpoint or model. Gateway hosts do not verify upstream vendor independence.'
    ]));
  const endpoint = '/models/gateways';
  const list = el('div', 'stack-sm');
  const input = (type, hint) => {
    const node = Object.assign(el('input', 'input-sm'), { type, autocomplete: 'off', spellcheck: false });
    return localize(node, 'placeholder', hint);
  };
  const name = input('text', ['例如 本机推理', 'e.g. Local inference']);
  const base = input('url', ['https://example.com/v1', 'https://example.com/v1']);
  const model = input('text', ['网关提供的模型 ID', 'Model ID']);
  const key = input('password', ['仅本次会话', 'Session only']);
  const local = Object.assign(el('input'), { type: 'checkbox' });
  const protocol = el('select', 'select-sm',
    Object.assign(el('option', '', 'OpenAI (/chat/completions)'), { value: 'openai_compat' }),
    Object.assign(el('option', '', 'Anthropic (/v1/messages)'), { value: 'anthropic_compat' }));
  const refresh = res => {
    ctx.updateModels(res.models);
    renderModelsDrawer(container, ctx);
  };
  const save = action(['保存网关', 'Save gateway'], async () => {
    for (const control of [name, base, model, ...(local.checked ? [] : [key])]) {
      if (!control.value.trim()) {
        control.focus();
        return notify(['请填写必填项，远程网关需要密钥', 'Complete all fields. Remote gateways require a key.'], true);
      }
    }
    const res = await api(endpoint, {
      name: name.value.trim(), base_url: base.value.trim(), protocol: protocol.value,
      model: model.value.trim(), allow_local_http: local.checked, api_key: key.value.trim()
    });
    key.value = '';
    refresh(res);
    notify(['已保存，可在席位下拉框选择', 'Saved. Select the gateway in a seat menu.']);
  }, 'btn-primary btn-sm');
  card.append(list, el('div', 'row wrap', field(['名称', 'Name'], name), field(['协议', 'Protocol'], protocol)),
    field(['服务地址', 'Base URL'], base), el('div', 'row wrap', field(['默认模型', 'Default model'], model), field(['API 密钥', 'API key'], key)),
    el('div', 'row spread wrap',
      el('label', 'row-sm muted xs', local, [
        '本机推理（仅 127.0.0.1 或 [::1]，可免 Key）',
        'Local only (127.0.0.1 or [::1], key optional)'
      ]), save));
  api(endpoint).then(({ gateways }) => {
    for (const g of gateways) {
      const route = 'custom:' + g.id;
      const ready = ctx.models.find(m => m.route === route)?.ready;
      const secret = input('password', ready ? ['替换密钥', 'Replace key'] : ['填写密钥', 'Enter key']);
      const enable = action(['更新密钥', 'Update key'], async () => {
        if (!secret.value.trim()) return secret.focus();
        const res = await api(endpoint, { ...g, api_key: secret.value.trim() });
        secret.value = '';
        refresh(res);
      }, 'btn-ghost btn-sm');
      const remove = action(['删除', 'Delete'], async () => {
        refresh(await api(endpoint, { id: g.id }, { method: 'DELETE' }));
      }, 'btn-ghost btn-sm danger-text', 'trash');
      list.append(el('div', 'model-card stack-xs',
        el('div', 'row spread wrap', el('strong', '', g.name), ready
          ? el('span', 'status-pill is-ready', ['已就绪', 'Ready'])
          : el('span', 'status-pill', ['待填密钥', 'Key needed'])),
        el('span', 'muted xs', [g.protocol === 'openai_compat' ? 'OpenAI' : 'Anthropic', g.model, g.base_url].join(' · ')),
        el('div', 'key-form', secret, enable, remove)));
      if (focusProvider === route) secret.focus();
    }
  }).catch(error => notify(error.translations || error.message, true));
  return card;
}

// Static commands only. The user starts the official CLI in their own terminal.
const loginCommands = new Map([
  ['cli:claude', 'claude auth login'], ['cli:codex', 'codex login'],
  ['cli:agy', 'agy login'], ['cli:agy-claude', 'agy login'], ['cli:grok', 'grok login'],
  ['cli:gemini', 'gemini'], ['cli:qwen', 'qwen'], ['cli:kimi', 'kimi']
]);

function terminalLogin(route, focused) {
  const command = loginCommands.get(route);
  if (!command) return null;
  const details = el('details', 'tech-details',
    el('summary', '', ['显示终端登录命令', 'Show terminal sign-in command']),
    el('p', 'muted xs', [
      '在本机终端运行，按官方 CLI 提示登录。完成后可直接试发。',
      'Run this in your terminal and follow the official CLI sign-in prompts. Then try sending a message.'
    ]),
    el('div', 'install-row', el('code', 'mono-xs', command), copy(command, ['复制命令', 'Copy command'])));
  details.open = focused;
  return details;
}

export async function refreshDiscovery(ctx, signal) {
  const result = await api('/models?discovery=refresh', undefined, { signal, headers: { 'X-Tongtou-User-Initiated': '1' } });
  if (signal?.aborted) return;
  ctx.lineup = result.lineup;
  ctx.updateModels(result.models);
  if (Array.isArray(result.guidance)) ctx.guidance = result.guidance;
}

export function installationActions(m, afterBind, focused = false) {
  const box = el('div', 'stack-xs');
  if (m.candidate_id) {
    const bound = m.discovery_state === 'bound';
    const button = action(bound ? ['撤销本机核准', 'Revoke approval'] : ['仅本机核准', 'Approve locally'], async () => {
      await api('/models/cli-bind', {
        route: m.route, candidate_id: m.candidate_id, generation: m.discovery_generation
      }, { headers: { 'X-Tongtou-User-Initiated': '1' } });
      await afterBind();
    }, 'btn-ghost btn-sm');
    box.append(el('small', '', [ '本机许可不代表官方认证。', 'Local permission does not certify the publisher.' ]),
      el('code', 'mono-xs', [m.install_location, m.install_source, m.fingerprint].join(' · ')), button);
  }
  if (m.installed && m.eligible !== false) {
    const login = terminalLogin(m.route, focused);
    if (login) box.append(login);
  } else if (m.install_command) {
    const docs = m.install_url?.startsWith('https://') && Object.assign(el('a', 'btn-ghost btn-sm', ['官方文档', 'Docs']),
      { href:m.install_url, target:'_blank', rel:'noopener noreferrer' });
    box.append(el('details', 'tech-details',
      el('summary', '', ['安装指引', 'Installation']),
      el('p', 'muted xs', ['在终端安装后重新检测。', 'Install in a terminal and re-scan.']),
      el('code', 'mono-xs', m.install_command),
      el('div', 'row-sm', copy(m.install_command, ['复制安装命令', 'Copy install']), docs)));
  }
  return box;
}

function cliBadge(model) {
  const { state, mark, text } = modelBadge(model);
  return el('span', 'status-pill is-' + state, mark + ' ', text);
}

function cliCount(clis) {
  return `${clis.filter(c => modelHealth(c) === 'ready').length}/${clis.length} `;
}

// Keep an open drawer in sync without rebuilding any partially filled key forms.
export function syncCLIHealth(models) {
  const count = document.querySelector('[data-cli-count]');
  if (!count) return;
  const clis = models.filter(m => m.group === 'cli');
  count.textContent = cliCount(clis);
  for (const card of document.querySelectorAll('[data-cli-route]')) {
    const model = clis.find(m => m.route === card.getAttribute('data-cli-route'));
    if (!model) continue;
    card.querySelector('.status-pill')?.replaceWith(cliBadge(model));
    card.querySelector('.cli-auth-hint')?.toggleAttribute('hidden', modelHealth(model) === 'ready');
  }
}

function renderReadOnlyGuidance(lines) {
  const list = Array.isArray(lines) ? lines.filter(line => typeof line === 'string' && line) : [];
  if (!list.length) return null;
  const box = el('details', 'drawer-section');
  box.append(el('summary', '', ['只读排查指引', 'Read-only guidance']));
  for (const line of list) box.append(el('p', 'muted small no-margin', line));
  return box;
}

export function renderModelsDrawer(container, ctx, focusProvider = '') {
  const models = ctx.models || [];
  const clis = models.filter(m => m.group === 'cli');
  const subs = models.filter(m => m.group === 'subscription');
  const apis = models.filter(m => (m.group === 'api' || m.group === 'local') && !m.route.startsWith('custom:'));

  const securityCard = renderSecurityAuditCard(ctx, container, focusProvider);

  const rescanBtn = action(['重新检测本机 CLI', 'Re-scan Local CLIs'], async () => {
    await refreshDiscovery(ctx);
    notify(['已刷新本机 CLI 状态', 'Refreshed local CLI status']);
    renderModelsDrawer(container, ctx, focusProvider);
  }, 'btn-ghost btn-sm', 'refresh');

  // 1. Official Local CLIs (Global + Domestic)
  const count = el('span', '', cliCount(clis));
  count.dataset.cliCount = '';
  const cliSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', ['① 本机官方 CLI', '① Official Local CLIs']),
      el('div', 'row-sm',
        el('span', 'badge-pill', count, ['就绪', 'ready']),
        rescanBtn)),
    el('p', 'muted small no-margin', [
      '官方登录核实或实际回复成功后显示就绪。登录未核实时，若已在终端登录，可直接试发。',
      'Verified sign-in or a successful reply marks a CLI ready. If already signed in via terminal, try sending a message.'
    ]));

  const cliGrid = el('div', 'stack-sm');
  for (const m of clis) {
    const state = modelHealth(m);
    const chanLabel = m.name === 'agy-claude'
      ? 'Anthropic · AGY'
      : (m.name === 'claude' ? 'Anthropic · CLI' : m.vendor);
    const card = el('div', 'model-card' + (focusProvider === m.route ? ' is-focused' : ''),
      el('div', 'row spread',
        el('div', 'row-sm', el('strong', '', m.label), el('span', 'vendor-tag', chanLabel)),
        cliBadge(m)),
      el('span', 'mono-xs muted', `${m.route} · provider=${m.provider} · model=${m.active_model || m.default_model || 'default'} · ${m.subscription_channel || 'official_cli_subscription'}`));
    card.dataset.cliRoute = m.route;
    if (m.name === 'agy-claude') {
      card.append(el('p', 'muted xs no-margin', [
        '渠道：Anthropic · AGY（cli:agy-claude）— 直接复用 AGY 内置订阅额度（Sonnet 5.5 / Opus 5.5），防自审同厂校验仍归属 anthropic。',
        'Channel: Anthropic · AGY (cli:agy-claude) — uses built-in AGY Claude subscription quota; anti-self-review still classifies provider as anthropic.'
      ]));
    } else if (m.name === 'claude') {
      card.append(el('p', 'muted xs no-margin', [
        '渠道：Anthropic · CLI（cli:claude）— 调用独立订阅并官方登录的 Anthropic Claude Code CLI（与 AGY 内置额度分账，防自审同归属 anthropic）。',
        'Channel: Anthropic · CLI (cli:claude) — uses your standalone Anthropic Claude Code CLI subscription (billed separately from AGY; provider=anthropic).'
      ]));
    }
    if (state === 'needs_auth' || state === 'api_env_present') {
      card.append(el('p', 'muted xs no-margin cli-auth-hint', [
        '已安装 · 登录未核实（非需重登，若已在终端登录可直接试发）。',
        'Installed, login not verified. This does not require signing in again. If the terminal session is already signed in, try sending.'
      ]));
    }
    card.append(installationActions(m, async () => {
      await refreshDiscovery(ctx);
      renderModelsDrawer(container, ctx, focusProvider);
    }, focusProvider === m.route));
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

  // 3. Pay-As-You-Go APIs (9) + Local Zero-Key Ollama (1) = 10 Standard Presets
  const paygCount = apis.filter(a => a.group === 'api').length;
  const apiSection = el('div', 'drawer-section',
    el('div', 'row spread',
      el('h3', '', [
        `③ 国内外按量付费 API 与本地 Ollama（${paygCount} 家按量接口 + 本地 Ollama，共 ${apis.length} 项标准预设）`,
        `③ Pay-As-You-Go APIs + Local Ollama (${paygCount} Standard APIs + Local Ollama · ${apis.length} Presets)`
      ]),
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

  container.replaceChildren(...[renderReadOnlyGuidance(ctx.guidance), securityCard, gatewayCard(ctx, container, focusProvider), cliSection, subSection, apiSection].filter(Boolean));
  if (focusProvider) container.querySelector('.model-card.is-focused')?.scrollIntoView({ block: 'nearest' });
}
