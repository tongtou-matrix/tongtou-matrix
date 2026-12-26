import { el, localize } from './api.js';
import { SEAT_SPECS } from './welcome.js';

const labels = {
  idle: ['空闲', 'Idle'],
  working: ['工作中', 'Working'],
  'needs-input': ['等待操作', 'Needs input'],
  done: ['已完成', 'Done'],
  conflict: ['席位冲突', 'Lineup conflict'],
  error: ['失败', 'Error']
};

function paint(dot, status, role) {
  if (!dot || dot.dataset.state === status) return;
  dot.dataset.state = status;
  dot.setAttribute('role', 'img');
  const name = SEAT_SPECS.find(s => s.role === role).short;
  const description = labels[status].map((label, i) => name[i] + ' · ' + label);
  localize(dot, 'title', description);
  localize(dot, 'aria-label', description);
}

function drawRow(group, roles, statuses) {
  if (group.dataset.roles !== roles.join(' ')) {
    group.dataset.roles = roles.join(' ');
    group.replaceChildren(...roles.map(role => {
      const dot = el('span', 'seat-dot');
      dot.dataset.role = role;
      return dot;
    }));
  }
  roles.forEach((role, i) => paint(group.children[i], statuses[role] || 'idle', role));
}

export function threadDots(thread) {
  const group = el('span', 'thread-dots');
  const count = { solo: 1, dual: 2, trio: 3, quad: 4 }[thread.mode] || 3;
  const roles = SEAT_SPECS.slice(0, count).map(s => s.role);
  const statuses = {};
  for (const role of roles) {
    const status = thread.seat_states?.[role];
    if (status === 'done' || status === 'error') statuses[role] = status;
  }
  drawRow(group, roles, statuses);
  return group;
}

export function resetSeatStatus(ui) {
  if (!ui) return;
  ui.statusBadge.textContent = '';
  ui.statusBadge.className = 'pane-timer';
  ui.lastCompletedRunId = '';
}

function seatStatus(ui) {
  if (ui.el.classList.contains('is-vendor-conflict')) return 'conflict';
  if (ui.awaitingInput) return 'needs-input';
  if (ui.busy) return 'working';
  if (ui.statusBadge.classList.contains('is-err')) return 'error';
  if (ui.statusBadge.classList.contains('is-live')) return 'error';
  if (ui.statusBadge.classList.contains('is-done')) return 'done';
  return ui.setupBtn.hidden ? 'idle' : 'needs-input';
}

export function syncSeatDots(state, roles) {
  const statuses = {};
  for (const [role, ui] of Object.entries(state.paneUI)) {
    const dot = ui.el.querySelector('.pane-head .role-dot');
    dot.classList.add('seat-dot');
    statuses[role] = seatStatus(ui);
    paint(dot, statuses[role], role);
  }
  const row = document.querySelector('.thread-item.is-active');
  const active = row?.getAttribute('data-id') === state.currentThreadId && row.querySelector('.thread-dots');
  const pending = document.getElementById('pending-dots');
  if (pending) pending.hidden = Boolean(active || !state.currentThreadId);
  if (active || pending) drawRow(active || pending, roles, statuses);
}
