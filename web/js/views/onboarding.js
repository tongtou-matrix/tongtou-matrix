import { api } from '../api.js';
import { action, el, icon, notify, openModal } from '../dom.js';
import { localize, t } from '../i18n.js';
import { defaultVariantFor, getEnabledReadyModels } from '../utils/seats.js';
import { ensureProviderCatalog, renderCustomProviderForm } from './custom_provider.js';
import { renderProviderCard } from './provider_card.js';

export function openSecurityAuditModal(store, onAfterWipe) {
  const out = el('div', 'stack-sm');
  const hasKeys = (store.state.models || []).some(
    m => m.key_source === 'session' || m.key_source === 'keychain'
  );

  const runBtn = action(['立即扫描本机状态目录', 'Run zero-leakage scan'], async () => {
    const res = await api('/security/selfcheck');
    const ok = res.ok && res.disk_plaintext_keys_found === 0;
    const kb = ((res.bytes_scanned || 0) / 1024).toFixed(1);
    out.replaceChildren(
      el('div', 'card stack-xs',
        el('div', 'spread',
          el('span', ok ? 'badge badge-good' : 'badge badge-bad',
            ok ? ['0 明文密钥残留 · 通过', 'Zero plaintext keys found'] : ['发现异常残留', 'Plaintext residue detected']),
          el('code', 'text-xs mono', `${res.files_scanned || 0} files (${kb} KB)`)),
        el('p', 'text-xs text-secondary no-margin', [
          `免 Key CLI: ${res.cli_zero_key_count} · 内存密钥: ${res.ram_keys_count} · 钥匙串: ${res.keychain_keys_count} · 环境变量: ${res.env_keys_count}`,
          `Zero-key CLIs: ${res.cli_zero_key_count} · RAM: ${res.ram_keys_count} · Keychain: ${res.keychain_keys_count} · Env: ${res.env_keys_count}`
        ])));
  }, 'btn btn-primary btn-sm', 'shield');

  const body = el('div', 'stack-sm',
    el('p', 'text-sm text-secondary no-margin', [
      'API 密钥仅保存在内存或操作系统钥匙串（DPAPI / Keychain），不会写入配置文件。前端无法读回已存密钥。',
      'API keys stay in RAM or your OS key vault only. They are never written to plain-text config files.'
    ]),
    el('div', 'row-sm', runBtn),
    out);

  const footer = [];
  if (hasKeys) {
    footer.push(action(['一键销毁全部密钥', 'Wipe all keys'], async () => {
      const res = await api('/security/panic-wipe', {});
      store.setModels(res.models || []);
      notify([`已销毁 ${res.wiped || 0} 项密钥`, `Wiped ${res.wiped || 0} keys`]);
      onAfterWipe?.();
    }, 'btn btn-danger btn-sm', 'trash'));
  }

  openModal({
    title: ['密钥安全自检', 'Key Vault Audit'],
    body,
    footer: footer.length ? el('div', 'row-sm', ...footer) : null
  });
}

export function createProvidersManager(store, {
  enabledSet,
  onChange,
  initialTab = 'cli'
}) {
  let activeTab = initialTab;
  let searchQuery = '';
  let customFormMode = null; // null | { spec }
  const root = el('div', 'stack-sm');

  const toggleRoute = (route, checked) => {
    if (checked) enabledSet.add(route);
    else enabledSet.delete(route);
    onChange();
    render();
  };

  const autoEnable = route => {
    enabledSet.add(route);
    onChange();
  };

  function render() {
    const models = store.state.models || [];
    const groups = {
      cli: models.filter(m => m.group === 'cli'),
      subscription: models.filter(m => m.group === 'subscription'),
      api: models.filter(m => m.group === 'api' || m.group === 'local'),
      custom: models.filter(m => m.group === 'custom')
    };

    const tabDefs = [
      { id: 'cli', label: ['本机 CLI', 'Local CLI'], count: groups.cli.filter(m => m.installed).length, total: groups.cli.length },
      { id: 'subscription', label: ['包月订阅', 'Subscriptions'], count: groups.subscription.filter(m => m.ready).length, total: groups.subscription.length },
      { id: 'api', label: ['API / 本地', 'API / Local'], count: groups.api.filter(m => m.ready).length, total: groups.api.length },
      { id: 'custom', label: ['自定义 URL', 'Custom URL'], count: groups.custom.filter(m => m.ready).length, total: groups.custom.length }
    ];

    const tabs = el('div', 'tabs', ...tabDefs.map(td => {
      const btn = el('button', 'tab-btn' + (activeTab === td.id ? ' is-active' : ''),
        td.label,
        el('span', 'tab-count', `${td.count}/${td.total}`));
      btn.type = 'button';
      btn.onclick = () => {
        activeTab = td.id;
        customFormMode = null;
        render();
      };
      return btn;
    }));

    const rightTools = el('div', 'row-sm');
    if (activeTab === 'cli') {
      rightTools.append(action(['重新扫描', 'Rescan'], async () => {
        const res = await api('/models');
        store.setModels(res.models || [], res);
        notify(['已刷新本机 CLI 状态', 'Refreshed CLI detection']);
        render();
      }, 'btn btn-ghost btn-sm', 'refresh'));
    } else if (activeTab === 'custom') {
      rightTools.append(action(['添加自定义 API', 'Add custom API'], async () => {
        await ensureProviderCatalog(store);
        customFormMode = { spec: null };
        render();
      }, 'btn btn-primary btn-sm', 'plus'));
    } else if (activeTab === 'api') {
      const qIn = Object.assign(el('input', 'input input-sm'), { value: searchQuery, type: 'search' });
      localize(qIn, 'placeholder', ['筛选厂商…', 'Filter providers…']);
      qIn.oninput = () => {
        searchQuery = qIn.value.trim().toLowerCase();
        renderList();
      };
      rightTools.append(qIn);
    }

    const listHost = el('div', 'stack-sm');

    const renderList = () => {
      listHost.replaceChildren();
      if (activeTab === 'custom' && customFormMode) {
        listHost.append(renderCustomProviderForm({
          store,
          existingSpec: customFormMode.spec,
          onDone: () => { customFormMode = null; render(); },
          onCancel: () => { customFormMode = null; render(); }
        }));
      }

      let items = groups[activeTab] || [];
      if (activeTab === 'api' && searchQuery) {
        items = items.filter(m =>
          `${m.label} ${m.name} ${m.vendor} ${m.host}`.toLowerCase().includes(searchQuery)
        );
      }

      if (activeTab === 'cli') {
        const installed = items.filter(m => m.installed);
        const missing = items.filter(m => !m.installed);
        for (const m of installed) {
          listHost.append(renderProviderCard(m, {
            store, enabled: enabledSet.has(m.route), onToggle: toggleRoute, onRefresh: render
          }));
        }
        if (missing.length) {
          const fold = el('details', 'fold',
            el('summary', '', [`未安装的本机 CLI (${missing.length})`, `Not installed (${missing.length})`]),
            el('div', 'stack-sm', ...missing.map(m => renderProviderCard(m, {
              store, enabled: false, onToggle: toggleRoute, onRefresh: render
            }))));
          fold.open = installed.length === 0;
          listHost.append(fold);
        }
        return;
      }

      if (!items.length && !customFormMode) {
        listHost.append(el('div', 'card text-sm text-muted',
          activeTab === 'custom'
            ? ['尚未添加自定义 API，点击右上角「添加自定义 API」开始。', 'No custom APIs yet. Click Add custom API above.']
            : ['没有匹配的模型源。', 'No matching providers.']));
        return;
      }

      for (const m of items) {
        const extra = [];
        if (m.custom) {
          extra.push(action(['修改', 'Edit'], async () => {
            await ensureProviderCatalog(store);
            customFormMode = { spec: store.state.customProviderSpecs[m.name] || { id: m.name, label: m.label, base_url: m.base_url, protocol: m.protocol, vendor_family: m.vendor_family, default_model: m.default_model, requires_api_key: m.requires_api_key } };
            render();
          }, 'btn btn-ghost btn-xs'));
          extra.push(action(['删除', 'Delete'], async () => {
            const res = await api('/providers/' + encodeURIComponent(m.name), undefined, { method: 'DELETE' });
            delete store.state.customProviderSpecs[m.name];
            enabledSet.delete(m.route);
            store.setModels(res.models || []);
            onChange();
            notify([`已删除 ${m.label}`, `Deleted ${m.label}`]);
            render();
          }, 'btn btn-danger btn-xs'));
        }
        listHost.append(renderProviderCard(m, {
          store,
          enabled: enabledSet.has(m.route),
          onToggle: toggleRoute,
          onRefresh: render,
          extraActions: extra,
          onAutoEnable: autoEnable
        }));
      }
    };

    renderList();
    root.replaceChildren(el('div', 'provider-toolbar', tabs, rightTools), listHost);
  }

  render();
  return { el: root, render };
}

export function renderOnboarding(container, store, { onFinish, onStartDemo }) {
  let step = 1;
  const enabledSet = new Set(store.state.prefs.enabled_routes || []);
  let selectedPrimaryRoute = store.state.prefs.primary_seat?.route || '';
  let workspaceInputVal = store.state.prefs.default_workspace || store.state.workspace?.path || '';

  // On brand-new onboarding, pre-check installed CLIs? No — user explicitly asked to choose!
  const countReadyEnabled = () => getEnabledReadyModels(store.state.models, { enabled_routes: [...enabledSet] });

  async function finish(skip = false) {
    const readyList = countReadyEnabled();
    let primary = null;
    if (!skip && readyList.length > 0) {
      const chosen = readyList.find(m => m.route === selectedPrimaryRoute) || readyList[0];
      primary = { route: chosen.route, ...defaultVariantFor(chosen) };
    }
    const wsPath = workspaceInputVal.trim();
    if (wsPath && wsPath !== store.state.workspace?.path) {
      try {
        const ws = await api('/workspace', { path: wsPath, tab_only: false });
        store.setWorkspace(ws, { explicitRebind: true });
      } catch (err) {
        notify(err.translations || err.message, true);
        return;
      }
    }
    await store.savePrefs({
      onboarded: true,
      enabled_routes: [...enabledSet],
      primary_seat: primary,
      default_workspace: wsPath,
      theme: store.state.theme,
      locale: store.state.locale
    });
    store.startNewThread();
    onFinish();
  }

  function render() {
    const readyList = countReadyEnabled();
    if (!readyList.some(m => m.route === selectedPrimaryRoute)) {
      selectedPrimaryRoute = readyList.find(m => m.has_local_tools)?.route || readyList[0]?.route || '';
    }

    const langBtn = el('button', 'btn btn-ghost btn-sm', ['EN / 中文', 'EN / 中文']);
    langBtn.type = 'button';
    langBtn.onclick = () => {
      store.applyLocale(store.state.locale === 'zh-CN' ? 'en' : 'zh-CN', false);
      render();
    };

    const themeBtn = el('button', 'btn btn-ghost btn-sm', icon(store.state.theme === 'dark' ? 'moon' : (store.state.theme === 'morandi' ? 'palette' : 'sun')),
      store.state.theme === 'dark' ? ['暗色', 'Dark'] : (store.state.theme === 'morandi' ? ['莫兰迪', 'Morandi'] : ['亮色', 'Light']));
    themeBtn.type = 'button';
    themeBtn.onclick = () => { store.cycleTheme(); render(); };

    const topbar = el('header', 'onboarding-topbar',
      el('div', 'brand',
        Object.assign(el('img', 'brand-logo'), { src: '/logo.jpg', alt: '' }),
        el('span', 'brand-name', 'Tongtou Matrix')),
      el('div', 'row-sm',
        el('button', 'btn btn-ghost btn-sm', icon('shield'), ['安全自检', 'Audit']),
        langBtn,
        themeBtn));
    topbar.querySelector('.btn-ghost').onclick = () => openSecurityAuditModal(store, render);

    const main = el('main', 'onboarding-main');
    const footLeft = el('div', 'row-sm');
    const footRight = el('div', 'row-sm');

    if (step === 1) {
      main.append(el('div', 'onboarding-header',
        el('div', 'onboarding-step-label', ['步骤 1 / 2', 'Step 1 of 2']),
        el('h1', 'onboarding-title', ['选择你要使用的模型', 'Choose your models']),
        el('p', 'onboarding-desc', [
          '勾选你已有的订阅、填入 API Key，或接入自定义 URL。之后只会从你启用的模型里选择对话与审席。',
          'Enable existing subscriptions, add API keys, or connect custom URLs. Only enabled models appear in your workspace.'
        ])));

      const mgr = createProvidersManager(store, {
        enabledSet,
        onChange: () => updateFooter()
      });
      main.append(mgr.el);

      const summary = el('span', 'text-sm text-secondary');
      const nextBtn = el('button', 'btn btn-primary', ['下一步：选择主对话', 'Next: Pick primary']);
      nextBtn.type = 'button';
      nextBtn.onclick = () => { step = 2; render(); };

      const skipBtn = action(['跳过', 'Skip'], () => finish(true), 'btn btn-ghost');

      function updateFooter() {
        const n = countReadyEnabled().length;
        summary.textContent = t(`已启用 ${n} 个可用模型`, `${n} ready model(s) selected`);
        nextBtn.disabled = n === 0;
      }
      updateFooter();

      footLeft.append(summary);
      footRight.append(
        el('button', 'btn btn-ghost btn-sm', icon('play', 'icon-sm'), ['离线演示', 'Offline demo']),
        skipBtn,
        nextBtn);
      footRight.firstChild.type = 'button';
      footRight.firstChild.onclick = async () => { await finish(true); onStartDemo(); };
    } else {
      main.append(el('div', 'onboarding-header',
        el('div', 'onboarding-step-label', ['步骤 2 / 2', 'Step 2 of 2']),
        el('h1', 'onboarding-title', ['选择默认主对话', 'Pick your primary conversation']),
        el('p', 'onboarding-desc', [
          '打开工作台后默认只开启这一个主对话，需要多模型复核时再点右上角「+ 新增审席」。',
          'Your workspace opens with this single primary seat. Click "+ Add reviewer" anytime to bring in another model.'
        ])));

      if (!readyList.length) {
        main.append(el('div', 'empty-onboarding-box stack-sm',
          el('strong', '', ['还没有启用的可用模型', 'No ready models selected']),
          el('p', 'text-sm text-muted no-margin', ['返回上一步勾选至少一个模型，或直接体验离线演示。', 'Go back to enable at least one model, or try the offline demo.']),
          el('div', 'row-sm',
            Object.assign(el('button', 'btn', ['返回上一步', 'Back']), { type: 'button', onclick: () => { step = 1; render(); } }),
            Object.assign(el('button', 'btn btn-primary', ['体验离线演示', 'Run offline demo']), { type: 'button', onclick: async () => { await finish(true); onStartDemo(); } }))));
      } else {
        const grid = el('div', 'primary-grid');
        for (const m of readyList) {
          const isSel = m.route === selectedPrimaryRoute;
          const card = el('button', 'primary-option' + (isSel ? ' is-selected' : ''),
            el('div', 'spread',
              el('span', 'primary-option-title truncate', m.label),
              isSel ? icon('check', 'icon-sm') : null),
            el('div', 'row-xs wrap',
              el('span', m.has_local_tools ? 'badge badge-accent' : 'badge',
                m.has_local_tools ? ['可读写代码', 'Can edit files'] : ['仅对话 / 审查', 'Chat & review']),
              el('span', 'text-xs text-muted mono truncate', m.active_model || m.default_model || '')));
          card.type = 'button';
          card.onclick = () => { selectedPrimaryRoute = m.route; render(); };
          grid.append(card);
        }
        main.append(grid);
      }

      const wsIn = Object.assign(el('input', 'input mono text-sm'), { value: workspaceInputVal });
      localize(wsIn, 'placeholder', ['可选：输入项目目录绝对路径，稍后也可在工作台绑定', 'Optional: project folder path (can be set later)']);
      wsIn.oninput = () => { workspaceInputVal = wsIn.value; };
      main.append(el('div', 'card stack-xs',
        el('strong', 'text-sm', ['默认项目目录（可选）', 'Default project folder (optional)']),
        wsIn));
      main.lastChild.style.marginTop = '20px';

      const backBtn = Object.assign(el('button', 'btn btn-ghost', icon('arrowLeft', 'icon-sm'), ['上一步', 'Back']), {
        type: 'button', onclick: () => { step = 1; render(); }
      });
      const doneBtn = action(['完成并进入工作台', 'Start workbench'], () => finish(false), 'btn btn-primary btn-lg');
      doneBtn.disabled = !readyList.length;

      footLeft.append(backBtn);
      footRight.append(doneBtn);
    }

    const footer = el('footer', 'onboarding-footer',
      el('div', 'onboarding-footer-inner', footLeft, footRight));

    container.replaceChildren(el('div', 'onboarding-page', topbar, main, footer));
  }

  render();
}
