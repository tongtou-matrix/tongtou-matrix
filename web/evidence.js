import { action, api, el, field, icon, localize, receipt, t } from './api.js';

const maxFile = 16 * 1024 * 1024;

function picker(label, multiple = false) {
  const input = el('input');
  input.type = 'file';
  input.multiple = multiple;
  const names = el('span', 'mono');
  input.onchange = () => {
    names.textContent = Array.from(input.files, file => file.name).join(' · ');
  };
  const view = el('label', 'drop', el('strong', 'row', icon('upload'), label), names, input);
  return { input, view };
}

function pack(ctx, selectPack) {
  const { input, view } = picker(['选择本机文件', 'Choose a local file']);
  const result = el('div');
  input.addEventListener('change', () => result.replaceChildren());
  const submit = action(['打包并签名', 'Pack and sign'], async () => {
    const file = input.files[0];
    if (!file) throw new Error(t('请先选择文件。', 'Choose a file first.'));
    if (file.size > maxFile) throw new Error(t('文件超过 16 MiB。', 'File exceeds 16 MiB.'));
    const reserved = ['manifest.json', 'rollback.json', 'summary.md', 'trust-anchor.json', 'transcript.key'];
    if (!/^[a-z0-9][a-z0-9._-]{0,63}$/i.test(file.name) || file.name.includes('..') ||
        reserved.includes(file.name.toLowerCase())) {
      throw Error(t('文件名无效或已保留，请重命名后再试。', 'Invalid or reserved filename. Rename it and try again.'));
    }
    const data = new FormData();
    data.append('file', file);
    input.disabled = true;
    result.replaceChildren();
    try {
      const sealed = await api('/pack', data);
      result.replaceChildren(receipt(sealed));
      await ctx.refresh();
      selectPack(sealed.pack_id);
    } finally {
      input.disabled = false;
    }
  }, 'primary', 'shield');

  return el('section', 'panel stack',
    el('div', 'spread', el('h2', '', ['打包', 'Pack']), el('span', 'badge', '≤ 16 MiB')),
    view, el('p', 'muted', ['文件须已脱敏。文件名限 64 位，以英文字母或数字开头，可含短横线、下划线和不连续的点。',
      'Use a redacted file. Name ≤64 characters, starting with A–Z or 0–9. Also accepts -, _ and single dots.']),
    el('div', 'row', submit), result);
}

function fileSet(files, anchor, pin) {
  if (!files.length || !anchor || !pin) {
    throw new Error(t('请选择包内文件、独立锚文件并填写锚摘要。', 'Select the pack files and separate anchor, then enter the digest.'));
  }
  if (anchor.size > 65536 || files.length > 31 || files.some(file => file.size > maxFile) ||
      files.reduce((size, file) => size + file.size, anchor.size) >= 2 * maxFile) {
    throw new Error(t('最多 31 个文件，每个 ≤ 16 MiB，锚 ≤ 64 KiB，总请求 ≤ 32 MiB。',
      'Up to 31 files of 16 MiB each, a 64 KiB anchor and a 32 MiB request limit.'));
  }
  const data = new FormData();
  data.append('anchor_sha256', pin);
  data.append('anchor', anchor);
  for (const file of files) data.append('file', file);
  return data;
}

function report(data) {
  const row = (key, value, style = 'mono') =>
    el('div', 'spread', el('span', 'muted', key), el('strong', style, value));
  const test = (key, ok) => row(key, ok ? ['通过', 'Pass'] : ['未通过', 'Not verified'], ok ? 'good' : 'danger');
  return el('section', 'inset stack',
    row(['验真结果', 'Verification'], data.status, data.status === 'LOCAL_PASS' ? 'good' : 'danger'),
    row(['格式', 'Format'], data.schema_ver || '—'),
    test(['完整性', 'Integrity'], data.integrity_ok),
    test(['签名', 'Signature'], data.signature_ok),
    test(['锚匹配', 'Anchor match'], data.anchor_match),
    row(['时效性', 'Freshness'], data.freshness),
    row('official_pass', String(data.official_pass)));
}

function refreshPacks(list, history) {
  const { packs = [], audit } = history;
  const previous = list.value;
  const ids = new Set(packs);
  const newest = (audit.entries || []).findLast(e => e.kind === 'pack' && ids.has(e.task_id));
  list.replaceChildren();
  for (const id of packs) list.add(new Option(id, id));
  if (!packs.length) {
    const empty = el('option', '', ['暂无证据包', 'No stored packs']);
    empty.value = '';
    list.add(empty);
  }
  list.disabled = !packs.length;
  list.value = ids.has(previous) ? previous : newest?.task_id || packs[0] || '';
  return previous !== list.value;
}

function verifyPayload(stored, list, files, anchor, digest) {
  const pin = digest.value.trim().toLowerCase();
  if (pin && !/^[a-f0-9]{64}$/.test(pin)) {
    throw new Error(t('锚摘要应为 64 位十六进制。', 'Enter a 64-digit hexadecimal digest.'));
  }
  if (stored.hidden) return fileSet([...files.input.files], anchor.input.files[0], pin);
  if (!list.value) throw new Error(t('请先选择包。', 'Choose a pack first.'));
  return { pack_id: list.value, anchor_sha256: pin || undefined };
}

function verifier(ctx) {
  const list = el('select', 'mono');
  const stored = field(['已封存证据包', 'Stored pack'], list);
  const files = picker(['选择包内全部文件', 'Choose all files inside the pack'], true);
  const anchor = picker(['选择独立锚文件', 'Choose the separate anchor file']);
  const uploads = el('div', 'stack', files.view, anchor.view);
  const digest = el('input', 'mono');
  digest.spellcheck = false;
  digest.autocomplete = 'off';
  const result = el('div');
  let revision = 0;
  function invalidate() {
    revision++;
    result.replaceChildren();
  }
  function switchSource(upload) {
    stored.hidden = upload;
    uploads.hidden = !upload;
    for (const [button, active] of [[local, !upload], [external, upload]]) {
      button.classList.toggle('active', active);
      button.setAttribute('aria-pressed', String(active));
    }
    localize(digest, 'placeholder', upload ? ['粘贴独立锚的 64 位摘要', 'Paste the 64-digit digest']
      : ['留空则使用审计链中的锚摘要', 'Leave empty to use the audit chain digest']);
    digest.value = '';
    invalidate();
  }

  const local = action(['历史包', 'History'], () => stored.hidden && switchSource(false));
  const external = action(['文件集', 'Upload'], () => uploads.hidden && switchSource(true));
  const submit = action(['验真', 'Verify'], async () => {
    invalidate();
    const current = revision;
    const data = await api('/verify', verifyPayload(stored, list, files, anchor, digest));
    if (revision === current) result.replaceChildren(report(data));
  }, 'primary', 'shield');
  const view = el('section', 'panel stack',
    el('div', 'spread', el('h2', '', ['验真', 'Verify']), el('div', 'segmented', local, external)),
    stored, uploads, field(['锚 SHA-256', 'Anchor SHA-256'], digest), el('div', 'row', submit), result);
  view.oninput = invalidate;
  list.onchange = () => switchSource(false);
  switchSource(false);

  function refresh() {
    if (refreshPacks(list, ctx.history) && !stored.hidden) switchSource(false);
  }
  return { view, refresh, selectPack(id) { list.value = id; switchSource(false); } };
}

function experiment() {
  const result = el('div');
  const test = action(['改动样本并验真', 'Alter sample and verify'], async () => {
    result.replaceChildren();
    const data = await api('/demo/tamper', { tamper: true });
    const sample = (line, hash) => el('div', 'inset', el('strong', 'mono', line), el('p', 'muted mono', hash));
    result.replaceChildren(el('div', 'stack',
      el('div', 'grid cols2', sample(data.before, data.original_sha256), sample(data.after, data.sha256)),
      data.verified ? el('strong', 'danger', ['未拦截', 'Not detected'])
        : el('strong', 'good', ['已拦截，清单 SHA-256 不匹配。', 'Rejected due to a manifest SHA-256 mismatch.'])));
  }, '', 'sparkles');
  return el('details', 'panel', el('summary', '', ['1 字节篡改实验', 'One-byte tamper experiment']),
    el('div', 'stack', el('p', 'muted', ['只修改临时样本中的 manifest.json，保留你的证据包原样。',
      'Only the temporary sample manifest.json changes. Your packs stay intact.']), el('div', 'row', test), result));
}

export function evidence(root, ctx) {
  const verify = verifier(ctx);
  root.append(el('h1', '', ['证据', 'Evidence']),
    el('div', 'grid cols2', pack(ctx, verify.selectPack), verify.view), experiment());
  verify.refresh();
  return verify.refresh;
}
