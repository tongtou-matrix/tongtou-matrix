import { action, api, el, notify, t } from './api.js';

function checkWorkspace(ctx) {
  if (ctx.isWorkspaceSwitching() || ctx.getLockedWorktree()) {
    throw Error(t('请等待工作区就绪。', 'Wait for the workspace to be ready.'));
  }
}

function draftPreview({ markdown, sha256_16 }, checkCurrent) {
  if (typeof markdown !== 'string' || !markdown.trim() || !/^[0-9a-f]{16}$/.test(sha256_16)) {
    throw Error(t('草稿内容或摘要缺失。', 'Missing draft or digest.'));
  }
  // Keep the Markdown inert and copy the exact bytes returned for this preview.
  const preview = el('pre', 'brief-result pr-reply-preview', markdown);
  preview.tabIndex = 0;
  const copy = action(['复制草稿', 'Copy draft'], async () => {
    checkCurrent();
    try {
      await navigator.clipboard.writeText(markdown);
      notify(['草稿已复制，发布前请核对。', 'Draft copied. Review it before posting.']);
    } catch {
      notify(['剪贴板不可用，请手动复制预览文本。', 'Clipboard unavailable. Copy the preview manually.'], true);
    }
  }, 'btn-ghost btn-sm', 'copy');
  return el('div', 'stack-sm', preview,
    el('div', 'row wrap spread', el('code', 'digest', 'sha256_16 ', sha256_16), copy));
}

export function prReplyCard(ctx) {
  const output = el('div', 'stack-xs');
  output.setAttribute('aria-live', 'polite');
  const generate = action(['生成 PR 评审回复草稿（本地人工确认）', 'Draft PR review reply for local review'], async () => {
    output.replaceChildren();
    checkWorkspace(ctx);
    const thread = ctx.getActiveThreadId();
    if (!thread) throw Error(t('请先选择已有会话。', 'Select an existing thread first.'));
    const worktree = ctx.workspace?.path_id || '';
    const seq = ctx.curWsSeq();
    function checkCurrent() {
      if (ctx.getActiveThreadId() !== thread || !ctx.isCurrentWsSeq(seq) || (ctx.workspace?.path_id || '') !== worktree) {
        output.replaceChildren();
        throw Error(t('会话或工作区已变更，请重新生成。', 'Thread or workspace changed. Generate a new draft.'));
      }
      checkWorkspace(ctx);
    }
    const result = await api('/studio/pr-reply/draft', { thread_id: thread, worktree });
    if (!output.isConnected) return;
    checkCurrent();
    output.replaceChildren(draftPreview(result, checkCurrent));
  }, 'btn-ghost', 'git');
  return el('section', 'drawer-card',
    el('div', 'row wrap', generate),
    el('p', 'drawer-lead', [
      '汇总当前会话最新一轮的票决和本地测试证据。仅供预览和复制，不会发布或合并。代码或评审变化后请重新生成。',
      'Preview and copy the latest votes and local test evidence for this thread. Nothing is posted or merged. Regenerate after code or review changes.'
    ]), output);
}
