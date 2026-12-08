import { get, post, put, del } from './api.js';
import { h, icon, fmt, meter, sparkline, toast, modal, confirmDialog, popover, closePopover, download } from './ui.js';
import { buildForm, flattenPaths } from './form.js';
import { PRESETS, resolveTheme, applyTheme, themeSchema } from './theme.js';
import { attachGrid, place, findSpot } from './grid.js';
import { renderAdmin } from './admin.js';

const state = {
  session: null,
  types: [],
  dashboards: [],
  dash: null,
  views: [],
  editing: false,
};
const $app = document.getElementById('app');
const user = () => state.session?.user;
const site = () => state.session?.site || {};
const canCreate = () => user() && user().role !== 'viewer';
const RANK = { none: 0, view: 1, edit: 2, manage: 3, owner: 4 };
const can = (need, level = state.dash?.level) => RANK[level || 'none'] >= RANK[need];
const typeInfo = (t) => state.types.find((x) => x.type === t);

// ------------------------------------------------------------------ boot & routing
async function boot() {
  try {
    [state.session, state.types] = await Promise.all([get('/session'), get('/widget-types')]);
  } catch (e) {
    $app.replaceChildren(h('div', { class: 'boot' }, `Cannot reach server: ${e.message}`));
    return;
  }
  document.title = site().title || 'Portico';
  window.addEventListener('hashchange', route);
  document.addEventListener('keydown', (e) => {
    if (e.key === '/' && !/INPUT|TEXTAREA|SELECT/.test(document.activeElement?.tagName)) {
      const s = document.querySelector('[data-search-widget]');
      if (s) { e.preventDefault(); s.focus(); }
    }
  });
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) state.views.forEach((v) => v.maybeRefresh());
  });
  route();
}

async function refreshSession() {
  state.session = await get('/session');
}

async function route() {
  closePopover();
  stopViews();
  const hash = location.hash.replace(/^#\/?/, '');
  const [path, query] = hash.split('?');
  const parts = path.split('/').filter(Boolean);
  applyTheme(resolveTheme(site().defaultTheme, user()?.prefs?.theme));

  if (state.session.setupRequired) return renderSetup();
  if (parts[0] === 'login') return renderLogin(new URLSearchParams(query).get('error'));

  if (!user()) {
    const pub = site().publicDashboardId;
    if (pub && (!parts.length || (parts[0] === 'd' && Number(parts[1]) === pub))) return showDashboard(pub);
    if (parts[0] === 'd') {
      try { return await showDashboard(Number(parts[1])); } catch { /* fall through to login */ }
    }
    return renderLogin();
  }

  try {
    state.dashboards = await get('/dashboards');
  } catch (e) {
    toast(e.message, 'error');
  }
  if (parts[0] === 'admin' && user().role === 'admin') return renderAdminPage(parts[1] || 'users');
  if (parts[0] === 'me') return renderProfile();
  if (parts[0] === 'd' && parts[1]) return showDashboard(Number(parts[1]));

  const home = user().prefs?.homeDashboard;
  const target = state.dashboards.find((d) => d.id === home) || state.dashboards[0];
  if (target) return showDashboard(target.id);
  renderShell(h('div', { class: 'dash-empty' },
    h('h2', {}, 'No dashboards yet'),
    canCreate() ? h('button', { class: 'btn primary', onclick: newDashboard }, '+ Create a dashboard') : h('p', {}, 'Nobody has shared a dashboard with you yet.')));
}

// ------------------------------------------------------------------ shell / top bar
function renderShell(content, { editBar = null } = {}) {
  const u = user();
  const tabs = h('nav', { class: 'tabs' }, state.dashboards.map((d) =>
    h('a', { class: 'tab' + (state.dash?.id === d.id ? ' active' : ''), href: `#/d/${d.id}`, title: d.level === 'owner' ? '' : `Shared by ${d.ownerName} · ${d.level}` },
      d.icon ? h('span', { class: 'ico' }, icon(d.icon)) : null, d.name)));
  const actions = h('div', { class: 'topbar-actions' });
  if (state.dash && can('edit') && content.classList?.contains('page')) {
    actions.append(h('button', { class: 'btn sm' + (state.editing ? ' primary' : ''), onclick: () => setEditing(!state.editing), title: 'Edit layout & widgets' }, state.editing ? '✓ Done' : '✏️ Edit'));
  }
  if (u) {
    if (canCreate()) actions.append(h('button', { class: 'icon-btn', title: 'New dashboard', onclick: newDashboard }, '＋'));
    actions.append(h('button', { class: 'icon-btn', title: 'Apps', onclick: (e) => openLauncher(e.currentTarget), style: { fontSize: '1.3rem' } }, '⠿'));
    actions.append(h('button', { class: 'avatar', title: u.displayName, onclick: (e) => openUserMenu(e.currentTarget) }, (u.displayName || u.username)[0].toUpperCase()));
  } else {
    actions.append(h('a', { class: 'btn sm primary', href: '#/login' }, 'Sign in'));
  }
  const top = h('header', { class: 'topbar' },
    h('a', { class: 'brand', href: '#/' }, '🏛️ ', h('span', { class: 'brand-text' }, site().title || 'Portico')),
    tabs, actions);
  $app.replaceChildren(top, editBar || '', content);
}

function openUserMenu(anchor) {
  const u = user();
  popover(anchor, h('div', {},
    h('div', { class: 'menu-head' }, h('div', { style: { color: 'var(--text)', fontWeight: 600 } }, u.displayName), `@${u.username} · ${u.role}`),
    h('div', { class: 'menu-sep' }),
    h('a', { class: 'menu-item', href: '#/me', onclick: closePopover }, '👤 Profile & theme'),
    canCreate() ? h('button', { class: 'menu-item', onclick: () => { closePopover(); importDashboard(); } }, '📥 Import dashboard') : null,
    u.role === 'admin' ? h('a', { class: 'menu-item', href: '#/admin/users', onclick: closePopover }, '🛡️ Admin') : null,
    h('div', { class: 'menu-sep' }),
    h('button', { class: 'menu-item', onclick: async () => { await post('/logout'); await refreshSession(); location.hash = '#/login'; route(); } }, '🚪 Sign out'),
    h('div', { class: 'menu-head small' }, `Portico v${state.session.version}`)));
}

// ------------------------------------------------------------------ app launcher (SSO apps)
let appsCache = null;
async function openLauncher(anchor) {
  const body = h('div', { class: 'launcher-body' }, h('div', { class: 'muted small' }, 'Loading apps…'));
  const search = h('input', { type: 'text', placeholder: 'Search apps…' });
  const pop = popover(anchor, h('div', {}, search, body), { className: 'launcher' });
  pop.classList.add('launcher');
  search.focus();
  try {
    if (!appsCache || Date.now() - appsCache.ts > 60000) appsCache = { ts: Date.now(), ...(await get('/apps')) };
  } catch (e) {
    body.replaceChildren(h('div', { class: 'widget-error' }, e.message));
    return;
  }
  const draw = () => {
    const q = search.value.trim().toLowerCase();
    const apps = appsCache.apps.filter((a) => !q || a.name.toLowerCase().includes(q) || (a.category || '').toLowerCase().includes(q));
    const groups = new Map();
    for (const a of apps) {
      if (!groups.has(a.category)) groups.set(a.category, []);
      groups.get(a.category).push(a);
    }
    body.replaceChildren(
      ...(!appsCache.apps.length ? [h('div', { class: 'muted small' }, user().role === 'admin' ? 'No apps yet. Add an app source in Admin → App sources (e.g. Authentik).' : 'No apps have been made available to you.')] : []),
      ...[...groups].map(([cat, list]) => h('div', {},
        groups.size > 1 ? h('div', { class: 'al-cat' }, cat) : null,
        h('div', { class: 'al-grid' }, list.map((a) => h('a', { class: 'al-app', href: a.url, target: '_blank', rel: 'noopener', title: a.description || a.name },
          h('span', { class: 'al-icon' }, icon(a.icon || a.name)), h('span', { class: 'al-name' }, a.name)))))),
      ...appsCache.errors.map((e) => h('div', { class: 'widget-error small' }, `${e.source}: ${e.error}`)),
    );
  };
  search.addEventListener('input', draw);
  search.addEventListener('keydown', (e) => { if (e.key === 'Enter') body.querySelector('a')?.click(); });
  ensureCss('app-launcher');
  draw();
}

// ------------------------------------------------------------------ dashboard view
async function showDashboard(id) {
  let dash;
  try {
    dash = await get(`/dashboards/${id}`);
  } catch (e) {
    if (!user()) throw e;
    toast(e.message, 'error');
    location.hash = '#/';
    return;
  }
  state.dash = dash;
  if (!can('edit')) state.editing = false;
  applyTheme(resolveTheme(site().defaultTheme, user()?.prefs?.theme, dash.theme));
  document.title = `${dash.name} · ${site().title || 'Portico'}`;

  const s = dash.settings || {};
  const cols = Math.max(1, Math.min(48, Number(s.columns) || 12));
  const gridEl = h('div', { class: 'grid', style: { '--cols': cols } });
  gridEl.style.setProperty('--cols', cols);
  gridEl.style.setProperty('--row-h', (Number(s.rowHeight) || 80) + 'px');
  gridEl.style.setProperty('--gap', (s.gap ?? 12) + 'px');
  const page = h('main', { class: 'page' + (state.editing ? ' editing' : '') }, gridEl);
  if (s.maxWidth) page.style.setProperty('--max-width', s.maxWidth + 'px');

  state.views = dash.widgets.map((w) => new WidgetView(w, cols));
  state.views.forEach((v) => { place(v.item); gridEl.append(v.el); });
  if (!dash.widgets.length) {
    gridEl.append(h('div', { class: 'dash-empty', style: { gridColumn: '1 / -1' } },
      can('edit') ? 'This dashboard is empty. Click ✏️ Edit, then “Add widget”.' : 'This dashboard is empty.'));
  }
  state.grid = attachGrid(gridEl, {
    cols,
    getItems: () => state.views.map((v) => v.item),
    onChange: async (changed) => {
      try {
        await put(`/dashboards/${dash.id}/layout`, { items: changed.map(({ id, x, y, w, h }) => ({ id, x, y, w, h })) });
      } catch (e) { toast(e.message, 'error'); }
    },
  });
  state.gridEl = gridEl;
  state.page = page;
  renderShell(page, { editBar: state.editing ? editBar() : null });
  state.grid.setEditing(state.editing);
  state.views.forEach((v) => v.start());
}

function setEditing(on) {
  state.editing = on;
  showDashboard(state.dash.id);
}

function editBar() {
  const d = state.dash;
  return h('div', { class: 'edit-bar' },
    h('button', { class: 'btn primary sm', onclick: addWidget }, '＋ Add widget'),
    h('button', { class: 'btn sm', onclick: dashboardSettings }, '⚙️ Dashboard settings'),
    can('manage') ? h('button', { class: 'btn sm', onclick: shareDialog }, '👥 Share') : null,
    h('span', { class: 'muted small' }, 'Drag widgets to move · drag the corner to resize'),
    h('span', { class: 'spacer' }),
    h('button', { class: 'btn sm', onclick: async () => download(`${d.name}.portico.json`, JSON.stringify(await get(`/dashboards/${d.id}/export`), null, 2)) }, '📤 Export'),
    canCreate() ? h('button', { class: 'btn sm', onclick: async () => { const r = await post(`/dashboards/${d.id}/duplicate`); state.editing = false; location.hash = `#/d/${r.id}`; toast('Dashboard duplicated', 'ok'); } }, '⧉ Duplicate') : null,
    can('owner') ? h('button', { class: 'btn sm danger', onclick: async () => {
      if (!(await confirmDialog(`Delete dashboard "${d.name}" and all its widgets?`))) return;
      await del(`/dashboards/${d.id}`);
      state.editing = false;
      state.dash = null;
      location.hash = '#/';
      route();
    } }, '🗑 Delete') : null);
}

function stopViews() {
  state.views.forEach((v) => v.stop());
  state.views = [];
}

const loadedCss = new Set();
function ensureCss(type) {
  if (loadedCss.has(type) || !typeInfo(type)?.css) return;
  loadedCss.add(type);
  document.head.append(h('link', { rel: 'stylesheet', href: `/w/${type}/style.css` }));
}
const modules = new Map();
function loadModule(type) {
  ensureCss(type);
  if (!modules.has(type)) modules.set(type, import(`/w/${type}/client.js`));
  return modules.get(type);
}

class WidgetView {
  constructor(w, cols) {
    this.w = w;
    this.type = typeInfo(w.type);
    const min = this.type?.minSize || {};
    const width = Math.min(w.w, cols);
    this.item = { id: w.id, x: Math.min(w.x, cols - width), y: w.y, w: width, h: w.h, minW: min.w, minH: min.h };
    this.buildFrame();
    this.item.el = this.el;
  }
  buildFrame() {
    const w = this.w;
    const st = w.style || {};
    this.body = h('div', { class: 'widget-body' });
    const tools = h('span', { class: 'widget-tools' },
      h('button', { class: 'icon-btn', title: 'Configure', onclick: () => editWidget(this) }, '⚙️'),
      h('button', { class: 'icon-btn', title: 'Duplicate', onclick: () => duplicateWidget(this) }, '⧉'),
      h('button', { class: 'icon-btn', title: 'Remove', onclick: () => removeWidget(this) }, '🗑'));
    const head = h('div', { class: 'widget-head' },
      st.icon ? h('span', { class: 'w-ico' }, icon(st.icon)) : null,
      h('span', { class: 'title' }, st.hideTitle ? '' : w.title || this.type?.name || w.type),
      tools);
    const el = h('div', { class: 'widget' + (st.transparent ? ' transparent' : '') + (st.hideTitle ? ' no-title' : ''), 'data-id': w.id }, head, this.body, h('div', { class: 'resize-handle', title: 'Resize' }));
    if (st.bg) el.style.setProperty('--w-bg', st.bg);
    if (st.text) el.style.setProperty('--w-text', st.text);
    if (st.accent) el.style.setProperty('--accent', st.accent);
    if (this.el) {
      this.el.replaceWith(el);
      this.item.el = el;
    }
    this.el = el;
  }
  async start() {
    this.stopped = false;
    if (!this.type) return this.showError(`Unknown widget type "${this.w.type}" (plugin missing?)`);
    try {
      this.mod = await loadModule(this.w.type);
    } catch (e) {
      return this.showError(`Could not load widget code: ${e.message}`);
    }
    if (this.type.hasFetch) {
      this.body.replaceChildren(h('div', { class: 'widget-loading' }, 'Loading…'));
      await this.load();
      const secs = Number(this.w.config.refresh) || this.type.refresh;
      if (secs > 0) this.timer = setInterval(() => !document.hidden && this.load(), Math.max(5, secs) * 1000);
    } else this.draw();
  }
  maybeRefresh() {
    if (this.type?.hasFetch && Date.now() - (this.lastLoad || 0) > 15000) this.load();
  }
  async load() {
    this.lastLoad = Date.now();
    try {
      const r = await get(`/widgets/${this.w.id}/data`);
      this.data = r.data;
      this.error = r.error;
    } catch (e) {
      this.error = e.message;
    }
    if (!this.stopped) this.draw();
  }
  draw() {
    this.cleanup?.();
    this.cleanup = null;
    this.body.className = 'widget-body';
    this.body.replaceChildren();
    if (this.error) return this.showError(this.error);
    try {
      const ctx = { widget: this.w, config: this.w.config || {}, data: this.data, h, icon, fmt, meter, sparkline, refresh: () => this.load() };
      const r = this.mod.render(this.body, ctx);
      if (typeof r === 'function') this.cleanup = r;
    } catch (e) {
      console.error(e);
      this.showError(`Widget crashed: ${e.message}`);
    }
  }
  showError(msg) {
    this.body.replaceChildren(h('div', { class: 'widget-error' }, `⚠️ ${msg}`, this.type?.hasFetch ? h('button', { class: 'btn sm', onclick: () => this.load() }, 'Retry') : null));
  }
  stop() {
    this.stopped = true;
    clearInterval(this.timer);
    this.cleanup?.();
  }
  update(w) {
    this.stop();
    this.w = w;
    this.buildFrame();
    place(this.item);
    this.data = undefined;
    this.error = undefined;
    this.start();
  }
}

// ------------------------------------------------------------------ widget editing
function addWidget() {
  const m = modal({
    title: 'Add a widget',
    wide: true,
    body: h('div', { class: 'type-grid' }, state.types.map((t) =>
      h('button', { class: 'type-card', onclick: () => { m.close(); widgetEditor(t, null); } },
        h('span', { class: 'ti' }, t.icon), h('span', { class: 'tn' }, t.name), h('span', { class: 'td' }, t.description)))),
  });
}

function editWidget(view) {
  widgetEditor(typeInfo(view.w.type), view);
}

const styleSchema = [
  { key: 'hideTitle', label: 'Hide title bar', type: 'checkbox' },
  { key: 'icon', label: 'Title icon', type: 'icon' },
  { key: 'transparent', label: 'Transparent (no card background)', type: 'checkbox' },
  { key: 'bg', label: 'Card color', type: 'color' },
  { key: 'text', label: 'Text color', type: 'color' },
  { key: 'accent', label: 'Accent color', type: 'color' },
];

function widgetEditor(type, view) {
  const w = view?.w;
  const title = h('input', { type: 'text', value: w ? w.title : type.name, placeholder: type.name });
  let cfgForm = buildForm(type.schema, w?.config || {});
  const cfgWrap = h('div', {}, cfgForm.el);
  const styleForm = buildForm(styleSchema, w?.style || {});

  let presetEl = null;
  if (type.presets?.length) {
    const sel = h('select', {}, h('option', { value: '' }, '— Start from a preset —'), type.presets.map((p, i) => h('option', { value: i }, p.name)));
    const help = h('div', { class: 'help' });
    sel.addEventListener('change', () => {
      const p = type.presets[sel.value];
      if (!p) return;
      const current = cfgForm.read();
      cfgForm = buildForm(type.schema, { ...current, ...p.config });
      cfgWrap.replaceChildren(cfgForm.el);
      help.textContent = p.help || '';
      if (!w || title.value === type.name) title.value = p.name.split(' – ')[0];
    });
    presetEl = h('div', { class: 'field' }, sel, help);
  }

  const testOut = h('div');
  const testBtn = type.testable
    ? h('button', { class: 'btn sm', type: 'button', onclick: async () => {
        testOut.replaceChildren(h('div', { class: 'test-out muted' }, 'Testing…'));
        try {
          const r = await post('/widgets/test', { type: type.type, config: cfgForm.read(), widgetId: w?.id });
          if (!r.ok) return testOut.replaceChildren(h('div', { class: 'test-out widget-error' }, `✗ ${r.error}`));
          const rows = r.data?.raw !== undefined ? flattenPaths(r.data.raw) : [];
          testOut.replaceChildren(h('div', { class: 'test-out' },
            h('div', { style: { color: 'var(--ok)', marginBottom: '.4rem' } }, `✓ Connected in ${r.data?.ms ?? '?'} ms.`, rows.length ? ' Click a path to add it as a value:' : ''),
            (r.data?.values || []).map((v) => h('div', { class: 'small' }, `${v.label}: `, h('b', {}, fmt.value(v.value, v)))),
            rows.map(([p, v]) => h('div', { class: 'path-row', title: 'Add as a value', onclick: () => {
              const cur = cfgForm.read();
              cur.fields = [...(cur.fields || []), { label: p.split(/[.[\]]/).filter(Boolean).pop(), path: p, format: 'auto' }];
              cfgForm = buildForm(type.schema, cur);
              cfgWrap.replaceChildren(cfgForm.el);
              toast(`Added "${p}"`, 'ok');
            } }, h('span', { class: 'p' }, p), h('span', { class: 'v' }, typeof v === 'string' ? JSON.stringify(v) : String(v))))));
        } catch (e) {
          testOut.replaceChildren(h('div', { class: 'test-out widget-error' }, e.message));
        }
      } }, '🔌 Test connection')
    : null;

  modal({
    title: `${type.icon} ${w ? 'Configure' : 'Add'} ${type.name}`,
    wide: true,
    body: h('div', { class: 'form' },
      h('div', { class: 'field' }, h('label', { class: 'lbl' }, 'Title'), title),
      type.schema.length ? h('div', { class: 'form-section' }, 'Settings') : null,
      presetEl,
      cfgWrap,
      testBtn ? h('div', {}, testBtn, testOut) : null,
      h('div', { class: 'form-section' }, 'Appearance'),
      styleForm.el),
    actions: [
      { label: 'Cancel' },
      { label: w ? 'Save' : 'Add widget', class: 'primary', onClick: async () => {
        cfgForm.validate();
        const body = { title: title.value.trim(), config: cfgForm.read(), style: styleForm.read() };
        if (w) {
          const updated = await put(`/widgets/${w.id}`, body);
          view.update(updated);
        } else {
          const size = type.defaultSize;
          const cols = Number(state.dash.settings?.columns) || 12;
          const spot = findSpot(state.views.map((v) => v.item), Math.min(size.w, cols), size.h, cols);
          await post(`/dashboards/${state.dash.id}/widgets`, { ...body, type: type.type, ...spot, w: Math.min(size.w, cols), h: size.h });
          showDashboard(state.dash.id);
        }
      } },
    ],
  });
}

async function duplicateWidget(view) {
  const { w } = view;
  const cols = Number(state.dash.settings?.columns) || 12;
  const spot = findSpot(state.views.map((v) => v.item), view.item.w, view.item.h, cols);
  // Secrets come back masked; the server can't copy them, so the copy needs them re-entered.
  await post(`/dashboards/${state.dash.id}/widgets`, { type: w.type, title: w.title, config: w.config, style: w.style, ...spot, w: view.item.w, h: view.item.h });
  showDashboard(state.dash.id);
}

async function removeWidget(view) {
  if (!(await confirmDialog(`Remove the "${view.w.title || view.type?.name}" widget?`, { okLabel: 'Remove' }))) return;
  await del(`/widgets/${view.w.id}`);
  view.stop();
  view.el.remove();
  state.views = state.views.filter((v) => v !== view);
  state.grid.refresh();
}

// ------------------------------------------------------------------ dashboards: create / settings / share / import
function newDashboard() {
  const name = h('input', { type: 'text', placeholder: 'e.g. Media, Infrastructure, Family' });
  const ico = buildForm([{ key: 'icon', label: 'Icon (optional)', type: 'icon' }]);
  modal({
    title: 'New dashboard',
    body: h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', { class: 'lbl' }, 'Name'), name), ico.el),
    actions: [{ label: 'Cancel' }, { label: 'Create', class: 'primary', onClick: async () => {
      const r = await post('/dashboards', { name: name.value || 'New dashboard', icon: ico.read().icon });
      state.editing = true;
      location.hash = `#/d/${r.id}`;
    } }],
  });
}

function importDashboard() {
  const file = h('input', { type: 'file', accept: '.json,application/json' });
  modal({
    title: 'Import dashboard',
    body: h('div', { class: 'form' }, h('p', { class: 'muted small', style: { margin: 0 } }, 'Choose a .portico.json file created with Export. Secrets (tokens/passwords) are not included in exports and must be re-entered.'), file),
    actions: [{ label: 'Cancel' }, { label: 'Import', class: 'primary', onClick: async () => {
      const f = file.files[0];
      if (!f) throw new Error('Choose a file first');
      const r = await post('/dashboards/import', JSON.parse(await f.text()));
      location.hash = `#/d/${r.id}`;
      toast('Dashboard imported', 'ok');
    } }],
  });
}

function dashboardSettings() {
  const d = state.dash;
  const s = d.settings || {};
  const general = buildForm([
    { key: 'name', label: 'Name', type: 'text', required: true },
    { key: 'icon', label: 'Icon', type: 'icon' },
    { type: 'section', label: 'Grid' },
    { key: 'columns', label: 'Columns', type: 'number', min: 1, max: 48, placeholder: '12' },
    { key: 'rowHeight', label: 'Row height (px)', type: 'number', min: 20, max: 400, placeholder: '80' },
    { key: 'gap', label: 'Gap between widgets (px)', type: 'number', min: 0, max: 60, placeholder: '12' },
    { key: 'maxWidth', label: 'Max page width (px, blank = full width)', type: 'number', min: 400, placeholder: 'full width' },
  ], { name: d.name, icon: d.icon, ...s });
  const t = d.theme || {};
  const mode = buildForm([{ key: 'mode', label: 'Theme', type: 'select', options: [['inherit', "Use each viewer's own theme"], ['custom', 'Custom theme for this dashboard']] }], { mode: t.mode || 'inherit' });
  const themeForm = buildForm(themeSchema.map((f) => (f.type === 'theme-preset' ? { ...f, allowInherit: true } : f)), t);
  const themeWrap = h('div', {}, themeForm.el);
  const sync = () => { themeWrap.style.display = mode.read().mode === 'custom' ? '' : 'none'; };
  mode.el.addEventListener('change', sync);
  sync();
  const preview = () => applyTheme(resolveTheme(site().defaultTheme, user()?.prefs?.theme, { ...themeForm.read(), mode: mode.read().mode }));
  themeWrap.addEventListener('input', preview);
  themeWrap.addEventListener('change', preview);
  mode.el.addEventListener('change', preview);

  modal({
    title: '⚙️ Dashboard settings',
    wide: true,
    onClose: () => applyTheme(resolveTheme(site().defaultTheme, user()?.prefs?.theme, state.dash.theme)),
    body: h('div', { class: 'form' }, general.el, h('div', { class: 'form-section' }, 'Look & feel'), mode.el, themeWrap),
    actions: [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => {
      general.validate();
      const g = general.read();
      await put(`/dashboards/${d.id}`, {
        name: g.name, icon: g.icon,
        settings: { columns: g.columns || undefined, rowHeight: g.rowHeight || undefined, gap: g.gap === '' ? undefined : g.gap, maxWidth: g.maxWidth || undefined },
        theme: { ...themeForm.read(), mode: mode.read().mode },
      });
      state.dashboards = await get('/dashboards');
      showDashboard(d.id);
    } }],
  });
}

async function shareDialog() {
  const d = state.dash;
  const [shares, principals] = await Promise.all([get(`/dashboards/${d.id}/shares`), get('/principals')]);
  const LEVELS = [['view', 'Can view'], ['edit', 'Can edit widgets'], ['manage', 'Can edit & share']];
  const label = (s) =>
    s.type === 'everyone' ? '🌐 Everyone signed in'
      : s.type === 'public' ? '🔓 Public – anyone with the link, no login'
      : s.type === 'group' ? `👥 ${principals.groups.find((g) => g.id === s.id)?.name || 'Deleted group'}`
      : `👤 ${principals.users.find((u) => u.id === s.id)?.name || 'Deleted user'}`;
  const list = h('div');
  let cur = shares.map((s) => ({ ...s }));
  const draw = () => list.replaceChildren(...(cur.length ? cur.map((s, i) => {
    const sel = h('select', { disabled: s.type === 'public' }, (s.type === 'public' ? [['view', 'Can view']] : LEVELS).map(([v, l]) => h('option', { value: v }, l)));
    sel.value = s.level;
    sel.addEventListener('change', () => (s.level = sel.value));
    return h('div', { class: 'share-row' }, h('span', { class: 'who' }, label(s)), sel, h('button', { class: 'icon-btn', onclick: () => { cur.splice(i, 1); draw(); } }, '✕'));
  }) : [h('div', { class: 'muted small' }, 'Only you (and admins) can see this dashboard.')]));
  draw();
  const who = h('select', {},
    h('option', { value: 'everyone:0' }, '🌐 Everyone signed in'),
    h('option', { value: 'public:0' }, '🔓 Public (no login)'),
    principals.groups.length ? h('optgroup', { label: 'Groups' }, principals.groups.map((g) => h('option', { value: `group:${g.id}` }, g.name))) : null,
    h('optgroup', { label: 'Users' }, principals.users.filter((u) => u.id !== d.ownerId).map((u) => h('option', { value: `user:${u.id}` }, `${u.name} (@${u.username})`))));
  const lvl = h('select', {}, LEVELS.map(([v, l]) => h('option', { value: v }, l)));
  modal({
    title: `👥 Share “${d.name}”`,
    body: h('div', { class: 'form' },
      h('div', { class: 'muted small' }, `Owner: ${d.ownerName}. Admins can always see and edit every dashboard. Users with the “viewer” role are always read-only.`),
      list,
      h('div', { class: 'row' }, who, lvl, h('button', { class: 'btn', style: { flex: 'none' }, onclick: () => {
        const [type, id] = who.value.split(':');
        const existing = cur.find((s) => s.type === type && s.id === Number(id));
        if (existing) existing.level = type === 'public' ? 'view' : lvl.value;
        else cur.push({ type, id: Number(id), level: type === 'public' ? 'view' : lvl.value });
        draw();
      } }, 'Add'))),
    actions: [{ label: 'Cancel' }, { label: 'Save sharing', class: 'primary', onClick: async () => {
      await put(`/dashboards/${d.id}/shares`, { shares: cur });
      toast('Sharing updated', 'ok');
    } }],
  });
}

// ------------------------------------------------------------------ profile
function renderProfile() {
  state.dash = null;
  const u = user();
  const info = buildForm([
    { key: 'displayName', label: 'Display name', type: 'text' },
    { key: 'email', label: 'Email', type: 'text', help: 'Used to match you to SSO app sources if configured that way.' },
    { key: 'homeDashboard', label: 'Home dashboard', type: 'select', options: [['', 'First in the list'], ...state.dashboards.map((d) => [String(d.id), d.name])] },
  ], { displayName: u.displayName, email: u.email, homeDashboard: String(u.prefs?.homeDashboard || '') });
  const themeForm = buildForm(themeSchema.map((f) => (f.type === 'theme-preset' ? { ...f, allowInherit: true } : f)), u.prefs?.theme || {});
  const preview = () => applyTheme(resolveTheme(site().defaultTheme, themeForm.read()));
  themeForm.el.addEventListener('input', preview);
  themeForm.el.addEventListener('change', preview);
  const cur = h('input', { type: 'password', autocomplete: 'current-password' });
  const nw = h('input', { type: 'password', autocomplete: 'new-password' });

  renderShell(h('main', { class: 'page' }, h('div', { class: 'admin' },
    h('h2', {}, '👤 Profile'),
    h('div', { class: 'panel' }, info.el,
      h('div', { style: { marginTop: '1rem' } }, h('button', { class: 'btn primary', onclick: async () => {
        const v = info.read();
        await put('/me', { displayName: v.displayName, email: v.email, prefs: { homeDashboard: v.homeDashboard ? Number(v.homeDashboard) : null } });
        await refreshSession();
        toast('Profile saved', 'ok');
      } }, 'Save profile'))),
    h('h2', {}, '🎨 Your theme'),
    h('div', { class: 'panel' },
      h('p', { class: 'muted small', style: { marginTop: 0 } }, 'Applies to every dashboard that doesn’t set its own theme. Changes preview live.'),
      themeForm.el,
      h('div', { style: { marginTop: '1rem' } }, h('button', { class: 'btn primary', onclick: async () => {
        await put('/me', { prefs: { theme: themeForm.read() } });
        await refreshSession();
        toast('Theme saved', 'ok');
      } }, 'Save theme'))),
    h('h2', {}, '🔑 Password'),
    h('div', { class: 'panel form' },
      u.sso && !u.hasPassword ? h('div', { class: 'muted small' }, 'You sign in with SSO. Setting a password also allows local sign-in.') : null,
      u.hasPassword ? h('div', { class: 'field' }, h('label', { class: 'lbl' }, 'Current password'), cur) : null,
      h('div', { class: 'field' }, h('label', { class: 'lbl' }, 'New password (min 8 characters)'), nw),
      h('div', {}, h('button', { class: 'btn primary', onclick: async () => {
        try {
          await put('/me', { currentPassword: cur.value, newPassword: nw.value });
          cur.value = nw.value = '';
          toast('Password changed', 'ok');
        } catch (e) { toast(e.message, 'error'); }
      } }, 'Change password'))))));
}

// ------------------------------------------------------------------ admin
function renderAdminPage(tab) {
  state.dash = null;
  const content = h('div', { class: 'admin' });
  renderShell(h('main', { class: 'page' }, content));
  renderAdmin(content, tab, { state, refreshSession, route, types: state.types });
}

// ------------------------------------------------------------------ setup & login
function renderSetup() {
  const f = buildForm([
    { key: 'siteTitle', label: 'Site name', type: 'text', default: 'Portico' },
    { key: 'username', label: 'Admin username', type: 'text', required: true, default: 'admin' },
    { key: 'password', label: 'Admin password (min 8 characters)', type: 'secret', required: true },
  ]);
  const go = async () => {
    try {
      f.validate();
      await post('/setup', f.read());
      await refreshSession();
      location.hash = '#/';
      route();
    } catch (e) { toast(e.message, 'error'); }
  };
  f.el.addEventListener('keydown', (e) => e.key === 'Enter' && go());
  $app.replaceChildren(h('div', { class: 'auth-wrap' }, h('div', { class: 'panel auth-card' },
    h('h1', {}, '🏛️ Welcome'), h('div', { class: 'sub' }, 'Create the first administrator account to get started.'),
    f.el, h('button', { class: 'btn primary', style: { width: '100%', justifyContent: 'center', marginTop: '1rem' }, onclick: go }, 'Create account'))));
}

function renderLogin(error) {
  const un = h('input', { type: 'text', autocomplete: 'username', placeholder: 'Username' });
  const pw = h('input', { type: 'password', autocomplete: 'current-password', placeholder: 'Password' });
  const go = async () => {
    try {
      await post('/login', { username: un.value, password: pw.value });
      await refreshSession();
      location.hash = '#/';
      route();
    } catch (e) { toast(e.message, 'error'); }
  };
  const form = h('form', { class: 'form', onsubmit: (e) => { e.preventDefault(); go(); } }, un, pw,
    h('button', { class: 'btn primary', style: { justifyContent: 'center' } }, 'Sign in'));
  const o = state.session.oidc;
  $app.replaceChildren(h('div', { class: 'auth-wrap' }, h('div', { class: 'panel auth-card' },
    h('h1', {}, `🏛️ ${site().title || 'Portico'}`), h('div', { class: 'sub' }, 'Sign in to your dashboards'),
    error ? h('div', { class: 'widget-error', style: { marginBottom: '1rem' } }, error) : null,
    o.enabled ? h('a', { class: 'btn primary', href: '/auth/oidc/login', style: { width: '100%', justifyContent: 'center' } }, `🔐 ${o.label}`) : null,
    o.enabled ? h('div', { class: 'or' }, 'or') : null,
    form,
    site().publicDashboardId ? h('div', { style: { marginTop: '1rem', textAlign: 'center' } }, h('a', { href: '#/', class: 'small' }, '← Back to public dashboard')) : null)));
  un.focus();
}

boot();
