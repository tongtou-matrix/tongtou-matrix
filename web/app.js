"use strict";
(() => {
const $ = id => document.getElementById(id);
const all = selector => [...document.querySelectorAll(selector)];
const set = (id, text) => { $(id).textContent = text; };
function el(tag, text = "", css = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = css;
  return node;
}
const paths = {
  person:"M16 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM4 21v-2a6 5 0 0 1 6-5h4a6 5 0 0 1 6 5v2",
  group:"M13 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM2 21v-2q0-5 7-5t7 5v2M17 4a4 4 0 0 1 0 7M18 14q4 1 4 6",
  sun:"M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5",
  moon:"M21 13a9 9 0 1 1-10-10A8 8 0 0 0 21 13Z",
  shield:"M12 2 3 6v6q0 6 9 10 9-4 9-10V6ZM8 12l3 3 5-6",
  scan:"M3 8V4h5m8 0h5v4M3 16v4h5m8 0h5v-4M2 12h20m-14-3h8M8 15h5",
  box:"M12 2 2 7v10l10 5 10-5V7ZM2 7l10 5 10-5M12 12v10M7 4.5l10 5",
  play:"M6 4v16l14-8Z", bolt:"M14 2 3 14h8l-1 8 11-13h-8Z",
  undo:"M3 5v6h6M4 10a9 9 0 1 1 1 7",
  file:"M5 2h9l5 5v15H5ZM14 2v6h5M9 12h6m-6 5h5",
  copy:"M9 9h12v12H9ZM15 5V3H3v12h2",
  info:"M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0ZM12 11v5m0-9v.5",
  plug:"M8 3v5m8-5v5M5 8h14v4a7 7 0 0 1-14 0ZM12 19v3",
  link:"M10 14l4-4M7 12l-2 2a4 4 0 0 0 6 6l3-3M10 7l3-3a4 4 0 0 1 6 6l-2 2"
};
function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", "icon");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(svg.namespaceURI, "path");
  path.setAttribute("d", paths[name]);
  svg.append(path);
  return svg;
}
all("[data-icon]").forEach(n => n.prepend(icon(n.dataset.icon)));
const labels = all("[data-zh]").map(n => [n, n.textContent, n.dataset.zh]);
const token = new URLSearchParams(location.hash.slice(1)).get("token");
history.replaceState(null, "", location.pathname);
let zh = false, localeChosen = false, page = "verify", snapshot, snippets;
const t = (en, cn) => zh ? cn : en;
async function api(path, body) {
  if (!token) throw Error("401");
  const response = await fetch("/api/v1/" + path, {
    method: body === undefined ? "GET" : "POST",
    headers: {"X-Tongtou-Token": token, "Content-Type": "application/json"},
    credentials: "omit", redirect: "error", cache: "no-store",
    body: JSON.stringify(body)
  });
  if (!response.ok) throw Error(String(response.status));
  return response.json();
}
function fail(e) {
  const errors = {
    401: t("Reopen the full URL printed by tongtou web.", "请重新打开 tongtou web 打印的完整链接。"),
    413: t("Request exceeds 64 KiB.", "请求超过 64 KiB。"),
    422: t("Output could not be verified. Nothing was returned.", "脱敏结果未通过检查，已停止输出。")
  };
  set("error", errors[e.message] || t("Local operation failed. Check the server and retry.", "本地操作失败，请检查服务后重试。"));
  $("error").hidden = false;
}
let toastTimer;
async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
    set("toast", t("Copied", "已复制"));
  } catch {
    set("toast", t("Clipboard unavailable. Select the text to copy.", "剪贴板不可用，请手动选择文本复制。"));
  }
  clearTimeout(toastTimer);
  $("toast").hidden = false;
  toastTimer = setTimeout(() => { $("toast").hidden = true; }, 2200);
}
all("[data-copy]").forEach(b => b.onclick = () => {
  const source = $(b.dataset.copy);
  copy(source.value ?? source.textContent);
});

const steps = {
  redaction:["scan","Redaction","隐私脱敏","Remove test secrets and local paths.","移除合成凭据与本机路径。"],
  provenance:["group","Review provenance","复核来源","Block self-review and evaluate three providers.","拦截同厂自审，校验三方独立性。"],
  tamper:["bolt","Tamper detection","篡改检测","Reject a one-byte manifest change.","拦截清单中 1 字节的改动。"],
  signature:["shield","Ed25519 signature","Ed25519 签名","Verify the original with a pinned key.","使用固定公钥验签原始证据包。"]
};
let demo, experiment, busy = false, demoFailed = false;
function renderChecks() {
  $("checks").replaceChildren();
  for (const [id, [glyph,en,cn,desc,detail]] of Object.entries(steps)) {
    const result = demo?.checks.find(item => item.id === id)?.result;
    const card = el("article","","panel");
    const row = el("div","","row"), tile = el("span","","tile");
    tile.append(icon(glyph));
    const blocked = result === "REJECT";
    const state = blocked ? t("Blocked","已拦截") : t("Passed","通过");
    row.append(tile, el("span",result ? state : "—","tag " + (result ? blocked ? "warn" : "ok" : "")));
    card.append(row,el("h3",t(en,cn)),el("p",t(desc,detail)));
    $("checks").append(card);
  }
  set("runtime", demo ? demo.pack_id + " · " + demo.elapsed_ms + " ms" : "");
  const result = experiment || demo;
  const rejected = experiment?.verified === false;
  const summary = rejected ? t("Tampering blocked","篡改已拦截") : experiment ? t("New pack verified","合法包已恢复") : t("4 / 4 checks complete","4 / 4 项验真已完成");
  $("summary").classList.toggle("failed",demoFailed);
  set("summary",busy ? t("Checking…","正在验真…") : demoFailed ? t("Check failed","验真失败") : summary);
  $("manifest").hidden = !result || busy || demoFailed;
  if (!result) return;
  set("file","manifest.json · SHA-256");
  set("digest",result.sha256);
  set("integrity", rejected ? t("Rejected","拒绝") : t("Verified","已验证"));
  $("integrity").className = rejected ? "tag bad" : "tag ok";
  $("diff").hidden = !rejected;
  if (!rejected) return;
  set("diagnostic", t(result.diagnostic,"VerifyPack 拒绝了 manifest.json，内容摘要 manifest_content_sha256 失配。"));
  set("original",result.original_sha256);
  set("modified",result.sha256);
  const pos = [...result.before].findIndex((c,i) => c !== result.after[i]);
  for (const id of ["before","after"]) {
    const raw = result[id];
    $(id).replaceChildren(raw.slice(0,pos), el("mark",raw[pos]), raw.slice(pos+1));
  }
}
async function runDemo(tamper) {
  if (busy) return;
  busy = true;
  demoFailed = false;
  $("error").hidden = true;
  if (tamper === undefined) demo = null;
  experiment = null;
  all("#controls button").forEach(b => b.disabled = true);
  renderChecks();
  try {
    if (tamper === undefined) demo = await api("demo/run",{});
    else experiment = await api("demo/tamper",{tamper});
  } catch (e) {
    demoFailed = true;
    fail(e);
  } finally {
    busy = false;
    all("#controls button").forEach(b => b.disabled = false);
    renderChecks();
  }
}
$("run").onclick = () => runDemo();
$("tamper").onclick = () => runDemo(true);
$("restore").onclick = () => runDemo(false);

let scanID = 0, scanResult;
function renderScan() {
  $("counts").replaceChildren();
  if (!scanResult) return;
  const {paths,secrets} = scanResult.counts;
  $("counts").append(el("span",t("Secrets","敏感项") + " · " + secrets,"tag warn"),
    el("span",t("Paths","路径") + " · " + paths,"tag assist"),
    el("span",scanResult.changed ? t("Redacted","已脱敏") : t("Unchanged","未改动"),"tag ok"));
}
const copyClean = document.querySelector('[data-copy="clean"]');
function resetScan() {
  scanID++;
  scanResult = null;
  $("clean").value = "";
  copyClean.disabled = true;
  const bytes = new TextEncoder().encode(JSON.stringify({text:$("raw").value})).length;
  set("size", (bytes / 1024).toFixed(2) + " / 64 KiB");
  $("scan").disabled = bytes > 65536 || !$("raw").value;
  renderScan();
}
$("raw").oninput = resetScan;
$("sample").onclick = () => {
  $("raw").value = "INFO  task=offline-demo\nDEBUG password=synthetic-demo\nWARN  /Users/example/private/plan.txt\nINFO  completed";
  resetScan();
};
$("scan").onclick = async () => {
  resetScan();
  const id = scanID;
  $("scan").disabled = true;
  $("error").hidden = true;
  try {
    const result = await api("redact",{text:$("raw").value});
    if (scanID !== id) return;
    scanResult = result;
    $("clean").value = result.redacted;
    copyClean.disabled = false;
    renderScan();
  } catch(e) { if (scanID === id) fail(e); }
  finally { if (scanID === id) $("scan").disabled = false; }
};

const names = {claude:"Claude Code",codex:"Codex",grok:"Grok",gemini:"Gemini",agy:"AGY",
  deepseek:"DeepSeek",qwen:"Qwen",kimi:"Kimi",glm:"GLM",ollama:"Ollama",minimax:"MiniMax",doubao:"Doubao",openai:"OpenAI"};
function readiness(list, data, cli) {
  $(list).replaceChildren();
  for (const entry of data) {
    const item = el("li"), row = el("div","","row");
    let state = entry.env_set ? t("Set","已配置") : t("Unset","未配置");
    if (entry.local_zero_key) state = t("No key needed","本地免 Key");
    if (cli) state = entry.installed ? t("Found","已发现") : t("Missing","未发现");
    const ready = cli ? entry.installed : entry.local_zero_key || entry.env_set;
    row.append(el("strong",names[entry.name]),el("span",state,ready ? "tag ok" : "tag warn"));
    item.append(row);
    if (cli) {
      const actions = el("div","","actions");
      const docs = el("a",t("Official docs ↗","官方文档 ↗"));
      docs.href = entry.install_url;
      docs.target = "_blank";
      docs.rel = "noopener noreferrer";
      actions.append(docs);
      if (!entry.installed) {
        const install = el("button",t("Copy install command","复制安装命令"));
        install.title = entry.install_command;
        install.onclick = () => copy(entry.install_command);
        actions.append(install);
      }
      item.append(actions);
    } else item.append(el("code",entry.api_key_env || entry.model));
    $(list).append(item);
  }
}

let multi = false, generation = 0, catalog = [], custom = [];
const selectors = all(".seat select");
const grades = {
  solo_draft:["Solo draft","单席草稿",""],
  self_review_blocked:["Self-review blocked","已拦截自审","bad"],
  unverified_route:["Unverified route","路由未核实","warn"],
  assisted_review:["Assisted review","辅助审查","assist"],
  cross_vendor_eligible:["Cross-vendor eligible","符合跨厂条件","ok"]
};
function renderOptions() {
  if (!snapshot) return;
  const cli = snapshot.seats_readiness.map(s => ({...s, route_type:"official_cli", label:names[s.name]+" CLI"}));
  const presets = snapshot.presets.map(s => ({...s, route_type:s.local_zero_key ? "local":"official_api",
    label:names[s.name]+(s.local_zero_key ? "" : " API")+" · "+s.model}));
  catalog = [...cli,...presets,...custom];
  const defaults = ["codex","claude","grok","gemini"];
  selectors.forEach((select,i) => {
    const old = select.value;
    select.replaceChildren();
    let index = 0;
    for (const [label,entries] of [["CLI",cli],[t("Presets","预设"),presets],[t("Custom","自定义"),custom]]) {
      if (!entries.length) continue;
      const group = el("optgroup");
      group.label = label;
      for (const entry of entries) group.append(new Option(entry.label,String(index++)));
      select.append(group);
    }
    select.value = old || String(cli.findIndex(s => s.name === defaults[i]));
  });
  readiness("clis",snapshot.seats_readiness,true);
  readiness("presets",snapshot.presets,false);
}
async function preview() {
  document.body.classList.toggle("many",multi);
  $("solo").setAttribute("aria-pressed",String(!multi));
  $("multi").setAttribute("aria-pressed",String(multi));
  $("blade").hidden = !$("extra").checked;
  if (page !== "seats" || !catalog.length) return;
  const seq = ++generation;
  const [author,a,b,fourth] = selectors.map(select => {
    const s = catalog[select.value];
    select.nextElementSibling.textContent = [s.provider,s.model,s.base,s.env].filter(Boolean).join(" · ");
    // Custom URLs, variable names and model IDs stay in the browser.
    if (s.route_type === "custom") return {name:"custom",provider:"unknown",route_type:"custom"};
    return {name:s.name, provider:s.provider, route_type:s.route_type};
  });
  $("verdict").className = "";
  set("grade",t("Checking…","正在评估…"));
  set("reason","");
  try {
    const result = await api("provenance/check",{
      mode: multi ? "multi":"solo", author, reviewers:multi ? [a,b]:[],
      fourth_blade:multi && $("extra").checked ? fourth : undefined
    });
    if (seq !== generation) return;
    const [en,cn,tone] = grades[result.grade];
    $("verdict").className = tone;
    set("grade",t(en,cn));
    set("reason",t(result.reason_en,result.reason_zh));
  } catch(e) {
    if (seq === generation) { set("grade",t("Unavailable","暂不可用")); fail(e); }
  }
}
selectors.forEach(select => select.onchange = preview);
$("extra").onchange = preview;
$("solo").onclick = () => { multi = false; preview(); };
$("multi").onclick = () => { multi = true; preview(); };

function validCustom(item) {
  const {name,provider,base,model,env} = item;
  if (![name,provider,base,model,env].every(s => typeof s === "string" && s.trim())) return false;
  if (!/^[A-Z_][A-Z0-9_]{0,63}$/.test(env) || !/^[\w./:-]{1,96}$/.test(model)) return false;
  if (![name,provider].every(s => /^[\p{L}\p{N} ._-]{1,48}$/u.test(s))) return false;
  if ([name,provider,base,model,env].some(s => /(?:sk-|xai-|ghp_|AIza|github_pat_|Bearer\s|[a-z0-9]{32})/i.test(s))) return false;
  let url;
  try { url = new URL(base); } catch { return false; }
  const local = ["localhost","127.0.0.1","[::1]"].includes(url.hostname);
  return base.length <= 200 && !url.username && !url.password && !url.search && !url.hash &&
    (url.protocol === "https:" || local && url.protocol === "http:") && /^[/\w.-]*$/.test(url.pathname);
}
function entryFor({name,provider,model,base,env}) {
  return {name,provider,model,base,env,route_type:"custom",label:name+" · "+model};
}
try {
  custom = JSON.parse(sessionStorage.getItem("tongtou.models") || "[]").filter(validCustom).map(entryFor);
} catch { custom = []; }
$("add").onclick = () => { $("custom").hidden = false; $("custom").elements[0].focus(); };
$("cancel").onclick = () => { $("custom").reset(); $("custom").hidden = $("invalid").hidden = true; };
$("custom").onsubmit = event => {
  event.preventDefault();
  const {title,vendor,base,model,env} = Object.fromEntries(new FormData(event.target));
  const item = {name:title.trim(),provider:vendor.trim(),model:model.trim(),base:base.trim(),env:env.trim()};
  if (!validCustom(item)) {
    $("invalid").hidden = false;
    event.target.reset();
    return;
  }
  custom.push(entryFor(item));
  try { sessionStorage.setItem("tongtou.models",JSON.stringify(custom)); } catch { /* memory only */ }
  $("cancel").click();
  renderOptions();
  $("author").value = String(catalog.length - 1);
  preview();
};

let client = "claude";
function renderMCP() {
  const codex = client === "codex";
  $("toml").hidden = !codex;
  $("toml").disabled = !snippets;
  document.querySelector('[data-copy="snippet"]').disabled = !snippets;
  all("[data-client]").forEach(b => b.setAttribute("aria-pressed",String(client === b.dataset.client)));
  set("configPath",codex ? t("Use native TOML in ~/.codex/config.toml. JSON shown for reference.",
    "请将原生 TOML 写入 ~/.codex/config.toml。下方 JSON 供对照。") : client === "claude" ? ".mcp.json" : ".cursor/mcp.json");
  set("snippet",snippets ? JSON.stringify(snippets[client],null,2) : "…");
}
$("toml").onclick = () => copy(snippets.codex_toml);
all("[data-client]").forEach(b => b.onclick = () => { client = b.dataset.client; renderMCP(); });

const packCommand = 'out=$(mktemp -d "$HOME/tongtou.XXXXXXXX") &&\n' +
  'printf "objective: local check\\n" > "$out/report.txt" &&\n' +
  'result=$(tongtou pack --artifact "$out/report.txt" --out "$out/pack") &&\n' +
  'printf "%s\\n" "$result" && pin=${result##* }';
const verifyCommand = 'tongtou verify --dir "$out/pack/evidence/local-pack" --anchor "$out/pack/trust-anchor.json" --anchor-sha256 "$pin"';
function commands() {
  $("commands").replaceChildren();
  const rows = [
    [t("Sign a sample file","签章示例文件"),packCommand],
    [t("Verify in the same shell after signing","签章成功后在同一终端验真"),verifyCommand],
    [t("Test encrypted transcripts","演练加密记录"),"tongtou transcript --demo"]
  ];
  for (const [label,cmd] of rows) {
    const panel = el("article","","panel"), row = el("div","","row");
    const button = el("button",t("Copy","复制"));
    button.prepend(icon("copy"));
    button.onclick = () => copy(cmd);
    row.append(el("h2",label),button);
    panel.append(row,el("pre",cmd));
    $("commands").append(panel);
  }
}
function audit(report) {
  $("valid").className = "tag " + (report?.valid ? "ok" : "warn");
  set("valid",report ? report.valid ? t("Valid","有效") : t("Invalid","无效") : "…");
  set("entries",report ? report.count + t(" entries · latest"," 条 · 最新哈希") : "");
  set("latest",report?.latest_hash || "");
}
function theme() {
  const dark = document.documentElement.dataset.theme === "dark";
  $("theme").replaceChildren(icon(dark ? "sun" : "moon"));
  $("theme").ariaLabel = dark ? t("Light mode","浅色主题") : t("Dark mode","深色主题");
}
function translate() {
  document.documentElement.lang = zh ? "zh-CN":"en";
  labels.forEach(([node,en,cn]) => node.textContent = t(en,cn));
  theme();
  renderChecks();
  renderScan();
  renderOptions();
  preview();
  renderMCP();
  commands();
  audit(snapshot?.audit);
}
$("theme").onclick = () => {
  const doc = document.documentElement;
  doc.dataset.theme = doc.dataset.theme === "dark" ? "light":"dark";
  theme();
};
$("locale").onclick = () => { localeChosen = true; zh = !zh; translate(); };

async function refresh() {
  if (page === "pack") audit(null);
  try {
    snapshot = await api("snapshot");
    if (!localeChosen) zh = snapshot.locale === "zh-CN";
    set("version",snapshot.version);
    translate();
  } catch(e) { fail(e); }
}
all("[data-page]").forEach(button => button.onclick = async () => {
  page = button.dataset.page;
  all("[data-page]").forEach(n => n.removeAttribute("aria-current"));
  button.setAttribute("aria-current","page");
  all("main > section").forEach(section => section.hidden = section.id !== page);
  $("error").hidden = true;
  if (page === "pack" || !snapshot) await refresh();
  if (page === "seats") {
    preview();
    if (!snippets) {
      try { snippets = await api("mcp-snippet"); renderMCP(); }
      catch (e) { fail(e); }
    }
  }
});
resetScan();
runDemo();
refresh();
})();
