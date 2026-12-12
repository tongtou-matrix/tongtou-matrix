import { action, api, copy, el, field, localize, t } from './api.js';

function eventRow(entry) {
  const label = el('summary', 'mono',
    el('span', 'muted', '#' + entry.chain_seq + '  '),
    el('strong', '', entry.kind), '  ', entry.task_id);
  return el('details', 'inset', label, el('div', 'stack',
    el('span', 'muted', ['事件序号', 'Event number'], ' · ' + entry.event_seq),
    el('code', 'mono', entry.summary),
    el('span', 'muted', ['前一条摘要', 'Previous hash']),
    el('code', 'mono', entry.prev_hash || '—'),
    el('span', 'muted', ['本条摘要', 'Entry hash']),
    el('code', 'mono', entry.entry_hash)));
}

function auditChain(audit) {
  const { count, valid, latest_hash: hash, entries = [] } = audit;
  const status = valid ? el('span', 'badge good', ['链有效', 'Valid'])
    : el('span', 'badge danger', ['链验证失败', 'Invalid chain']);
  const panel = el('section', 'panel stack',
    el('div', 'spread', el('h2', '', ['SHA-256 审计链', 'SHA-256 audit chain']), status),
    el('div', 'spread', el('span', 'muted', ['链头摘要', 'Latest hash']), hash ? copy(hash) : null),
    el('code', 'mono audit-head', hash || '—'),
    el('div', 'spread', el('h3', '', ['审计事件', 'Audit events']), el('span', 'badge', String(count ?? '—'))));
  if (!valid) {
    panel.append(el('p', 'danger', ['审计链无法验证，历史记录不可用。',
      'History is unavailable because the audit chain failed verification.']));
  } else if (!entries.length) {
    panel.append(el('p', 'muted', ['运行任务或封存文件后，事件会出现在这里。',
      'Run a task or seal a file to see events here.']));
  } else {
    for (const entry of [...entries].reverse()) panel.append(eventRow(entry));
  }
  return panel;
}

async function exportSession(scope, output) {
  const data = await api('/transcript/export', scope);
  if (!data.redacted) throw new Error(t('导出未脱敏。', 'Export was not redacted.'));
  const json = JSON.stringify(data.records, null, 2);
  output.replaceChildren(el('div', 'stack',
    el('div', 'spread', el('strong', '', ['脱敏 JSON', 'Redacted JSON']),
      el('div', 'row', copy(json), action(['关闭', 'Close'], () => output.replaceChildren(), 'quiet'))),
    el('pre', 'mono', json)));
}

async function previewPurge(scope, output, ctx) {
  const preview = await api('/transcript/purge-preview', scope);
  const item = preview.targets?.[0];
  if (preview.targets?.length !== 1 || item.session_id !== scope.session_id || !preview.scope_digest) {
    throw new Error(t('会话已变更，请刷新记录。', 'Session changed. Refresh history.'));
  }
  const remove = action(['确认清理', 'Confirm purge'], async () => {
    const row = output.closest('article');
    row.inert = true;
    output.replaceChildren();
    try {
      await api('/transcript/purge', { ...scope, scope_digest: preview.scope_digest, confirm: true });
      await ctx.refresh();
    } finally {
      row.inert = false;
    }
  }, 'danger', 'trash');
  output.replaceChildren(el('div', 'stack',
    el('strong', 'danger', ['将永久删除此会话', 'Permanently delete this session']),
    el('code', 'mono', item.session_id),
    el('span', '', [item.count + ' 条记录', item.count + ' records'], ' · ' + item.bytes + ' B'),
    el('p', 'muted', ['审计链会保留。系统快照中可能仍有副本。',
      'The audit chain stays intact. OS snapshots may retain copies.']),
    el('div', 'row', action(['取消', 'Cancel'], () => output.replaceChildren()), remove)));
}

function sessionRow(session, ctx) {
  const scope = { session_id: session.session_id };
  const output = el('div');
  const time = new Date(session.updated_at_unix * 1000).toISOString().replace('T', ' ').replace('.000Z', ' UTC');
  const protection = session.encrypted ? el('span', 'badge good', 'AEAD')
    : el('span', 'badge danger', ['未加密', 'Unencrypted']);
  const show = action(['脱敏导出', 'Export redacted'], async () => {
    preview.disabled = true;
    output.replaceChildren();
    try { await exportSession(scope, output); }
    finally { preview.disabled = false; }
  }, '', 'download');
  const preview = action(['预览清理', 'Preview purge'], async () => {
    show.disabled = true;
    output.replaceChildren();
    try { await previewPurge(scope, output, ctx); }
    finally { show.disabled = false; }
  }, 'quiet', 'trash');
  return el('article', 'inset stack',
    el('div', 'spread', el('strong', 'mono', session.session_id), protection),
    el('span', 'muted', [session.records + ' 条记录', session.records + ' records'], ' · ' + time),
    el('div', 'row', show, preview), output);
}

function sessions(rows, ctx) {
  const panel = el('section', 'panel stack',
    el('div', 'spread', el('h2', '', ['本地加密会话', 'Encrypted sessions']),
      el('span', 'badge', String(rows?.length ?? '—'))),
    el('p', 'muted', ['默认目录', 'Default directory'], ' · ', el('code', 'mono', '~/.tongtou/transcript/')));
  if (!rows) panel.append(el('p', 'warn', ['会话不可用。', 'Sessions unavailable.']));
  else if (!rows.length) panel.append(el('p', 'muted', ['在工作台勾选「写入加密本地会话」再运行任务。',
    'Enable encrypted transcripts in Workbench before running a task.']));
  else {
    for (const row of [...rows].sort((a, b) => b.updated_at_unix - a.updated_at_unix)) {
      panel.append(sessionRow(row, ctx));
    }
  }
  return panel;
}

function logScrubber() {
  const input = el('textarea', 'mono');
  input.rows = 4;
  input.spellcheck = false;
  input.autocomplete = 'off';
  localize(input, 'placeholder', ['粘贴需要脱敏的日志…', 'Paste a log to redact…']);
  const output = el('div');
  input.oninput = () => output.replaceChildren();
  const sample = action(['填入示例', 'Use example'], () => {
    input.value = 'INFO task=demo\nDEBUG password=synthetic-demo\nWARN /Users/example/private/plan.txt';
    output.replaceChildren();
  }, 'quiet');
  const scrub = action(['脱敏日志', 'Redact log'], async () => {
    const text = input.value;
    if (!text.trim()) throw new Error(t('先输入日志。', 'Enter a log first.'));
    output.replaceChildren();
    const { redacted, changed } = await api('/redact', { text });
    if (text !== input.value) return;
    const status = changed ? ['已脱敏', 'Redacted'] : ['未改动', 'Unchanged'];
    output.replaceChildren(el('div', 'inset stack',
      el('div', 'spread', el('strong', '', status), copy(redacted)), el('pre', 'mono', redacted)));
  }, '', 'sparkles');
  return el('section', 'panel stack', el('h2', '', ['日志脱敏', 'Log redaction']),
    field(['原始日志', 'Raw log'], input), el('div', 'spread', sample, scrub), output);
}

export function history(root, ctx) {
  const audit = el('div');
  const library = el('div');
  root.append(el('div', 'spread', el('h1', '', ['记录', 'History & Audit']),
    action(['刷新记录', 'Refresh history'], () => ctx.refresh(), '', 'refresh')),
    el('div', 'grid cols2', audit, el('div', 'stack', library, logScrubber())));
  function refresh() {
    audit.replaceChildren(auditChain(ctx.history.audit));
    library.replaceChildren(sessions(ctx.history.sessions, ctx));
  }
  refresh();
  return refresh;
}
