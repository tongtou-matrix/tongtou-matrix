import { el, localize } from './api.js';
import { renderMarkdown as renderSafe } from './markdown.js';
import { followLatest } from './seat_scroll.js';

const views = new WeakMap();

// Keep metadata, errors and truncation notices outside the replaceable text.
// The same button survives streaming deltas without resetting the reader's mode.
function createView(container) {
  const toggle = el('button', 'md-toggle');
  toggle.type = 'button';
  const body = el('div', 'md-view');
  container.append(toggle, body);
  let raw = '';
  let source = false;
  const paint = () => {
    body.classList.toggle('md-source', source);
    if (source) body.textContent = raw;
    else renderSafe(body, raw);
  };
  const setLabel = () => {
    localize(toggle, '', source ? ['预览', 'Preview'] : ['原文', 'Source']);
    localize(toggle, 'title', source ? ['预览 Markdown', 'Preview Markdown'] : ['显示 Markdown 原文', 'Show Markdown source']);
  };
  toggle.onclick = () => {
    source = !source;
    setLabel();
    paint();
    followLatest(container.closest('.pane-stream'));
  };
  setLabel();
  return value => {
    raw = value;
    paint();
  };
}

export function renderMarkdown(container, text) {
  if (!text && !views.has(container)) return;
  if (!views.has(container)) views.set(container, createView(container));
  views.get(container)(String(text || ''));
}

// A local preview of a brief must never offer copy/link actions on the
// unredacted text. Keep the actual textarea and its existing handlers intact.
export function addDraftPreview(field) {
  const draft = field.querySelector('textarea');
  const toggle = el('button', 'md-toggle');
  toggle.type = 'button';
  const preview = el('div', 'md-body md-draft-preview');
  const edit = () => {
    field.hidden = false;
    preview.hidden = true;
    preview.replaceChildren();
    localize(toggle, '', ['预览 Markdown', 'Preview Markdown']);
  };
  edit();
  toggle.onclick = () => {
    if (!preview.hidden) {
      edit();
      draft.focus();
      return;
    }
    renderSafe(preview, draft.value);
    for (const button of preview.querySelectorAll('button')) button.remove();
    for (const link of preview.querySelectorAll('a')) link.replaceWith(link.textContent);
    field.hidden = true;
    preview.hidden = false;
    localize(toggle, '', ['编辑原文', 'Edit source']);
  };
  const onInput = draft.oninput;
  draft.oninput = event => {
    if (!preview.hidden) edit();
    onInput?.call(draft, event);
  };
  return el('div', 'md-draft', toggle, field, preview);
}
