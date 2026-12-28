import { action, api, el, icon, notify, receipt } from './api.js';
import { prReplyCard } from './pr_reply.js';

function verifyBadge(report) {
  const ok = report.status === 'LOCAL_PASS';
  return el('div', 'seal-receipt ' + (ok ? 'is-ok' : 'is-bad'),
    el('div', 'row ' + (ok ? 'good' : 'bad'), icon('shield'),
      el('strong', '', ok
        ? ['验证通过 · 内容完好未被篡改', 'Verified · Intact & untampered']
        : ['验真拦截 · 检测到内容被篡改或指纹不匹配', 'Rejected · Tampering or anchor mismatch detected'])),
    el('details', 'tech-details',
      el('summary', '', ['查看底层密码学校验细节', 'Show cryptographic details']),
      el('div', 'kv-grid',
        el('span', 'muted', ['状态', 'Status']), el('code', '', report.status),
        el('span', 'muted', ['签名', 'Signature']), el('code', '', String(report.signature_ok)),
        el('span', 'muted', ['锚点匹配', 'Anchor Match']), el('code', '', String(report.anchor_match)),
        el('span', 'muted', ['完整性', 'Integrity']), el('code', '', String(report.integrity_ok)))));
}

export function renderSealDrawer(container, ctx) {
  const resultBox = el('div', 'stack');

  // 1. Seal a local file
  const sealInput = el('input', 'hidden-input');
  sealInput.type = 'file';
  const sealBtn = action(['选择本机文件并加盖封条', 'Pick a file to seal'], () => sealInput.click(), 'btn-primary', 'upload');
  sealInput.onchange = async () => {
    const file = sealInput.files?.[0];
    sealInput.value = '';
    if (!file) return;
    try {
      const form = new FormData();
      form.append('file', file, file.name);
      const pack = await api('/pack', form);
      resultBox.replaceChildren(receipt(pack));
      notify(['已加盖防篡改封条', 'Sealed locally']);
      await ctx.refreshHistory();
    } catch (err) {
      notify(err.translations || err.message, true);
    }
  };

  // 2. Verify local files
  const verifyInput = el('input', 'hidden-input');
  verifyInput.type = 'file';
  verifyInput.multiple = true;
  const verifyBtn = action(['选择封条包文件验真', 'Pick pack files to verify'], () => verifyInput.click(), 'btn-ghost', 'shield');
  verifyInput.onchange = async () => {
    const files = [...(verifyInput.files || [])];
    verifyInput.value = '';
    if (!files.length) return;
    try {
      const form = new FormData();
      files.forEach(f => form.append('file', f, f.name));
      const report = await api('/verify', form);
      resultBox.replaceChildren(verifyBadge(report));
    } catch (err) {
      notify(err.translations || err.message, true);
    }
  };

  // 3. 1-byte tamper experiment
  const tamperBtn = action(['体验“改 1 个字节当场识破”', 'Try 1-byte tamper test'], async () => {
    const res = await api('/demo/tamper', { tamper: true });
    resultBox.replaceChildren(el('div', 'seal-receipt is-bad',
      el('div', 'row bad', icon('shield'), el('strong', '', ['已篡改 1 个字节 → 验真引擎当场拦截 (REJECT)', '1 byte modified → Rejected immediately'])),
      el('p', 'muted small', ['原始文档与篡改后文档指纹不一致，任何悄悄改写结论的行为都会立刻暴露。', 'Even a single flipped byte invalidates the Ed25519 signature immediately.']),
      el('details', 'tech-details',
        el('summary', '', ['对比前后 SHA-256 指纹', 'Compare SHA-256 digests']),
        el('div', 'stack-xs',
          el('span', 'muted small', ['修改前', 'Before']), el('code', 'digest', res.original_sha256),
          el('span', 'muted small', ['修改 1 字节后', 'After (1 byte flipped)']), el('code', 'digest', res.tampered_sha256)))));
  }, 'btn-ghost', 'zap');

  // Saved seals list
  const packsList = el('div', 'stack-sm');
  const packs = ctx.history?.packs || [];
  if (!packs.length) {
    packsList.append(el('p', 'muted small', ['还没有已保存的封条。你可以在对话结束后点顶部“封存证明”，或上方直接选择本机文件。', 'No seals yet. Click "Seal Proof" after a run or upload a file above.']));
  } else {
    for (const id of packs.slice(0, 12)) {
      packsList.append(el('div', 'list-row',
        el('code', 'mono-sm', id),
        action(['立即验真', 'Verify'], async () => {
          const report = await api('/verify', { pack_id: id });
          resultBox.replaceChildren(verifyBadge(report));
        }, 'btn-ghost btn-sm', 'check')));
    }
  }

  container.replaceChildren(
    el('p', 'drawer-lead', [
      '给重要方案、代码结论或本机文档加盖 Ed25519 数字封条。改 1 个字节就会当场验真失败，全部在你的本机离线完成。',
      'Stamp any important decision, thread, or file with a local Ed25519 seal. Changing even 1 byte breaks verification offline.'
    ]),
    el('div', 'drawer-card stack-sm',
      el('div', 'row wrap', sealBtn, verifyBtn, tamperBtn),
      sealInput, verifyInput),
    resultBox,
    prReplyCard(ctx),
    el('div', 'drawer-section',
      el('h3', '', ['本机已封存列表', 'Saved Local Seals']),
      packsList)
  );
}
