import { action, api, copy, el, field, icon } from './api.js'

const kinds = new Map([
  ['sim', ['演练', 'Simulated']],
  ['local', ['本机', 'Local']],
  ['api', 'API'],
  ['cli', 'CLI']
])

function readiness(route, kind) {
  const status = el('div', 'row')
  function flag(ready, yes, no) {
    status.append(el('span', ready ? 'badge good' : 'badge muted', ready ? yes : no))
  }
  if (kind === 'cli') {
    flag(route.installed, ['PATH 已发现', 'On PATH'], ['PATH 未发现', 'Off PATH'])
    status.append(el('small', 'muted', ['仅发现', 'Discovery only']))
    return status
  }
  if (kind === 'api') {
    flag(route.env_set, ['变量已设', 'Env set'], ['变量未设', 'Env unset'])
    flag(route.armed, ['已武装', 'Armed'], ['未武装', 'Unarmed'])
  }
  flag(route.runnable, ['可运行', 'Runnable'], ['不可运行', 'Disabled'])
  return status
}

function setup(route, kind) {
  if (kind !== 'cli') return el('code', 'muted', route.api_key_env || route.host || '—')
  const button = copy(route.install_command, ['复制安装命令', 'Copy install command'])
  button.title = route.install_command
  const docs = el('a', 'row', ['官方文档', 'Docs'], icon('external'))
  docs.href = route.install_url
  docs.target = '_blank'
  docs.rel = 'noopener noreferrer'
  return el('div', 'row', button, docs)
}

function routeTable(routes) {
  const columns = [['类型', 'Type'], ['规范路由', 'Route'], ['厂商 / 模型', 'Provider / Model'],
    ['就绪状态', 'Readiness'], ['配置', 'Setup']]
  const header = el('tr', '', ...columns.map(label => el('th', '', label)))
  const table = el('table', 'routes', el('thead', '', header))
  const unique = new Map(routes.map(row => [row.route, row]))
  for (const [kind, label] of kinds) {
    const body = el('tbody', '')
    for (const r of unique.values()) {
      if (!r.route.startsWith(kind + ':')) continue
      const row = el('tr', '',
        el('td', '', el('span', 'badge', label)),
        el('td', 'mono', r.route),
        el('td', '', el('strong', '', r.provider), r.model ? el('small', 'muted', r.model) : null),
        el('td', '', readiness(r, kind)),
        el('td', '', setup(r, kind)))
      row.dataset.route = r.route
      body.append(row)
    }
    table.append(body)
  }
  return table
}

function draftForm() {
  const model = el('input', '')
  const env = el('input', '')
  for (const input of [model, env]) {
    input.autocomplete = 'off'
    input.spellcheck = false
    input.maxLength = 64
  }
  model.placeholder = 'my-model:1'
  env.placeholder = 'MY_MODEL_API_KEY'
  const result = el('div', 'row')
  result.setAttribute('aria-live', 'polite')
  const form = el('form', 'stack',
    el('p', 'muted', ['仅在本页暂存，刷新即清除。草稿不参与运行，不出站。只填环境变量名，切勿粘贴密钥。',
      'Page-only draft. Reload to discard. No requests. Enter a variable name, never a key.']),
    el('div', 'grid cols2', field(['模型 ID', 'Model ID'], model), field(['环境变量名', 'Environment variable'], env)),
    el('div', 'row', el('button', '', ['暂存草稿', 'Save draft']), result))
  form.onsubmit = event => {
    event.preventDefault()
    const id = model.value.trim()
    const name = env.value.trim()
    form.reset()
    if (!/^[\w][\w./:-]{0,63}$/.test(id) || !/^[A-Z_][A-Z0-9_]{0,63}$/.test(name) ||
        /(?:sk-|xai-|ghp_|AIza|github_pat_|[a-z0-9]{32})/i.test(id + ' ' + name)) {
      result.replaceChildren(el('span', 'warn', ['请检查模型 ID 和大写变量名，勿填密钥。',
        'Check the model ID and uppercase variable name. Omit secrets.']))
      return
    }
    result.replaceChildren(el('span', 'badge', ['草稿', 'Draft']), el('code', '', id + ' · ' + name),
      action(['移除', 'Remove'], () => result.replaceChildren(), 'quiet'))
  }
  return el('details', 'draft', el('summary', '', ['自定义草稿模型', 'Custom model draft']), form)
}

function mcpSelfcheck() {
  const result = el('div', 'row')
  result.setAttribute('aria-live', 'polite')
  const check = action(['本地 MCP 一键自检', 'Run local MCP self-check'], async () => {
    result.replaceChildren()
    const { ok, initialize, tools } = await api('/mcp/selfcheck', {})
    if (!ok || !initialize?.protocolVersion || !Array.isArray(tools)) {
      result.append(el('span', 'warn', ['自检未通过', 'Self-check failed']))
      return
    }
    result.append(el('span', 'badge good', ['initialize 通过', 'initialize passed']),
      el('code', 'muted', initialize.protocolVersion),
      el('span', 'badge good', ['tools/list 通过', 'tools/list passed']),
      ...tools.map(tool => el('code', '', tool.name)))
  }, 'primary', 'activity')
  return el('div', 'row', check, result)
}

function clients(snippets) {
  const choices = el('div', 'segmented')
  const config = el('div', 'stack')
  const options = [
    ['Claude Code', '.mcp.json', JSON.stringify(snippets.claude, null, 2)],
    ['Codex', '~/.codex/config.toml', snippets.codex_toml],
    ['Cursor', '.cursor/mcp.json', JSON.stringify(snippets.cursor, null, 2)]
  ]
  function select(index) {
    Array.from(choices.children).forEach((button, i) => {
      button.classList.toggle('active', i === index)
      button.setAttribute('aria-pressed', String(i === index))
    })
    const [, path, snippet] = options[index]
    config.replaceChildren(el('div', 'row spread', el('code', 'muted', path),
      copy(snippet, ['复制配置', 'Copy configuration'])), el('pre', 'mono', snippet))
  }
  options.forEach(([name], index) => {
    const button = el('button', '', name)
    button.onclick = () => select(index)
    choices.append(button)
  })
  select(0)
  return el('div', 'stack', choices, config)
}

export function connect(root, ctx) {
  const { routes, mcp } = ctx.catalog
  const table = routeTable(routes)
  root.append(el('h1', '', ['连接', 'Models & MCP']),
    el('section', 'panel stack',
      el('div', 'row spread', el('h2', '', ['模型路由', 'Model routes']),
        el('span', 'badge', String(table.querySelectorAll('[data-route]').length), [' 条路由', ' routes'])),
      el('p', 'muted', ['可运行仅表示配置允许调用。未探测服务、登录或额度。CLI 只提供安装指引。',
        'Runnable checks configuration only. Service, login and quota unverified. Install CLIs manually.']),
      table, draftForm()),
    el('section', 'panel stack', el('h2', '', ['接入你的 AI 工具（MCP）', 'Connect your AI tools (MCP)']),
      mcpSelfcheck(), clients(mcp)))
}
