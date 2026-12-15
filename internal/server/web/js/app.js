import {
  state, get, post, h, mount, can, canGlobal, connectEvents, disconnectEvents, bus, on, toast, toastErr,
  field, select, checkbox, fmtAgo, fmtPct, statusDot, kindTag, badge, table, spinner, errorBox, loadGroups, loadDevices, modal, copyBtn, fmtTime, del,
} from './core.js';
import { devicesPage, groupsPage } from './devices.js';
import { devicePage } from './device.js';
import { automationPage } from './automation.js';
import { alertsPage } from './alerts.js';
import { deployPage } from './deploy.js';
import { adminPage } from './admin.js';
import { webPagesPage } from './webpages.js';

const root = document.getElementById('root');

// theme
const savedTheme = (() => { try { return localStorage.getItem('theme'); } catch { return null; } })();
if (savedTheme) document.documentElement.dataset.theme = savedTheme;
function toggleTheme() {
  const cur = document.documentElement.dataset.theme || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  const next = cur === 'dark' ? 'light' : 'dark';
  document.documentElement.dataset.theme = next;
  try { localStorage.setItem('theme', next); } catch {}
}

async function loadMe() {
  try {
    state.me = await get('/api/me', { noRedirect: true });
    state.meta = await get('/api/meta');
    return true;
  } catch { state.me = null; return false; }
}

// ---------- login ----------
async function loginPage(params) {
  disconnectEvents();
  let prov = { sso: [], local: true };
  try { prov = await get('/api/auth/providers'); } catch {}
  const err = h('div', { class: 'badge crit hidden', style: { marginBottom: '12px', whiteSpace: 'normal' } });
  const showErr = (m) => { err.textContent = m; err.classList.remove('hidden'); };
  if (params.get('error')) showErr(params.get('error'));
  const user = h('input', { autocomplete: 'username', placeholder: 'Username' });
  const pass = h('input', { type: 'password', autocomplete: 'current-password', placeholder: 'Password' });
  const code = h('input', { inputmode: 'numeric', autocomplete: 'one-time-code', placeholder: '123456', maxlength: 6 });
  const card = h('div', { class: 'card' });
  const step1 = () => mount(card,
    h('div', { class: 'brand' }, h('span', { class: 'logo' }, 'P'), prov.site_name || 'PoskillRMM'),
    err,
    prov.local !== false || !prov.sso.length ? h('form', {
      onsubmit: async (e) => {
        e.preventDefault();
        try {
          const r = await post('/api/auth/login', { username: user.value, password: pass.value });
          if (r.need_2fa) step2(); else go();
        } catch (e) { showErr(e.message); }
      },
    }, field('Username', user), field('Password', pass), h('button', { class: 'btn primary', style: { width: '100%', justifyContent: 'center' } }, 'Sign in')) : null,
    prov.sso.length ? [h('div', { class: 'divider' }, 'or'), prov.sso.map((p) => h('a', { class: 'btn', style: { width: '100%', justifyContent: 'center', marginBottom: '8px' }, href: `/api/auth/sso/${p.id}/start` }, 'Sign in with ' + p.name))] : null);
  const step2 = () => mount(card,
    h('div', { class: 'brand' }, h('span', { class: 'logo' }, 'P'), 'Two-factor authentication'), err,
    h('form', {
      onsubmit: async (e) => {
        e.preventDefault();
        try { await post('/api/auth/2fa', { code: code.value }); go(); } catch (e) { showErr(e.message); }
      },
    }, field('Authenticator code', code), h('button', { class: 'btn primary', style: { width: '100%', justifyContent: 'center' } }, 'Verify')));
  const go = async () => { await loadMe(); location.hash = '#/'; route(); };
  step1();
  mount(root, h('div', { class: 'login' }, card));
}

// ---------- layout ----------
let shell = null;
function nav() {
  const items = [
    ['', '⌂', 'Dashboard', true],
    ['devices', '▤', 'Devices', can('devices.view')],
    ['groups', '◫', 'Groups & Policies', can('devices.view')],
    ['web', '🌐', 'Web pages', can('tunnel.use')],
    ['alerts', '⚠', 'Alerts', can('alerts.view')],
    ['automation', '⚙', 'Automation', can('scripts.view') || can('jobs.view') || can('automation.view')],
    ['deploy', '⇩', 'Deploy Agents', canGlobal('agent.deploy')],
    ['admin', '⛭', 'Administration', canGlobal('users.view') || canGlobal('settings.manage') || canGlobal('sso.manage') || canGlobal('audit.view') || canGlobal('roles.manage')],
  ];
  return items.filter((i) => i[3]);
}

function buildShell() {
  const navEl = h('nav', { class: 'nav' });
  const connDot = statusDot(false, 'live updates');
  const sidebar = h('aside', { class: 'sidebar' },
    h('div', { class: 'brand' }, h('span', { class: 'logo' }, 'P'), state.me.site_name || 'PoskillRMM'),
    navEl,
    h('div', { class: 'sidefoot' }, connDot, h('span', 'Live'), h('span', { style: { flex: 1 } }), h('span', { title: 'server build ' + (state.me.build || '') }, 'v' + (state.me.version || '') + ' · ' + (state.me.build || ''))));
  const title = h('h1');
  const actions = h('div', { class: 'row' });
  const userBtn = h('a', { href: '#/profile', class: 'btn ghost' }, '👤 ', state.me.display_name || state.me.username);
  const topbar = h('div', { class: 'topbar' },
    h('button', { class: 'btn menu-btn', onclick: () => sidebar.classList.toggle('open') }, '☰'),
    title, h('div', { class: 'grow' }), actions,
    h('button', { class: 'btn ghost', title: 'Toggle theme', onclick: toggleTheme }, '◐'),
    userBtn,
    h('button', { class: 'btn ghost', onclick: logout }, 'Sign out'));
  const content = h('div', { class: 'content' });
  const main = h('main', { class: 'main' }, topbar, content);
  mount(root, h('div', { id: 'app' }, sidebar, main));
  bus.addEventListener('conn', (e) => connDot.classList.toggle('on', e.detail));
  shell = { navEl, title, actions, content, sidebar };
}

async function logout() {
  try { await post('/api/auth/logout'); } catch {}
  state.me = null; shell = null;
  disconnectEvents();
  location.hash = '#/login';
}

function setNav(active) {
  mount(shell.navEl, nav().map(([k, ico, label]) => h('a', {
    href: '#/' + k, class: active === k ? 'active' : '', onclick: () => shell.sidebar.classList.remove('open'),
  }, h('span', { class: 'ico' }, ico), label)));
}

// page context handed to pages
function ctx(titleText) {
  shell.title.textContent = titleText;
  document.title = titleText + ' · ' + (state.me.site_name || 'PoskillRMM');
  mount(shell.actions);
  mount(shell.content, spinner());
  return {
    content: shell.content,
    setTitle: (t) => { shell.title.replaceChildren(t); document.title = (typeof t === 'string' ? t : t.textContent) + ' · PoskillRMM'; },
    setActions: (...a) => mount(shell.actions, ...a),
  };
}

// ---------- router ----------
let routing = false, again = false;
async function route() {
  if (routing) { again = true; return; }
  routing = true;
  try {
    const raw = location.hash.replace(/^#\/?/, '');
    const [path, qs] = raw.split('?');
    const params = new URLSearchParams(qs || '');
    const parts = path.split('/').filter(Boolean);
    if (parts[0] === 'login') { shell = null; await loginPage(params); return; }
    if (!state.me && !(await loadMe())) { location.hash = '#/login'; shell = null; await loginPage(params); return; }
    if (!shell) { buildShell(); connectEvents(); await Promise.all([loadGroups(), loadDevices()]); }
    if (state.me.must_setup_2fa && parts[0] !== 'profile') { location.hash = '#/profile'; return; }
    const section = parts[0] || '';
    setNav(section === 'devices' && parts[1] ? 'devices' : section);
    try {
      switch (section) {
        case '': await dashboardPage(ctx('Dashboard')); break;
        case 'devices':
          if (parts[1]) await devicePage(ctx('Device'), parts[1], parts[2] || 'overview', params);
          else await devicesPage(ctx('Devices'), params);
          break;
        case 'groups': await groupsPage(ctx('Groups & Policies')); break;
        case 'web': await webPagesPage(ctx('Web pages')); break;
        case 'alerts': await alertsPage(ctx('Alerts'), parts[1] || 'active'); break;
        case 'automation': await automationPage(ctx('Automation'), parts[1] || 'scripts', parts[2]); break;
        case 'deploy': await deployPage(ctx('Deploy Agents')); break;
        case 'admin': await adminPage(ctx('Administration'), parts[1] || 'users'); break;
        case 'profile': await profilePage(ctx('Profile')); break;
        default: mount(shell.content, h('div', { class: 'empty' }, 'Page not found'));
      }
    } catch (e) { mount(shell.content, errorBox(e)); }
  } finally {
    routing = false;
    if (again) { again = false; route(); }
  }
}
window.addEventListener('hashchange', route);
route();

// ---------- dashboard ----------
async function dashboardPage(c) {
  const load = async () => {
    const d = await get('/api/dashboard');
    const kinds = [['host', 'Hosts'], ['vm', 'Virtual machines'], ['container', 'Containers'], ['bmc', 'BMCs']];
    mount(c.content,
      h('div', { class: 'grid g4' },
        h('div', { class: 'card stat' }, h('div', { class: 'l' }, 'Devices online'), h('div', { class: 'v' }, `${d.online} / ${d.total}`)),
        kinds.map(([k, l]) => h('a', { class: 'card stat', href: '#/devices?kind=' + k, style: { color: 'inherit', textDecoration: 'none' } },
          h('div', { class: 'l' }, l), h('div', { class: 'v' }, `${d.by_kind[k]?.online || 0} / ${d.by_kind[k]?.total || 0}`))),
        h('a', { class: 'card stat', href: '#/alerts', style: { color: 'inherit', textDecoration: 'none' } }, h('div', { class: 'l' }, 'Open alerts'),
          h('div', { class: 'v' }, String((d.alerts.critical || 0) + (d.alerts.warning || 0) + (d.alerts.info || 0))),
          h('div', { class: 'row small' }, badge(`${d.alerts.critical || 0} critical`, 'crit'), badge(`${d.alerts.warning || 0} warning`, 'warn')))),
      h('div', { class: 'grid g2', style: { marginTop: '16px' } },
        h('div', { class: 'card' }, h('h2', 'Recent alerts'), table({
          rows: d.recent_alerts || [], emptyText: 'No open alerts 🎉', onRow: (r) => { location.hash = '#/devices/' + r.device_id; },
          columns: [
            { key: 'severity', label: 'Severity', render: (r) => badge(r.severity, r.severity) },
            { key: 'device_name', label: 'Device' },
            { key: 'message', label: 'Message' },
            { key: 'opened_at', label: 'Opened', render: (r) => fmtAgo(r.opened_at) },
          ],
        }).el),
        h('div', { class: 'card' }, h('h2', 'Busiest devices'), table({
          rows: d.top_cpu || [], emptyText: 'No online devices', onRow: (r) => { location.hash = '#/devices/' + r.id; },
          columns: [
            { key: 'name', label: 'Device' },
            { key: 'cpu', label: 'CPU', render: (r) => fmtPct(r.cpu) },
            { key: 'mem', label: 'RAM', render: (r) => fmtPct(r.mem) },
            { key: 'disk', label: 'Disk', render: (r) => fmtPct(r.disk) },
          ],
        }).el)));
  };
  await load();
  let t = null;
  const refresh = () => { clearTimeout(t); t = setTimeout(() => load().catch(() => {}), 1500); };
  on(c.content.firstChild, 'device.online', refresh);
  on(c.content.firstChild, 'device.offline', refresh);
  on(c.content.firstChild, 'alert.open', refresh);
  on(c.content.firstChild, 'alert.resolved', refresh);
}

// ---------- profile ----------
async function profilePage(c) {
  const me = await get('/api/me');
  state.me = { ...state.me, ...me };
  const cur = h('input', { type: 'password', autocomplete: 'current-password' });
  const nw = h('input', { type: 'password', autocomplete: 'new-password' });
  const nw2 = h('input', { type: 'password', autocomplete: 'new-password' });
  const pw = h('div', { class: 'card' }, h('h2', 'Password'),
    me.auth_source !== 'local' ? h('p', { class: 'muted' }, 'Your account signs in through single sign-on; manage your password with your identity provider.') : [
      field('Current password', cur), field('New password (min. 10 characters)', nw), field('Repeat new password', nw2),
      h('button', {
        class: 'btn primary', onclick: async () => {
          if (nw.value !== nw2.value) return toast('Passwords do not match', 'error');
          try { await post('/api/me/password', { current: cur.value, new: nw.value }); toast('Password changed', 'ok'); cur.value = nw.value = nw2.value = ''; } catch (e) { toastErr(e); }
        },
      }, 'Change password')]);

  const tfa = h('div', { class: 'card' });
  const drawTfa = () => {
    if (me.totp_enabled) {
      const code = h('input', { placeholder: 'Current code', maxlength: 6 });
      mount(tfa, h('h2', 'Two-factor authentication'), h('p', badge('Enabled', 'ok')),
        h('div', { class: 'row' }, code, h('button', {
          class: 'btn danger', onclick: async () => { try { await post('/api/me/2fa/disable', { code: code.value }); me.totp_enabled = false; drawTfa(); toast('2FA disabled'); } catch (e) { toastErr(e); } },
        }, 'Disable 2FA')));
      return;
    }
    mount(tfa, h('h2', 'Two-factor authentication'),
      me.must_setup_2fa ? h('p', badge('Required by your administrator', 'warn')) : null,
      h('p', { class: 'muted' }, 'Protect your account with an authenticator app (Microsoft/Google Authenticator, 1Password, Bitwarden, Aegis…).'),
      h('button', {
        class: 'btn primary', onclick: async () => {
          const s = await post('/api/me/2fa/setup');
          const qr = qrcode(0, 'M'); qr.addData(s.uri); qr.make();
          const img = h('img', { src: qr.createDataURL(5, 8), alt: 'QR code', style: { background: '#fff', borderRadius: '8px' } });
          const code = h('input', { placeholder: '123456', maxlength: 6, inputmode: 'numeric' });
          mount(tfa, h('h2', 'Set up two-factor authentication'),
            h('div', { class: 'row', style: { alignItems: 'flex-start' } }, img, h('div', { class: 'stack' },
              h('div', 'Scan the QR code, or enter this secret manually:'), h('code', s.secret),
              field('Code from the app', code),
              h('button', {
                class: 'btn primary', onclick: async () => {
                  try { await post('/api/me/2fa/enable', { secret: s.secret, code: code.value }); me.totp_enabled = true; state.me.must_setup_2fa = false; toast('2FA enabled', 'ok'); drawTfa(); } catch (e) { toastErr(e); }
                },
              }, 'Verify and enable'))));
        },
      }, 'Set up 2FA'));
  };
  drawTfa();

  const tokCard = h('div', { class: 'card' });
  const drawTokens = async () => {
    const toks = await get('/api/me/tokens');
    const name = h('input', { placeholder: 'Token name, e.g. "tunnel laptop"' });
    const days = h('input', { type: 'number', placeholder: 'Days (0 = never)', style: { width: '150px' } });
    mount(tokCard, h('h2', 'Personal API tokens'),
      h('p', { class: 'muted small' }, 'Use with the REST API (Authorization: Bearer …) or the agent\'s tunnel client to reach RDP/SSH/SMB with native apps. Tokens carry your permissions.'),
      table({
        rows: toks, emptyText: 'No tokens',
        columns: [
          { key: 'name', label: 'Name' },
          { key: 'created_at', label: 'Created', render: (r) => fmtTime(r.created_at) },
          { key: 'last_used', label: 'Last used', render: (r) => fmtAgo(r.last_used) },
          { key: 'expires_at', label: 'Expires', render: (r) => r.expires_at ? fmtTime(r.expires_at) : 'never' },
          { key: 'x', label: '', sort: false, render: (r) => h('button', { class: 'btn sm danger', onclick: async () => { await del('/api/me/tokens/' + r.id); drawTokens(); } }, 'Revoke') },
        ],
      }).el,
      h('div', { class: 'row', style: { marginTop: '12px' } }, name, days, h('button', {
        class: 'btn primary', onclick: async () => {
          try {
            const r = await post('/api/me/tokens', { name: name.value, days: Number(days.value) || 0 });
            modal({ title: 'New API token', body: h('div', { class: 'stack' }, h('p', 'Copy it now — it will not be shown again.'), h('div', { class: 'cmd' }, h('pre', r.token), copyBtn(r.token))), actions: [{ label: 'Done', class: 'primary' }] });
            drawTokens();
          } catch (e) { toastErr(e); }
        },
      }, 'Create token')));
  };
  await drawTokens();

  // email alerts subscription
  const mailCard = h('div', { class: 'card' });
  {
    const em = h('input', { value: me.email || '', type: 'email', placeholder: 'you@example.com', disabled: me.auth_source !== 'local' });
    const on = checkbox('Email me alerts for devices I can see', me.alert_email);
    const sev = select([['info', 'Everything (info and up)'], ['warning', 'Warnings and critical'], ['critical', 'Critical only']], me.alert_min_severity || 'warning');
    mount(mailCard, h('h2', 'Email alerts'),
      field('Email address', em, me.auth_source !== 'local' ? 'Comes from your single sign-on account.' : null), on.el, field('Minimum severity', sev),
      h('div', { class: 'row' },
        h('button', { class: 'btn primary', onclick: async () => { try { await post('/api/me/alert-email', { enabled: on.input.checked, min_severity: sev.value, email: em.value }); state.me.email = em.value; toast('Saved', 'ok'); } catch (e) { toastErr(e); } } }, 'Save'),
        h('button', { class: 'btn', onclick: async () => { try { await post('/api/me/alert-email', { enabled: on.input.checked, min_severity: sev.value, email: em.value }); await post('/api/settings/notifications/test-email', {}); toast('Test email sent', 'ok'); } catch (e) { toastErr(e); } } }, 'Send me a test')),
      h('p', { class: 'small muted' }, 'Alert rules can also email you through a user group, even with this switched off.'));
  }
  const sess = await get('/api/me/sessions');
  mount(c.content, h('div', { class: 'grid g2' },
    h('div', h('div', { class: 'card' }, h('h2', 'Account'), h('dl', { class: 'kv' },
      h('dt', 'Username'), h('dd', me.username), h('dt', 'Name'), h('dd', me.display_name || '–'), h('dt', 'Email'), h('dd', me.email || '–'),
      h('dt', 'Sign-in'), h('dd', me.auth_source), h('dt', 'Superadmin'), h('dd', me.superadmin ? 'yes' : 'no'))), pw),
    h('div', tfa, mailCard, tokCard, h('div', { class: 'card' }, h('h2', 'Active sessions'), table({
      rows: sess, columns: [
        { key: 'ip', label: 'IP' }, { key: 'user_agent', label: 'Browser', render: (r) => h('span', { class: 'small' }, (r.user_agent || '').slice(0, 70)) },
        { key: 'created_at', label: 'Signed in', render: (r) => fmtAgo(r.created_at) },
      ],
    }).el))));
}

export { route };
