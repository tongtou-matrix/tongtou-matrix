import { notify, roleLabelText } from '../dom.js';

const HISTORY_KEY = 'tongtou_cmd_history_v1';
const FONT_KEY = 'tongtou_pane_fonts_v1';

export function loadCmdHistory() {
  try {
    const arr = JSON.parse(localStorage.getItem(HISTORY_KEY) || '[]');
    return Array.isArray(arr) ? arr.slice(-100) : [];
  } catch {
    return [];
  }
}

export function pushCmdHistory(list, text) {
  const clean = (text || '').trim();
  if (!clean) return list;
  const next = [...list.filter(x => x !== clean), clean].slice(-100);
  try { localStorage.setItem(HISTORY_KEY, JSON.stringify(next)); } catch {}
  return next;
}

export function loadPaneFont() {
  try {
    const n = Number(localStorage.getItem(FONT_KEY));
    return n >= 12 && n <= 20 ? n : 14;
  } catch {
    return 14;
  }
}

export function savePaneFont(size) {
  const clamped = Math.max(12, Math.min(20, size));
  try { localStorage.setItem(FONT_KEY, String(clamped)); } catch {}
  return clamped;
}

export function exportThreadMarkdown(thread) {
  if (!thread || !thread.turns?.length) {
    notify(['当前会话还没有可导出的内容', 'Nothing to export in this thread'], true);
    return;
  }
  const lines = [`# ${thread.title || 'Tongtou Matrix Session'}`, ''];
  if (thread.worktree) lines.push(`- Workspace: \`${thread.worktree}\``, '');
  for (let i = 0; i < thread.turns.length; i++) {
    const turn = thread.turns[i];
    lines.push(`## Turn ${i + 1}`, '', `**User:** ${turn.prompt || ''}`, '');
    for (const st of (turn.seats || [])) {
      lines.push(`### ${roleLabelText(st.role)} · ${st.model || st.route}`, '', st.output || st.error || '', '');
    }
    if (turn.critiques?.length) {
      lines.push('### Cross-Examination', '');
      for (const cr of turn.critiques) {
        lines.push(`#### ${roleLabelText(cr.role)}`, '', cr.output || '', '');
      }
    }
    if (turn.synthesis) {
      lines.push('### Synthesis', '', turn.synthesis, '');
    }
  }
  const blob = new Blob([lines.join('\n')], { type: 'text/markdown;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = Object.assign(document.createElement('a'), {
    href: url,
    download: `${(thread.id || 'session').replace(/[^a-z0-9_-]/gi, '_')}.md`
  });
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
  notify(['已导出 Markdown 报告', 'Exported Markdown report']);
}
