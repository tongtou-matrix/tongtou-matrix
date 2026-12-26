import { el, localize } from './api.js';

// Keep the native selects as the single source for swap, stream and brief payloads.
function showEfforts(segments, select) {
  const buttons = Array.from(select.options, option => {
    const button = el('button', 'effort-choice', option.value);
    button.type = 'button';
    button.dataset.effort = option.value;
    button.title = option.textContent;
    button.setAttribute('aria-pressed', String(option.selected));
    button.onclick = () => {
      if (select.disabled || option.selected || !select.contains(option)) return;
      select.value = option.value;
      select.dispatchEvent(new Event('change', { bubbles: true }));
    };
    return button;
  });
  segments.replaceChildren(...buttons);
}

function placePopover(button, pop) {
  const rect = button.getBoundingClientRect();
  const margin = 10;
  const x = Math.min(rect.left, window.innerWidth - pop.offsetWidth - margin);
  const y = Math.min(rect.bottom + 6, window.innerHeight - pop.offsetHeight - margin);
  pop.style.left = Math.max(margin, Math.round(x)) + 'px';
  pop.style.top = Math.max(margin, Math.round(y)) + 'px';
}

export function createSeatControls(modelSel, effortSel) {
  const text = el('span', 'pane-model-pill-text');
  const modelPill = el('button', 'pane-model-pill', text, el('span', 'pane-model-caret', '▾'));
  modelPill.type = 'button';
  const modelRow = el('label', 'pane-pop-row', el('span', 'pane-pop-lbl', ['模型版本', 'Model']), modelSel);
  const segments = el('div', 'effort-segments');
  segments.setAttribute('role', 'group');
  localize(segments, 'aria-label', ['推理强度', 'Reasoning effort']);
  const effortRow = el('div', 'pane-pop-row', el('span', 'pane-pop-lbl', ['推理强度', 'Effort']), effortSel, segments);
  const modelPop = el('div', 'pane-model-pop', modelRow, effortRow);
  const modelWrap = el('div', 'pane-model-wrap', modelPill, modelPop);
  const close = () => { modelPop.hidden = true; };
  close();
  modelPill.onclick = e => {
    e.stopPropagation();
    if (modelPill.disabled) return;
    const willOpen = modelPop.hidden;
    document.querySelectorAll('.pane-model-pop').forEach(p => p.setAttribute('hidden', ''));
    if (!willOpen) return;
    modelPop.hidden = false;
    placePopover(modelPill, modelPop);
  };
  document.addEventListener('click', e => {
    if (!modelPop.hidden && e.target instanceof Node && !modelWrap.contains(e.target)) close();
  });
  window.addEventListener('resize', close);
  window.addEventListener('scroll', e => {
    if (!modelPop.hidden && e.target instanceof Node && e.target.contains(modelWrap)) close();
  }, true);
  window.addEventListener('keydown', e => { if (e.key === 'Escape' && !modelPop.hidden) close(); });

  function refresh() {
    modelRow.hidden = modelSel.hidden;
    effortRow.hidden = effortSel.hidden;
    modelPill.hidden = modelSel.hidden && effortSel.hidden;
    if (modelPill.hidden) close();
    showEfforts(segments, effortSel);
    if (!modelPop.hidden) placePopover(modelPill, modelPop);
  }

  function showSelection(label, effort) {
    text.textContent = label;
    modelPill.title = label;
    for (const button of segments.children) {
      button.setAttribute('aria-pressed', String(button.dataset.effort === effort));
    }
  }
  return { modelWrap, modelPill, modelPop, refresh, showSelection };
}
