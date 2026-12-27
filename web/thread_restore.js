import { el, icon, localize, notify } from './api.js';

// Only IDs in the paired page's memory. Restoring always re-reads the server,
// never recreates a deleted thread or restores an old authorization.
export function installThreadRestore(openThread, isBusy) {
  const button = el('button', 'icon-btn', icon('restore'));
  button.id = 'restore-thread';
  button.type = 'button';
  const help = ['恢复上次关闭的会话 (⌘/Ctrl+Shift+T)', 'Reopen last closed thread (⌘/Ctrl+Shift+T)'];
  localize(button, 'title', help);
  localize(button, 'aria-label', help);
  let ids = [];
  let opening = false;

  function sync() {
    button.disabled = opening || !ids.length;
  }

  function forget(id) {
    ids = ids.filter(item => item !== id);
    sync();
  }

  function leave(id) {
    if (!id) return;
    forget(id);
    ids.push(id);
    ids = ids.slice(-12);
    sync();
  }

  button.onclick = async () => {
    if (opening || !ids.length) return;
    if (isBusy()) {
      notify(['请等本轮结束再恢复会话', 'Wait for this turn to finish before reopening a thread.']);
      return;
    }
    opening = true;
    sync();
    try {
      await openThread(ids.at(-1), true);
    } finally {
      opening = false;
      sync();
    }
  };
  window.addEventListener('keydown', event => {
    if (!event.shiftKey || !(event.ctrlKey || event.metaKey) || event.altKey ||
        event.key.toLowerCase() !== 't' || event.isComposing || event.defaultPrevented ||
        !ids.length || !button.isConnected || document.querySelector('dialog[open]')) return;
    event.preventDefault();
    if (!event.repeat) button.click();
  });
  sync();
  return { button, leave, forget };
}
