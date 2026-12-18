import { t } from '../i18n.js';

export const ROLE_SLOTS = ['lead', 'deputy_a', 'deputy_b', 'blade'];

export function nextAvailableRole(activeSeats) {
  const used = new Set((activeSeats || []).map(s => s.role));
  return ROLE_SLOTS.find(r => !used.has(r)) || '';
}

export function deriveMode(count) {
  if (count <= 1) return 'solo';
  if (count === 2) return 'duo';
  if (count >= 4) return 'quad';
  return 'trio';
}

export function defaultVariantFor(modelObj) {
  if (!modelObj) return { model: '', effort: '' };
  const variants = Array.isArray(modelObj.variants) ? modelObj.variants : [];
  const def = variants.find(v => v.default) || variants[0];
  const efforts = Array.isArray(def?.efforts) ? def.efforts : [];
  const defEff = efforts.find(e => e.default) || efforts[0];
  return {
    model: modelObj.active_model || def?.id || modelObj.default_model || '',
    effort: def?.default_effort || defEff?.id || modelObj.default_effort || ''
  };
}

export function effectiveProvider(modelObj, selectedModel = '') {
  const mdl = String(selectedModel || '').toLowerCase();
  if (mdl.includes('claude') || mdl === 'sonnet' || mdl === 'opus' || mdl === 'haiku') return 'anthropic';
  if (mdl.includes('gemini')) return 'google';
  if (mdl.includes('grok')) return 'xai';
  if (mdl.includes('deepseek')) return 'deepseek';
  if (mdl.includes('qwen')) return 'qwen';
  if (mdl.includes('llama') || mdl.startsWith('meta/')) return 'meta';
  if (mdl.includes('mistral') || mdl.includes('mixtral')) return 'mistral';
  if (mdl.includes('glm')) return 'glm';
  if (mdl.includes('kimi') || mdl.includes('moonshot')) return 'moonshot';
  if (mdl.includes('minimax')) return 'minimax';
  if (mdl.includes('doubao')) return 'bytedance';
  if (mdl.startsWith('gpt-') || mdl.startsWith('o1') || mdl.startsWith('o3') || mdl.startsWith('o4')) return 'openai';
  return modelObj?.vendor_family || modelObj?.provider || modelObj?.vendor || modelObj?.route || 'unknown';
}

export function computeIndependence(models, activeSeats) {
  if (!activeSeats || activeSeats.length <= 1) {
    return { kind: 'solo', count: 1, label: ['单席对话', 'Single seat'], tone: '' };
  }
  const byRoute = new Map((models || []).map(m => [m.route, m]));
  const providers = new Set();
  let allSim = true;
  let anySim = false;
  for (const s of activeSeats) {
    const m = byRoute.get(s.route);
    if (m?.provider === 'simulated') anySim = true;
    else allSim = false;
    providers.add(effectiveProvider(m, s.model));
  }
  if (allSim) return { kind: 'simulated', count: providers.size, label: ['离线演示', 'Offline demo'], tone: '' };
  if (anySim) return { kind: 'mixed', count: providers.size, label: ['含模拟席', 'Mixed demo'], tone: 'badge-warn' };
  if (providers.size >= 2) {
    return {
      kind: 'independent',
      count: providers.size,
      label: [`${providers.size} 厂独立`, `${providers.size} vendors independent`],
      tone: 'badge-good'
    };
  }
  return { kind: 'same_vendor', count: 1, label: ['同厂辅助', 'Same-vendor assisted'], tone: 'badge-warn' };
}

export function shortModelDisplay(modelObj, seat) {
  const base = (modelObj?.label || seat?.route || '').replace(/\s*\([^)]*\)\s*/g, '').trim();
  const mdl = seat?.model || '';
  const eff = seat?.effort || '';
  const variants = Array.isArray(modelObj?.variants) ? modelObj.variants : [];
  const variant = variants.find(v => v.id === mdl) || (mdl ? null : (variants.find(v => v.default) || variants[0]));

  const parts = [];
  if (variant?.label) {
    parts.push(variant.label);
  } else if (mdl && mdl !== 'offline' && !base.toLowerCase().includes(mdl.toLowerCase())) {
    parts.push(mdl);
  } else {
    parts.push(base || mdl || 'Unconfigured');
  }

  if (eff) {
    const effObj = (variant?.efforts || []).find(e => e.id === eff);
    if (effObj) {
      parts.push(t(effObj.label_zh || effObj.id, effObj.label_en || effObj.id));
    } else {
      parts.push(eff);
    }
  }
  return parts.join(' · ');
}

export function getEnabledReadyModels(models, prefs) {
  const enabled = new Set(prefs?.enabled_routes || []);
  return (models || []).filter(m => m.group !== 'simulated' && enabled.has(m.route) && m.ready);
}

export function inferSeatsFromThread(thread, models, fallbackPrimary) {
  if (Array.isArray(thread?.active_seats) && thread.active_seats.length > 0) {
    return thread.active_seats.map(s => ({ ...s }));
  }
  const byRole = new Map();
  for (const turn of (thread?.turns || [])) {
    for (const st of (turn.seats || [])) {
      if (st.role && st.route) {
        byRole.set(st.role, { role: st.role, route: st.route, model: st.model || '', effort: st.effort || '' });
      }
    }
  }
  const ordered = ROLE_SLOTS.filter(r => byRole.has(r)).map(r => byRole.get(r));
  if (ordered.length > 0) return ordered;
  if (fallbackPrimary?.route) return [{ role: 'lead', ...fallbackPrimary }];
  return [];
}

export function trustLabel(trust) {
  if (trust === 'official') return { text: ['官方直连', 'Official'], cls: 'badge-accent' };
  if (trust === 'custom_local') return { text: ['本地', 'Local'], cls: '' };
  if (trust === 'custom_remote') return { text: ['自定义远程', 'Custom remote'], cls: 'badge-warn' };
  return null;
}

export function protocolLabel(proto) {
  if (proto === 'anthropic_messages') return 'Anthropic Messages';
  if (proto === 'openai_responses') return 'OpenAI Responses';
  return 'OpenAI Chat';
}
