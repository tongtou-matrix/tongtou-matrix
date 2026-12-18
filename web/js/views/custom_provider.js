import { api } from '../api.js';
import { action, check, el, field, notify } from '../dom.js';
import { localize, t } from '../i18n.js';

function parseHeadersText(text) {
  const out = {};
  for (const raw of (text || '').split('\n')) {
    const line = raw.trim();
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

export async function ensureProviderCatalog(store) {
  const res = await api('/providers');
  store.state.providerTemplates = res.templates || [];
  const specs = {};
  for (const c of (res.custom || [])) specs[c.id] = c;
  store.state.customProviderSpecs = specs;
}

export function renderCustomProviderForm({ store, existingSpec = null, onDone, onCancel }) {
  const isEdit = Boolean(existingSpec);
  const spec = existingSpec || {
    id: '', label: '', vendor_family: '', protocol: 'openai_chat',
    base_url: '', auth: 'bearer', auth_header_name: '',
    requires_api_key: true, default_model: '', proxy_mode: 'none', proxy_url: '',
    allow_private_ip: false, extra_headers: null
  };

  const idIn = Object.assign(el('input', 'input input-sm mono'), { value: spec.id || '', disabled: isEdit });
  localize(idIn, 'placeholder', ['如 my-gateway', 'e.g. my-gateway']);

  const labelIn = Object.assign(el('input', 'input input-sm'), { value: spec.label || '' });
  localize(labelIn, 'placeholder', ['如 OpenRouter', 'e.g. OpenRouter']);

  const protoSel = el('select', 'select select-sm',
    ...[
      ['openai_chat', 'OpenAI Chat (/chat/completions)'],
      ['openai_responses', 'OpenAI Responses (/responses)'],
      ['anthropic_messages', 'Anthropic Messages (/v1/messages)']
    ].map(([v, l]) => Object.assign(el('option', '', l), { value: v, selected: (spec.protocol || 'openai_chat') === v })));

  const urlIn = Object.assign(el('input', 'input input-sm mono'), { value: spec.base_url || '' });
  localize(urlIn, 'placeholder', ['https://api.example.com/v1', 'https://api.example.com/v1']);

  const modelIn = Object.assign(el('input', 'input input-sm mono'), { value: spec.default_model || '' });
  localize(modelIn, 'placeholder', ['如 gpt-4.1-mini', 'e.g. gpt-4.1-mini']);

  const vendorIn = Object.assign(el('input', 'input input-sm'), { value: spec.vendor_family || '' });
  localize(vendorIn, 'placeholder', ['如 openai / anthropic / gateway', 'e.g. openai / anthropic']);

  const authSel = el('select', 'select select-sm',
    ...[
      ['bearer', 'Bearer Token'],
      ['x-api-key', 'x-api-key'],
      ['header', 'Custom Header'],
      ['none', 'None']
    ].map(([v, l]) => Object.assign(el('option', '', l), { value: v, selected: (spec.auth || 'bearer') === v })));

  const authHdrIn = Object.assign(el('input', 'input input-sm mono'), { value: spec.auth_header_name || '' });
  localize(authHdrIn, 'placeholder', ['如 api-key', 'e.g. api-key']);
  const authHdrField = field(['自定义认证头', 'Auth header'], authHdrIn);
  authHdrField.hidden = authSel.value !== 'header';
  authSel.onchange = () => { authHdrField.hidden = authSel.value !== 'header'; };

  const reqKeyCb = Object.assign(document.createElement('input'), { type: 'checkbox', checked: spec.requires_api_key !== false });
  const privCb = Object.assign(document.createElement('input'), { type: 'checkbox', checked: Boolean(spec.allow_private_ip) });

  const proxySel = el('select', 'select select-sm',
    ...[
      ['none', '不使用代理 / None'],
      ['env', '环境变量 / Env'],
      ['explicit', '指定代理 / Explicit']
    ].map(([v, l]) => Object.assign(el('option', '', l), { value: v, selected: (spec.proxy_mode || 'none') === v })));

  const proxyUrlIn = Object.assign(el('input', 'input input-sm mono'), { value: spec.proxy_url || '' });
  localize(proxyUrlIn, 'placeholder', ['http://127.0.0.1:7890', 'http://127.0.0.1:7890']);
  const proxyUrlField = field(['代理 URL', 'Proxy URL'], proxyUrlIn);
  proxyUrlField.hidden = proxySel.value !== 'explicit';
  proxySel.onchange = () => { proxyUrlField.hidden = proxySel.value !== 'explicit'; };

  const hdrsArea = Object.assign(el('textarea', 'textarea mono text-xs'), {
    rows: 2,
    value: formatHeadersText(spec.extra_headers)
  });
  localize(hdrsArea, 'placeholder', ['每行一条 Key: Value', 'One Key: Value per line']);

  const tplRow = el('div', 'template-chips');
  if (!isEdit && Array.isArray(store.state.providerTemplates)) {
    for (const tpl of store.state.providerTemplates) {
      const chip = el('button', 'btn btn-ghost btn-xs', tpl.spec.label || tpl.spec.id);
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

  const saveBtn = action(isEdit ? ['保存修改', 'Save'] : ['创建端点', 'Create'], async () => {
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
    store.state.customProviderSpecs[res.provider.id] = res.provider;
    store.setModels(res.models || []);
    notify([isEdit ? '已更新端点' : '已创建自定义端点，请填入 API Key 后启用', isEdit ? 'Provider updated' : 'Provider created']);
    onDone(res.provider);
  }, 'btn btn-primary btn-sm');

  const cancelBtn = el('button', 'btn btn-ghost btn-sm', ['取消', 'Cancel']);
  cancelBtn.type = 'button';
  cancelBtn.onclick = onCancel;

  const advanced = el('details', 'fold',
    el('summary', '', ['高级选项（厂商族、认证方式、代理、请求头）', 'Advanced options']),
    el('div', 'stack-sm',
      el('div', 'form-grid-2',
        field(['逻辑厂商族', 'Vendor family'], vendorIn),
        field(['认证方式', 'Auth mode'], authSel),
        authHdrField,
        field(['代理策略', 'Proxy mode'], proxySel),
        proxyUrlField),
      el('div', 'row wrap',
        check(['需要 API Key', 'Requires API key'], reqKeyCb),
        check(['允许私网 IP / LAN HTTP', 'Allow private IP / LAN HTTP'], privCb)),
      field(['自定义请求头', 'Extra headers'], hdrsArea)));

  return el('div', 'card stack-sm',
    el('strong', '', isEdit ? [`编辑：${spec.id}`, `Edit: ${spec.id}`] : ['添加自定义 API 端点', 'Add Custom API']),
    !isEdit && tplRow.childElementCount ? el('div', 'stack-xs',
      el('span', 'text-xs text-muted', ['快速填充模板：', 'Templates:']), tplRow) : null,
    el('div', 'form-grid-2',
      field(['唯一 ID', 'ID'], idIn),
      field(['显示名称', 'Label'], labelIn),
      field(['协议', 'Protocol'], protoSel),
      field(['默认模型 ID', 'Default model'], modelIn)),
    field(['Base URL', 'Base URL'], urlIn),
    advanced,
    el('div', 'row-sm', saveBtn, cancelBtn));
}
