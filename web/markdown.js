import { copy, el, t } from './api.js';

// Safe DOM-only Markdown renderer (zero innerHTML, zero external dependencies).
function appendInline(parent, text) {
  const regex = /(\[[^\]\n]{1,240}\]\([^)\s]{1,1024}\)|\*\*[^*\n]{1,600}\*\*|`[^`\n]{1,600}`|\*[^*\n]{1,400}\*)/g;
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
        el('pre', '', el('code', '', codeText)));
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
  if (!blk || !blk.reasonWrap || !blk.reasonBody) return;
  const raw = String(blk.reasoning || '').replace(/\r\n/g, '\n');
  if (!raw.trim()) {
    blk.reasonWrap.hidden = true;
    return;
  }
  blk.reasonWrap.hidden = false;

  const frag = document.createDocumentFragment();
  const lines = raw.split('\n');
  let stepCount = 0;
  let proseChars = 0;
  let latestStep = '';
  let proseBuf = [];

  const flushProse = () => {
    if (!proseBuf.length) return;
    const txt = proseBuf.join('\n').trim();
    proseBuf = [];
    if (!txt) return;
    proseChars += txt.length;
    frag.append(el('div', 'trace-prose', txt));
  };

  for (const rawLine of lines) {
    const trimmed = rawLine.trim();
    if (!trimmed) {
      if (proseBuf.length) proseBuf.push('');
      continue;
    }
    const line = normalizeLegacyTraceLine(trimmed);
    const toolMatch = /^●\s+(Ran(?:\s+[A-Za-z0-9_.-]+)?|Explored|Searched(?:\s+web)?|Listed|Edited)(.*)$/.exec(line);
    if (toolMatch) {
      flushProse();
      stepCount++;
      const verb = toolMatch[1];
      const rest = toolMatch[2] || '';
      latestStep = (verb + rest).trim();
      frag.append(el('div', 'trace-row is-tool',
        el('span', 'trace-dot is-ok', '●'),
        el('span', 'trace-verb', verb),
        rest ? el('span', 'trace-rest', rest) : null));
      continue;
    }
    if (line.startsWith('○ ')) {
      flushProse();
      stepCount++;
      const rest = line.slice(2).trim();
      if (!latestStep) latestStep = rest;
      frag.append(el('div', 'trace-row is-thought',
        el('span', 'trace-dot is-thought', '○'),
        el('span', 'trace-thought-text', rest)));
      continue;
    }
    proseBuf.push(rawLine);
  }
  flushProse();

  blk.reasonBody.replaceChildren(frag);

  const summaryEl = blk.reasonWrap.querySelector('summary');
  if (summaryEl) {
    if (isLive && !hasAnswer) {
      const preview = latestStep.length > 52 ? latestStep.slice(0, 52) + '…' : latestStep;
      summaryEl.textContent = preview
        ? t(`正在执行 (${stepCount} 步) · ${preview}`, `Running (${stepCount}) · ${preview}`)
        : t('正在思考与检索…', 'Thinking & exploring…');
    } else if (stepCount > 0) {
      summaryEl.textContent = t(`执行与思考轨迹 (${stepCount} 步)`, `Terminal & Thought Trace (${stepCount} steps)`);
    } else {
      summaryEl.textContent = t('思考与执行轨迹', 'Thinking & Tool Trace');
    }
  }

  if (!blk.userToggledReason) {
    if (isLive && !hasAnswer) {
      blk.reasonWrap.open = true;
    } else if (proseChars === 0 && stepCount > 0 && stepCount <= 6) {
      // Compact terminal trace (1-6 tool/thought lines): keep visible right above answer like native CLI!
      blk.reasonWrap.open = true;
    } else {
      blk.reasonWrap.open = false;
    }
  }
}
