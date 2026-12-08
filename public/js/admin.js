// Admin pages: users, groups, app sources (SSO app launcher), site settings.
import { get, post, put, del } from './api.js';
import { h, icon, toast, modal, confirmDialog } from './ui.js';
import { buildForm } from './form.js';
import { themeSchema, applyTheme, resolveTheme } from './theme.js';

const TABS = [['users', '👤 Users'], ['groups', '👥 Groups'], ['apps', '🧭 App sources'], ['site', '🌐 Site']];
const ROLE_OPTS = [['user', 'User – can create & share dashboards'], ['viewer', 'Viewer – read-only'], ['admin', 'Admin – full control']];

export async function renderAdmin(root, tab, ctx) {
  const body = h('div', {});
  root.append(
    h('h2', {}, '🛡️ Administration'),
    h('div', { class: 'seg' }, TABS.map(([k, l]) => h('button', { class: tab === k ? 'on' : '', onclick: () => (location.hash = `#/admin/${k}`) }, l))),
    body,
  );
  try {
    if (tab === 'users') await usersTab(body, ctx);
    else if (tab === 'groups') await groupsTab(body);
    else if (tab === 'apps') await appsTab(body);
    else if (tab === 'site') await siteTab(body, ctx);
  } catch (e) {
    body.append(h('div', { class: 'widget-error' }, e.message));
  }
}

// ------------------------------------------------------------------ users
async function usersTab(root, ctx) {
  const [users, groups] = await Promise.all([get('/users'), get('/groups')]);
  const reload = () => { root.replaceChildren(); usersTab(root, ctx); };
  const groupName = (id) => groups.find((g) => g.id === id)?.name;
  root.append(h('div', { class: 'panel' },
    h('div', { class: 'row', style: { marginBottom: '.8rem' } }, h('div', { class: 'muted small' }, `${users.length} user(s)`),
      h('div', { style: { textAlign: 'right' } }, h('button', { class: 'btn primary sm', onclick: () => userEditor(null, groups, reload) }, '＋ Add user'))),
    h('table', { class: 'tbl' },
      h('thead', {}, h('tr', {}, h('th', {}, 'User'), h('th', {}, 'Role'), h('th', {}, 'Groups'), h('th', {}, 'Sign-in'), h('th', {}))),
      h('tbody', {}, users.map((u) => h('tr', {},
        h('td', {}, h('div', {}, u.displayName), h('div', { class: 'muted small' }, `@${u.username}${u.email ? ' · ' + u.email : ''}`)),
        h('td', {}, h('span', { class: 'badge ' + (u.role === 'admin' ? 'admin' : '') }, u.role), u.disabled ? h('span', { class: 'badge off', style: { marginLeft: '.3rem' } }, 'disabled') : null),
        h('td', {}, h('div', { class: 'chips' }, u.groups.map((g) => h('span', { class: 'badge' }, groupName(g))))),
        h('td', { class: 'small muted' }, [u.hasPassword ? 'password' : null, u.sso ? 'SSO' : null].filter(Boolean).join(' + ') || 'proxy'),
        h('td', { class: 'actions' },
          h('button', { class: 'btn sm', onclick: () => userEditor(u, groups, reload) }, 'Edit'),
          u.id !== ctx.state.session.user.id ? h('button', { class: 'btn sm danger', onclick: async () => {
            if (!(await confirmDialog(`Delete user "${u.username}"? Their dashboards will be transferred to you.`))) return;
            await del(`/users/${u.id}`);
            reload();
          } }, 'Delete') : null)))))));
}

function userEditor(u, groups, done) {
  const f = buildForm([
    { key: 'username', label: 'Username', type: 'text', required: !u },
    { key: 'displayName', label: 'Display name', type: 'text' },
    { key: 'email', label: 'Email', type: 'text' },
    { key: 'role', label: 'Role', type: 'select', options: ROLE_OPTS, default: 'user' },
    { key: 'password', label: u ? 'Set new password (blank = unchanged)' : 'Password (blank = SSO/proxy sign-in only)', type: 'secret' },
    { key: 'groups', label: 'Groups', type: 'checklist', options: groups.map((g) => [g.id, g.name]), emptyText: 'No groups yet – create them on the Groups tab.' },
    ...(u ? [{ key: 'disabled', label: 'Disable this account (blocks sign-in)', type: 'checkbox' }] : []),
  ], u ? { ...u, password: '' } : {});
  if (u) f.el.querySelector('input').disabled = true;
  modal({
    title: u ? `Edit ${u.username}` : 'Add user',
    body: f.el,
    actions: [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => {
      f.validate();
      const v = f.read();
      if (!v.password) delete v.password;
      if (u) await put(`/users/${u.id}`, v);
      else await post('/users', v);
      toast('User saved', 'ok');
      done();
    } }],
  });
}

// ------------------------------------------------------------------ groups
async function groupsTab(root) {
  const [groups, users] = await Promise.all([get('/groups'), get('/users')]);
  const reload = () => { root.replaceChildren(); groupsTab(root); };
  const edit = (g) => {
    const f = buildForm([
      { key: 'name', label: 'Group name', type: 'text', required: true },
      { key: 'members', label: 'Members', type: 'checklist', options: users.map((u) => [u.id, `${u.displayName} (@${u.username})`]) },
    ], g || {});
    modal({
      title: g ? `Edit group ${g.name}` : 'New group',
      body: h('div', {}, f.el, g?.source === 'oidc' ? h('p', { class: 'muted small' }, 'This group is synced from your SSO provider; memberships are updated on each SSO login.') : null),
      actions: [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => {
        f.validate();
        if (g) await put(`/groups/${g.id}`, f.read());
        else await post('/groups', f.read());
        reload();
      } }],
    });
  };
  root.append(h('div', { class: 'panel' },
    h('div', { class: 'row', style: { marginBottom: '.8rem' } },
      h('div', { class: 'muted small' }, 'Groups let you share dashboards and app sources with many people at once.'),
      h('div', { style: { textAlign: 'right', flex: 'none' } }, h('button', { class: 'btn primary sm', onclick: () => edit(null) }, '＋ New group'))),
    groups.length ? h('table', { class: 'tbl' },
      h('thead', {}, h('tr', {}, h('th', {}, 'Group'), h('th', {}, 'Members'), h('th', {}))),
      h('tbody', {}, groups.map((g) => h('tr', {},
        h('td', {}, g.name, g.source === 'oidc' ? h('span', { class: 'badge', style: { marginLeft: '.4rem' } }, 'SSO') : null),
        h('td', {}, h('div', { class: 'chips' }, g.members.map((id) => h('span', { class: 'badge' }, users.find((u) => u.id === id)?.username)))),
        h('td', { class: 'actions' },
          h('button', { class: 'btn sm', onclick: () => edit(g) }, 'Edit'),
          h('button', { class: 'btn sm danger', onclick: async () => {
            if (!(await confirmDialog(`Delete group "${g.name}"? Dashboard shares to this group will be removed.`))) return;
            await del(`/groups/${g.id}`);
            reload();
          } }, 'Delete'))))))
      : h('div', { class: 'muted' }, 'No groups yet.')));
}

// ------------------------------------------------------------------ app sources
async function appsTab(root) {
  const [sources, types, groups] = await Promise.all([get('/app-sources'), get('/app-source-types'), get('/groups')]);
  const reload = () => { root.replaceChildren(); appsTab(root); };
  root.append(h('div', { class: 'panel' },
    h('p', { class: 'muted small', style: { marginTop: 0 } },
      'App sources fill the ⠿ app launcher menu and the “SSO App Launcher” widget. Connect Authentik to show each user exactly the apps they’re allowed to open, or keep a manual list. Restrict a source to groups to show different apps to different people.'),
    h('div', { style: { marginBottom: '.8rem' } }, types.map((t) => h('button', { class: 'btn sm', style: { marginRight: '.4rem' }, onclick: () => sourceEditor(null, t, groups, reload) }, `＋ ${t.name}`))),
    sources.length ? h('table', { class: 'tbl' },
      h('thead', {}, h('tr', {}, h('th', {}, 'Source'), h('th', {}, 'Type'), h('th', {}, 'Visible to'), h('th', {}))),
      h('tbody', {}, sources.map((s) => h('tr', {},
        h('td', {}, s.name, !s.enabled ? h('span', { class: 'badge off', style: { marginLeft: '.4rem' } }, 'off') : null),
        h('td', { class: 'muted' }, types.find((t) => t.type === s.type)?.name || s.type),
        h('td', {}, s.allowedGroups.length ? h('div', { class: 'chips' }, s.allowedGroups.map((id) => h('span', { class: 'badge' }, groups.find((g) => g.id === id)?.name || '?'))) : h('span', { class: 'muted small' }, 'Everyone')),
        h('td', { class: 'actions' },
          h('button', { class: 'btn sm', onclick: () => sourceEditor(s, types.find((t) => t.type === s.type), groups, reload) }, 'Edit'),
          h('button', { class: 'btn sm danger', onclick: async () => {
            if (!(await confirmDialog(`Delete app source "${s.name}"?`))) return;
            await del(`/app-sources/${s.id}`);
            reload();
          } }, 'Delete'))))))
      : h('div', { class: 'muted' }, 'No app sources yet.')));
}

function sourceEditor(s, type, groups, done) {
  if (!type) return toast('This source type is no longer installed', 'error');
  const meta = buildForm([
    { key: 'name', label: 'Name (shown as the category)', type: 'text', default: type.name },
    { key: 'enabled', label: 'Enabled', type: 'checkbox', default: true },
    { key: 'allowedGroups', label: 'Visible to groups (none ticked = everyone)', type: 'checklist', options: groups.map((g) => [g.id, g.name]), emptyText: 'No groups defined – visible to everyone.' },
  ], s || {});
  const cfg = buildForm(type.schema, s?.config || {});
  const out = h('div');
  modal({
    title: `${s ? 'Edit' : 'Add'} app source · ${type.name}`,
    wide: true,
    body: h('div', { class: 'form' },
      h('div', { class: 'muted small' }, type.description),
      meta.el, h('div', { class: 'form-section' }, 'Connection'), cfg.el,
      h('div', {}, h('button', { class: 'btn sm', type: 'button', onclick: async () => {
        out.replaceChildren(h('div', { class: 'test-out muted' }, 'Testing…'));
        const r = await post('/app-sources/test', { id: s?.id, type: type.type, config: cfg.read() });
        out.replaceChildren(h('div', { class: 'test-out' }, r.ok
          ? [h('div', { style: { color: 'var(--ok)' } }, `✓ ${r.apps.length} app(s) found for you:`),
             h('div', { class: 'chips', style: { marginTop: '.4rem' } }, r.apps.slice(0, 40).map((a) => h('span', { class: 'badge' }, a.name)))]
          : h('div', { class: 'widget-error' }, `✗ ${r.error}`)));
      } }, '🔌 Test'), out)),
    actions: [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => {
      cfg.validate();
      const body = { ...meta.read(), type: type.type, config: cfg.read() };
      if (s) await put(`/app-sources/${s.id}`, body);
      else await post('/app-sources', body);
      toast('App source saved', 'ok');
      done();
    } }],
  });
}

// ------------------------------------------------------------------ site settings
async function siteTab(root, ctx) {
  const [settings, dashboards] = await Promise.all([get('/settings'), get('/dashboards')]);
  const f = buildForm([
    { key: 'siteTitle', label: 'Site name', type: 'text' },
    { key: 'publicDashboardId', label: 'Public home page (shown to visitors who are not signed in)', type: 'select',
      options: [['', 'None – show the sign-in page'], ...dashboards.map((d) => [String(d.id), d.name])],
      help: 'The dashboard must also be shared as “Public” from its Share dialog.' },
  ], { ...settings, publicDashboardId: String(settings.publicDashboardId || '') });
  const theme = buildForm(themeSchema, settings.defaultTheme || {});
  const preview = () => applyTheme(resolveTheme(theme.read()));
  theme.el.addEventListener('input', preview);
  theme.el.addEventListener('change', preview);
  root.append(
    h('div', { class: 'panel' }, f.el),
    h('h3', {}, 'Default theme'),
    h('div', { class: 'panel' }, h('p', { class: 'muted small', style: { marginTop: 0 } }, 'Used for everyone who hasn’t picked their own theme.'), theme.el),
    h('div', { style: { marginTop: '1rem' } }, h('button', { class: 'btn primary', onclick: async () => {
      const v = f.read();
      await put('/settings', { siteTitle: v.siteTitle, publicDashboardId: v.publicDashboardId ? Number(v.publicDashboardId) : null, defaultTheme: theme.read() });
      await ctx.refreshSession();
      document.title = v.siteTitle;
      toast('Site settings saved', 'ok');
      ctx.route();
    } }, 'Save settings')),
    h('h3', {}, 'Installed widgets'),
    h('div', { class: 'panel' }, h('p', { class: 'muted small', style: { marginTop: 0 } }, 'Add your own by dropping a folder into data/plugins/widgets/ and restarting – see README.'),
      h('div', { class: 'chips' }, ctx.types.map((t) => h('span', { class: 'badge', title: t.description }, `${t.icon} ${t.name}`)))),
  );
}
