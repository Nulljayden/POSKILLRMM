export function render(el, { config, data, h, fmt, sparkline }) {
  if (!data) return;
  const { values = [], ms, history } = data;
  if (!values.length) return el.append(h('div', { class: 'empty-hint' }, 'Connected ✓ – now add some "Values to show" (use Test to find paths).'));
  const layout = config.layout || 'tiles';
  const box = h('div', { class: `apistats apistats-${layout}` });
  for (const v of values) {
    const pct = v.format === 'ratio' ? v.value * 100 : v.value;
    const warn = v.warn !== undefined && v.warn !== '' && typeof pct === 'number' && pct > Number(v.warn);
    box.append(
      h('div', { class: 'apistat' + (warn ? ' warn' : '') },
        h('div', { class: 'apistat-value' }, fmt.value(v.value, v)),
        h('div', { class: 'apistat-label' }, v.label),
      ),
    );
  }
  el.append(box);
  if (history?.length > 1) el.append(h('div', { class: 'apistats-spark' }, sparkline(history.map((p) => p.value))));
  if (config.showLatency && ms != null) el.append(h('div', { class: 'apistats-ms' }, `${ms} ms`));
}
