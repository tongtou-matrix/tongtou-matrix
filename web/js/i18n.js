const labels = new WeakMap();

export const isZH = () => (document.documentElement.lang || '').toLowerCase().startsWith('zh');

export const t = (zh, en) => (isZH() ? zh : en);

export function localize(node, attr, pair) {
  if (!labels.has(node)) labels.set(node, new Map());
  labels.get(node).set(attr, pair);
  if (attr) node.setAttribute(attr, t(pair[0], pair[1]));
  else node.textContent = t(pair[0], pair[1]);
  return node;
}

export function setLanguage(lang) {
  const next = lang === 'en' ? 'en' : 'zh-CN';
  document.documentElement.lang = next;
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    const node = walker.currentNode;
    labels.get(node)?.forEach((pair, attr) => localize(node, attr, pair));
  }
}
