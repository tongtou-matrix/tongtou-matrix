import { el, localize } from './api.js';

const followers = new WeakMap();

// Append/replay may build a complete turn synchronously. Measure once, after
// its final output has rendered and the user's scroll events have run.
export function followLatest(stream) {
  followers.get(stream)?.();
}

export function seatViewport(stream) {
  const jump = el('button', 'pane-jump', '▼');
  jump.type = 'button';
  jump.hidden = true;
  const label = ['回到最新消息', 'Jump to latest'];
  localize(jump, 'aria-label', label);
  localize(jump, 'title', label);
  const viewport = el('div', 'pane-viewport', stream, jump);
  let pending = false;
  let pinned = true;
  let destination = null;
  let first;
  const sync = () => {
    if (!stream.clientHeight) return;
    const chat = stream.querySelector('.msg-user, .msg-assistant');
    pinned = !chat || stream.scrollHeight - stream.scrollTop - stream.clientHeight <= 8;
    jump.hidden = pinned;
  };
  const schedule = () => {
    if (pending) return;
    pending = true;
    requestAnimationFrame(() => {
      pending = false;
      // A pane reused for a different thread should start at its own latest turn.
      if (first !== stream.firstElementChild) {
        first = stream.firstElementChild;
        pinned = true;
      }
      if (pinned && stream.querySelector('.msg-assistant, .msg-user')) stream.scrollTop = stream.scrollHeight;
      sync();
    });
  };
  followers.set(stream, schedule);
  stream.addEventListener('scroll', sync, { passive: true });
  stream.addEventListener('scrollend', () => {
    // More deltas may have landed during the smooth scroll. Catch up only
    // when the jump actually arrived, never when the user stopped it early.
    if (destination !== null && stream.scrollTop >= destination - 1) {
      pinned = true;
      schedule();
    }
    destination = null;
  });
  stream.addEventListener('toggle', sync, true);
  new ResizeObserver(schedule).observe(stream);
  new MutationObserver(schedule).observe(stream, { childList: true });
  jump.onclick = () => {
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    destination = stream.scrollHeight - stream.clientHeight;
    stream.scrollTo({ top: destination, behavior: reduced ? 'instant' : 'smooth' });
  };
  return viewport;
}
