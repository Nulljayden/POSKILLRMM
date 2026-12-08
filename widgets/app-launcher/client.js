export function render(el, { config, data, h, icon }) {
  if (!data) return;
  if (!data.signedIn) return el.append(h('div', { class: 'empty-hint' }, 'Sign in to see your apps.'));
  if (!data.apps.length) return el.append(h('div', { class: 'empty-hint' }, data.errors?.length ? `App source error: ${data.errors[0].error}` : 'No apps. An admin can add app sources in Admin → App sources.'));
  const groups = new Map();
  for (const a of data.apps) {
    const k = config.groupByCategory ? a.category || 'Apps' : '';
    if (!groups.has(k)) groups.set(k, []);
    groups.get(k).push(a);
  }
  for (const [name, apps] of groups) {
    if (name) el.append(h('div', { class: 'al-cat' }, name));
    el.append(
      h('div', { class: 'al-grid' }, apps.map((a) =>
        h('a', { class: 'al-app', href: a.url, target: config.newTab !== false ? '_blank' : '_self', rel: 'noopener', title: a.description || a.name },
          h('span', { class: 'al-icon' }, icon(a.icon || a.name)),
          h('span', { class: 'al-name' }, a.name),
          config.showDescription && a.description ? h('span', { class: 'al-desc' }, a.description) : null,
        ))),
    );
  }
}
