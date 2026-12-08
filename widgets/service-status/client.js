export function render(el, { config, data, h, icon }) {
  const items = config.items || [];
  if (!items.length) return el.append(h('div', { class: 'empty-hint' }, 'Edit this widget to add services to monitor.'));
  const up = (data || []).filter((d) => d?.up).length;
  el.append(h('div', { class: 'svc-summary' }, data ? `${up} / ${items.length} up` : 'Checking…'));
  const list = h('div', { class: 'svc-list' });
  items.forEach((it, i) => {
    const st = data?.[i];
    list.append(
      h('a', { class: 'svc', href: it.link || it.url, target: '_blank', rel: 'noopener' },
        h('span', { class: `status-dot ${!st ? 'pending' : st.up ? 'up' : 'down'}` }),
        h('span', { class: 'svc-icon' }, icon(it.icon || it.name)),
        h('span', { class: 'svc-name' }, it.name),
        h('span', { class: 'svc-ms', title: st?.error || '' }, !st ? '' : st.up ? (config.showLatency !== false ? `${st.ms} ms` : 'up') : st.error ? 'down' : `HTTP ${st.status}`),
      ),
    );
  });
  el.append(list);
}
