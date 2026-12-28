import { el, icon, localize, notify } from './api.js';
import { canSubmitModel, isClearCommandText } from './pane_helpers.js';

// The stream owns the queue through its final persisted "done", including
// gaps between seat_done, peer rounds and the authoritative thread refresh.
export function installSeatQueue(role, ui, deps, clearInput) {
  const { state, ctx, filePicker, seatPayloadForRoles, getStreamRunner } = deps;
  const { paneInput: input, paneSendBtn: send, pendingQueue: items } = ui;
  const row = el('div', 'seat-queue');
  row.setAttribute('aria-live', 'polite');
  ui.paneFoot.prepend(row);
  const workspace = () => ctx.workspace?.path_id || '';
  const blocked = () => state.workspaceSwitching || state.worktreeRestoreFailed || state.closingStep;
  let owner = null;
  let paused = false;
  let revision = 0;
  const active = () => Boolean(owner);

  function refresh() {
    const stop = ui.busy && !input.value.trim();
    const action = stop ? 'stop' : active() ? 'layers' : 'send';
    if (send.dataset.action !== action) {
      send.dataset.action = action;
      send.classList.toggle('is-stop', stop);
      send.replaceChildren(icon(action));
    }
    if (!state.vendorConflict) {
      localize(send, 'title', stop ? ['停止本席', 'Stop seat'] :
        active() ? ['排队追问 (Enter)', 'Queue follow-up (Enter)'] : ['发送 (Enter)', 'Send (Enter)']);
    }
  }

  function restore(item) {
    input.value = item.txt;
    if (workspace() === item.originWs) {
      state.paneAttachments[role] = item.files;
      filePicker.renderPaneAttachChips(role);
    }
    input.dispatchEvent(new Event('input', { bubbles: true }));
  }

  function remove(item, edit) {
    const index = items.indexOf(item);
    if (index < 0) return;
    if (edit && (input.value || state.paneAttachments[role].length)) {
      notify(['请先处理输入框中的草稿或附件', 'Finish your current draft or attachments first'], true);
      return;
    }
    items.splice(index, 1);
    if (edit) {
      restore(item);
      input.focus();
    }
    if (!items.length) paused = false;
    render();
  }

  function pill(item) {
    const edit = el('button', 'queue-edit', ['编辑', 'Edit']);
    const cancel = el('button', 'queue-cancel', icon('x'));
    edit.type = cancel.type = 'button';
    edit.dataset.action = 'edit';
    cancel.dataset.action = 'cancel';
    localize(cancel, 'aria-label', ['取消追问', 'Cancel follow-up']);
    edit.onclick = () => remove(item, true);
    cancel.onclick = () => remove(item, false);
    const preview = el('span', 'queue-preview', item.txt);
    preview.title = [item.txt, ...item.files].join('\n');
    return el('div', 'queue-pill', preview, edit, cancel);
  }

  function render() {
    row.hidden = !items.length;
    row.classList.toggle('is-paused', paused);
    const n = items.length;
    row.replaceChildren(el('span', 'queue-label', paused
      ? [`已暂停 · ${n}`, `Paused · ${n}`] : [`排队 · ${n}`, `Queued · ${n}`]), ...items.map(pill));
    refresh();
  }

  function pause() {
    paused = items.length > 0;
    if (owner) owner.cancelled = true;
    render();
  }

  function discard(detach = false) {
    revision++;
    items.length = 0;
    if (detach) owner = null;
    pause();
  }

  function dispatch(item, expectedClearEpoch = undefined) {
    const rev = revision;
    getStreamRunner().startStream(item.txt, [item.seat], 'blind', {
      fromPane: true, files: item.files, pureCollab: item.pureCollab,
      commandId: item.commandId, expectedClearEpoch,
      restoreOnEarlyFail: () => {
        if (revision !== rev || state.threadGeneration !== item.generation) return;
        if (expectedClearEpoch === undefined && !input.value && !state.paneAttachments[role].length) {
          restore(item);
        } else {
          items.unshift(item);
          pause();
        }
      }
    });
  }

  function begin(turn) {
    if (owner?.turn !== turn) owner = { turn, cancelled: false };
  }

  function finish(turn, success) {
    if (owner?.turn !== turn) return;
    const cancelled = owner.cancelled;
    owner = null;
    refresh();
    if (!items.length) return;
    const epoch = turn.epochs?.[role] ?? 0;
    const latest = turn.snapshot?.clear_seq?.[role] ?? 0;
    if (turn.snapshot && latest !== epoch) return discard();
    const head = items[0];
    const current = seatPayloadForRoles([role])[0];
    if (!success || paused || cancelled || !turn.epochs || !Number.isSafeInteger(epoch) ||
        !turn.snapshot || blocked() || state.vendorConflict || ui.stopping || ui.busy ||
        state.threadGeneration !== head.generation || state.currentThreadId !== head.threadId ||
        head.originWs !== workspace() || head.permission !== state.permission ||
        Boolean(head.pureCollab) !== Boolean(state.pureCollab) ||
        head.seat.route !== current.route || head.seat.model !== current.model ||
        head.seat.effort !== current.effort) return pause();
    // Consume exactly once before any new request can synchronously claim this seat.
    items.shift();
    render();
    dispatch(head, epoch);
  }

  function takeInput(txt) {
    const item = {
      txt, files: [...state.paneAttachments[role]], pureCollab: state.pureCollab,
      seat: seatPayloadForRoles([role])[0], permission: state.permission,
      originWs: workspace(), threadId: state.currentThreadId, generation: state.threadGeneration,
      commandId: active() ? crypto.randomUUID() : undefined
    };
    state.paneAttachments[role] = [];
    filePicker.renderPaneAttachChips(role);
    clearInput();
    refresh();
    return item;
  }

  async function submit() {
    const runner = getStreamRunner();
    const txt = input.value.trim();
    if (!txt) return input.focus();
    if (state.workspaceSwitching || state.closingStep) {
      return notify(['工作区或步骤同步中，请稍候', 'Wait for workspace or step sync'], true);
    }
    if (isClearCommandText(txt)) {
      const gen = state.threadGeneration;
      discard();
      clearInput();
      if (ui.busy) await ui.stopOnlyThisSeat();
      if (state.threadGeneration === gen) await runner.tryHandleLocalCommand(txt, role);
      return;
    }
    if (active()) {
      if (ui.stopping || owner.cancelled || paused || items.length >= 8 ||
          /^(?:\/(?:new|reset)$|\/?cd\s+|新会话$|重置会话$)/i.test(txt)) {
        return notify(['暂不可排队，草稿已保留', 'Queue unavailable. Draft kept.'], true);
      }
      items.push(takeInput(txt));
      render();
      return;
    }
    if (ui.busy || state.activeMasterRun?.roles?.includes(role)) return;
    const rev = revision;
    if (await runner.tryHandleLocalCommand(txt, role)) {
      if (input.value.trim() === txt) clearInput();
      return;
    }
    if (input.value.trim() !== txt || rev !== revision || ui.busy || active()) return;
    if (state.vendorConflict) return notify([state.vendorConflict.reasonZH, state.vendorConflict.reasonEN], true);
    const m = ctx.models.find(x => x.route === state.seatConfig[role].route);
    if (!canSubmitModel(m)) {
      notify([`${m?.label || state.seatConfig[role].route} 需要配置，草稿已保留`, `${m?.label || state.seatConfig[role].route} needs setup. Draft kept.`], true);
      return ctx.drawer.open('models', state.seatConfig[role].route);
    }
    dispatch(takeInput(txt));
  }

  input.addEventListener('input', refresh);
  send.onclick = () => ui.busy && !input.value.trim() ? ui.stopOnlyThisSeat() : submit();
  render();
  ui.queue = { active, begin, finish, pause, discard, refresh, submit };
  return ui.queue;
}
