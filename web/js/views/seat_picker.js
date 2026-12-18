import { closeOverlay, el, icon, openPopover, roleLabelText } from '../dom.js';
import { t } from '../i18n.js';
import { defaultVariantFor, effectiveProvider, getEnabledReadyModels } from '../utils/seats.js';

export function openAddReviewerPicker(anchor, store, { onPick, onManage }) {
  const ready = getEnabledReadyModels(store.state.models, store.state.prefs);
  const byRoute = new Map(store.state.models.map(m => [m.route, m]));
  const openProviders = new Set(store.state.activeSeats.map(s => effectiveProvider(byRoute.get(s.route), s.model)));
  const openByRoute = new Map(store.state.activeSeats.map(s => [s.route, s.role]));

  const sorted = [...ready].sort((a, b) => {
    const aOpen = openByRoute.has(a.route) ? 1 : 0;
    const bOpen = openByRoute.has(b.route) ? 1 : 0;
    if (aOpen !== bOpen) return aOpen - bOpen;
    const aDiff = openProviders.has(effectiveProvider(a, a.active_model)) ? 1 : 0;
    const bDiff = openProviders.has(effectiveProvider(b, b.active_model)) ? 1 : 0;
    return aDiff - bDiff;
  });

  const box = el('div', 'stack-xs');
  box.append(el('div', 'picker-section-title', ['从已配置的模型中选择审席', 'Pick a reviewer from configured models']));

  if (!sorted.length) {
    box.append(el('div', 'text-xs text-muted picker-section-title',
      ['暂无已启用的可用模型，请先前往配置。', 'No enabled ready models. Configure one first.']));
  } else {
    for (const m of sorted) {
      const openRole = openByRoute.get(m.route);
      const sameVendor = openProviders.has(effectiveProvider(m, m.active_model));
      const badge = openRole
        ? el('span', 'badge', [`已在${roleLabelText(openRole)}`, `In ${roleLabelText(openRole)}`])
        : (sameVendor
          ? el('span', 'badge badge-warn', ['同厂辅助', 'Same vendor'])
          : el('span', 'badge badge-good', ['跨厂独立', 'Independent']));
      const btn = el('button', 'picker-item',
        el('div', 'stack-xs min-zero',
          el('span', 'picker-item-name truncate', m.label),
          el('span', 'picker-item-sub mono truncate', m.active_model || m.default_model || m.vendor)),
        badge);
      btn.type = 'button';
      btn.onclick = () => {
        closeOverlay();
        onPick(m.route);
      };
      box.append(btn);
    }
  }

  box.append(el('div', 'menu-sep'));
  const manageBtn = el('button', 'menu-item', icon('plus', 'icon-sm'), ['配置或启用更多模型…', 'Configure more models…']);
  manageBtn.type = 'button';
  manageBtn.onclick = () => { closeOverlay(); onManage(); };
  box.append(manageBtn);

  openPopover(anchor, box, { align: 'right' });
}

export function openSeatModelPicker(anchor, store, seat, { onSelect, onManage }) {
  const ready = getEnabledReadyModels(store.state.models, store.state.prefs);
  const curModelObj = store.getModel(seat.route);
  const list = [...ready];
  if (curModelObj && curModelObj.group !== 'simulated' && !list.some(m => m.route === curModelObj.route)) {
    list.unshift(curModelObj);
  }

  const box = el('div', 'stack-xs');
  const variants = Array.isArray(curModelObj?.variants) ? curModelObj.variants : [];
  const choices = Array.isArray(curModelObj?.model_choices) ? curModelObj.model_choices : [];
  const variantItems = variants.length
    ? variants.map(v => ({ id: v.id, label: v.label || v.id, efforts: v.efforts || [], defaultEffort: v.default_effort || '' }))
    : choices.filter(Boolean).map(c => ({ id: c, label: c, efforts: [], defaultEffort: '' }));

  let hasSection = false;
  if (variantItems.length > 0) {
    hasSection = true;
    box.append(el('div', 'picker-section-title', ['模型', 'Model']));
    for (const v of variantItems.slice(0, 14)) {
      const active = v.id === seat.model || (variantItems.length === 1 && !seat.model);
      const btn = el('button', 'picker-item' + (active ? ' is-active' : ''),
        el('span', 'picker-item-name mono truncate', v.label),
        active ? icon('check', 'icon-sm') : null);
      btn.type = 'button';
      btn.onclick = () => {
        closeOverlay();
        onSelect({ route: seat.route, model: v.id, effort: v.defaultEffort || seat.effort || '' });
      };
      box.append(btn);
    }
  }

  const curVariant = variantItems.find(v => v.id === seat.model) || variantItems[0];
  if (curVariant?.efforts?.length > 1) {
    if (hasSection) box.append(el('div', 'menu-sep'));
    hasSection = true;
    box.append(el('div', 'picker-section-title', ['思考等级', 'Reasoning effort']));
    for (const ef of curVariant.efforts) {
      const active = ef.id === seat.effort;
      const btn = el('button', 'picker-item' + (active ? ' is-active' : ''),
        el('span', 'picker-item-name', [ef.label_zh || ef.id, ef.label_en || ef.id]),
        active ? icon('check', 'icon-sm') : null);
      btn.type = 'button';
      btn.onclick = () => {
        closeOverlay();
        onSelect({ route: seat.route, model: seat.model, effort: ef.id });
      };
      box.append(btn);
    }
  }

  if (list.length > 1) {
    if (hasSection) box.append(el('div', 'menu-sep'));
    hasSection = true;
    box.append(el('div', 'picker-section-title', ['切换订阅 / 渠道', 'Switch provider']));
    for (const m of list) {
      const active = m.route === seat.route;
      const btn = el('button', 'picker-item' + (active ? ' is-active' : ''),
        el('div', 'min-zero',
          el('div', 'picker-item-name truncate', m.label),
          el('div', 'picker-item-sub mono truncate', m.active_model || m.default_model || '')),
        active ? icon('check', 'icon-sm') : null);
      btn.type = 'button';
      btn.onclick = () => {
        const def = defaultVariantFor(m);
        closeOverlay();
        onSelect({ route: m.route, model: def.model, effort: def.effort });
      };
      box.append(btn);
    }
  }

  box.append(el('div', 'menu-sep'));
  const manageBtn = el('button', 'menu-item', icon('sliders', 'icon-sm'), ['管理模型与订阅…', 'Manage models…']);
  manageBtn.type = 'button';
  manageBtn.onclick = () => { closeOverlay(); onManage(); };
  box.append(manageBtn);

  openPopover(anchor, box, { align: 'left' });
}
