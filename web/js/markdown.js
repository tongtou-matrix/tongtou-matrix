import { copy, el } from './dom.js';
import { t } from './i18n.js';

function appendInline(parent, text) {
  const regex = /(\[[^\]\n]{1,240}\]\([^)\s]{1,1024}\)|\*\*[^*\n]{1,600}\*\*|`[^`\n]{1,600}`|\*[^*\n]{1,400}\*)/g;
  let last = 0;
  let match;
  while ((match = regex.exec(text)) !== null) {
    if (match.index > last) parent.append(document.createTextNode(text.slice(last, match.index)));
    const token = match[0];
    if (token.startsWith('[') && token.includes('](') && token.endsWith(')')) {
      const splitIdx = token.indexOf('](');
      const label = token.slice(1, splitIdx);
      const url = token.slice(splitIdx + 2, -1);
      if (/^https?:\/\//i.test(url)) {
        const a = el('a', 'md-link', label);
        a.href = url;
        a.title = url;
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
        parent.append(a);
      } else {
        const chip = el('code', 'inline-code', label);
        chip.title = url.replace(/^file:\/\//, '');
        parent.append(chip);
      }
    } else if (token.startsWith('**') && token.endsWith('**')) {
      parent.append(el('strong', '', token.slice(2, -2)));
    } else if (token.startsWith('`') && token.endsWith('`')) {
      parent.append(el('code', 'inline-code', token.slice(1, -1)));
    } else if (token.startsWith('*') && token.endsWith('*')) {
      parent.append(el('em', '', token.slice(1, -1)));
    }
    last = regex.lastIndex;
  }
  if (last < text.length) parent.append(document.createTextNode(text.slice(last)));
}

export function renderMarkdown(container, rawText) {
  const frag = document.createDocumentFragment();
  const lines = String(rawText || '').replace(/\r\n/g, '\n').split('\n');
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    if (line.trim().startsWith('```')) {
      const lang = line.trim().slice(3).trim() || 'code';
      const codeLines = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      const codeText = codeLines.join('\n');
      frag.append(el('div', 'md-code',
        el('div', 'md-code-head', el('span', '', lang), copy(codeText, ['复制', 'Copy'])),
        el('pre', '', el('code', '', codeText))));
      continue;
    }
    if (!line.trim()) { i++; continue; }

    const hMatch = /^(#{1,4})\s+(.*)$/.exec(line);
    if (hMatch) {
      const level = Math.min(4, hMatch[1].length);
      const h = el('h' + (level + 1), 'md-h');
      appendInline(h, hMatch[2].trim());
      frag.append(h);
      i++;
      continue;
    }
    if (/^([-*_])\1{2,}\s*$/.test(line.trim())) {
      frag.append(el('hr', 'md-hr'));
      i++;
      continue;
    }
    if (line.trim().startsWith('>')) {
      const quoteLines = [];
      while (i < lines.length && lines[i].trim().startsWith('>')) {
        quoteLines.push(lines[i].trim().replace(/^>\s?/, ''));
        i++;
      }
      const bq = el('blockquote', 'md-quote');
      appendInline(bq, quoteLines.join(' '));
      frag.append(bq);
      continue;
    }
    if (/^\s*[-*•]\s+/.test(line)) {
      const ul = el('ul', 'md-list');
      while (i < lines.length && /^\s*[-*•]\s+/.test(lines[i])) {
        const li = el('li', '');
        appendInline(li, lines[i].replace(/^\s*[-*•]\s+/, ''));
        ul.append(li);
        i++;
      }
      frag.append(ul);
      continue;
    }
    if (/^\s*\d+\.\s+/.test(line)) {
      const ol = el('ol', 'md-list');
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        const li = el('li', '');
        appendInline(li, lines[i].replace(/^\s*\d+\.\s+/, ''));
        ol.append(li);
        i++;
      }
      frag.append(ol);
      continue;
    }
    const paraLines = [];
    while (i < lines.length && lines[i].trim() &&
      !lines[i].trim().startsWith('```') &&
      !/^#{1,4}\s+/.test(lines[i]) &&
      !lines[i].trim().startsWith('>') &&
      !/^\s*[-*•]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i])) {
      paraLines.push(lines[i]);
      i++;
    }
    const p = el('p', 'md-p');
    appendInline(p, paraLines.join('\n'));
    frag.append(p);
  }
  container.replaceChildren(frag);
}

function normalizeTraceLine(line) {
  if (line === '● Bus -> teammates') return t('⇄ 正在征询其他审席…', '⇄ Consulting other seats…');
  const m = /^▸\s+([A-Za-z0-9_.-]+)(?::\s*(.*))?$/.exec(line);
  if (!m) return line;
  const tool = m[1];
  const arg = (m[2] || '').trim();
  const map = {
    run_command: 'Ran', Bash: 'Ran', command_execution: 'Ran',
    read_file: 'Read', view_file: 'Read', Read: 'Read',
    grep_search: 'Searched', find_by_name: 'Searched', Grep: 'Searched', Glob: 'Searched',
    list_dir: 'Listed', LS: 'Listed',
    edit_file: 'Edited', write_file: 'Edited', write_to_file: 'Edited'
  };
  const verb = map[tool] || `Ran ${tool}`;
  return arg ? `● ${verb} (${arg})` : `● ${verb}`;
}

export function renderReasonTrace(wrap, rawText, { hasAnswer = false, isLive = false } = {}) {
  if (!wrap) return;
  const raw = String(rawText || '').replace(/\r\n/g, '\n');
  if (!raw.trim()) {
    wrap.hidden = true;
    wrap.replaceChildren();
    return;
  }
  wrap.hidden = false;
  const prevDetails = [...wrap.querySelectorAll('details.thought-inline')];
  const toggled = prevDetails.map(d => (d.dataset.userToggled === '1' ? d.open : null));

  const frag = document.createDocumentFragment();
  const lines = raw.split('\n');
  let prose = [];
  let detIdx = 0;

  const flushProse = () => {
    if (!prose.length) return;
    const txt = prose.join('\n').trim();
    prose = [];
    if (!txt) return;
    const idx = detIdx++;
    const first = txt.split('\n')[0].trim();
    const preview = first.length > 60 ? first.slice(0, 60) + '…' : first;
    const sum = el('summary', 'thought-inline-sum',
      isLive && !hasAnswer ? `${t('思考中', 'Thinking')} · ${preview}` : `${t('思考过程', 'Thought')} · ${preview}`);
    const det = el('details', 'thought-inline', sum, el('div', 'trace-prose', txt));
    if (toggled[idx] !== undefined && toggled[idx] !== null) {
      det.open = toggled[idx];
      det.dataset.userToggled = '1';
    } else if (isLive && !hasAnswer) {
      det.open = true;
    }
    sum.addEventListener('click', () => { det.dataset.userToggled = '1'; });
    frag.append(det);
  };

  for (const rawLine of lines) {
    const trimmed = rawLine.trim();
    if (!trimmed) { if (prose.length) prose.push(''); continue; }
    const line = normalizeTraceLine(trimmed);
    if (line.startsWith('⇄ ') || line.startsWith('✓ ') || line.startsWith('⚠ ')) {
      flushProse();
      const ch = line[0];
      const cls = ch === '✓' ? 'is-ok' : (ch === '⚠' ? 'is-warn' : 'is-mesh');
      frag.append(el('div', 'trace-row', el('span', `trace-dot ${cls}`, ch), el('span', '', line.slice(2).trim())));
      continue;
    }
    if (line.startsWith('● ')) {
      flushProse();
      frag.append(el('div', 'trace-row', el('span', 'trace-dot is-ok', '●'), el('span', 'trace-verb', line.slice(2))));
      continue;
    }
    prose.push(rawLine);
  }
  flushProse();
  wrap.replaceChildren(frag);
}
