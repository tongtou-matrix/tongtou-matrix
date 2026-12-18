import { api } from '../api.js';
import { action, check, copy, el, icon, notify, toggleSwitch } from '../dom.js';
import { localize, t } from '../i18n.js';
import { protocolLabel, trustLabel } from '../utils/seats.js';

function makeModelCombo(id, choices, activeValue) {
  const input = el('input', 'input input-sm mono');
  input.type = 'text';
  input.setAttribute('list', id);
  input.value = activeValue || '';
  input.autocomplete = 'off';
  localize(input, 'placeholder', ['默认模型 ID', 'Default model ID']);
  const dl = document.createElement('datalist');
  dl.id = id;
  for (const ch of new Set((choices || []).filter(Boolean))) {
    const opt = document.createElement('option');
    opt.value = ch;
    dl.append(opt);
  }
  return { input, wrap: el('div', 'min-zero', input, dl) };
}

function statusBadge(m, isLocalNoKey) {
  if (m.group === 'cli') {
    return m.installed
      ? el('span', 'badge badge-good', el('span', 'dot'), ['已安装', 'Installed'])
      : el('span', 'badge', ['未安装', 'Not installed']);
  }
  if (isLocalNoKey) {
    return el('span', 'badge badge-good', el('span', 'dot'), ['本地零密钥', 'Local']);
  }
  if (m.ready) {
    const label = m.key_source === 'keychain'
      ? ['钥匙串已存', 'Keychain']
      : (m.key_source === 'env' ? ['环境变量', 'Env'] : ['已启用(内存)', 'Active (RAM)']);
    return el('span', 'badge badge-good', el('span', 'dot'), label);
  }
  return el('span', 'badge', ['待配置', 'Needs key']);
}

export function renderProviderCard(m, {
  store,
  enabled,
  onToggle,
  onRefresh,
  extraActions = [],
  onAutoEnable = null
}) {
  const isCLI = m.group === 'cli';
  const isSub = m.group === 'subscription';
  const isLocalNoKey = m.group === 'local' || (m.custom && m.requires_api_key === false);
  const canToggle = Boolean(m.ready || isLocalNoKey);

  const card = el('div', 'provider-card' + (enabled && canToggle ? ' is-enabled' : ''));
  const trust = m.trust ? trustLabel(m.trust) : null;
  const bodyHost = el('div', 'provider-card-body stack-sm');
  let expanded = false;

  const toggleBtn = !isCLI && !isLocalNoKey
    ? el('button', 'btn btn-ghost btn-xs', m.ready ? ['编辑', 'Edit'] : ['配置', 'Configure'])
    : null;
  if (toggleBtn) {
    toggleBtn.type = 'button';
    toggleBtn.onclick = () => {
      expanded = !expanded;
      bodyHost.hidden = !expanded;
    };
  }

  const sw = toggleSwitch(enabled && canToggle, checked => {
    onToggle(m.route, checked);
  }, !canToggle);
  if (!canToggle) {
    localize(sw, 'title', [
      isCLI ? '请先在终端安装该 CLI 后重新扫描' : '请先配置并保存密钥',
      isCLI ? 'Install this CLI first, then rescan' : 'Configure and save a key first'
    ]);
  }

  const titleRow = el('div', 'row-sm wrap min-zero',
    el('span', 'provider-name', m.label),
    statusBadge(m, isLocalNoKey),
    trust && m.custom ? el('span', `badge ${trust.cls}`, trust.text) : null,
    m.custom ? el('span', 'badge', protocolLabel(m.protocol)) : null,
    isCLI && m.name === 'agy-claude' ? el('span', 'badge', ['复用 AGY 额度', 'Uses AGY quota']) : null);

  const rightRow = el('div', 'row-sm',
    ...extraActions,
    toggleBtn,
    sw);

  card.append(el('div', 'provider-card-head', titleRow, rightRow));

  if (isCLI && !m.installed && m.install_command) {
    const docs = m.install_url && m.install_url.startsWith('https://')
      ? Object.assign(el('a', 'btn btn-ghost btn-xs', icon('external', 'icon-sm'), ['文档', 'Docs']), {
          href: m.install_url, target: '_blank', rel: 'noopener noreferrer'
        })
      : null;
    bodyHost.append(
      el('div', 'install-cmd-row', el('code', '', m.install_command), copy(m.install_command), docs),
      el('span', 'text-xs text-muted', ['安装并登录后，点击上方「重新扫描」即可启用。', 'Install and sign in, then click Rescan above.']));
    bodyHost.hidden = false;
    card.append(bodyHost);
    return card;
  }

  if (!isCLI) {
    const needsKey = !isLocalNoKey;
    const keyInput = needsKey ? el('input', 'input input-sm') : null;
    if (keyInput) {
      keyInput.type = 'password';
      keyInput.autocomplete = 'off';
      localize(keyInput, 'placeholder', [
        m.ready ? '已配置（粘贴新密钥可替换）' : (isSub ? '粘贴订阅 Key…' : '粘贴 API Key…'),
        m.ready ? 'Configured (paste to replace)' : 'Paste API key…'
      ]);
    }
    const combo = makeModelCombo('dl-' + m.name.replace(/[^a-z0-9_-]/gi, '_'), m.model_choices || [m.default_model], m.active_model || m.default_model);
    const kcCheck = Object.assign(document.createElement('input'), {
      type: 'checkbox',
      checked: m.key_source === 'keychain' || Boolean(store.state.keychainSupported && !m.ready)
    });
    const testOut = el('span', 'text-xs text-muted');

    const saveBtn = action(['保存', 'Save'], async () => {
      if (keyInput && !keyInput.value.trim() && !m.ready) {
        keyInput.focus();
        notify(['请先粘贴密钥', 'Please paste a key first'], true);
        return;
      }
      const res = await api('/session/keys', {
        provider: m.name,
        api_key: keyInput ? keyInput.value.trim() : '',
        model: combo.input.value.trim(),
        persist_keychain: Boolean(store.state.keychainSupported && kcCheck.checked && needsKey)
      });
      store.setModels(res.models || []);
      onAutoEnable?.(m.route);
      notify([`已保存 ${m.label}`, `Saved ${m.label}`]);
      onRefresh();
    }, 'btn btn-primary btn-sm');

    const testBtn = action(['测试连接', 'Test'], async () => {
      testOut.textContent = t('测试中…', 'Testing…');
      const body = keyInput?.value.trim() ? { api_key: keyInput.value.trim() } : {};
      const res = await api('/providers/' + encodeURIComponent(m.name) + '/test', body);
      if (res.ok) {
        const cnt = (res.models || []).length;
        testOut.textContent = t(`连接成功 (${res.latency_ms}ms，${cnt} 个模型)`, `Connected (${res.latency_ms}ms, ${cnt} models)`);
        const refreshed = await api('/models');
        store.setModels(refreshed.models || []);
      } else {
        testOut.textContent = t(`失败：${res.error || '未知错误'}`, `Failed: ${res.error || 'error'}`);
        notify(testOut.textContent, true);
      }
    }, 'btn btn-ghost btn-sm');

    const rowActions = el('div', 'row-xs', saveBtn, testBtn);
    if (m.key_source === 'session' || m.key_source === 'keychain') {
      rowActions.append(action(['清除密钥', 'Wipe'], async () => {
        const res = await api('/session/keys?provider=' + encodeURIComponent(m.name), undefined, { method: 'DELETE' });
        store.setModels(res.models || []);
        onToggle(m.route, false);
        notify([`已清除 ${m.label} 密钥`, `Wiped ${m.label} key`]);
        onRefresh();
      }, 'btn btn-danger btn-xs'));
    }

    if (needsKey) {
      bodyHost.append(el('div', 'provider-key-row', keyInput, combo.wrap, rowActions));
    } else {
      bodyHost.append(el('div', 'row-sm wrap', combo.wrap, rowActions));
    }

    const metaRow = el('div', 'spread wrap');
    if (store.state.keychainSupported && needsKey) {
      metaRow.append(check(['存入系统钥匙串（加密持久化）', 'Save in OS Keychain'], kcCheck));
    } else if (needsKey) {
      metaRow.append(el('span', 'text-xs text-muted', ['仅驻留当前会话内存，不写磁盘', 'Stored in RAM only for this session']));
    }
    metaRow.append(testOut);
    bodyHost.append(metaRow);

    const epText = m.custom
      ? (m.base_url || m.host || '')
      : `${m.host || ''}${m.api_key_env ? ` · Env: ${m.api_key_env}` : ''}`;
    const epRow = el('div', 'spread wrap',
      el('span', 'text-xs text-muted mono truncate', epText));
    if (isSub && m.install_url && m.install_url.startsWith('https://')) {
      epRow.append(Object.assign(el('a', 'text-xs', ['官方订阅页', 'Subscribe']), {
        href: m.install_url, target: '_blank', rel: 'noopener noreferrer'
      }));
    }
    bodyHost.append(epRow);
    bodyHost.hidden = !isLocalNoKey;
    if (isLocalNoKey) bodyHost.hidden = true;
    card.append(bodyHost);

    if (isLocalNoKey && !toggleBtn) {
      const cfgBtn = el('button', 'btn btn-ghost btn-xs', ['测试', 'Test']);
      cfgBtn.type = 'button';
      cfgBtn.onclick = () => { expanded = !expanded; bodyHost.hidden = !expanded; };
      rightRow.insertBefore(cfgBtn, sw);
    }
  }

  return card;
}
