"use strict";
const byId = id => document.getElementById(id);
const put = (id, value) => { byId(id).textContent = String(value ?? ""); };
const setAttr = (node, name, value) => {
  if (!node) return;
  if (value) { if (node.setAttribute) node.setAttribute(name, value); else if (node.dataset && name.startsWith("data-")) node.dataset[name.slice(5)] = value; }
  else { if (node.removeAttribute) node.removeAttribute(name); else if (node.dataset && name.startsWith("data-")) delete node.dataset[name.slice(5)]; }
};
const list = (id, rows) => {
  const node = byId(id);
  node.replaceChildren();
  for (const value of rows || []) { const li = document.createElement("li"); li.textContent = String(value); node.appendChild(li); }
};
const BREAKER_LABELS = {
  none: ["正常", "Normal"], unknown_cost_locked: ["未知费用已锁定", "Unknown cost locked"],
  budget_cap: ["已达预算上限", "Budget limit reached"], budget_exceeded: ["超出预算上限", "Budget limit exceeded"],
  wall_clock_cap: ["运行超时暂停", "Time limit reached"], wall_timeout: ["运行超时暂停", "Time limit reached"],
  idle_timeout: ["空闲超时暂停", "Idle timeout reached"], loop_detected: ["检测到重复循环已停止", "Repeated loop stopped"],
  hop_cap: ["步骤次数达上限", "Step limit reached"], repeat_error_cap: ["连续报错次数达上限", "Repeated error limit reached"],
  lead_unavailable: ["主推进席暂不可用", "Lead seat unavailable"], manual_halt: ["已手动暂停", "Paused by operator"]
};
const BADGE_KINDS = new Set(["formal_gate", "multi_seat_qa", "partial_qa", "single_seat_qa"]);
const FRESHNESS_LABELS = { FRESH: ["最新", "Fresh"], STALE: ["已过期", "Stale"], UNKNOWN: ["未知", "Unknown"] };
const EVIDENCE_LABELS = {
  integrity_failed: ["包完整校验失败", "Pack integrity failed"], dissent_open: ["存在未解异议", "Unresolved dissent"],
  single_seat: ["单席快答（未经独立双席复核）", "Single-seat fast answer (not independently reviewed)"],
  independent_pass: ["独立复核通过", "Independent review passed"], baseline_drill_pass: ["仅离线演练通过", "Offline drill only"],
  review_missing: ["独立复核未满足", "Independent review missing"]
};
const UI_LABELS = {
  aggregate: ["聚合与席位", "Aggregate & Seats"], approvals: ["审批与议会", "Approvals & Council"],
  budget: ["预算与审计", "Budget & Audit"], evidence: ["证据", "Evidence"],
  dialogue: ["对话", "Dialogue"], diff: ["工作区差异", "Workspace Diff"],
  transcript: ["本地记录", "Local Transcript"], health: ["本机健康", "Local Health"],
  readiness: ["本机官方 CLI 与就绪状态", "Local Official CLIs & Readiness"]
};
let userLocale = "", latestSnapshot = null;
function setLabels(zh) {
  document.documentElement.lang = zh ? "zh-CN" : "en";
  for (const node of document.querySelectorAll("[data-i18n]")) {
    node.textContent = UI_LABELS[node.dataset.i18n][zh ? 0 : 1];
  }
  put("readiness-note", zh ? "发现路径不代表已登录；认证、额度与上游均未核实。" : "A found path is not a login. Auth, quota and upstream are unverified.");
  put("theme", zh ? "主题" : "Theme");
}
function renderReadiness(rows, zh) {
  const node = byId("seats-readiness");
  node.replaceChildren();
  for (const seat of rows || []) {
    const li = document.createElement("li");
    const info = document.createElement("div");
    info.className = "readiness-info";
    const title = document.createElement("strong");
    title.textContent = seat.name || "CLI";
    const status = document.createElement("span");
    status.className = "meta-line";
    status.textContent = [seat.installed ? (zh ? "已发现" : "Found") : (zh ? "未发现" : "Not found"),
      seat.version || "", `${zh ? "认证" : "Auth"}: ${seat.auth_status || "unverified"}`,
      `${zh ? "额度" : "Quota"}: ${seat.quota_status || "unverified"}`,
      `${zh ? "上游" : "Upstream"}: ${seat.upstream_status || "unverified"}`].filter(Boolean).join(" · ");
    info.append(title, status);
    const actions = document.createElement("div");
    actions.className = "readiness-actions";
    if (seat.install_url) {
      try {
        const url = new URL(seat.install_url);
        if (url.protocol === "https:") {
          const link = document.createElement("a");
          link.href = url.href;
          link.target = "_blank";
          link.rel = "noopener noreferrer";
          link.textContent = zh ? "官方安装页" : "Official install page";
          actions.appendChild(link);
        }
      } catch (_) {}
    }
    if (seat.install_command) {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = zh ? "复制安装命令" : "Copy Install Command";
      button.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(seat.install_command);
          button.textContent = zh ? "已复制" : "Copied";
        } catch (_) { button.textContent = zh ? "复制失败" : "Copy unavailable"; }
      });
      actions.appendChild(button);
    }
    li.append(info, actions);
    node.appendChild(li);
  }
  if (!node.children.length) {
    const li = document.createElement("li");
    li.textContent = zh ? "本机发现数据暂不可用" : "Local discovery is unavailable";
    node.appendChild(li);
  }
}
function breakerText(reason, zh) {
  if (!reason || reason === "none") return "";
  return (Object.hasOwn(BREAKER_LABELS, reason) ? BREAKER_LABELS[reason] : ["已安全暂停", "Paused for safety"])[zh ? 0 : 1];
}
function renderBudget(b, zh) {
  const base = `${b?.spent_micro_usd ?? 0} / ${b?.cap_micro_usd ?? 0} µUSD`;
  const locked = Boolean(b?.unknown_cost_locked), reason = b?.last_breaker_reason || "";
  const reasonLabel = breakerText(reason, zh), lockLabel = BREAKER_LABELS.unknown_cost_locked[zh ? 0 : 1];
  let badgeText = "", lockState = "";
  if (locked) {
    lockState = "locked";
    badgeText = reason && reason !== "none" && reason !== "unknown_cost_locked" ? `${lockLabel} · ${reasonLabel}` : lockLabel;
  } else if (reasonLabel) { lockState = "breaker"; badgeText = reasonLabel; }
  put("budget", badgeText ? `${base} · ${badgeText}` : base);
  const badge = byId("budget-lock-badge");
  badge.textContent = badgeText; badge.hidden = !badgeText; setAttr(badge, "data-lock", lockState);
}
function renderQA(qa, zh) {
  const node = byId("qa-badge");
  if (!qa) { node.textContent = ""; node.hidden = true; setAttr(node, "data-badge", ""); return; }
  const badge = (zh ? qa.badge_label_zh : qa.badge_label_en) || qa.badge_label_zh || qa.badge_label_en || "";
  const seatTag = (zh ? qa.seat_tag_label_zh : qa.seat_tag_label_en) || qa.seat_tag_label_zh || qa.seat_tag_label_en || "";
  const text = badge ? [badge, seatTag].filter(Boolean).join(" ") : "";
  const rawKind = qa.badge_kind || qa.badge || qa.kind || "";
  node.textContent = text; node.hidden = !text;
  setAttr(node, "data-badge", text && BADGE_KINDS.has(rawKind) ? rawKind : "");
}
function renderEvidence(ev, zh) {
  if (!ev) { put("evidence-route", ""); put("evidence-pack", ""); return; }
  let state = Object.hasOwn(EVIDENCE_LABELS, ev.state) ? ev.state : "integrity_failed";
  if (ev.schema_ver === "v2" && !Object.hasOwn(EVIDENCE_LABELS, ev.state)) {
    state = ev.integrity_ok === false ? "integrity_failed" : (ev.dissent_count > 0 ? "dissent_open" : (ev.official_pass === true && ev.can_stamp_independent === true ? "independent_pass" : (ev.route_mode === "fast" ? "single_seat" : "review_missing")));
  }
  put("evidence-route", EVIDENCE_LABELS[state][zh ? 0 : 1]);
  if (ev.schema_ver === "v2") {
    const fk = Object.hasOwn(FRESHNESS_LABELS, ev.freshness) ? ev.freshness : "UNKNOWN";
    const pass = ev.official_pass === true ? (zh ? "正式核验通过" : "Official check passed") : (zh ? "未通过正式核验" : "Not officially verified");
    put("evidence-pack", [ev.pack_id || "", ev.content_scan_status || "", `${FRESHNESS_LABELS[fk][zh ? 0 : 1]} (${fk})`, pass].filter(Boolean).join(" · "));
  } else { put("evidence-pack", `${ev.pack_id || ""} · ${ev.content_scan_status || ""}`); }
}
function render(s) {
  latestSnapshot = s;
  const zh = (userLocale || s.locale) === "zh-CN", snapId = s.snapshot_id || "";
  setLabels(zh);
  diffState.locale = zh ? "zh-CN" : "en";
  put("version", s.version);
  const snapNode = byId("snapshot-id");
  snapNode.textContent = snapId ? `${zh ? "快照" : "Snapshot"} ${snapId}` : ""; snapNode.hidden = !snapId;
  put("phase", s.five_phase?.phase || "Unknown");
  put("task", `${s.task_id || ""} · ${s.state || ""}`);
  put("local", zh ? "纯本地 · 零外发" : "Local only · Zero outbound");
  put("metrics", `${s.aggregate_metrics?.actual_model || "unknown"} · ${s.aggregate_metrics?.token_count ?? "unknown"} tokens`);
  list("seats", (s.seats || []).map(x => `${x.seat} · ${x.actual_model_status}`));
  list("leases", (s.leases || []).map(x => `${x.pane_id} · ${x.ui_state}`));
  list("approvals", (s.approvals || []).map(x => `${x.approval_ref} · ${x.status}`));
  list("verdicts", (s.council_verdicts || []).map(x => `${x.verdict_id} · ${x.council_grade}`));
  list("locks", (s.file_locks || []).map(x => x.rel_path));
  renderBudget(s.budget, zh);
  put("audit", `${s.audit?.count ?? 0} entries · ${s.audit?.valid === false ? "invalid" : (s.audit?.valid === true ? "valid" : "unknown")}`);
  renderEvidence(s.evidence, zh);
  renderQA(s.qa_consultation, zh);
  const dlg = s.dialogue;
  if (dlg) {
    const labels = {
      not_run: zh ? "未运行" : "Not run",
      integrity_failed: zh ? "对话证据完整性失败" : "Dialogue integrity failed",
      unresolved_dissent: zh ? "多席异议未解" : "Unresolved dialogue dissent",
      converged: zh ? "多席对话已收敛" : "Dialogue converged"
    };
    put("dialogue-status", labels[dlg.status] || labels.integrity_failed);
    put("dialogue-seats", (dlg.seats || []).join(", "));
  } else { put("dialogue-status", ""); put("dialogue-seats", ""); }
  const tr = s.transcript;
  if (tr) {
    const historyText = tr.history_present ? (zh ? "历史仍保留" : "History remains") : (zh ? "无历史" : "No history");
    const capText = tr.cap_reached ? (zh ? "容量触顶停写" : "Capacity write blocked") : "";
    const retentionText = tr.retention_blocked ? (zh ? "保留期到期停写" : "Retention write blocked") : "";
    const forcedText = tr.forced_none_reason ? `${zh ? "强制关闭原因" : "Forced none reason"}: ${tr.forced_none_reason}` : "";
    const bytesText = `${zh ? "字节用量" : "Bytes used"}: ${tr.total_bytes ?? 0} / ${tr.cap_bytes ?? 0}`;
    put("transcript-mode", `${zh ? "配置" : "Configured"} ${tr.configured_mode} · ${zh ? "有效" : "Effective"} ${tr.effective_mode} · ${historyText} · ${bytesText} · ${forcedText} · ${capText} ${retentionText} ${tr.status_notice || ""}`);
    list("transcript-list", (tr.recent_entries || []).map(e => `${e.session_id} #${e.seq} · ${e.preview}`));
  } else { put("transcript-mode", ""); list("transcript-list", []); }
  put("diff-prev", zh ? "上一页" : "Previous"); put("diff-next", zh ? "下一页" : "Next");
  if (!snapId && diffState.snapshotId) resetDiff();
  put("feedback", s.feedback_prompt?.visible ? s.feedback_prompt.message : "");
  renderReadiness(s.seats_readiness, zh);
}
let token = "";
try { token = new URLSearchParams(location.hash.slice(1)).get("token") || ""; } catch (_) {}
history.replaceState(null, "", location.pathname + location.search);
const themeKey = "tongtou.cockpit.theme";
let theme = "dark";
try { const saved = localStorage.getItem(themeKey); if (saved === "dark" || saved === "light") theme = saved; } catch (_) {}
document.documentElement.dataset.theme = theme;
byId("theme").addEventListener("click", () => {
  theme = theme === "dark" ? "light" : "dark";
  document.documentElement.dataset.theme = theme;
  try { localStorage.setItem(themeKey, theme); } catch (_) {}
});
byId("locale").addEventListener("click", () => {
  userLocale = (userLocale || latestSnapshot?.locale || "en") === "zh-CN" ? "en" : "zh-CN";
  if (latestSnapshot) render(latestSnapshot);
  else setLabels(userLocale === "zh-CN");
});
function setMode(mode) {
  document.documentElement.dataset.mode = mode;
  byId("mode-solo").setAttribute("aria-pressed", String(mode === "solo"));
  byId("mode-multi").setAttribute("aria-pressed", String(mode === "multi"));
}
byId("mode-solo").addEventListener("click", () => setMode("solo"));
byId("mode-multi").addEventListener("click", () => setMode("multi"));
setMode("solo");
let generation = 0, viewSeq = -1, eventId = "", active = false, stopped = false;
let streamController = null, pollController = null, refreshController = null, pollTimer = null, retryTimer = null;
const diffState = { snapshotId: "", cursor: "", history: [], nextCursor: "", staleRetried: false, controller: null, locale: "en" };
const headers = () => ({ Authorization: `Bearer ${token}`, ...(eventId ? { "Last-Event-ID": eventId } : {}) });
const diffHeaders = () => (token ? { Authorization: `Bearer ${token}` } : {});
function clearTimers() { if (pollTimer !== null) clearTimeout(pollTimer); if (retryTimer !== null) clearTimeout(retryTimer); pollTimer = retryTimer = null; }
function resetDiff() {
  diffState.controller?.abort(); diffState.controller = null;
  diffState.snapshotId = ""; diffState.cursor = ""; diffState.history = []; diffState.nextCursor = ""; diffState.staleRetried = false;
  put("diff-meta", ""); list("diff-list", []); byId("diff-prev").disabled = true; byId("diff-next").disabled = true;
}
function stop(message) {
  stopped = true; generation++; active = false; clearTimers();
  streamController?.abort(); pollController?.abort(); refreshController?.abort(); diffState.controller?.abort();
  put("health", message);
}
function unauthorized() { stop("Reconnect: open a fresh tongtou web link"); }
function renderDiffData(data) {
  const zh = diffState.locale === "zh-CN", rows = data?.items || data?.entries || data?.files || [];
  list("diff-list", rows.map(e => {
    const add = e.added_lines ?? e.added ?? e.insertions, del = e.removed_lines ?? e.deleted ?? e.deletions;
    const stats = add != null || del != null ? `+${add ?? 0} / -${del ?? 0}` : "";
    return [e.status || e.change_kind || e.op || "", e.rel_path || e.path || "", stats, e.summary || "", e.truncated ? (zh ? "已截断" : "Truncated") : ""].filter(Boolean).join(" · ");
  }));
  diffState.nextCursor = data?.next_cursor || "";
  const page = diffState.history.length + 1, count = data?.total_files ?? data?.total ?? data?.total_entries ?? rows.length;
  const meta = [zh ? `${count} 项` : `${count} items`, zh ? `第 ${page} 页` : `Page ${page}`, data?.truncated ? (zh ? "已截断" : "Truncated") : ""].filter(Boolean).join(" · ");
  put("diff-meta", rows.length ? meta : (zh ? "当前无文件变更" : "No workspace changes"));
  byId("diff-prev").disabled = diffState.history.length === 0; byId("diff-next").disabled = !diffState.nextCursor;
}
async function refreshSnapshot(gen) {
  if (stopped || gen !== generation || !token || refreshController) return;
  const controller = new AbortController(); refreshController = controller;
  try {
    const res = await fetch("/api/v1/snapshot", { headers: headers(), credentials: "omit", cache: "no-store", signal: controller.signal });
    if (res.status === 401) { unauthorized(); return; }
    if (res.ok) apply(await res.json(), gen);
  } catch (_) {}
  finally { if (refreshController === controller) refreshController = null; }
}
async function loadDiff(snapId, cursor, gen) {
  if (stopped || gen !== generation || !snapId) return;
  diffState.controller?.abort();
  const controller = new AbortController(); diffState.controller = controller;
  const url = "/api/v1/diff?snapshot_id=" + encodeURIComponent(snapId) + "&limit=20" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : "");
  try {
    const res = await fetch(url, { headers: diffHeaders(), credentials: "omit", cache: "no-store", signal: controller.signal });
    if (stopped || gen !== generation || snapId !== diffState.snapshotId) return;
    if (res.status === 401) { unauthorized(); return; }
    if (res.status === 409) {
      let code = ""; try { const err = await res.json(); code = err?.code || err?.error || ""; } catch (_) {}
      put("diff-meta", diffState.locale === "zh-CN" ? "快照已更新，正在刷新变更…" : "Snapshot updated; refreshing diff…");
      if ((!code || code === "ERR_SNAPSHOT_STALE") && !diffState.staleRetried) { diffState.staleRetried = true; refreshSnapshot(gen); }
      return;
    }
    if (!res.ok) throw new Error("diff unavailable");
    const data = await res.json();
    if (!stopped && gen === generation && snapId === diffState.snapshotId) renderDiffData(data);
  } catch (_) {
    if (!stopped && gen === generation && snapId === diffState.snapshotId && !(controller.aborted || controller.signal?.aborted)) {
      put("diff-meta", diffState.locale === "zh-CN" ? "变更暂不可用" : "Diff unavailable");
    }
  } finally { if (diffState.controller === controller) diffState.controller = null; }
}
byId("diff-next").addEventListener("click", () => {
  if (stopped || !diffState.snapshotId || !diffState.nextCursor) return;
  diffState.history.push(diffState.cursor); diffState.cursor = diffState.nextCursor;
  loadDiff(diffState.snapshotId, diffState.cursor, generation);
});
byId("diff-prev").addEventListener("click", () => {
  if (stopped || !diffState.snapshotId || !diffState.history.length) return;
  diffState.cursor = diffState.history.pop(); loadDiff(diffState.snapshotId, diffState.cursor, generation);
});
function apply(s, gen) {
  if (stopped || gen !== generation) return;
  const seq = Number(s.view_seq ?? -1);
  if (Number.isFinite(seq) && seq >= 0 && seq < viewSeq) return;
  if (Number.isFinite(seq) && seq >= 0) viewSeq = seq;
  render(s); put("health", "ok");
  const snapId = s.snapshot_id || "";
  if (snapId && snapId !== diffState.snapshotId) {
    diffState.snapshotId = snapId; diffState.cursor = ""; diffState.history = []; diffState.nextCursor = ""; diffState.staleRetried = false;
    loadDiff(snapId, "", gen);
  }
}
async function poll() {
  if (stopped || active || !token || pollController) return;
  const gen = generation, controller = new AbortController(); pollController = controller;
  try {
    const res = await fetch("/api/v1/snapshot", { headers: headers(), credentials: "omit", cache: "no-store", signal: controller.signal });
    if (res.status === 401) { unauthorized(); return; }
    if (!res.ok) throw new Error("snapshot unavailable");
    apply(await res.json(), gen);
  } catch (_) { if (!stopped && gen === generation) put("health", "Local view unavailable"); }
  finally {
    if (pollController === controller) pollController = null;
    if (!stopped && !active && gen === generation) pollTimer = setTimeout(poll, 5000);
  }
}
function fallback(gen) {
  if (stopped || gen !== generation) return;
  active = false;
  if (pollTimer === null && !pollController) poll();
  if (retryTimer === null) retryTimer = setTimeout(function retry() {
    retryTimer = null;
    if (pollController) { retryTimer = setTimeout(retry, 1000); return; }
    connect();
  }, 5000);
}
function consumeFrame(frame, gen) {
  let event = "message", id = "", data = "";
  for (const line of frame.split("\n")) {
    if (line.startsWith("event:")) event = line.slice(6).trim();
    else if (line.startsWith("id:")) id = line.slice(3).trim();
    else if (line.startsWith("data:")) data += line.slice(5).trimStart();
  }
  if (gen !== generation || stopped || !data) return;
  if (event === "reset") { viewSeq = -1; eventId = ""; return; }
  if (event === "error") {
    try {
      const alert = JSON.parse(data);
      if (alert.error === "ERR_STREAM_BACKPRESSURE") {
        put("health", diffState.locale === "zh-CN" ? "实时更新积压；正在恢复" : "Live updates delayed; recovering");
      } else {
        put("health", diffState.locale === "zh-CN" ? "实时更新暂不可用" : "Live updates unavailable");
      }
    } catch (_) { put("health", "Live updates unavailable"); }
    return;
  }
  if (event !== "snapshot" && event !== "message") return;
  try { const snapshot = JSON.parse(data); const seq = Number(id.split(":").pop()); if (id && Number.isSafeInteger(seq)) snapshot.view_seq = seq; apply(snapshot, gen); if (id) eventId = id; } catch (_) {}
}
async function connect() {
  if (stopped || !token) { unauthorized(); return; }
  const gen = ++generation;
  clearTimers(); pollController?.abort(); pollController = null;
  const controller = new AbortController(); streamController = controller;
  try {
    const res = await fetch("/api/v1/events", { headers: headers(), credentials: "omit", cache: "no-store", signal: controller.signal });
    if (res.status === 401) { unauthorized(); return; }
    if (!res.ok || !res.body?.getReader) throw new Error("stream unavailable");
    active = true;
    const reader = res.body.getReader(), decoder = new TextDecoder(); let buffer = "";
    while (!stopped && gen === generation) {
      const { value, done } = await reader.read(); if (done) break;
      buffer += decoder.decode(value, { stream: true }).replace(/\r\n/g, "\n");
      let end; while ((end = buffer.indexOf("\n\n")) >= 0) { consumeFrame(buffer.slice(0, end), gen); buffer = buffer.slice(end + 2); }
      if (buffer.length > 262144) throw new Error("stream frame too large");
    }
  } catch (_) {}
  finally { controller.abort(); if (streamController === controller) streamController = null; fallback(gen); }
}
window.addEventListener("pagehide", () => stop("Closed"));
if (!token) unauthorized(); else connect();
