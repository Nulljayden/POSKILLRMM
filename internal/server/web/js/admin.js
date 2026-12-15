import {
  state, get, post, put, del, h, mount, canGlobal, toast, toastErr, field, select, checkbox, modal, confirmDlg,
  fmtAgo, fmtTime, badge, table, spinner, errorBox, tabs, loadGroups, groupName, copyBtn,
} from './core.js';

export async function adminPage(c, tab) {
  await loadGroups();
  const items = [
    ['users', 'Users', canGlobal('users.view')],
    ['usergroups', 'User groups', canGlobal('users.view')],
    ['roles', 'Roles', canGlobal('users.view')],
    ['access', 'Access assignments', canGlobal('users.view')],
    ['sso', 'Single sign-on', canGlobal('sso.manage')],
    ['notifications', 'Notifications', canGlobal('settings.manage')],
    ['settings', 'Server settings', canGlobal('settings.manage')],
    ['audit', 'Audit log', canGlobal('audit.view')],
  ].filter((x) => x[2]);
  if (!items.find((x) => x[0] === tab)) tab = items[0][0];
  const body = h('div');
  const views = { users, usergroups, roles, access, sso, notifications, settings, audit };
  const show = (k) => { mount(body, spinner()); views[k](body).catch((e) => mount(body, errorBox(e))); };
  mount(c.content, tabs(items.map(([k, l]) => ({ key: k, label: l })), tab, (k) => { history.replaceState(null, '', '#/admin/' + k); show(k); }), body);
  show(tab);
}

const M = () => canGlobal('users.manage');

// ---------- users ----------
async function users(el) {
  const [us, gs] = await Promise.all([get('/api/users'), get('/api/user-groups')]);
  const reload = () => users(el);
  const edit = (u) => {
    u = u || { username: '', display_name: '', email: '', superadmin: false, disabled: false, groups: [] };
    const un = h('input', { value: u.username, disabled: !!u.id });
    const dn = h('input', { value: u.display_name });
    const em = h('input', { value: u.email, type: 'email' });
    const pw = h('input', { type: 'password', autocomplete: 'new-password', placeholder: u.id ? '(leave empty to keep)' : 'min. 10 characters' });
    const sa = checkbox('Superadmin (bypasses all permission checks)', u.superadmin, { disabled: !state.me.superadmin });
    const dis = checkbox('Disabled', u.disabled);
    const gcb = gs.map((g) => ({ g, cb: checkbox(g.name, u.groups.includes(g.id)) }));
    modal({
      title: u.id ? `Edit ${u.username}` : 'New user', size: 'wide',
      body: h('div', { class: 'grid g2' }, h('div', field('Username', un), field('Display name', dn), field('Email', em),
        u.auth_source && u.auth_source !== 'local' ? h('p', { class: 'muted small' }, `Signs in via ${u.auth_source}.`) : field('Password', pw)),
      h('div', h('h3', 'User groups'), gs.length ? gcb.map((x) => x.cb.el) : h('p', { class: 'muted small' }, 'No user groups yet.'), h('hr'), sa.el, dis.el,
        h('p', { class: 'small muted' }, 'Permissions come from roles assigned to the user or their groups (Access assignments).'))),
      actions: [{ label: 'Cancel' }, {
        label: 'Save', class: 'primary', onClick: async () => {
          const b = { username: un.value, display_name: dn.value, email: em.value, password: pw.value, superadmin: sa.input.checked, disabled: dis.input.checked, groups: gcb.filter((x) => x.cb.input.checked).map((x) => x.g.id) };
          if (u.id) await put('/api/users/' + u.id, b); else await post('/api/users', b);
          toast('Saved', 'ok'); reload();
        },
      }],
    });
  };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Users'), M() ? h('button', { class: 'btn primary', onclick: () => edit() }, '+ New user') : null),
    table({
      rows: us, columns: [
        { key: 'username', label: 'Username', render: (u) => h('span', h('b', u.username), u.display_name ? h('div', { class: 'small muted' }, u.display_name) : null) },
        { key: 'email', label: 'Email' },
        { key: 'auth_source', label: 'Sign-in', render: (u) => badge(u.auth_source, u.auth_source === 'local' ? '' : 'accent') },
        { key: 'groups', label: 'Groups', render: (u) => u.groups.map((g) => gs.find((x) => x.id === g)?.name).filter(Boolean).join(', ') },
        { key: 'flags', label: '', sort: false, render: (u) => h('span', { class: 'row' }, u.superadmin ? badge('superadmin', 'warn') : null, u.disabled ? badge('disabled', 'crit') : null, u.totp_enabled ? badge('2FA', 'ok') : null) },
        { key: 'last_login', label: 'Last login', render: (u) => fmtAgo(u.last_login) },
        {
          key: 'x', label: '', sort: false, render: (u) => M() ? h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
            h('button', { class: 'btn sm', onclick: () => edit(u) }, 'Edit'),
            u.totp_enabled ? h('button', { class: 'btn sm', onclick: async () => { if (await confirmDlg(`Reset 2FA for ${u.username}?`)) { await post(`/api/users/${u.id}/reset-2fa`); reload(); } } }, 'Reset 2FA') : null,
            u.id !== state.me.id ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete user ${u.username}?`, { danger: true })) { await del('/api/users/' + u.id); reload(); } } }, 'Delete') : null) : '',
        },
      ],
    }).el));
}

// ---------- user groups ----------
async function usergroups(el) {
  const gs = await get('/api/user-groups');
  const reload = () => usergroups(el);
  const edit = (g) => {
    g = g || { name: '', description: '', sso_mapping: '' };
    const n = h('input', { value: g.name });
    const d = h('input', { value: g.description });
    const m = h('input', { value: g.sso_mapping, placeholder: 'e.g. RMM-Admins, 3f2a…-group-object-id' });
    modal({
      title: g.id ? 'Edit user group' : 'New user group',
      body: h('div', field('Name', n), field('Description', d), field('SSO group mapping', m, 'Comma-separated values of the IdP groups claim. SSO users are added/removed automatically at each login.')),
      actions: [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => { const b = { name: n.value, description: d.value, sso_mapping: m.value }; if (g.id) await put('/api/user-groups/' + g.id, b); else await post('/api/user-groups', b); reload(); } }],
    });
  };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'User groups'), M() ? h('button', { class: 'btn primary', onclick: () => edit() }, '+ New group') : null),
    table({
      rows: gs, emptyText: 'No user groups — create groups like "Helpdesk" or "Site A techs", then assign roles to them.',
      columns: [{ key: 'name', label: 'Name' }, { key: 'description', label: 'Description' }, { key: 'sso_mapping', label: 'SSO mapping', render: (g) => g.sso_mapping ? h('code', g.sso_mapping) : '' }, { key: 'members', label: 'Members' },
        { key: 'x', label: '', sort: false, render: (g) => M() ? h('span', { class: 'row', style: { justifyContent: 'flex-end' } }, h('button', { class: 'btn sm', onclick: () => edit(g) }, 'Edit'), h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete group ${g.name}?`, { danger: true })) { await del('/api/user-groups/' + g.id); reload(); } } }, 'Delete')) : '' }],
    }).el));
}

// ---------- roles ----------
async function roles(el) {
  const rs = await get('/api/roles');
  const reload = () => roles(el);
  const canEdit = canGlobal('roles.manage');
  const perms = state.meta.permissions;
  const areas = [...new Set(perms.map((p) => p.area))];
  const edit = (r) => {
    r = r || { name: '', description: '', permissions: [] };
    const n = h('input', { value: r.name, disabled: r.builtin });
    const d = h('input', { value: r.description });
    const cbs = perms.map((p) => ({ p, cb: checkbox(h('span', h('code', p.key), ' ', h('span', { class: 'muted small' }, p.desc), p.global ? [' ', badge('global')] : null), r.permissions.includes(p.key)) }));
    const areaEls = areas.map((a) => {
      const mine = cbs.filter((x) => x.p.area === a);
      return h('div', { class: 'perm-area' }, h('h4', h('span', a, ' '), h('a', { class: 'small', onclick: () => { const all = mine.every((x) => x.cb.input.checked); mine.forEach((x) => { x.cb.input.checked = !all; }); } }, 'toggle all')), mine.map((x) => x.cb.el));
    });
    modal({
      title: r.id ? `Edit role ${r.name}` : 'New role', size: 'wide',
      body: h('div', h('div', { class: 'grid g2' }, field('Name', n), field('Description', d)),
        h('p', { class: 'small muted' }, 'Device permissions can be granted for all devices or scoped to device groups when assigning the role. "Global" permissions only take effect with an "all devices" assignment.'),
        h('div', { class: 'grid g2' }, areaEls)),
      actions: [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => { const b = { name: n.value, description: d.value, permissions: cbs.filter((x) => x.cb.input.checked).map((x) => x.p.key) }; if (r.id) await put('/api/roles/' + r.id, b); else await post('/api/roles', b); reload(); } }],
    });
  };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Roles'), canEdit ? h('button', { class: 'btn primary', onclick: () => edit() }, '+ New role') : null),
    h('p', { class: 'muted small' }, `${perms.length} fine-grained permissions across ${areas.length} areas. Combine roles freely — permissions add up.`),
    table({
      rows: rs, columns: [
        { key: 'name', label: 'Role', render: (r) => h('span', h('b', r.name), r.builtin ? [' ', badge('built-in')] : null) },
        { key: 'description', label: 'Description' },
        { key: 'permissions', label: 'Permissions', render: (r) => `${r.permissions.length} / ${perms.length}` },
        {
          key: 'x', label: '', sort: false, render: (r) => h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
            h('button', { class: 'btn sm', onclick: () => canEdit && r.name !== 'Administrator' ? edit(r) : modal({ title: r.name, body: h('div', r.permissions.map((p) => [h('code', p), ' '])), actions: [{ label: 'Close' }] }) }, canEdit && r.name !== 'Administrator' ? 'Edit' : 'View'),
            canEdit ? h('button', { class: 'btn sm', onclick: () => edit({ ...r, id: undefined, builtin: false, name: r.name + ' (copy)' }) }, 'Duplicate') : null,
            canEdit && !r.builtin ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete role ${r.name}?`, { danger: true })) { await del('/api/roles/' + r.id); reload(); } } }, 'Delete') : null),
        },
      ],
    }).el));
}

// ---------- access assignments ----------
async function access(el) {
  const [bs, rs, us, gs] = await Promise.all([get('/api/bindings'), get('/api/roles'), get('/api/users'), get('/api/user-groups')]);
  const reload = () => access(el);
  const canEdit = canGlobal('roles.manage');
  const add = () => {
    const who = select([['', '— choose —'], ...gs.map((g) => ['g' + g.id, 'Group: ' + g.name]), ...us.map((u) => ['u' + u.id, 'User: ' + u.username])], '');
    const role = select(rs.map((r) => [r.id, r.name]), rs[0]?.id);
    const all = checkbox('All devices (required for global permissions)', true);
    const dgs = state.groups.map((g) => ({ g, cb: checkbox(g.name, false) }));
    const dgBox = h('div', { class: 'row hidden', style: { gap: '4px 16px' } }, dgs.map((x) => x.cb.el));
    all.input.onchange = () => dgBox.classList.toggle('hidden', all.input.checked);
    modal({
      title: 'Assign role', body: h('div', field('Who', who), field('Role', role), h('h3', 'Scope'), all.el, dgBox, h('p', { class: 'small muted' }, 'Scoping to a group includes its sub-groups.')),
      actions: [{ label: 'Cancel' }, {
        label: 'Assign', class: 'primary', onClick: async () => {
          const w = who.value;
          await post('/api/bindings', { role_id: Number(role.value), user_id: w.startsWith('u') ? Number(w.slice(1)) : 0, user_group_id: w.startsWith('g') ? Number(w.slice(1)) : 0, scope_all: all.input.checked, device_groups: dgs.filter((x) => x.cb.input.checked).map((x) => x.g.id) });
          reload();
        },
      }],
    });
  };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Access assignments'), canEdit ? h('button', { class: 'btn primary', onclick: add }, '+ Assign role') : null),
    h('p', { class: 'muted small' }, 'Who gets which role, on which devices. Superadmins always have full access.'),
    table({
      rows: bs, emptyText: 'No assignments yet',
      columns: [
        { key: 'who', label: 'Who', render: (b) => b.username ? h('span', '👤 ', b.username) : h('span', '👥 ', b.user_group) },
        { key: 'role', label: 'Role', render: (b) => badge(b.role, 'accent') },
        { key: 'scope', label: 'Devices', render: (b) => b.scope_all ? 'All devices' : (b.device_groups || []).map(groupName).join(', ') },
        { key: 'x', label: '', sort: false, render: (b) => canEdit ? h('button', { class: 'btn sm danger', onclick: async () => { await del('/api/bindings/' + b.id); reload(); } }, 'Remove') : '' },
      ],
    }).el));
}

// ---------- SSO ----------
async function sso(el) {
  const cfg = await get('/api/settings/sso');
  const ugs = await get('/api/user-groups');
  let ps = cfg.providers;
  const reload = () => sso(el);
  const save = async () => { await put('/api/settings/sso', { providers: ps }); toast('Saved', 'ok'); reload(); };
  const templates = {
    'Microsoft Entra ID': { issuer: 'https://login.microsoftonline.com/<tenant-id>/v2.0', username_claim: 'preferred_username', groups_claim: 'groups' },
    'Google Workspace': { issuer: 'https://accounts.google.com', username_claim: 'email', groups_claim: 'groups' },
    'Authentik': { issuer: 'https://auth.example.com/application/o/poskillrmm/', username_claim: 'preferred_username', groups_claim: 'groups' },
    'Keycloak': { issuer: 'https://kc.example.com/realms/<realm>', username_claim: 'preferred_username', groups_claim: 'groups' },
    'Okta': { issuer: 'https://<org>.okta.com', username_claim: 'preferred_username', groups_claim: 'groups' },
    'Generic OIDC': { issuer: '', username_claim: 'preferred_username', groups_claim: 'groups' },
  };
  const edit = (p, idx) => {
    p = p || { id: '', name: '', enabled: true, issuer: '', client_id: '', client_secret: '', scopes: 'openid profile email', username_claim: 'preferred_username', groups_claim: 'groups', auto_create: true, default_groups: [], superadmin_values: '', allowed_domains: '' };
    const f = {};
    const inp = (k, attrs = {}) => (f[k] = h('input', { value: p[k] ?? '', ...attrs }));
    const tpl = select(Object.keys(templates), 'Generic OIDC', { onchange: (e) => { const t = templates[e.target.value]; f.issuer.value = t.issuer; f.username_claim.value = t.username_claim; f.groups_claim.value = t.groups_claim; if (!f.name.value) f.name.value = e.target.value; } });
    const en = checkbox('Enabled', p.enabled);
    const ac = checkbox('Create users automatically on first login', p.auto_create);
    const dg = ugs.map((g) => ({ g, cb: checkbox(g.name, (p.default_groups || []).includes(g.id)) }));
    modal({
      title: p.id ? `Edit ${p.name}` : 'Add SSO provider (OpenID Connect)', size: 'wide',
      body: h('div', p.id ? null : field('Template', tpl),
        h('div', { class: 'grid g2' },
          h('div', field('Button label', inp('name', { placeholder: 'Microsoft' })), field('Issuer URL', h('div', { class: 'row', style: { flexWrap: 'nowrap' } }, inp('issuer', { style: { flex: 1 } }),
            h('button', { class: 'btn sm', onclick: async (ev) => {
              ev.preventDefault();
              try { const r = await post('/api/settings/sso/test', { issuer: f.issuer.value }); toast('OK — issuer ' + r.issuer, 'ok'); if (r.issuer && r.issuer !== f.issuer.value) f.issuer.value = r.issuer; } catch (e) { toastErr(e); }
            } }, 'Test')), 'The exact issuer from the provider (Test fills it in, including any trailing slash)'), field('Client ID', inp('client_id')),
            field('Client secret', inp('client_secret', { type: 'password', autocomplete: 'new-password' })), field('Scopes', inp('scopes'))),
          h('div', field('Username claim', inp('username_claim')), field('Groups claim', inp('groups_claim'), 'Map these values to user groups in User groups → SSO mapping'),
            field('Superadmin group values', inp('superadmin_values', { placeholder: 'optional, comma separated' })),
            field('Allowed email domains', inp('allowed_domains', { placeholder: 'optional, e.g. example.com' })),
            en.el, ac.el, ugs.length ? field('Default user groups for new SSO users', h('div', dg.map((x) => x.cb.el))) : null)),
        p.id ? field('Redirect URI (register this in your IdP)', h('div', { class: 'cmd' }, h('pre', cfg.redirect_base + p.id + '/callback'), copyBtn(cfg.redirect_base + p.id + '/callback'))) : h('p', { class: 'small muted' }, 'The redirect URI is shown after saving.')),
      actions: [{ label: 'Cancel' }, {
        label: 'Save', class: 'primary', onClick: async () => {
          const np = { ...p };
          Object.entries(f).forEach(([k, v]) => { np[k] = v.value; });
          np.enabled = en.input.checked; np.auto_create = ac.input.checked; np.default_groups = dg.filter((x) => x.cb.input.checked).map((x) => x.g.id);
          if (idx === undefined) ps = [...ps, np]; else ps = ps.map((x, i) => (i === idx ? np : x));
          await save();
        },
      }],
    });
  };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Single sign-on'), h('button', { class: 'btn primary', onclick: () => edit() }, '+ Add provider')),
    h('p', { class: 'muted small' }, 'Register a redirect URI for every address you sign in from (', (cfg.all_urls || []).map((u, i) => [i ? ', ' : '', h('code', u + '/api/auth/sso/<id>/callback')]), '). '),
    h('p', { class: 'muted small' }, 'OpenID Connect works with Microsoft Entra ID (Azure AD), Google Workspace, Okta, Authentik, Keycloak, Auth0, JumpCloud, Zitadel, Authelia and more. Superadmins can always sign in with a local password (break-glass).'),
    table({
      rows: ps.map((p, i) => ({ ...p, _i: i })), emptyText: 'No SSO providers configured',
      columns: [
        { key: 'name', label: 'Name', render: (p) => h('b', p.name) }, { key: 'issuer', label: 'Issuer', render: (p) => h('code', { class: 'small' }, p.issuer) },
        { key: 'enabled', label: '', render: (p) => p.enabled ? badge('enabled', 'ok') : badge('disabled') },
        { key: 'redirect', label: 'Redirect URI', sort: false, render: (p) => h('code', { class: 'small' }, cfg.redirect_base + p.id + '/callback') },
        { key: 'x', label: '', sort: false, render: (p) => h('span', { class: 'row', style: { justifyContent: 'flex-end' } }, h('button', { class: 'btn sm', onclick: () => edit(p, p._i) }, 'Edit'), h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Remove ${p.name}?`, { danger: true })) { ps = ps.filter((_, i) => i !== p._i); await save(); } } }, 'Remove')) },
      ],
    }).el));
}

// ---------- notifications ----------
async function notifications(el) {
  const n = await get('/api/settings/notifications');
  n.webhooks = n.webhooks || [];
  const whList = h('div');
  const drawWh = () => mount(whList, n.webhooks.map((w, i) => h('div', { class: 'row', style: { marginBottom: '6px' } },
    h('input', { value: w.name, placeholder: 'name', style: { width: '140px' }, oninput: (e) => { w.name = e.target.value; } }),
    select([['generic', 'Generic JSON'], ['slack', 'Slack'], ['discord', 'Discord'], ['teams', 'Microsoft Teams'], ['ntfy', 'ntfy']], w.format || 'generic', { onchange: (e) => { w.format = e.target.value; } }),
    h('input', { value: w.url, placeholder: 'https://hooks…', style: { flex: 1 }, oninput: (e) => { w.url = e.target.value; } }),
    h('button', { class: 'btn sm danger', onclick: () => { n.webhooks.splice(i, 1); drawWh(); } }, '✕'))),
    h('button', { class: 'btn sm', onclick: () => { n.webhooks.push({ name: '', url: '', format: 'generic' }); drawWh(); } }, '+ Add webhook'));
  drawWh();
  const e = n.email || {};
  n.email = e;
  const PRESETS = {
    '': ['Custom', '', 0, 'auto', 'auto', ''],
    gmail: ['Gmail / Google Workspace', 'smtp.gmail.com', 587, 'starttls', 'plain', 'Use an App Password (Google Account → Security → 2-Step Verification → App passwords).'],
    m365: ['Microsoft 365 / Exchange Online', 'smtp.office365.com', 587, 'starttls', 'login', 'Needs "Authenticated SMTP" enabled for the mailbox (Microsoft 365 admin → user → Mail → Manage email apps).'],
    outlook: ['Outlook.com', 'smtp-mail.outlook.com', 587, 'starttls', 'login', ''],
    sendgrid: ['SendGrid', 'smtp.sendgrid.net', 587, 'starttls', 'plain', 'Username is literally "apikey", password is your API key.'],
    mailgun: ['Mailgun', 'smtp.mailgun.org', 587, 'starttls', 'plain', ''],
    ses: ['Amazon SES (us-east-1)', 'email-smtp.us-east-1.amazonaws.com', 587, 'starttls', 'plain', 'Use SES SMTP credentials; change the region in the host if needed.'],
    fastmail: ['Fastmail', 'smtp.fastmail.com', 465, 'tls', 'plain', 'Use an app password.'],
    zoho: ['Zoho Mail', 'smtp.zoho.com', 465, 'tls', 'plain', ''],
    local: ['Local relay (no auth)', '', 25, 'auto', 'none', 'e.g. Postfix on your network.'],
  };
  const f = {};
  const inp = (k, attrs = {}) => (f[k] = h('input', { value: e[k] ?? '', ...attrs, oninput: (ev) => { e[k] = attrs.type === 'number' ? Number(ev.target.value) : ev.target.value; } }));
  const en = checkbox(h('b', 'Send alert emails'), e.enabled, { onchange: (ev) => { e.enabled = ev.target.checked; } });
  const insec = checkbox('Allow a self-signed certificate (local mail relays)', !!e.insecure_tls, { onchange: (ev) => { e.insecure_tls = ev.target.checked; } });
  const nores = checkbox('Also email when an alert is resolved', !e.no_resolved, { onchange: (ev) => { e.no_resolved = !ev.target.checked; } });
  const sec = select([['auto', 'Auto (STARTTLS if offered, TLS on 465)'], ['starttls', 'STARTTLS (587)'], ['tls', 'TLS / SSL (465)'], ['none', 'None (unencrypted)']], e.security || 'auto', { onchange: (ev) => { e.security = ev.target.value; } });
  const auth = select([['auto', 'Auto'], ['plain', 'PLAIN'], ['login', 'LOGIN (Microsoft 365)'], ['none', 'No authentication']], e.auth || 'auto', { onchange: (ev) => { e.auth = ev.target.value; } });
  const hint = h('div', { class: 'small muted' });
  const preset = select(Object.entries(PRESETS).map(([k, v]) => [k, v[0]]), '', {
    onchange: (ev) => {
      const [, host, port, s2, a2, note] = PRESETS[ev.target.value];
      if (host) { e.host = f.host.value = host; }
      if (port) { e.port = port; f.port.value = port; }
      e.security = sec.value = s2; e.auth = auth.value = a2;
      hint.textContent = note;
    },
  });
  const testTo = h('input', { placeholder: 'test recipient', value: state.me.email || '' });
  const save = () => put('/api/settings/notifications', n);
  mount(el, h('div', { class: 'grid g2' },
    h('div', { class: 'card' }, h('h2', 'Email (SMTP)'), en.el,
      field('Provider', preset, hint),
      h('div', { class: 'grid', style: { gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: '0 14px' } },
        field('SMTP host', inp('host', { placeholder: 'smtp.example.com' })), field('Port', inp('port', { type: 'number', placeholder: '587' })),
        field('Security', sec, insec.el), field('Authentication', auth),
        field('Username', inp('username', { autocomplete: 'off' })), field('Password', inp('password', { type: 'password', autocomplete: 'new-password' })),
        field('From address', inp('from', { placeholder: 'rmm@example.com' })), field('From name', inp('from_name', { placeholder: 'PoskillRMM' }))),
      field('Always email (comma separated)', inp('to', { placeholder: 'ops@example.com, oncall@example.com' }), 'Gets every alert at or above the minimum severity below. Users can also subscribe in their Profile, and each alert rule can add its own recipients.'),
      h('div', { class: 'grid', style: { gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: '0 14px' } }, field('Don\'t repeat the same alert within (minutes)', inp('cooldown_minutes', { type: 'number', placeholder: '15' })), h('div', { style: { paddingTop: '22px' } }, nores.el)),
      h('div', { class: 'row' }, testTo, h('button', {
        class: 'btn', onclick: async (ev) => {
          ev.target.disabled = true;
          try { await save(); const r = await post('/api/settings/notifications/test-email', { to: testTo.value }); toast('Test email sent to ' + r.to.join(', '), 'ok'); }
          catch (er) { modal({ title: 'Test email failed', body: h('pre', er.message), actions: [{ label: 'Close' }] }); }
          ev.target.disabled = false;
        },
      }, 'Save & send test email'))),
    h('div', { class: 'card' }, h('h2', 'Webhooks'), whList)),
  h('div', { class: 'card' }, field('Minimum severity (webhooks and the "Always email" list)', select([['info', 'Info'], ['warning', 'Warning'], ['critical', 'Critical']], n.min_severity || 'info', { onchange: (ev) => { n.min_severity = ev.target.value; } })),
    h('div', { class: 'row' }, h('button', { class: 'btn primary', onclick: async () => { try { await save(); toast('Saved', 'ok'); } catch (er) { toastErr(er); } } }, 'Save'),
      h('button', { class: 'btn', onclick: async () => { try { await save(); await post('/api/settings/notifications/test'); toast('Webhook test sent', 'ok'); } catch (er) { toastErr(er); } } }, 'Save & test webhooks'))));
}

// ---------- server settings ----------
async function settings(el) {
  const [g, r] = await Promise.all([get('/api/settings/general'), get('/api/settings/retention')]);
  const site = h('input', { value: g.site_name || 'PoskillRMM' });
  const sess = h('input', { type: 'number', value: g.session_hours || 12 });
  const local = checkbox('Allow local username/password login (superadmins can always use it)', g.local_login !== false);
  const r2fa = checkbox('Require 2FA for all local users', !!g.require_2fa);
  const num = (k) => h('input', { type: 'number', value: r[k] ?? 0 });
  const ret = { metrics_days: num('metrics_days'), jobs_days: num('jobs_days'), audit_days: num('audit_days'), alerts_days: num('alerts_days'), speedtest_days: num('speedtest_days') };
  mount(el, h('div', { class: 'grid g2' },
    h('div', { class: 'card' }, h('h2', 'General'), field('Site name', site), field('Session lifetime (hours)', sess), local.el, r2fa.el,
      h('button', { class: 'btn primary', onclick: async () => { await put('/api/settings/general', { site_name: site.value, session_hours: Number(sess.value), local_login: local.input.checked, require_2fa: r2fa.input.checked }); toast('Saved', 'ok'); } }, 'Save')),
    h('div', { class: 'card' }, h('h2', 'Data retention (days, 0 = keep forever)'), h('div', { class: 'grid g2' }, field('Metrics', ret.metrics_days), field('Job history', ret.jobs_days), field('Audit log', ret.audit_days), field('Resolved alerts', ret.alerts_days), field('Speed tests', ret.speedtest_days)),
      h('button', { class: 'btn primary', onclick: async () => { const b = {}; Object.entries(ret).forEach(([k, v]) => { b[k] = Number(v.value); }); await put('/api/settings/retention', b); toast('Saved', 'ok'); } }, 'Save')),
    h('div', { class: 'card' }, h('h2', 'Server'), h('dl', { class: 'kv' }, h('dt', 'Version'), h('dd', state.meta.version), h('dt', 'This session'), h('dd', h('code', location.origin)), h('dt', 'Known addresses'), h('dd', (state.meta.all_urls || [state.meta.public_url]).map((u) => [h('code', u), ' '])), h('dt', 'TLS mode'), h('dd', state.meta.tls_mode),
      state.meta.cert_pin ? [h('dt', 'Certificate SHA-256'), h('dd', h('code', { class: 'small' }, state.meta.cert_pin))] : null),
      h('p', { class: 'small muted' }, 'TLS, listen address and public URL are set with environment variables (see README).'))));
}

// ---------- audit ----------
async function audit(el) {
  const user = h('input', { placeholder: 'user' });
  const action = h('input', { placeholder: 'action (e.g. terminal, login, rpc)' });
  const target = h('input', { placeholder: 'target / device id' });
  const out = h('div');
  const load = async () => {
    const q = new URLSearchParams({ user: user.value, action: action.value, target: target.value, limit: 1000 });
    const rows = await get('/api/audit?' + q);
    mount(out, table({
      rows, tall: true, columns: [
        { key: 'ts', label: 'Time', render: (a) => h('span', { class: 'nowrap small' }, fmtTime(a.ts)) },
        { key: 'username', label: 'User' }, { key: 'action', label: 'Action', render: (a) => h('code', a.action) },
        { key: 'target', label: 'Target', render: (a) => h('span', { class: 'small mono' }, a.target) },
        { key: 'details', label: 'Details', render: (a) => h('span', { class: 'small muted', title: a.details }, (a.details || '').slice(0, 120)) },
        { key: 'ip', label: 'IP', render: (a) => h('span', { class: 'small' }, a.ip) },
      ],
    }).el);
  };
  [user, action, target].forEach((i) => i.addEventListener('keydown', (e) => { if (e.key === 'Enter') load(); }));
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row', style: { marginBottom: '10px' } }, user, action, target, h('button', { class: 'btn', onclick: load }, 'Search')), out));
  load();
}
