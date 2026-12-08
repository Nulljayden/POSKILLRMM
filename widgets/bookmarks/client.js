export function render(el, { config, data, h, icon }) {
  const items = config.items || [];
  if (!items.length) return el.append(h('div', { class: 'empty-hint' }, 'No links yet – edit this widget to add some.'));
  const layout = config.layout || 'grid';
  const wrap = h('div', { class: `bm bm-${layout} bm-${config.iconSize || 'md'}` });
  items.forEach((it, i) => {
    const st = data?.[i];
    const dot = config.statusCheck && st ? h('span', { class: `status-dot ${st.up ? 'up' : 'down'}`, title: st.up ? `Up · ${st.ms} ms` : `Down · ${st.error || 'HTTP ' + st.status}` }) : null;
    wrap.append(
      h('a', { class: 'bm-item', href: it.url, target: config.newTab !== false ? '_blank' : '_self', rel: 'noopener', title: it.description || it.url },
        h('span', { class: 'bm-icon' }, icon(it.icon || it.name), dot),
        h('span', { class: 'bm-text' }, h('span', { class: 'bm-name' }, it.name), layout === 'list' && it.description ? h('span', { class: 'bm-desc' }, it.description) : null),
      ),
    );
  });
  el.append(wrap);
}
