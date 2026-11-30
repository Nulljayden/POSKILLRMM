import {
  state, get, post, del, h, mount, toast, field, select, checkbox, modal, confirmDlg, fmtAgo, fmtTime, badge, table, copyBtn,
  loadGroups, groupName, tabs, download,
} from './core.js';

export async function deployPage(c) {
  await loadGroups();
  const [info, toks] = await Promise.all([get('/api/agent/builder'), get('/api/enroll-tokens')]);
  const reload = () => deployPage(c);
  c.setActions(h('button', { class: 'btn primary', onclick: () => createToken(info, reload) }, '+ New enrollment token'));
  mount(c.content,
    h('div', { class: 'card' }, h('h2', 'How agents connect'),
      h('p', 'Agents only make ', h('b', 'outbound HTTPS'), ' connections to ', h('code', info.public_url), ' — no port forwarding on the managed network. They prefer a persistent WebSocket (fastest) and automatically fall back to HTTPS long-polling when a proxy or firewall blocks WebSockets. Agents run as root / SYSTEM as a system service.'),
      h('dl', { class: 'kv' },
        h('dt', 'Server URL'), h('dd', h('code', info.public_url), info.public_url.includes('localhost') || info.public_url.match(/\/\/(10|192\.168|172\.)/) ? [' ', badge('set RMM_PUBLIC_URL to an address agents can reach', 'warn')] : null),
        h('dt', 'TLS'), h('dd', info.tls_mode, info.tls_mode === 'selfsigned' ? [' — agents pin certificate ', h('code', { class: 'small' }, info.cert_pin)] : null),
        h('dt', 'Agent builder'), h('dd', info.toolchain ? badge('custom builds per feature set', 'ok') : badge('prebuilt agents (features restricted by policy and local hard-disable)', 'warn')))),
    h('div', { class: 'card' }, h('h2', 'Enrollment tokens'),
      h('p', { class: 'muted small' }, 'A token decides which features are compiled into the agent, which groups new devices join, and how long it may be used.'),
      table({
        rows: toks, emptyText: 'Create a token to start deploying agents',
        columns: [
          { key: 'name', label: 'Name', render: (t) => h('b', t.name) },
          { key: 'features', label: 'Features', render: (t) => h('span', { class: 'row', style: { gap: '3px' } }, t.features.length === state.meta.features.length ? badge('all features', 'accent') : t.features.map((f) => badge(f))) },
          { key: 'groups', label: 'Groups', render: (t) => (t.groups || []).map(groupName).join(', ') || '–' },
          { key: 'uses', label: 'Used', render: (t) => `${t.uses}${t.max_uses ? ' / ' + t.max_uses : ''}` },
          { key: 'expires_at', label: 'Expires', render: (t) => t.expires_at ? fmtTime(t.expires_at) : 'never' },
          { key: 'status', label: 'Status', render: (t) => t.revoked ? badge('revoked') : (t.expires_at && t.expires_at < Date.now() / 1000) || (t.max_uses && t.uses >= t.max_uses) ? badge('used up / expired', 'warn') : badge('active', 'ok') },
          {
            key: 'x', label: '', sort: false, render: (t) => t.revoked ? '' : h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
              h('button', { class: 'btn sm primary', onclick: () => showInstall(t, info) }, 'Install…'),
              h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Revoke "${t.name}"? Installed agents keep working.`, { danger: true, okLabel: 'Revoke' })) { await del('/api/enroll-tokens/' + t.id); reload(); } } }, 'Revoke')),
          },
        ],
      }).el));
}

function createToken(info, done) {
  const name = h('input', { placeholder: 'e.g. "Linux servers – datacenter A"' });
  const feats = state.meta.features.map((f) => ({ f, cb: checkbox(h('span', h('b', f.key), ' ', h('span', { class: 'muted small' }, f.desc)), true, { disabled: f.key === 'metrics' }) }));
  const custom = state.groups.filter((g) => !g.auto_kind);
  const groups = custom.map((g) => ({ g, cb: checkbox(g.name, false) }));
  const transport = select([['auto', 'Auto — WebSocket, fall back to HTTPS (recommended)'], ['wss', 'WebSocket only'], ['https', 'HTTPS long-polling only (strict proxies)']], 'auto');
  const days = h('input', { type: 'number', value: 30 });
  const uses = h('input', { type: 'number', value: 0 });
  const presets = {
    full: () => feats.forEach((x) => { x.cb.input.checked = true; }),
    monitor: () => feats.forEach((x) => { x.cb.input.checked = ['metrics', 'speedtest', 'update'].includes(x.f.key); }),
    helpdesk: () => feats.forEach((x) => { x.cb.input.checked = ['metrics', 'backstage', 'files', 'software', 'scripts', 'speedtest', 'update', 'tunnel'].includes(x.f.key); }),
    hypervisor: () => feats.forEach((x) => { x.cb.input.checked = ['metrics', 'terminal', 'files', 'software', 'scripts', 'backstage', 'virt', 'ipmi', 'update', 'tunnel', 'speedtest'].includes(x.f.key); }),
  };
  modal({
    title: 'New enrollment token', size: 'wide',
    body: h('div', field('Name', name),
      h('h3', 'Agent feature set'),
      h('div', { class: 'row', style: { marginBottom: '6px' } }, h('span', { class: 'small muted' }, 'Presets:'), Object.keys(presets).map((k) => h('button', { class: 'btn sm', onclick: presets[k] }, k))),
      h('div', { class: 'stack', style: { marginBottom: '12px' } }, feats.map((x) => x.cb.el)),
      h('p', { class: 'small muted' }, info.toolchain ? 'Unselected features are compiled out of the binary entirely.' : 'Unselected features are hard-disabled on the device at install time.'),
      custom.length ? field('Add new devices to groups', h('div', { class: 'row', style: { gap: '4px 16px' } }, groups.map((x) => x.cb.el)), 'Devices also join the automatic Host / VM / Container group for their type.') : null,
      h('div', { class: 'grid g3' }, field('Transport', transport), field('Valid for (days, 0 = forever)', days), field('Max devices (0 = unlimited)', uses))),
    actions: [{ label: 'Cancel' }, {
      label: 'Create', class: 'primary', onClick: async () => {
        await post('/api/enroll-tokens', { name: name.value, features: feats.filter((x) => x.cb.input.checked).map((x) => x.f.key), groups: groups.filter((x) => x.cb.input.checked).map((x) => x.g.id), transport: transport.value, days: Number(days.value), max_uses: Number(uses.value) });
        toast('Token created', 'ok'); done();
      },
    }],
  });
}

function showInstall(t, info) {
  const bases = [info.public_url, ...(info.local_urls || [])];
  let url = bases.includes(location.origin) ? location.origin : info.public_url;
  const fb = (info.local_urls || []).join(',');
  let ss, linux, win;
  const calc = () => {
    ss = info.tls_mode === 'selfsigned' || url !== info.public_url;
    linux = `curl -fsSL${ss ? 'k' : ''} ${url}/install/${t.token}/install.sh | sudo sh`;
    win = ss
      ? `[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; [Net.ServicePointManager]::SecurityProtocol='Tls12'; iex (New-Object Net.WebClient).DownloadString('${url}/install/${t.token}/install.ps1')`
      : `[Net.ServicePointManager]::SecurityProtocol='Tls12'; irm ${url}/install/${t.token}/install.ps1 | iex`;
  };
  calc();
  const cmd = (c) => h('div', { class: 'cmd' }, h('pre', c), copyBtn(c));
  const body = h('div');
  const views = {
    linux: () => mount(body, h('p', 'Run as root on Linux (any distro), macOS, FreeBSD / TrueNAS CORE, or inside a container / LXC:'), cmd(linux),
      h('p', { class: 'small muted' }, 'Installs /usr/local/bin/poskill-agent as a systemd / OpenRC / launchd service running as root. Installs ipmitool when the IPMI feature is selected.'),
      h('h3', 'TrueNAS SCALE / immutable systems'), h('p', { class: 'small muted' }, 'Run the command from the TrueNAS shell, or add it as a Post-Init script so it survives upgrades. On Proxmox VE install it on the node to see all VMs and LXC containers.'),
      ss ? h('p', { class: 'small' }, badge('self-signed', 'warn'), ' The download uses curl -k; the agent then pins certificate ', h('code', info.cert_pin.slice(0, 16) + '…'), ' for all traffic. Use RMM_TLS_MODE=acme for a trusted certificate.') : null),
    windows: () => mount(body, h('p', 'Run in an elevated PowerShell (Windows 10 / Server 2016+):'), cmd(win),
      h('p', { class: 'small muted' }, 'Installs "PoskillRMM Agent" as a Windows service running as LocalSystem with automatic restart. Works on Windows ARM64 too.'),
      h('h3', 'Mass deployment (GPO / Intune / RMM)'), h('p', { class: 'small muted' }, 'Download the .exe below and run silently:'),
      cmd(`poskill-agent-windows-amd64.exe install --server ${info.public_url}${fb ? ' --fallback ' + fb : ''} --token ${t.token}${info.cert_pin ? ' --pin ' + info.cert_pin : ''}`)),
    download: () => mount(body, h('p', 'Direct downloads with this token\'s feature set. The server address, token' + (ss ? ' and certificate pin' : '') + ' are embedded — just run ', h('code', 'poskill-agent install'), ' as root / Administrator.'),
      h('div', { class: 'grid g3' }, info.targets.map((tg) => h('button', {
        class: 'btn', style: { justifyContent: 'space-between' }, onclick: () => { toast(info.toolchain ? 'Building agent… (first build of a variant can take ~30 s)' : 'Downloading…'); download(`/api/agent/build?os=${tg.OS}&arch=${tg.Arch}&token=${encodeURIComponent(t.token)}`); },
      }, h('span', tg.Label), h('span', { class: 'muted small' }, `${tg.OS}/${tg.Arch}`))))),
  };
  let cur = 'linux';
  const addr = bases.length > 1 ? h('div', { class: 'row', style: { marginBottom: '10px' } }, h('span', 'Install from'),
    select(bases.map((b) => [b, b === info.public_url ? `${b} (public)` : `${b} (LAN)`]), url, { onchange: (e) => { url = e.target.value; calc(); views[cur](); } }),
    h('span', { class: 'small muted' }, 'Agents always get every address and fail over automatically.')) : null;
  modal({
    title: `Install agent — ${t.name}`, size: 'wide', body: h('div', addr, tabs([{ key: 'linux', label: 'Linux / macOS / BSD' }, { key: 'windows', label: 'Windows' }, { key: 'download', label: 'Downloads' }], 'linux', (k) => { cur = k; views[k](); }), body),
    actions: [{ label: 'Close' }],
  });
  views.linux();
}
