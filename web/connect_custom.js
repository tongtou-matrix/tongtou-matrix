import { action, api, el, field, check, icon, localize, notify, t } from './api.js';

export function trustBadge(trust) {
  if (trust === 'official') {
    return el('span', 'trust-pill is-official', ['官方直连', 'Official']);
  }
  if (trust === 'custom_local') {
    return el('span', 'trust-pill is-custom-local', ['本地', 'Local']);
  }
  return el('span', 'trust-pill is-custom-remote', ['自定义 (远程)', 'Custom (Remote)']);
}

export function protocolLabel(proto) {
  switch (proto) {
    case 'anthropic_messages': return 'Anthropic Messages';
    case 'openai_responses': return 'OpenAI Responses';
    default: return 'OpenAI Chat';
  }
}

export function makeModelCombo(listId, choices, activeValue) {
  const input = el('input', 'input-sm model-combo');
  input.type = 'text';
  input.setAttribute('list', listId);
  input.value = activeValue || '';
  input.autocomplete = 'off';
  localize(input, 'placeholder', ['选择或手填模型 ID…', 'Select or type model ID…']);
  const dl = document.createElement('datalist');
  dl.id = listId;
  const seen = new Set();
  for (const ch of (choices || [])) {
    if (!ch || seen.has(ch)) continue;
    seen.add(ch);
    const opt = document.createElement('option');
    opt.value = ch;
    dl.append(opt);
  }
  return { input, datalist: dl, wrap: el('span', 'model-combo-wrap', input, dl) };
}

function parseHeadersText(text) {
  const out = {};
  for (const raw of (text || '').split('\n')) {
    const line = raw.trim();
    if (!line) continue;
    const idx = line.indexOf(':');
    if (idx <= 0) continue;
    const k = line.slice(0, idx).trim();
    const v = line.slice(idx + 1).trim();
    if (k) out[k] = v;
  }
  return Object.keys(out).length ? out : undefined;
}

function formatHeadersText(obj) {
  if (!obj) return '';
  return Object.entries(obj).map(([k, v]) => `${k}: ${v}`).join('\n');
}

export function renderCustomProvidersSection(ctx, container, rerender, renderCard) {
  const section = el('div', 'drawer-section stack-sm');
  const formHost = el('div', '');
  const listHost = el('div', 'stack-sm');
  const customs = (ctx.models || []).filter(m => m.group === 'custom');

  let cachedTemplates = ctx._providerTemplates || null;
  let cachedCustomSpecs = ctx._customProviderSpecs || {};

  async function ensureCatalog() {
    const res = await api('/providers');
    cachedTemplates = res.templates || [];
    ctx._providerTemplates = cachedTemplates;
    cachedCustomSpecs = {};
    for (const c of (res.custom || [])) {
      cachedCustomSpecs[c.id] = c;
    }
    ctx._customProviderSpecs = cachedCustomSpecs;
  }

  function openForm(existingSpec = null) {
    const isEdit = Boolean(existingSpec);
    const spec = existingSpec || {
      id: '', label: '', vendor_family: '', protocol: 'openai_chat',
      base_url: '', models_path: '/models', auth: 'bearer', auth_header_name: '',
      requires_api_key: true, default_model: '', proxy_mode: 'none', proxy_url: '',
      allow_private_ip: false, extra_headers: null
    };

    const idIn = el('input', 'input-sm');
    idIn.value = spec.id || '';
    idIn.disabled = isEdit;
    localize(idIn, 'placeholder', ['如 nvidia-nim', 'e.g. nvidia-nim']);

    const labelIn = el('input', 'input-sm');
    labelIn.value = spec.label || '';
    localize(labelIn, 'placeholder', ['如 NVIDIA NIM', 'e.g. NVIDIA NIM']);

    const vendorIn = el('input', 'input-sm');
    vendorIn.value = spec.vendor_family || '';
    localize(vendorIn, 'placeholder', ['如 nvidia / gateway / openai', 'e.g. nvidia / gateway / openai']);

    const protoSel = el('select', 'select-sm',
      ...[['openai_chat', 'OpenAI Chat (/chat/completions)'], ['openai_responses', 'OpenAI Responses (/responses)'], ['anthropic_messages', 'Anthropic Messages (/v1/messages)']]
        .map(([v, l]) => Object.assign(el('option', '', l), { value: v, selected: (spec.protocol || 'openai_chat') === v })));

    const urlIn = el('input', 'input-sm');
    urlIn.value = spec.base_url || '';
    localize(urlIn, 'placeholder', ['https://integrate.api.nvidia.com/v1', 'https://integrate.api.nvidia.com/v1']);

    const modelIn = el('input', 'input-sm');
    modelIn.value = spec.default_model || '';
    localize(modelIn, 'placeholder', ['如 meta/llama-3.1-70b-instruct', 'e.g. meta/llama-3.1-70b-instruct']);

    const authSel = el('select', 'select-sm',
      ...[['bearer', 'Bearer Token'], ['x-api-key', 'x-api-key'], ['header', 'Custom Header'], ['none', 'None (No Auth)']]
        .map(([v, l]) => Object.assign(el('option', '', l), { value: v, selected: (spec.auth || 'bearer') === v })));

    const authHdrIn = el('input', 'input-sm');
    authHdrIn.value = spec.auth_header_name || '';
    localize(authHdrIn, 'placeholder', ['如 api-key (Azure)', 'e.g. api-key (Azure)']);
    const authHdrField = field(['自定义认证头', 'Auth Header Name'], authHdrIn);
    authHdrField.hidden = authSel.value !== 'header';
    authSel.onchange = () => { authHdrField.hidden = authSel.value !== 'header'; };

    const reqKeyCb = Object.assign(document.createElement('input'), { type: 'checkbox', checked: spec.requires_api_key !== false });
    const privCb = Object.assign(document.createElement('input'), { type: 'checkbox', checked: Boolean(spec.allow_private_ip) });

    const proxySel = el('select', 'select-sm',
      ...[['none', '不使用代理 / None'], ['env', '环境变量 / Env'], ['explicit', '指定代理 URL / Explicit']]
        .map(([v, l]) => Object.assign(el('option', '', l), { value: v, selected: (spec.proxy_mode || 'none') === v })));

    const proxyUrlIn = el('input', 'input-sm');
    proxyUrlIn.value = spec.proxy_url || '';
    localize(proxyUrlIn, 'placeholder', ['http://127.0.0.1:7890', 'http://127.0.0.1:7890']);
    const proxyUrlField = field(['代理 URL', 'Proxy URL'], proxyUrlIn);
    proxyUrlField.hidden = proxySel.value !== 'explicit';
    proxySel.onchange = () => { proxyUrlField.hidden = proxySel.value !== 'explicit'; };

    const hdrsArea = el('textarea', 'input-sm');
    hdrsArea.rows = 2;
    hdrsArea.value = formatHeadersText(spec.extra_headers);
    localize(hdrsArea, 'placeholder', ['可选，每行一条 Key: Value（如 X-Title: Tongtou）', 'Optional, one Key: Value per line']);

    const tplRow = el('div', 'template-chips');
    if (!isEdit && Array.isArray(cachedTemplates)) {
      for (const tpl of cachedTemplates) {
        const chip = el('button', 'btn-ghost btn-xs template-chip', tpl.spec.label || tpl.spec.id);
        chip.type = 'button';
        chip.title = t(tpl.description_zh, tpl.description_en);
        chip.onclick = () => {
          const s = tpl.spec;
          idIn.value = s.id || '';
          labelIn.value = s.label || '';
          vendorIn.value = s.vendor_family || '';
          protoSel.value = s.protocol || 'openai_chat';
          urlIn.value = s.base_url || '';
          modelIn.value = s.default_model || '';
          authSel.value = s.auth || 'bearer';
          authHdrIn.value = s.auth_header_name || '';
          authHdrField.hidden = authSel.value !== 'header';
          reqKeyCb.checked = s.requires_api_key !== false;
          hdrsArea.value = formatHeadersText(s.extra_headers);
        };
        tplRow.append(chip);
      }
    }

    const saveBtn = action(isEdit ? ['保存修改', 'Save Changes'] : ['创建端点', 'Create Provider'], async () => {
      const payload = {
        id: idIn.value.trim(),
        label: labelIn.value.trim(),
        vendor_family: vendorIn.value.trim(),
        protocol: protoSel.value,
        base_url: urlIn.value.trim(),
        default_model: modelIn.value.trim(),
        auth: authSel.value,
        auth_header_name: authSel.value === 'header' ? authHdrIn.value.trim() : '',
        requires_api_key: reqKeyCb.checked,
        allow_private_ip: privCb.checked,
        proxy_mode: proxySel.value,
        proxy_url: proxySel.value === 'explicit' ? proxyUrlIn.value.trim() : '',
        extra_headers: parseHeadersText(hdrsArea.value)
      };
      const res = isEdit
        ? await api('/providers/' + encodeURIComponent(spec.id), payload, { method: 'PUT' })
        : await api('/providers', payload, { method: 'POST' });
      ctx._customProviderSpecs = { ...(ctx._customProviderSpecs || {}), [res.provider.id]: res.provider };
      ctx.updateModels(res.models || []);
      notify([isEdit ? `已更新 ${payload.label || payload.id}` : `已添加自定义端点 ${payload.label || payload.id}`, isEdit ? 'Provider updated' : 'Custom provider created']);
      rerender();
    }, 'btn-primary btn-sm');

    const cancelBtn = el('button', 'btn-ghost btn-sm', ['取消', 'Cancel']);
    cancelBtn.type = 'button';
    cancelBtn.onclick = () => formHost.replaceChildren();

    const form = el('div', 'drawer-card stack-sm custom-provider-form',
      el('strong', '', isEdit ? [`编辑自定义 API：${spec.id}`, `Edit Custom Provider: ${spec.id}`] : ['添加自定义 API 端点', 'Add Custom API Provider']),
      !isEdit && tplRow.childElementCount ? el('div', 'stack-xs', el('span', 'muted xs', ['一键填充社区模板：', 'Quick-fill community template:']), tplRow) : null,
      el('div', 'form-grid-2',
        field(['唯一 ID', 'Provider ID'], idIn),
        field(['显示名称', 'Display Label'], labelIn),
        field(['协议类型', 'Protocol'], protoSel),
        field(['逻辑厂商族', 'Vendor Family'], vendorIn),
        field(['Base URL', 'Base URL'], urlIn),
        field(['默认模型 ID', 'Default Model ID'], modelIn),
        field(['认证方式', 'Auth Mode'], authSel),
        authHdrField,
        field(['代理策略', 'Proxy Mode'], proxySel),
        proxyUrlField),
      el('div', 'row wrap',
        check(['需要 API Key', 'Requires API Key'], reqKeyCb),
        check(['允许私网 IP / 局域网 HTTP', 'Allow Private IP / LAN HTTP'], privCb)),
      field(['自定义请求头 (Extra Headers)', 'Extra Headers'], hdrsArea),
      el('div', 'row-sm', saveBtn, cancelBtn));
    formHost.replaceChildren(form);
    if (!isEdit) idIn.focus();
  }

  const addBtn = action(['添加自定义 API', 'Add Custom API'], async () => {
    await ensureCatalog();
    openForm(null);
  }, 'btn-primary btn-sm', 'plus');

  section.append(
    el('div', 'row spread wrap',
      el('h3', '', ['④ 自定义 API / URL 端点（多协议与社区网关）', '④ Custom API / URL Providers']),
      el('div', 'row-sm',
        el('span', 'badge-pill', `${customs.filter(c => c.ready).length}/${customs.length}`),
        addBtn)),
    el('p', 'muted small no-margin', [
      '支持 OpenAI Chat、OpenAI Responses 与 Anthropic Messages 协议。元数据保存在本地 providers.json（不含密钥），API Key 仍与内置厂商一样仅存内存或系统钥匙串；自定义端点不会伪装成官方直连。',
      'Supports OpenAI Chat, OpenAI Responses, and Anthropic Messages. Metadata lives in local providers.json without secrets; keys stay in RAM or OS Keychain and endpoints are never labeled Official.'
    ]),
    formHost,
    listHost);

  for (const m of customs) {
    const testOut = el('span', 'muted xs');
    const card = renderCard(m, ctx, container, '', false, {
      extraActions: [
        action(['测试连接 & 拉取模型', 'Test & Fetch Models'], async () => {
          testOut.textContent = t('测试中…', 'Testing…');
          const res = await api('/providers/' + encodeURIComponent(m.name) + '/test', {});
          if (res.ok) {
            const count = (res.models || []).length;
            testOut.textContent = t(`✓ 连接成功 (${res.latency_ms}ms，发现 ${count} 个模型)`, `✓ OK (${res.latency_ms}ms, ${count} models)`);
            const refreshed = await api('/models');
            ctx.updateModels(refreshed.models || []);
            rerender();
          } else {
            testOut.textContent = `✗ ${res.error || 'failed'} (${res.latency_ms}ms)`;
            notify(testOut.textContent, true);
          }
        }, 'btn-ghost btn-sm'),
        action(['编辑', 'Edit'], async () => {
          await ensureCatalog();
          openForm(cachedCustomSpecs[m.name] || { id: m.name, label: m.label, base_url: m.base_url, protocol: m.protocol, vendor_family: m.vendor_family, default_model: m.default_model, requires_api_key: m.requires_api_key });
        }, 'btn-ghost btn-sm'),
        action(['删除', 'Delete'], async () => {
          const res = await api('/providers/' + encodeURIComponent(m.name), undefined, { method: 'DELETE' });
          delete (ctx._customProviderSpecs || {})[m.name];
          ctx.updateModels(res.models || []);
          notify([`已删除 ${m.label} 并清理对应密钥`, `Deleted ${m.label} and wiped key`]);
          rerender();
        }, 'btn-ghost btn-sm danger-text')
      ],
      extraFooter: testOut
    });
    listHost.append(card);
  }
  return section;
}
