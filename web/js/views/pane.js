import { el, icon, roleLabel } from '../dom.js';
import { localize, t } from '../i18n.js';
import { renderMarkdown, renderReasonTrace } from '../markdown.js';
import { attachFilePicker } from '../utils/files.js';
import { shortModelDisplay } from '../utils/seats.js';
import { openSeatModelPicker } from './seat_picker.js';
import { renderVoteStrip } from './stream.js';

const QUICK_PROMPTS = [
  {
    label: ['梳理项目架构', 'Explain architecture'],
    prompt: ['请梳理当前项目的核心目录结构、主要模块职责和数据流。', 'Explain the core directory layout, module responsibilities, and data flow of this project.']
  },
  {
    label: ['审查未提交改动', 'Review git changes'],
    prompt: ['请检查当前工作区未提交的 Git 改动，指出潜在 bug、边界条件和安全问题。', 'Review uncommitted Git changes for bugs, edge cases, and security issues.']
  },
  {
    label: ['排查性能或逻辑隐患', 'Find risks & bugs'],
    prompt: ['请找出当前代码中最值得关注的逻辑缺陷、并发风险或性能瓶颈。', 'Identify the highest-impact logic bugs, concurrency risks, or performance bottlenecks.']
  }
];

export function createPaneView(store, seat, { streamCtrl, onOpenModels, onClose }) {
  const role = seat.role;
  const isLead = role === 'lead';
  let histIdx = -1;
  let draftBeforeHist = '';

  const modelText = el('span', 'model-trigger-text');
  const lockIcon = icon('lock', 'icon-sm');
  lockIcon.setAttribute('hidden', '');
  const modelBtn = el('button', 'model-trigger', lockIcon, modelText, icon('chevronDown', 'icon-sm'));
  modelBtn.type = 'button';
  modelBtn.onclick = () => {
    if (store.state.busyRoles.has(role)) return;
    const cur = store.state.activeSeats.find(s => s.role === role) || seat;
    openSeatModelPicker(modelBtn, store, cur, {
      onSelect: nextCfg => store.updateSeat(role, nextCfg),
      onManage: onOpenModels
    });
  };

  const timerEl = el('span', 'pane-timer');
  const zoomBtn = el('button', 'icon-btn icon-btn-sm', icon('maximize', 'icon-sm'));
  zoomBtn.type = 'button';
  localize(zoomBtn, 'title', ['放大 / 还原', 'Expand / restore']);
  zoomBtn.onclick = () => store.setZoomed(role);

  const clearBtn = el('button', 'icon-btn icon-btn-sm', icon('rotateCcw', 'icon-sm'));
  clearBtn.type = 'button';
  localize(clearBtn, 'title', ['清空本席上下文 (/clear)', 'Clear seat context (/clear)']);
  clearBtn.onclick = () => streamCtrl.clearSeat(role);

  const closeBtn = !isLead ? el('button', 'icon-btn icon-btn-sm', icon('x', 'icon-sm')) : null;
  if (closeBtn) {
    closeBtn.type = 'button';
    localize(closeBtn, 'title', ['关闭该审席', 'Close reviewer']);
    closeBtn.onclick = () => onClose(role);
  }

  const head = el('div', 'pane-head',
    el('div', 'pane-head-left',
      el('span', `role-dot role-${role}`),
      el('span', 'pane-role-name', roleLabel(role)),
      modelBtn,
      timerEl),
    el('div', 'row-xs', zoomBtn, clearBtn, closeBtn));

  const inner = el('div', 'pane-stream-inner');
  const streamEl = el('div', 'pane-stream', inner);

  const attachRow = el('div', 'composer-attachments');
  attachRow.hidden = true;

  const input = el('textarea', 'composer-input');
  input.rows = 1;

  const autoResize = () => {
    input.style.height = 'auto';
    input.style.height = Math.min(180, Math.max(26, input.scrollHeight)) + 'px';
  };
  input.addEventListener('input', autoResize);

  const quotaEl = el('span', 'pane-quota-pill truncate');
  const sendModeSel = isLead ? el('select', 'send-mode-select',
    Object.assign(el('option', '', ['仅主对话', 'Primary only']), { value: 'primary' }),
    Object.assign(el('option', '', ['并发盲审', 'Parallel blind']), { value: 'blind' }),
    Object.assign(el('option', '', ['交叉定盘', 'Cross-review']), { value: 'converge' })) : null;
  if (sendModeSel) {
    sendModeSel.value = store.state.sendMode;
    sendModeSel.onchange = () => { store.state.sendMode = sendModeSel.value; };
  }

  const sendBtn = el('button', 'btn btn-primary btn-sm', icon('arrowUp', 'icon-sm'));
  sendBtn.type = 'button';
  localize(sendBtn, 'title', ['发送 (Enter)', 'Send (Enter)']);

  const stopBtn = el('button', 'btn btn-danger btn-sm', icon('stop', 'icon-sm'), ['停止', 'Stop']);
  stopBtn.type = 'button';
  stopBtn.hidden = true;
  stopBtn.onclick = () => streamCtrl.stopSeat(role);

  const composerWrap = el('div', 'pane-composer-wrap',
    el('div', 'composer-box',
      attachRow,
      input,
      el('div', 'composer-bar',
        el('div', 'composer-meta', quotaEl),
        el('div', 'row-xs', sendModeSel, stopBtn, sendBtn))));

  const renderAttachments = () => {
    const files = store.state.attachments[role] || [];
    attachRow.hidden = !files.length;
    attachRow.replaceChildren(...files.map(f => {
      const rm = Object.assign(el('button', 'icon-btn icon-btn-sm', icon('x', 'icon-sm')), {
        type: 'button',
        onclick: () => {
          store.state.attachments[role] = files.filter(x => x !== f);
          renderAttachments();
        }
      });
      return el('span', 'attach-chip', '@' + f, rm);
    }));
  };

  attachFilePicker(input, composerWrap, file => {
    const cur = store.state.attachments[role] || [];
    if (!cur.includes(file) && cur.length < 4) {
      store.state.attachments[role] = [...cur, file];
      renderAttachments();
    }
  }, () => store.state.workspace?.path || '');

  const doSend = async () => {
    const text = input.value.trim();
    if (!text) return;
    const curSeat = store.state.activeSeats.find(s => s.role === role);
    if (!curSeat) return;
    const files = [...(store.state.attachments[role] || [])];
    input.value = '';
    autoResize();
    histIdx = -1;
    store.state.attachments[role] = [];
    renderAttachments();

    let targetSeats = [curSeat];
    let pipeline = 'blind';
    if (isLead && store.state.activeSeats.length > 1) {
      if (store.state.sendMode === 'blind') targetSeats = [...store.state.activeSeats];
      else if (store.state.sendMode === 'converge') {
        targetSeats = [...store.state.activeSeats];
        pipeline = 'converge';
      }
    }
    await streamCtrl.sendPrompt({ prompt: text, targetSeats, pipeline, files });
  };

  sendBtn.onclick = doSend;
  input.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      doSend();
      return;
    }
    if (e.key === 'ArrowUp' && input.selectionStart === 0 && input.selectionEnd === 0 && !input.value.includes('\n')) {
      const h = store.state.cmdHistory;
      if (!h.length) return;
      if (histIdx === -1) draftBeforeHist = input.value;
      histIdx = Math.min(h.length - 1, histIdx + 1);
      input.value = h[h.length - 1 - histIdx];
      autoResize();
    } else if (e.key === 'ArrowDown' && histIdx >= 0) {
      const h = store.state.cmdHistory;
      histIdx--;
      input.value = histIdx < 0 ? draftBeforeHist : h[h.length - 1 - histIdx];
      autoResize();
    }
  });

  const clearWelcome = () => {
    inner.querySelector('.pane-welcome')?.remove();
  };

  function showWelcome() {
    if (isLead) {
      const wsName = store.state.workspace?.name;
      const pills = el('div', 'prompt-pills', ...QUICK_PROMPTS.map(qp => {
        const b = el('button', 'prompt-pill', qp.label);
        b.type = 'button';
        b.onclick = () => {
          input.value = t(...qp.prompt);
          autoResize();
          input.focus();
        };
        return b;
      }));
      inner.replaceChildren(el('div', 'pane-welcome',
        el('h2', 'pane-welcome-title', wsName ? [wsName, wsName] : ['开始新对话', 'Start a conversation']),
        el('p', 'pane-welcome-sub', [
          '输入问题直接对话，输入 @ 引用项目文件。需要多模型交叉复核时，点击右上角「+ 新增审席」。',
          'Ask anything or type @ to attach workspace files. Click "+ Add reviewer" for a second opinion.'
        ]),
        pills));
    } else {
      inner.replaceChildren(el('div', 'pane-welcome is-compact',
        el('span', `role-dot role-${role}`),
        el('h3', 'pane-welcome-title', roleLabel(role)),
        el('p', 'pane-welcome-sub', ['可直接在此单独提问，或在主对话切换「并发盲审 / 交叉定盘」。', 'Chat here directly, or switch Primary to parallel/cross-review.'])));
    }
  }

  function appendUserMessage(text, files = []) {
    clearWelcome();
    const fileRow = files?.length
      ? el('div', 'msg-files', ...files.map(f => el('code', 'msg-file-tag mono', '@' + f)))
      : null;
    inner.append(el('div', 'msg-user', fileRow, document.createTextNode(text)));
    scrollToBottom();
  }

  function appendAssistantBlock(phaseLabel = '', extraCls = '') {
    clearWelcome();
    const reasonWrap = el('div', 'reason-wrap');
    reasonWrap.hidden = true;
    const mdBody = el('div', 'md-body is-streaming');
    const foot = el('div', 'msg-foot');
    foot.hidden = true;
    const wrap = el('div', 'msg-assistant' + (extraCls ? ' ' + extraCls : ''),
      phaseLabel ? el('div', 'msg-phase-label', phaseLabel) : null,
      reasonWrap,
      mdBody,
      foot);
    inner.append(wrap);
    scrollToBottom();
    return { wrap, reasonWrap, mdBody, foot };
  }

  function appendResetDivider() {
    clearWelcome();
    inner.append(el('div', 'reset-divider', ['上下文已重置', 'Context cleared']));
    scrollToBottom();
  }

  function scrollToBottom() {
    streamEl.scrollTop = streamEl.scrollHeight;
  }

  function setTimer(text, cls = '') {
    timerEl.textContent = text;
    timerEl.className = cls ? `pane-timer ${cls}` : 'pane-timer';
  }

  function renderThreadHistory(thread) {
    inner.replaceChildren();
    let rendered = false;
    const resetIdxSet = new Set(thread?.reset_markers?.[role] || []);
    const turns = thread?.turns || [];
    for (let i = 0; i < turns.length; i++) {
      const turn = turns[i];
      const st = (turn.seats || []).find(s => s.role === role);
      if (st) {
        rendered = true;
        appendUserMessage(st.prompt || turn.prompt || '', turn.files || []);
        const blk = appendAssistantBlock();
        blk.mdBody.classList.remove('is-streaming');
        if (st.reasoning) renderReasonTrace(blk.reasonWrap, st.reasoning, { hasAnswer: Boolean(st.output), isLive: false });
        if (st.output) renderMarkdown(blk.mdBody, st.output);
        if (st.error) blk.mdBody.append(el('div', 'msg-error', st.error));
        if (st.elapsed_ms) {
          blk.foot.textContent = (st.elapsed_ms / 1000).toFixed(1) + 's';
          blk.foot.hidden = false;
        }
      }
      const cr = (turn.critiques || []).find(c => c.role === role);
      if (cr?.output) {
        rendered = true;
        const blk = appendAssistantBlock(t('交叉质询', 'Cross-examination'), 'is-critique');
        blk.mdBody.classList.remove('is-streaming');
        renderMarkdown(blk.mdBody, cr.output);
      }
      if (isLead && turn.synthesis) {
        rendered = true;
        const blk = appendAssistantBlock(t('综合定盘', 'Synthesis'), 'is-synthesis');
        blk.mdBody.classList.remove('is-streaming');
        renderMarkdown(blk.mdBody, turn.synthesis);
        if (turn.votes?.length) {
          renderVoteStrip(inner, turn.synthesis_sha256_16, turn.votes, {
            converged: Boolean(turn.converged), persisted: true
          });
        }
      }
      if (resetIdxSet.has(i + 1)) appendResetDivider();
    }
    if (!rendered) showWelcome();
    scrollToBottom();
  }

  function sync() {
    const cur = store.state.activeSeats.find(s => s.role === role) || seat;
    const m = store.getModel(cur.route);
    modelText.textContent = shortModelDisplay(m, cur);
    const busy = store.state.busyRoles.has(role);
    lockIcon.toggleAttribute('hidden', !busy);
    modelBtn.disabled = busy;
    clearBtn.disabled = busy;
    if (closeBtn) closeBtn.disabled = busy;
    sendBtn.hidden = busy;
    stopBtn.hidden = !busy;
    const zoomed = store.state.zoomedRole === role;
    zoomBtn.replaceChildren(icon(zoomed ? 'minimize' : 'maximize', 'icon-sm'));
    zoomBtn.hidden = store.state.activeSeats.length <= 1;
    if (sendModeSel) {
      sendModeSel.hidden = store.state.activeSeats.length <= 1;
      sendModeSel.value = store.state.sendMode;
    }
    localize(input, 'placeholder', isLead
      ? ['输入消息，@ 引用文件…', 'Message, or type @ for files…']
      : [`单独发给${t(...roleLabel(role))}…`, `Message ${t(...roleLabel(role))}…`]);

    const q = store.state.quotas?.[cur.route];
    if (q) {
      quotaEl.textContent = t(q.badge_zh || '', q.badge_en || '');
      const pct = q.used_pct_max || 0;
      quotaEl.className = 'pane-quota-pill truncate' + (pct >= 85 ? ' is-bad' : (pct >= 60 ? ' is-warn' : ''));
    } else if (isLead && store.state.lifecycle?.lead_pct > 0) {
      quotaEl.textContent = `ctx ${store.state.lifecycle.lead_pct}%`;
      quotaEl.className = 'pane-quota-pill truncate' + (store.state.lifecycle.lead_pct >= 55 ? ' is-warn' : '');
    } else {
      quotaEl.textContent = '';
    }
  }

  const root = el('section', 'pane', head, streamEl, composerWrap);
  root.dataset.role = role;
  sync();
  renderThreadHistory(store.state.activeThread);

  return {
    role, el: root, inner, input, sync,
    appendUserMessage, appendAssistantBlock, appendResetDivider,
    renderThreadHistory, scrollToBottom, setTimer,
    focus: () => input.focus()
  };
}
