import { copy, el, t } from './api.js';

// Safe DOM-only Markdown renderer (zero innerHTML, zero external dependencies).
const CODE_KW_RE = /\b(func|return|if|else|for|range|switch|case|default|type|struct|interface|package|import|export|const|let|var|async|await|function|class|new|try|catch|throw|finally|def|from|as|with|yield|true|false|null|nil|undefined|error|string|int|bool|void)\b/g;

function appendHighlightedCodeLine(target, line) {
  if (line.length > 2000) {
    target.append(document.createTextNode(line));
    return;
  }
  const trimmed = line.trimStart();
  if (trimmed.startsWith('//') || trimmed.startsWith('# ')) {
    target.append(el('span', 'md-tok-cmt', line));
    return;
  }
  const parts = line.split(/("[^"\\]*(?:\\.[^"\\]*)*"|'[^'\\]*(?:\\.[^'\\]*)*')/g);
  for (const part of parts) {
    if (!part) continue;
    if ((part.startsWith('"') && part.endsWith('"')) || (part.startsWith("'") && part.endsWith("'"))) {
      target.append(el('span', 'md-tok-str', part));
      continue;
    }
    let last = 0;
    let m;
    CODE_KW_RE.lastIndex = 0;
    while ((m = CODE_KW_RE.exec(part)) !== null) {
      if (m.index > last) target.append(document.createTextNode(part.slice(last, m.index)));
      target.append(el('span', 'md-tok-kw', m[0]));
      last = m.index + m[0].length;
    }
    if (last < part.length) target.append(document.createTextNode(part.slice(last)));
  }
}

function buildCodeElement(lang, codeLines) {
  const lower = String(lang || '').toLowerCase();
  const isDiff = lower === 'diff' || lower === 'patch' ||
    (codeLines.some(l => l.startsWith('@@ ')) && codeLines.some(l => l.startsWith('+') || l.startsWith('-')));
  const codeEl = el('code', isDiff ? 'md-diff-code' : '');
  if (isDiff) {
    codeLines.forEach((line, idx) => {
      let cls = 'md-diff-line';
      if (line.startsWith('@@')) cls += ' is-hunk';
      else if (line.startsWith('+++') || line.startsWith('---')) cls += ' is-meta';
      else if (line.startsWith('+')) cls += ' is-add';
      else if (line.startsWith('-')) cls += ' is-del';
      const row = el('span', cls);
      appendHighlightedCodeLine(row, line);
      codeEl.append(row);
      if (idx + 1 < codeLines.length) codeEl.append(document.createTextNode('\n'));
    });
    return codeEl;
  }
  const highlightLangs = new Set(['go', 'golang', 'js', 'javascript', 'ts', 'typescript', 'py', 'python', 'sh', 'bash', 'zsh', 'rust', 'rs', 'json']);
  if (highlightLangs.has(lower) && codeLines.length <= 400) {
    codeLines.forEach((line, idx) => {
      appendHighlightedCodeLine(codeEl, line);
      if (idx + 1 < codeLines.length) codeEl.append(document.createTextNode('\n'));
    });
    return codeEl;
  }
  codeEl.textContent = codeLines.join('\n');
  return codeEl;
}

function appendInline(parent, text) {
  const regex = /(\[[^\]\n]{1,400}\]\([^)\s]{1,2048}\)|\*\*[^*\n]{1,4000}\*\*|`[^`\n]{1,4000}`|\*[^*\n]{1,2000}\*)/g;
  let last = 0;
  let match;
  while ((match = regex.exec(text)) !== null) {
    if (match.index > last) {
      parent.append(document.createTextNode(text.slice(last, match.index)));
    }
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
        const cleanPath = url.replace(/^file:\/\//, '');
        const chip = el('code', 'inline-code', label);
        chip.title = cleanPath;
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
  if (last < text.length) {
    parent.append(document.createTextNode(text.slice(last)));
  }
}

export function renderMarkdown(container, rawText) {
  const frag = document.createDocumentFragment();
  const lines = String(rawText || '').replace(/\r\n/g, '\n').split('\n');
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Fenced code block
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
      const block = el('div', 'md-code',
        el('div', 'md-code-head',
          el('span', 'md-code-lang', lang),
          copy(codeText, ['复制', 'Copy'])),
        el('pre', '', buildCodeElement(lang, codeLines)));
      frag.append(block);
      continue;
    }

    if (!line.trim()) {
      i++;
      continue;
    }

    // Headings
    const hMatch = /^(#{1,4})\s+(.*)$/.exec(line);
    if (hMatch) {
      const level = Math.min(4, hMatch[1].length);
      const h = el('h' + (level + 1), 'md-h');
      appendInline(h, hMatch[2].trim());
      frag.append(h);
      i++;
      continue;
    }

    // Horizontal rule
    if (/^([-*_])\1{2,}\s*$/.test(line.trim())) {
      frag.append(el('hr', 'md-hr'));
      i++;
      continue;
    }

    // Blockquote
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

    // Unordered list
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

    // Ordered list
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

    // Paragraph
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

function normalizeLegacyTraceLine(line) {
  if (line === '● Bus -> teammates') {
    return t('⇄ 协同总线 · 正在征询队友…', '⇄ Mesh Bus · Consulting teammates…');
  }
  const m = /^▸\s+([A-Za-z0-9_.-]+)(?::\s*(.*))?$/.exec(line);
  if (!m) return line;
  const tool = m[1];
  const arg = (m[2] || '').trim();
  if (tool === 'run_command' || tool === 'Bash' || tool === 'command_execution') {
    return arg ? `● Ran (${arg})` : '● Ran';
  }
  if (tool === 'read_file' || tool === 'view_file' || tool === 'Read') {
    return arg ? `● Explored 1 file (${arg})` : '● Explored 1 file';
  }
  if (tool === 'grep_search' || tool === 'find_by_name' || tool === 'Grep' || tool === 'Glob') {
    return arg ? `● Searched (${arg})` : '● Searched';
  }
  if (tool === 'list_dir' || tool === 'LS') {
    return arg ? `● Listed (${arg})` : '● Listed (.)';
  }
  if (tool === 'edit_file' || tool === 'write_file' || tool === 'write_to_file') {
    return arg ? `● Edited 1 file (${arg})` : '● Edited 1 file';
  }
  return arg ? `● Ran ${tool} (${arg})` : `● Ran ${tool}`;
}

export function renderReasonTrace(blk, { hasAnswer = false, isLive = false } = {}) {
  if (!blk || !blk.reasonWrap) return;
  const raw = String(blk.reasoning || '').replace(/\r\n/g, '\n');
  if (!raw.trim()) {
    blk.reasonWrap.hidden = true;
    blk.reasonWrap.replaceChildren();
    return;
  }
  blk.reasonWrap.hidden = false;

  // Preserve explicit user open/closed toggle choices across streaming updates
  const prevDetails = [...blk.reasonWrap.querySelectorAll('details.thought-inline')];
  const toggledStates = prevDetails.map(d => (d.dataset.userToggled === '1' ? d.open : null));

  const frag = document.createDocumentFragment();
  const lines = raw.split('\n');
  let proseBuf = [];
  let detIdx = 0;

  const flushProse = () => {
    if (!proseBuf.length) return;
    const txt = proseBuf.join('\n').trim();
    proseBuf = [];
    if (!txt) return;
    const idx = detIdx++;
    const firstLine = txt.split('\n')[0].trim();
    const preview = firstLine.length > 64 ? firstLine.slice(0, 64) + '…' : firstLine;
    const sumText = (isLive && !hasAnswer)
      ? `${t('思考中', 'Thinking')} · ${preview}`
      : `${t("思考", "Thought")} (${preview})`;
    const sumEl = el('summary', 'thought-inline-sum', sumText);
    const det = el('details', 'thought-inline', sumEl, el('div', 'trace-prose', txt));
    if (toggledStates[idx] !== undefined && toggledStates[idx] !== null) {
      det.open = toggledStates[idx];
      det.dataset.userToggled = '1';
    } else if (isLive && !hasAnswer) {
      det.open = true;
    }
    sumEl.addEventListener('click', () => { det.dataset.userToggled = '1'; });
    frag.append(det);
  };

  // Determine whether the latest mesh dispatch line is still awaiting replies
  let lastMeshIdx = -1;
  let lastMeshExpected = 1;
  let repliesAfterLastMesh = 0;
  for (let idx = 0; idx < lines.length; idx++) {
    const ln = normalizeLegacyTraceLine(lines[idx].trim());
    if (ln.startsWith('⇄ ')) {
      lastMeshIdx = idx;
      const body = ln.slice(2);
      const sepCount = (body.match(/[、,]/g) || []).length;
      lastMeshExpected = Math.max(1, sepCount + 1);
      repliesAfterLastMesh = 0;
    } else if (lastMeshIdx >= 0 && (ln.startsWith('✓ ') || ln.startsWith('⚠ '))) {
      repliesAfterLastMesh++;
    }
  }

  for (let idx = 0; idx < lines.length; idx++) {
    const rawLine = lines[idx];
    const trimmed = rawLine.trim();
    if (!trimmed) {
      if (proseBuf.length) proseBuf.push('');
      continue;
    }
    const line = normalizeLegacyTraceLine(trimmed);
    if (line.startsWith('⇄ ')) {
      flushProse();
      const rest = line.slice(2).trim();
      const waiting = isLive && idx === lastMeshIdx && repliesAfterLastMesh < lastMeshExpected;
      frag.append(el('div', 'trace-row is-mesh',
        el('span', waiting ? 'trace-dot is-mesh is-pulsing' : 'trace-dot is-mesh', '⇄'),
        el('span', 'trace-mesh-text', rest)));
      continue;
    }
    if (line.startsWith('✓ ')) {
      flushProse();
      const rest = line.slice(2).trim();
      frag.append(el('div', 'trace-row is-mesh-ok',
        el('span', 'trace-dot is-ok', '✓'),
        el('span', 'trace-mesh-ok-text', rest)));
      continue;
    }
    if (line.startsWith('⚠ ')) {
      flushProse();
      const rest = line.slice(2).trim();
      frag.append(el('div', 'trace-row is-mesh-warn',
        el('span', 'trace-dot is-warn', '⚠'),
        el('span', 'trace-mesh-warn-text', rest)));
      continue;
    }
    const toolMatch = /^●\s+(Ran(?:\s+[A-Za-z0-9_.-]+)?|Explored(?:\s+\d+\s+files?)?|Searched(?:\s+web)?|Listed|Edited(?:\s+\d+\s+files?)?)(.*)$/.exec(line);
    if (toolMatch) {
      flushProse();
      const verb = toolMatch[1];
      const rest = toolMatch[2] || '';
      frag.append(el('div', 'trace-row is-tool',
        el('span', 'trace-dot is-ok', '●'),
        el('span', 'trace-verb', verb),
        rest ? el('span', 'trace-rest', rest) : null));
      continue;
    }
    if (line.startsWith('○ ')) {
      flushProse();
      const rest = line.slice(2).trim();
      frag.append(el('div', 'trace-row is-thought',
        el('span', 'trace-dot is-thought', '○'),
        el('span', 'trace-thought-text', rest)));
      continue;
    }
    proseBuf.push(rawLine);
  }
  flushProse();

  blk.reasonWrap.replaceChildren(frag);
}
