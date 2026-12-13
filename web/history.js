import { action, api, copy, el, icon, notify } from './api.js';

export function renderMCPDrawer(container, ctx) {
  const mcp = ctx.mcp || {};
  const hist = ctx.history || {};
  const audit = hist.audit || { count: 0, valid: true };
  const tr = hist.transcript || { session_count: 0 };

  const snippetCard = (title, text) => el('div', 'drawer-card stack-xs',
    el('div', 'row spread', el('strong', '', title), copy(text, ['复制配置', 'Copy'])),
    el('pre', 'code-mini', text));

  const checkOut = el('div', 'stack-xs');
  const checkBtn = action(['测试本机 MCP 连通性', 'Run MCP self-check'], async () => {
    const res = await api('/mcp/selfcheck', {});
    checkOut.replaceChildren(el('div', 'seal-receipt is-ok',
      el('div', 'row good', icon('check'), el('strong', '', ['MCP 协议校验通过', 'MCP protocol verified'])),
      el('code', 'mono-xs', `protocol ${res.protocolVersion || 'ok'} · ${(res.tools || []).join(', ')}`)));
  }, 'btn-primary btn-sm', 'play');

  const trOut = el('div', 'stack-xs');
  const exportBtn = action(['导出加密会话备份', 'Export encrypted backup'], async () => {
    const res = await api('/transcript/export', { scope: 'latest' });
    const blob = new Blob([JSON.stringify(res, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = Object.assign(document.createElement('a'), { href: url, download: 'tongtou-transcript.json' });
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    notify(['已导出加密会话文件', 'Encrypted transcript exported']);
  }, 'btn-ghost btn-sm', 'download');

  const purgeBtn = action(['清空加密会话', 'Purge transcripts'], async () => {
    await api('/transcript/purge', { confirm: true });
    await ctx.refreshHistory();
    notify(['已清空本地加密会话', 'Local transcripts purged']);
    renderMCPDrawer(container, ctx);
  }, 'btn-ghost btn-sm danger-text', 'trash');

  container.replaceChildren(
    el('p', 'drawer-lead', [
      '把 Tongtou Matrix 的只读脱敏与验真能力一键接入 Claude Code、Codex 或 Cursor。',
      'Connect Tongtou Matrix read-only redaction and verification directly into Claude Code, Codex, or Cursor.'
    ]),
    el('div', 'drawer-section stack-sm',
      el('div', 'row spread', el('h3', '', ['一键接入配置', 'Client Config Snippets']), checkBtn),
      checkOut,
      mcp.claude ? snippetCard('Claude Code / Cursor (JSON)', JSON.stringify(mcp.claude, null, 2)) : null,
      mcp.codex_toml ? snippetCard('Codex CLI (~/.codex/config.toml)', mcp.codex_toml) : null),
    el('div', 'drawer-section stack-sm',
      el('h3', '', ['本机防篡改审计账本', 'Local Tamper-Evident Audit Ledger']),
      el('div', 'drawer-card stack-xs',
        el('div', 'row spread',
          el('span', '', ['审计链状态', 'Audit Chain']),
          el('span', 'status-pill ' + (audit.valid ? 'is-ready' : 'is-bad'),
            el('span', 'dot'),
            audit.valid ? [`完整 · ${audit.count} 条记录`, `Valid · ${audit.count} entries`] : ['校验异常', 'Broken'])),
        el('div', 'row spread',
          el('span', 'muted small', [`加密会话数：${tr.session_count || 0}`, `Encrypted sessions: ${tr.session_count || 0}`]),
          el('div', 'row-sm', exportBtn, purgeBtn)),
        trOut)),
    (ctx.envelopes?.length ? el('details', 'drawer-card',
      el('summary', 'small', [`底层多向通信信封诊断 (${ctx.envelopes.length} 条 pkg/protocol v1)`, `Background Protocol Envelopes (${ctx.envelopes.length})`]),
      el('div', 'stack-xs', ...ctx.envelopes.slice(-20).map(env =>
        el('code', 'mono-xs', `[${env.kind}] ${env.from_seat} → ${env.to_seat} · ${(env.artifact_sha256 || '').slice(0, 12)}`)))) : null)
  );
}
