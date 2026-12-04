import {
  state, get, post, patch, del, rpc, rpcAsync, runTask, h, mount, can, canGlobal, on, toast, toastErr, field, select, checkbox, modal, confirmDlg,
  fmtAgo, fmtPct, fmtBytes, fmtRate, fmtTime, fmtDur, statusDot, kindTag, badge, table, spinner, errorBox, empty, meter,
  agentOutdated, clipPref, clipWrite, clipRead, pasteDialog, lineChart, tabs, segmented, wsURL, copyBtn, download, loadDevices, loadGroups, osName,
} from './core.js';
import { addBMCDialog } from './devices.js';
import { deviceWebTab } from './webpages.js';

export async function devicePage(c, id, tab, params) {
  const info = await get('/api/devices/' + id);
  const d = info.device;
  const perms = info.perms;
  const inv = d.inventory || {};
  const has = (feat) => d.kind !== 'bmc' && (d.features || []).includes(feat) && info.policy.features?.[feat] !== false && !(d.local_disabled || []).includes(feat);
  const P = (p) => !!perms[p];
  if (!state.devices.length) await loadDevices();
  const parent = state.devices.find((x) => x.id === d.parent_id);
  const ipmiTarget = d.kind === 'bmc' ? d.id : (parent?.kind === 'bmc' ? parent.id : (inv.has_local_ipmi && has('ipmi') ? d.id : null));

  const T = [
    ['overview', 'Overview', true],
    ['monitoring', 'Monitoring', d.kind !== 'bmc' && P('metrics.view')],
    ['terminal', 'Terminal', has('terminal') && P('terminal.use')],
    ['files', 'Files', has('files') && P('files.read')],
    ['software', 'Software', has('software') && P('software.view')],
    ['backstage', 'Backstage', has('backstage') && Object.keys(perms).some((p) => p.startsWith('backstage.'))],
    ['scripts', 'Scripts', has('scripts') && (P('scripts.run') || P('jobs.view'))],
    ['virt', 'VMs & Containers', has('virt') && P('virt.view') && (inv.guests?.length || d.kind === 'host')],
    ['ipmi', 'IPMI', !!ipmiTarget && P('ipmi.view')],
    ['remote', 'Remote access', has('tunnel') && P('tunnel.use')],
    ['web', 'Web pages', has('tunnel') && P('tunnel.use')],
    ['alerts', 'Alerts', P('alerts.view')],
    ['settings', 'Settings', P('devices.edit') || P('ipmi.manage') || P('agent.manage')],
  ].filter((t) => t[2]);
  if (!T.find((t) => t[0] === tab)) tab = 'overview';

  const online = d.online;
  c.setTitle(h('span', { class: 'row', style: { gap: '8px' } }, statusDot(online), d.name, kindTag(d.kind), h('span', { class: 'muted small', style: { fontWeight: 400 } }, osName(d))));
  c.setActions(
    P('devices.power') && online && d.kind !== 'bmc' ? [
      h('button', { class: 'btn', onclick: () => power('reboot') }, '↻ Reboot'),
      h('button', { class: 'btn', onclick: () => power('shutdown') }, '⏻ Shut down')] : null,
    P('devices.delete') ? h('button', {
      class: 'btn danger', onclick: async () => {
        const un = P('agent.manage') && online && d.kind !== 'bmc';
        const cb = checkbox('Also uninstall the agent from the device', un, { disabled: !un });
        modal({
          title: 'Remove device', body: h('div', h('p', `Remove "${d.name}" and its history?`), un ? cb.el : null),
          actions: [{ label: 'Cancel' }, { label: 'Remove', class: 'danger', onClick: async () => { await del(`/api/devices/${id}${cb.input.checked ? '?uninstall=1' : ''}`); await loadDevices(); location.hash = '#/devices'; } }],
        });
      },
    }, 'Remove') : null);
  async function power(action) {
    if (!await confirmDlg(`${action === 'reboot' ? 'Reboot' : 'Shut down'} ${d.name} now?`, { danger: true, okLabel: action === 'reboot' ? 'Reboot' : 'Shut down' })) return;
    try { await rpc(id, 'sys.power', { action }); toast(`${action} sent`, 'ok'); } catch (e) { toastErr(e); }
  }

  const body = h('div');
  const outdatedBar = agentOutdated(d) && online ? h('div', { class: 'card row between', style: { marginBottom: '12px', borderColor: 'var(--warn)' } },
    h('span', badge('Agent outdated', 'warn'), ` This device runs agent ${d.agent_version.split('+')[0]}, the server is ${state.meta.version}. Newer features (e.g. Quick install) need an update.`),
    P('agent.manage') ? h('button', {
      class: 'btn primary', onclick: async (e) => {
        e.target.disabled = true; e.target.replaceChildren(h('span', { class: 'spin' }), ' Updating…');
        try { await runTask(`/api/devices/${id}/agent/update`); toast('Update sent — the agent restarts and reconnects in a few seconds', 'ok'); }
        catch (err) { toastErr(err); e.target.disabled = false; e.target.textContent = 'Update agent now'; }
      },
    }, 'Update agent now') : null) : null;
  const tabBar = tabs(T.map(([k, l]) => ({ key: k, label: l })), tab, (k) => { history.replaceState(null, '', `#/devices/${id}/${k}`); show(k); });
  mount(c.content, outdatedBar, tabBar, body);
  const ctx = { id, d, info, perms, P, has, inv, parent, ipmiTarget, online };
  function show(k) {
    mount(body, spinner());
    const fn = { overview, monitoring, terminal, files, software, backstage, scripts, virt, ipmi, remote, web: deviceWebTab, alerts, settings }[k];
    Promise.resolve(fn(body, ctx, params)).catch((e) => mount(body, errorBox(e)));
  }
  show(tab);
  on(body, 'device.online', (e) => { if (e.device_id === id && !online) devicePage(c, id, tab, params); });
  on(body, 'device.offline', (e) => { if (e.device_id === id) { toast(`${d.name} went offline`, 'error'); } });
}

const offline = (ctx) => !ctx.online ? h('div', { class: 'card empty' }, 'Device is offline.') : null;

// ---------- overview ----------
async function overview(el, ctx) {
  const { d, inv, info, id } = ctx;
  const m = d.latest || {};
  const kv = (pairs) => h('dl', { class: 'kv' }, pairs.filter(([, v]) => v !== undefined && v !== null && v !== '').map(([k, v]) => [h('dt', k), h('dd', v)]));
  const devLink = (x) => x ? h('a', { href: '#/devices/' + x.id }, x.name) : null;
  const children = (info.children || []).map((cid) => state.devices.find((x) => x.id === cid)).filter(Boolean);
  const live = h('div');
  const drawLive = (m) => mount(live, d.kind === 'bmc' ? null : h('div', { class: 'stack' },
    h('div', { class: 'grid g4' },
      h('div', h('div', { class: 'muted small' }, 'CPU'), meter(m.cpu)),
      h('div', h('div', { class: 'muted small' }, 'Memory ', h('span', fmtBytes(m.mem_used) + ' / ' + fmtBytes(m.mem_total))), meter(m.mem_pct)),
      h('div', h('div', { class: 'muted small' }, 'Swap'), meter(m.swap_pct)),
      h('div', h('div', { class: 'muted small' }, 'Fullest disk'), meter(m.disk_pct))),
    kv([['Network', `↓ ${fmtRate(m.net_rx)}  ↑ ${fmtRate(m.net_tx)}`], ['Disk I/O', `R ${fmtBytes(m.disk_r)}/s  W ${fmtBytes(m.disk_w)}/s`],
      ['Load', m.load1 !== undefined ? `${(m.load1 || 0).toFixed(2)} ${(m.load5 || 0).toFixed(2)} ${(m.load15 || 0).toFixed(2)}` : null],
      ['Temperature', m.temp ? m.temp.toFixed(0) + ' °C' : null], ['Processes', m.procs], ['Logged-in users', m.users], ['Uptime', m.uptime ? fmtDur(m.uptime) : null],
      ['Updated', m.ts ? fmtAgo(m.ts) : 'no data yet']]),
    m.disks?.length ? table({
      rows: m.disks, columns: [
        { key: 'mount', label: 'Mount' }, { key: 'fs', label: 'FS' },
        { key: 'total', label: 'Size', render: (r) => fmtBytes(r.total) }, { key: 'used', label: 'Used', render: (r) => fmtBytes(r.used) },
        { key: 'pct', label: '', render: (r) => meter(r.pct) }],
    }).el : null));
  drawLive(m);
  let cpuChart = null;
  if (d.kind !== 'bmc' && ctx.P('metrics.view')) {
    const data = await get(`/api/devices/${id}/metrics?range=3600`);
    cpuChart = lineChart({ ts: data.ts, series: [{ label: 'CPU %', data: data.series.cpu || [] }, { label: 'Memory %', data: data.series.mem || [] }], max: 100, format: (v) => v.toFixed(0) + '%', height: 150 });
    on(live, 'metrics', (e) => {
      if (e.device_id !== id) return;
      drawLive(e.data);
      data.ts.push(e.data.ts); data.series.cpu.push(e.data.cpu); data.series.mem.push(e.data.mem_pct);
      if (data.ts.length > 400) { data.ts.shift(); data.series.cpu.shift(); data.series.mem.shift(); }
      cpuChart.update({ ts: data.ts, series: [{ label: 'CPU %', data: data.series.cpu }, { label: 'Memory %', data: data.series.mem }] });
    });
  }
  mount(el, h('div', { class: 'grid g2' },
    h('div', { class: 'card' }, h('h2', 'System'), kv([
      ['Hostname', d.hostname], ['Type', [kindTag(d.kind), inv.virtualization ? ' ' + inv.virtualization : '']],
      ['OS', osName(d)], ['Kernel', inv.kernel], ['Architecture', d.arch],
      ['CPU', inv.cpu_model ? `${inv.cpu_model} (${inv.cpu_cores}C/${inv.cpu_threads}T)` : null],
      ['Memory', inv.mem_total ? fmtBytes(inv.mem_total) : null],
      ['Hardware', [inv.manufacturer, inv.model].filter(Boolean).join(' ')], ['Serial', inv.serial], ['BIOS', inv.bios],
      ['IP addresses', (inv.ips || []).length ? h('span', { class: 'mono small' }, (inv.ips || []).join(', ')) : (d.ipmi_address || null)],
      ['MAC addresses', (inv.macs || []).length ? h('span', { class: 'mono small' }, inv.macs.join(', ')) : null],
      ['Package managers', (inv.pkg_managers || []).join(', ')],
      ['Local BMC', inv.has_local_ipmi ? 'yes (in-band /dev/ipmi0)' : null],
      ['Parent', devLink(ctx.parent)],
      ['Children', children.length ? children.map((x, i) => [i ? ', ' : '', devLink(x)]) : null],
      ['Groups', d.groups.map((g) => [badge(state.groups.find((x) => x.id === g)?.name || g), ' '])],
      ['Tags', (d.tags || []).map((t) => [badge(t, 'accent'), ' '])],
      ['Agent', d.kind === 'bmc' ? `via proxy ${state.devices.find((x) => x.id === d.ipmi_proxy_id)?.name || d.ipmi_proxy_id}` : d.agent_version],
      ['Connection', ctx.online ? (d.kind === 'bmc' ? `${d.transport || 'ipmi'} · power ${d.ipmi_state}` : `${info.connection.transport} since ${fmtTime(info.connection.connected)}`) : `offline, last seen ${fmtAgo(d.last_seen)}`],
      ['Enrolled', fmtTime(d.enrolled_at)],
      ['Notes', d.notes ? h('span', { style: { whiteSpace: 'pre-wrap' } }, d.notes) : null],
    ])),
    h('div', { class: 'card' }, h('h2', 'Live'), d.kind === 'bmc' ? h('p', 'See the IPMI tab for power state and sensors.') : [live, cpuChart ? h('div', { style: { marginTop: '14px' } }, h('h3', 'Last hour'), cpuChart) : null])));
}

// ---------- monitoring ----------
async function monitoring(el, ctx) {
  const { id } = ctx;
  let range = 3600;
  const charts = h('div', { class: 'grid g2' });
  const speed = h('div', { class: 'card', style: { marginTop: '16px' } });
  const draw = async () => {
    const m = await get(`/api/devices/${id}/metrics?range=${range}`);
    const s = m.series;
    const card = (t, chart) => h('div', { class: 'card' }, h('h3', t), chart);
    mount(charts,
      card('CPU', lineChart({ ts: m.ts, series: [{ label: 'Average %', data: s.cpu || [] }, { label: 'Peak %', data: s.cpu_max || [] }], max: 100, format: (v) => v.toFixed(0) + '%' })),
      card('Memory', lineChart({ ts: m.ts, series: [{ label: 'RAM %', data: s.mem || [] }, { label: 'Swap %', data: s.swap || [] }], max: 100, format: (v) => v.toFixed(0) + '%' })),
      card('Disk usage (fullest volume)', lineChart({ ts: m.ts, series: [{ label: 'Used %', data: s.disk || [] }], max: 100, format: (v) => v.toFixed(0) + '%' })),
      card('Network', lineChart({ ts: m.ts, series: [{ label: 'Receive', data: s.net_rx || [] }, { label: 'Transmit', data: s.net_tx || [] }], format: fmtRate })),
      card('Disk I/O', lineChart({ ts: m.ts, series: [{ label: 'Read', data: s.disk_r || [] }, { label: 'Write', data: s.disk_w || [] }], format: (v) => fmtBytes(v) + '/s' })),
      card('Load & temperature', lineChart({ ts: m.ts, series: [{ label: 'Load (1m)', data: s.load1 || [] }, { label: 'Temp °C', data: s.temp || [] }], format: (v) => v.toFixed(1) })));
  };
  const drawSpeed = async () => {
    const st = (await get(`/api/devices/${id}/speedtests`)).filter((x) => !x.error).reverse();
    const all = await get(`/api/devices/${id}/speedtests`);
    const prov = select([['', 'Default (policy)'], ['cloudflare', 'Cloudflare (internet)'], ['server', 'RMM server']], '');
    const runBtn = h('button', {
      class: 'btn primary', disabled: !ctx.online || !ctx.P('speedtest.run') || !ctx.has('speedtest'), onclick: async () => {
        runBtn.disabled = true; runBtn.replaceChildren(h('span', { class: 'spin' }), ' Testing… (~20s)');
        try { const r = await post(`/api/devices/${id}/speedtest`, { provider: prov.value }); toast(`↓ ${r.down_mbps} Mb/s  ↑ ${r.up_mbps} Mb/s  ${r.latency_ms?.toFixed(1)} ms`, 'ok'); drawSpeed(); } catch (e) { toastErr(e); drawSpeed(); }
      },
    }, 'Run speed test');
    mount(speed, h('div', { class: 'row between' }, h('h2', 'Internet speed'), h('div', { class: 'row' }, prov, runBtn)),
      st.length ? lineChart({ ts: st.map((x) => x.ts), series: [{ label: 'Download Mb/s', data: st.map((x) => x.down) }, { label: 'Upload Mb/s', data: st.map((x) => x.up) }], format: (v) => v.toFixed(0), fill: false }) : h('p', { class: 'muted' }, 'No speed tests yet. Set "Auto speed test" in a group policy to schedule them.'),
      table({
        rows: all.slice(0, 50), emptyText: '', columns: [
          { key: 'ts', label: 'When', render: (r) => fmtTime(r.ts) },
          { key: 'down', label: 'Download', render: (r) => r.error ? '' : `${r.down?.toFixed(1)} Mb/s` },
          { key: 'up', label: 'Upload', render: (r) => r.error ? '' : `${r.up?.toFixed(1)} Mb/s` },
          { key: 'latency', label: 'Latency', render: (r) => r.error ? '' : `${r.latency?.toFixed(1)} ms (±${r.jitter?.toFixed(1)})` },
          { key: 'provider', label: 'Server' },
          { key: 'error', label: '', render: (r) => r.error ? badge(r.error.slice(0, 80), 'crit') : '' },
        ],
      }).el);
  };
  mount(el, h('div', { class: 'row', style: { marginBottom: '12px' } },
    segmented([[3600, '1 hour'], [21600, '6 hours'], [86400, '24 hours'], [604800, '7 days'], [2592000, '30 days']], range, (v) => { range = v; draw(); })), charts, speed);
  await Promise.all([draw(), drawSpeed()]);
}

// ---------- terminal (also used for IPMI SOL) ----------
function xtermSession(container, url, banner) {
  const term = new Terminal({ cursorBlink: true, fontSize: 13, fontFamily: 'ui-monospace, Menlo, Consolas, monospace', theme: { background: '#0b0e13' }, scrollback: 5000 });
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open(container);
  fit.fit();
  const ws = new WebSocket(url + (url.includes('?') ? '&' : '?') + `cols=${term.cols}&rows=${term.rows}`);
  ws.binaryType = 'arraybuffer';
  const enc = new TextEncoder();
  if (banner) term.writeln(`\x1b[90m${banner}\x1b[0m`);
  ws.onmessage = (m) => {
    if (typeof m.data === 'string') {
      try {
        const j = JSON.parse(m.data);
        if (j.error) term.writeln(`\r\n\x1b[31m${j.error}\x1b[0m`);
        if (j.exit !== undefined) term.writeln(`\r\n\x1b[90m[process exited with code ${j.exit}]\x1b[0m`);
      } catch {}
      return;
    }
    term.write(new Uint8Array(m.data));
  };
  ws.onclose = () => term.writeln('\r\n\x1b[90m[disconnected]\x1b[0m');
  term.onData((s) => { if (ws.readyState === 1) ws.send(enc.encode(s)); });
  const sendText = (t) => { if (t && ws.readyState === 1) term.paste(t); };
  const copySel = async () => { const t = term.getSelection(); if (t && await clipWrite(t)) toast('Copied to your clipboard', 'ok'); };
  const paste = async () => { const t = await clipRead(); if (t === null) pasteDialog('Paste into terminal', sendText); else sendText(t); term.focus(); };
  // Ctrl+Shift+C / Ctrl+Shift+V (Cmd+C / Cmd+V on macOS)
  term.attachCustomKeyEventHandler((e) => {
    if (e.type !== 'keydown') return true;
    const mod = (e.ctrlKey && e.shiftKey) || e.metaKey;
    if (mod && (e.key === 'C' || e.key === 'c') && term.hasSelection()) { e.preventDefault(); copySel(); return false; }
    if (mod && (e.key === 'V' || e.key === 'v')) { e.preventDefault(); paste(); return false; }
    return true;
  });
  term.onSelectionChange(() => { if (clipPref.get('termCopyOnSelect', false) && term.hasSelection()) clipWrite(term.getSelection()); });
  container.addEventListener('contextmenu', (e) => { if (clipPref.get('termRightPaste', true)) { e.preventDefault(); if (term.hasSelection()) copySel(); else paste(); } });
  term.onBinary((s) => { if (ws.readyState === 1) ws.send(Uint8Array.from(s, (c) => c.charCodeAt(0))); });
  const resize = () => { try { fit.fit(); } catch {} if (ws.readyState === 1) ws.send(JSON.stringify({ resize: [term.cols, term.rows] })); };
  const ro = new ResizeObserver(resize);
  ro.observe(container);
  const iv = setInterval(() => { if (!container.isConnected) { clearInterval(iv); ro.disconnect(); ws.close(); term.dispose(); } }, 1000);
  term.focus();
  return { term, ws, copySel, paste, close: () => { ws.close(); } };
}

// clipboard controls for terminal-style sessions
function termClipBar(getSess) {
  const cos = checkbox('Copy on select', clipPref.get('termCopyOnSelect', false), { onchange: (e) => clipPref.set('termCopyOnSelect', e.target.checked) });
  const rcp = checkbox('Right-click copies / pastes', clipPref.get('termRightPaste', true), { onchange: (e) => clipPref.set('termRightPaste', e.target.checked) });
  return h('span', { class: 'row' },
    h('button', { class: 'btn', title: 'Ctrl+Shift+C', onclick: () => getSess()?.copySel() }, '⧉ Copy'),
    h('button', { class: 'btn', title: 'Ctrl+Shift+V', onclick: () => getSess()?.paste() }, '📋 Paste'),
    cos.el, rcp.el);
}

async function terminal(el, ctx) {
  if (!ctx.online) return mount(el, offline(ctx));
  let shells = [];
  try { shells = await rpc(ctx.id, 'terminal.shells'); } catch {}
  const shell = select([['', 'Default shell'], ...(shells || []).map((s) => [s, s])], '');
  const box = h('div', { class: 'term' });
  let sess = null;
  const connect = () => {
    if (sess) sess.close();
    box.replaceChildren();
    sess = xtermSession(box, wsURL(`/api/devices/${ctx.id}/terminal?shell=${encodeURIComponent(shell.value)}`), `Connecting to ${ctx.d.name} as root/SYSTEM…`);
  };
  const full = h('button', { class: 'btn', onclick: () => { box.classList.toggle('full'); setTimeout(() => sess?.term.focus(), 50); } }, '⤢ Fullscreen');
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && e.ctrlKey) box.classList.remove('full'); });
  mount(el, h('div', { class: 'row', style: { marginBottom: '10px' } }, shell, h('button', { class: 'btn primary', onclick: connect }, 'Reconnect'), full,
    termClipBar(() => sess),
    h('span', { class: 'muted small' }, 'Ctrl+Shift+C / Ctrl+Shift+V copy & paste. Ctrl+Esc leaves fullscreen. Sessions are audited.')), box);
  connect();
}

// ---------- files ----------
async function files(el, ctx) {
  if (!ctx.online) return mount(el, offline(ctx));
  const { id } = ctx;
  const W = ctx.P('files.write');
  const roots = await rpc(id, 'fs.roots');
  let cwd = (() => { try { return sessionStorage.getItem('cwd:' + id); } catch { return null; } })() || roots.home || roots.roots[0];
  const pathIn = h('input', { class: 'mono', style: { flex: 1, minWidth: '240px' } });
  const listEl = h('div');
  const fileIn = h('input', { type: 'file', multiple: true, class: 'hidden', onchange: () => upload([...fileIn.files]) });
  const sep = ctx.d.os === 'windows' ? '\\' : '/';
  const join = (a, b) => a.endsWith(sep) ? a + b : a + sep + b;
  const load = async (p) => {
    mount(listEl, spinner());
    try {
      const r = await rpc(id, 'fs.list', { path: p });
      cwd = r.path; pathIn.value = cwd;
      try { sessionStorage.setItem('cwd:' + id, cwd); } catch {}
      mount(listEl, table({
        rows: r.entries.map((e) => ({ ...e, id: e.path })), tall: true, emptyText: 'Empty folder',
        onRow: (e) => e.dir ? load(e.path) : null,
        columns: [
          { key: 'name', label: 'Name', sort: (e) => (e.dir ? '0' : '1') + e.name.toLowerCase(), render: (e) => h('span', e.dir ? '📁 ' : '📄 ', e.dir ? h('a', { onclick: () => load(e.path) }, e.name) : e.name, e.link ? h('span', { class: 'muted' }, ' ⇢') : '') },
          { key: 'size', label: 'Size', render: (e) => e.dir ? '' : fmtBytes(e.size) },
          { key: 'mode', label: 'Mode', render: (e) => h('span', { class: 'mono small' }, e.mode) },
          { key: 'mtime', label: 'Modified', render: (e) => h('span', { class: 'small' }, fmtTime(e.mtime)) },
          {
            key: 'x', label: '', sort: false, render: (e) => h('span', { class: 'row', style: { justifyContent: 'flex-end', flexWrap: 'nowrap' } },
              h('button', { class: 'btn sm', title: e.dir ? 'Download as zip' : 'Download', onclick: () => download(`/api/devices/${id}/files/download?path=${encodeURIComponent(e.path)}`) }, '⇩'),
              !e.dir && e.size < 2 * 1024 * 1024 ? h('button', { class: 'btn sm', onclick: () => edit(e.path) }, W ? 'Edit' : 'View') : null,
              W ? h('button', { class: 'btn sm', onclick: () => rename(e) }, 'Rename') : null,
              W ? h('button', { class: 'btn sm danger', onclick: () => remove(e) }, 'Delete') : null),
          },
        ],
      }).el);
    } catch (e) { mount(listEl, errorBox(e)); }
  };
  const upload = async (fs) => {
    for (const f of fs) {
      toast(`Uploading ${f.name}…`);
      try { await post(`/api/devices/${id}/files/upload?path=${encodeURIComponent(join(cwd, f.name))}`, f); toast(`Uploaded ${f.name}`, 'ok'); } catch (e) { toastErr(e); }
    }
    fileIn.value = ''; load(cwd);
  };
  const edit = async (p) => {
    try {
      const r = await rpc(id, 'fs.read', { path: p });
      const ta = h('textarea', { class: 'code', style: { minHeight: '55vh' }, readonly: !W }, r.content);
      modal({ title: p, size: 'xwide', body: ta, actions: W ? [{ label: 'Cancel' }, { label: 'Save', class: 'primary', onClick: async () => { await rpc(id, 'fs.write', { path: p, content: ta.value }); toast('Saved', 'ok'); } }] : [{ label: 'Close' }] });
    } catch (e) { toastErr(e); }
  };
  const rename = (e) => {
    const n = h('input', { value: e.path, class: 'mono', style: { width: '100%' } });
    modal({ title: 'Rename / move', body: field('New path', n), actions: [{ label: 'Cancel' }, { label: 'Rename', class: 'primary', onClick: async () => { await rpc(id, 'fs.rename', { path: e.path, to: n.value }); load(cwd); } }] });
  };
  const remove = async (e) => {
    if (!await confirmDlg(`Delete ${e.path}${e.dir ? ' and everything inside it' : ''}?`, { danger: true, okLabel: 'Delete' })) return;
    try { await rpc(id, 'fs.delete', { path: e.path, recursive: e.dir }); load(cwd); } catch (err) { toastErr(err); }
  };
  const mkdir = () => {
    const n = h('input', { placeholder: 'folder name' });
    modal({ title: 'New folder', body: field('Name', n), actions: [{ label: 'Cancel' }, { label: 'Create', class: 'primary', onClick: async () => { await rpc(id, 'fs.mkdir', { path: join(cwd, n.value) }); load(cwd); } }] });
  };
  // drag and drop upload
  listEl.addEventListener('dragover', (e) => { if (W) e.preventDefault(); });
  listEl.addEventListener('drop', (e) => { if (!W) return; e.preventDefault(); upload([...e.dataTransfer.files]); });
  mount(el, h('div', { class: 'card' },
    h('div', { class: 'row', style: { marginBottom: '10px' } },
      roots.roots.length > 1 ? select(roots.roots, '', { onchange: (e) => load(e.target.value) }) : null,
      h('button', { class: 'btn', title: 'Up', onclick: () => load(cwd.replace(/[\\/][^\\/]*[\\/]?$/, '') || roots.roots[0]) }, '↑'),
      pathIn, h('button', { class: 'btn', onclick: () => load(pathIn.value) }, 'Go'), h('button', { class: 'btn', onclick: () => load(cwd) }, '⟳'),
      W ? [h('button', { class: 'btn', onclick: mkdir }, '+ Folder'), h('button', { class: 'btn primary', onclick: () => fileIn.click() }, '⇧ Upload'), fileIn] : null),
    W ? h('p', { class: 'muted small', style: { margin: '0 0 8px' } }, 'Tip: drag & drop files onto the list to upload.') : null,
    listEl));
  pathIn.addEventListener('keydown', (e) => { if (e.key === 'Enter') load(pathIn.value); });
  load(cwd);
}

// ---------- software ----------
async function software(el, ctx, params) {
  if (!ctx.online) return mount(el, offline(ctx));
  const { id } = ctx;
  const M = ctx.P('software.manage');
  const body = h('div');
  const showOutput = (title, out) => modal({ title, size: 'wide', body: h('pre', { style: { maxHeight: '60vh' } }, out || '(no output)'), actions: [{ label: 'Close' }] });
  const act = async (manager, action, packages, label) => {
    toast(`${label}… this can take a while`);
    try {
      const r = await rpcAsync(id, 'sw.action', { manager, action, packages });
      showOutput(r.error ? `${label} — finished with errors` : `${label} — done`, (r.output || '') + (r.error ? '\n\nERROR: ' + r.error : ''));
    } catch (e) { toastErr(e); }
  };
  const installed = async () => {
    mount(body, spinner());
    const r = await rpc(id, 'sw.list', { manager: 'all' });
    let q = '', mgr = '';
    const list = h('div');
    const draw = () => mount(list, table({
      rows: r.packages.filter((p) => (!mgr || p.manager === mgr) && (!q || (p.name + ' ' + (p.publisher || '')).toLowerCase().includes(q))).slice(0, 3000).map((p, i) => ({ ...p, pkgid: p.id, id: i })),
      tall: true, columns: [
        { key: 'name', label: 'Name' }, { key: 'version', label: 'Version', render: (p) => h('span', { class: 'mono small' }, p.version) },
        { key: 'publisher', label: 'Publisher / info', render: (p) => h('span', { class: 'small muted' }, (p.publisher || '').slice(0, 60)) },
        { key: 'manager', label: 'Source', render: (p) => badge(p.manager) },
        { key: 'x', label: '', sort: false, render: (p) => M && p.manager !== 'windowsupdate' && p.manager !== 'softwareupdate' ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Uninstall ${p.name}?`, { danger: true, okLabel: 'Uninstall' })) act(p.manager, 'remove', [p.manager === 'winget' && p.pkgid ? p.pkgid : p.name], `Removing ${p.name}`); } }, 'Uninstall') : '' },
      ],
    }).el);
    mount(body, h('div', { class: 'row', style: { marginBottom: '10px' } },
      h('input', { class: 'search', placeholder: `Search ${r.packages.length} packages…`, oninput: (e) => { q = e.target.value.toLowerCase(); draw(); } }),
      select([['', 'All sources'], ...r.managers.map((m) => [m, m])], '', { onchange: (e) => { mgr = e.target.value; draw(); } }),
      r.errors?.length ? badge(r.errors.join('; ').slice(0, 120), 'warn') : null), list);
    draw();
  };
  const updates = async () => {
    mount(body, h('div', { class: 'loading' }, h('span', { class: 'spin' }), ' Checking for updates (refreshing package indexes)…'));
    const r = await rpcAsync(id, 'sw.updates', { manager: 'all' });
    const rows = r.updates.map((p, i) => ({ ...p, pkgid: p.id, id: i }));
    const t = table({
      rows, selectable: M, emptyText: 'Everything is up to date ✔', columns: [
        { key: 'name', label: 'Package' }, { key: 'version', label: 'Installed', render: (p) => h('span', { class: 'mono small' }, p.version || '') },
        { key: 'available', label: 'Available', render: (p) => h('span', { class: 'mono small' }, p.available) }, { key: 'manager', label: 'Source', render: (p) => badge(p.manager) },
      ],
    });
    mount(body, h('div', { class: 'row', style: { marginBottom: '10px' } },
      h('b', `${rows.length} update(s) available`), r.errors?.length ? badge(r.errors.join('; ').slice(0, 120), 'warn') : null,
      M ? h('button', {
        class: 'btn', onclick: () => {
          const sel = rows.filter((p) => t.selected.has(p.id));
          if (!sel.length) return toast('Select packages first');
          const by = {};
          sel.forEach((p) => (by[p.manager] = by[p.manager] || []).push(p.manager === 'winget' && p.pkgid ? p.pkgid : p.name));
          Object.entries(by).forEach(([m, ps]) => act(m, m === 'windowsupdate' || m === 'softwareupdate' ? 'upgrade_all' : 'upgrade', ps, `Updating ${ps.length} ${m} package(s)`));
        },
      }, 'Update selected') : null,
      M ? h('button', { class: 'btn primary', onclick: async () => { if (await confirmDlg('Install all available updates (all package managers, including OS updates)?', { okLabel: 'Update everything' })) act('all', 'upgrade_all', [], 'Updating everything'); } }, 'Update all') : null), t.el);
  };
  const install = async () => {
    const mgrs = await rpc(id, 'sw.managers');
    const mgr = select(mgrs, mgrs[0]);
    const q = h('input', { placeholder: 'Search packages, e.g. htop / 7zip / Mozilla.Firefox', class: 'search', style: { flex: 1 } });
    const res = h('div');
    const doSearch = async () => {
      mount(res, spinner());
      try {
        const r = await rpc(id, 'sw.search', { manager: mgr.value, query: q.value });
        mount(res, table({
          rows: (r || []).map((p, i) => ({ ...p, pkgid: p.id, id: i })), emptyText: 'No results', tall: true, columns: [
            { key: 'name', label: 'Name' }, { key: 'pkgid', label: 'ID', render: (p) => h('span', { class: 'mono small' }, p.pkgid || '') },
            { key: 'version', label: 'Version' }, { key: 'publisher', label: 'Description', render: (p) => h('span', { class: 'small muted' }, (p.publisher || '').slice(0, 80)) },
            { key: 'x', label: '', sort: false, render: (p) => M ? h('button', { class: 'btn sm primary', onclick: () => act(mgr.value, 'install', [p.pkgid || p.name], `Installing ${p.name}`) }, 'Install') : '' },
          ],
        }).el);
      } catch (e) { mount(res, errorBox(e)); }
    };
    q.addEventListener('keydown', (e) => { if (e.key === 'Enter') doSearch(); });
    const direct = h('input', { placeholder: 'exact package name(s), space separated', class: 'mono', style: { flex: 1 } });
    mount(body, h('div', { class: 'card' }, h('h3', 'Search & install'), h('div', { class: 'row' }, mgr, q, h('button', { class: 'btn', onclick: doSearch }, 'Search')), h('div', { style: { marginTop: '10px' } }, res)),
      M ? h('div', { class: 'card' }, h('h3', 'Install by name'), h('div', { class: 'row' }, direct, h('button', { class: 'btn primary', onclick: () => act(mgr.value, 'install', direct.value.split(/\s+/).filter(Boolean), 'Installing ' + direct.value) }, 'Install'))) : null);
  };
  const quick = () => quickInstall(body, ctx);
  const sub = { quick, installed, updates, install };
  const wrap = (fn) => () => fn().catch((e) => mount(body, errorBox(e)));
  const first = params?.get?.('sub') === 'quick' ? 'quick' : 'installed';
  mount(el, tabs([{ key: 'installed', label: 'Installed' }, { key: 'updates', label: 'Updates' }, ...(M ? [{ key: 'quick', label: 'Quick install' }, { key: 'install', label: 'Install new' }] : [])], first, (k) => wrap(sub[k])(), 'subtabs'), body);
  wrap(sub[first])();
}

// ---------- backstage ----------
async function backstage(el, ctx) {
  if (!ctx.online) return mount(el, offline(ctx));
  const { id, P } = ctx;
  const body = h('div');
  const items = [
    ['processes', 'Processes', P('backstage.processes.view')], ['services', 'Services', P('backstage.services.view')],
    ['logs', 'Logs', P('backstage.logs.view')], ['network', 'Network', P('backstage.network.view')], ['sessions', 'Sessions', P('backstage.sessions.view')],
  ].filter((x) => x[2]);
  const views = {
    async processes() {
      const ps = await rpc(id, 'proc.list');
      let q = '';
      const list = h('div');
      const draw = () => mount(list, table({
        rows: ps.filter((p) => !q || (p.name + ' ' + p.cmd + ' ' + p.user + ' ' + p.pid).toLowerCase().includes(q)).map((p) => ({ ...p, id: p.pid })), tall: true,
        columns: [
          { key: 'pid', label: 'PID' }, { key: 'name', label: 'Name' }, { key: 'user', label: 'User' },
          { key: 'cpu', label: 'CPU', render: (p) => fmtPct(p.cpu) }, { key: 'rss', label: 'Memory', render: (p) => fmtBytes(p.rss) },
          { key: 'started', label: 'Started', render: (p) => h('span', { class: 'small' }, fmtAgo(p.started)) },
          { key: 'cmd', label: 'Command', render: (p) => h('span', { class: 'mono small', title: p.cmd }, (p.cmd || '').slice(0, 90)) },
          { key: 'x', label: '', sort: false, render: (p) => P('backstage.processes.kill') ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Kill ${p.name} (${p.pid})?`, { danger: true, okLabel: 'Kill' })) { try { await rpc(id, 'proc.kill', { pid: p.pid, force: true }); toast('Killed', 'ok'); views.processes(); } catch (e) { toastErr(e); } } } }, 'Kill') : '' },
        ],
      }).el);
      mount(body, h('div', { class: 'row', style: { marginBottom: '10px' } }, h('input', { class: 'search', placeholder: `Filter ${ps.length} processes…`, oninput: (e) => { q = e.target.value.toLowerCase(); draw(); } }), h('button', { class: 'btn', onclick: () => views.processes() }, '⟳ Refresh')), list);
      draw();
    },
    async services() {
      const ss = await rpc(id, 'svc.list');
      let q = '', st = '';
      const list = h('div');
      const act = async (s, a) => { try { const r = await rpc(id, 'svc.action', { name: s.name, action: a }); toast(`${a} ${s.name}: ok`, 'ok'); views.services(); } catch (e) { toastErr(e); } };
      const draw = () => mount(list, table({
        rows: ss.filter((s) => (!q || (s.name + ' ' + s.display + ' ' + (s.description || '')).toLowerCase().includes(q)) && (!st || (st === 'running' ? ['running', 'active'].includes(s.state) || s.sub === 'running' : !(['running', 'active'].includes(s.state))))).map((s) => ({ ...s, id: s.name })),
        tall: true, columns: [
          { key: 'display', label: 'Service', render: (s) => h('span', h('b', s.display), s.display !== s.name ? h('div', { class: 'small muted mono' }, s.name) : null) },
          { key: 'state', label: 'State', render: (s) => badge(s.sub && s.sub !== s.state ? `${s.state} (${s.sub})` : s.state, ['running', 'active'].includes(s.state) ? 'ok' : s.state === 'failed' ? 'crit' : '') },
          { key: 'startup', label: 'Startup' }, { key: 'description', label: 'Description', render: (s) => h('span', { class: 'small muted' }, (s.description || '').slice(0, 80)) },
          {
            key: 'x', label: '', sort: false, render: (s) => P('backstage.services.manage') ? h('span', { class: 'row', style: { flexWrap: 'nowrap' } },
              ['start', 'stop', 'restart'].map((a) => h('button', { class: 'btn sm', onclick: () => act(s, a) }, a)),
              select([['', '…'], ['enable', 'enable'], ['disable', 'disable']], '', { class: 'btn sm', onchange: (e) => e.target.value && act(s, e.target.value) })) : '',
          },
        ],
      }).el);
      mount(body, h('div', { class: 'row', style: { marginBottom: '10px' } },
        h('input', { class: 'search', placeholder: `Filter ${ss.length} services…`, oninput: (e) => { q = e.target.value.toLowerCase(); draw(); } }),
        select([['', 'All'], ['running', 'Running'], ['stopped', 'Not running']], '', { onchange: (e) => { st = e.target.value; draw(); } }),
        h('button', { class: 'btn', onclick: () => views.services() }, '⟳ Refresh')), list);
      draw();
    },
    async logs() {
      const sources = await rpc(id, 'logs.sources');
      const src = select(sources, sources[0]);
      const unit = h('input', { placeholder: ctx.d.os === 'linux' ? 'unit (e.g. sshd)' : '', style: { width: '160px' }, class: ctx.d.os === 'linux' ? '' : 'hidden' });
      const grep = h('input', { placeholder: 'search text' });
      const level = select([['', 'All levels'], ['err', 'Errors'], ['warning', 'Warnings+']], '');
      const lines = select([[200, '200 lines'], [500, '500'], [1000, '1000'], [3000, '3000']], 200);
      const out = h('div');
      const load = async () => {
        mount(out, spinner());
        try {
          const r = await rpc(id, 'logs.read', { source: src.value, unit: unit.value, grep: grep.value, level: level.value, lines: Number(lines.value) });
          mount(out, table({
            rows: (r || []).slice().reverse().map((x, i) => ({ ...x, id: i })), tall: true, emptyText: 'No log entries',
            columns: [
              { key: 'ts', label: 'Time', render: (x) => h('span', { class: 'small nowrap' }, x.ts ? fmtTime(x.ts) : '') },
              { key: 'level', label: 'Level', render: (x) => x.level ? badge(x.level, /err|crit|alert|emerg/.test(x.level) ? 'crit' : /warn/.test(x.level) ? 'warn' : '') : '' },
              { key: 'source', label: 'Source', render: (x) => h('span', { class: 'small' }, x.source) },
              { key: 'message', label: 'Message', render: (x) => h('span', { class: 'mono small', style: { whiteSpace: 'pre-wrap' } }, (x.message || '').slice(0, 2000)) },
            ],
          }).el);
        } catch (e) { mount(out, errorBox(e)); }
      };
      mount(body, h('div', { class: 'row', style: { marginBottom: '10px' } }, src, unit, level, grep, lines, h('button', { class: 'btn primary', onclick: load }, 'Load')), out);
      load();
    },
    async network() {
      const cs = await rpc(id, 'net.conns');
      let q = '';
      const list = h('div');
      const draw = () => mount(list, table({
        rows: cs.filter((x) => !q || JSON.stringify(x).toLowerCase().includes(q)).map((x, i) => ({ ...x, id: i })), tall: true,
        columns: [{ key: 'proto', label: 'Proto' }, { key: 'local', label: 'Local', render: (x) => h('span', { class: 'mono small' }, x.local) },
          { key: 'remote', label: 'Remote', render: (x) => h('span', { class: 'mono small' }, x.remote) }, { key: 'status', label: 'State' },
          { key: 'pid', label: 'PID' }, { key: 'proc', label: 'Process' }],
      }).el);
      mount(body, h('div', { class: 'row', style: { marginBottom: '10px' } }, h('input', { class: 'search', placeholder: 'Filter (e.g. LISTEN, :443, sshd)…', oninput: (e) => { q = e.target.value.toLowerCase(); draw(); } }), h('button', { class: 'btn', onclick: () => views.network() }, '⟳ Refresh')), list);
      draw();
    },
    async sessions() {
      const us = await rpc(id, 'sessions');
      mount(body, table({ rows: (us || []).map((u, i) => ({ ...u, id: i })), emptyText: 'Nobody is logged in', columns: [{ key: 'user', label: 'User' }, { key: 'terminal', label: 'Terminal' }, { key: 'host', label: 'From' }, { key: 'started', label: 'Since', render: (u) => fmtTime(u.started) }] }).el);
    },
  };
  const run = (k) => { mount(body, spinner()); views[k]().catch((e) => mount(body, errorBox(e))); };
  if (!items.length) return mount(el, empty('No backstage permissions'));
  mount(el, h('p', { class: 'muted small', style: { marginTop: 0 } }, 'Backstage tools run silently in the background — the logged-in user is not disturbed.'),
    tabs(items.map(([k, l]) => ({ key: k, label: l })), items[0][0], run, 'subtabs'), body);
  run(items[0][0]);
}

// ---------- scripts ----------
async function scripts(el, ctx) {
  const { id, P } = ctx;
  const hist = h('div');
  const loadHist = async () => {
    if (!P('jobs.view')) return;
    const js = await get(`/api/devices/${id}/jobs`);
    mount(hist, table({
      rows: js.map((j) => ({ ...j, id: j.job_id })), emptyText: 'No scripts have run on this device yet',
      onRow: (j) => modal({ title: `${j.name} — ${j.status}`, size: 'wide', body: h('div', { class: 'stack' }, h('div', { class: 'muted small' }, `exit code ${j.exit_code} · ${fmtTime(j.finished_at)} · by ${j.created_by}`), h('h3', 'Output'), h('pre', j.stdout || '(empty)'), j.stderr ? [h('h3', 'Errors'), h('pre', j.stderr)] : null), actions: [{ label: 'Close' }] }),
      columns: [{ key: 'job_id', label: '#' }, { key: 'name', label: 'Script' }, { key: 'status', label: 'Status', render: (j) => badge(j.status, j.status === 'success' ? 'ok' : ['failed', 'error', 'timeout'].includes(j.status) ? 'crit' : '') },
        { key: 'exit_code', label: 'Exit' }, { key: 'created_by', label: 'By' }, { key: 'created_at', label: 'When', render: (j) => fmtAgo(j.created_at) }],
    }).el);
  };
  const runner = h('div', { class: 'card' });
  if (P('scripts.run') && ctx.has('scripts')) {
    let lib = [];
    try { if (can('scripts.view')) lib = await get('/api/scripts'); } catch {}
    const os = ctx.d.os;
    const libSel = select([['', P('scripts.run_adhoc') ? '— ad-hoc script —' : '— choose —'], ...lib.filter((s) => !s.os_filter || s.os_filter === os).map((s) => [s.id, `${s.category ? s.category + ' / ' : ''}${s.name} (${s.language})`])], '');
    const lang = select(os === 'windows' ? ['powershell', 'cmd', 'python'] : ['bash', 'sh', 'python', 'zsh', 'perl'], os === 'windows' ? 'powershell' : 'bash');
    const code = h('textarea', { class: 'code', placeholder: os === 'windows' ? 'Get-ComputerInfo | Select-Object OsName, OsVersion' : 'uptime; df -h' });
    const timeout = h('input', { type: 'number', value: 300, style: { width: '100px' } });
    const out = h('div');
    const adhoc = h('div', field('Language', lang), field('Script', code));
    libSel.onchange = () => { adhoc.classList.toggle('hidden', !!libSel.value); };
    if (!P('scripts.run_adhoc')) adhoc.classList.add('hidden');
    mount(runner, h('h2', 'Run a script'), field('Script', libSel), adhoc, h('div', { class: 'row' }, field('Timeout (s)', timeout), h('button', {
      class: 'btn primary', disabled: !ctx.online, onclick: async (e) => {
        e.target.disabled = true;
        mount(out, h('div', { class: 'loading' }, h('span', { class: 'spin' }), ' Running…'));
        try {
          const body = libSel.value ? { script_id: Number(libSel.value) } : { language: lang.value, content: code.value };
          const r = await post('/api/jobs', { ...body, timeout: Number(timeout.value), target: { devices: [id] } });
          const poll = async () => {
            const j = await get('/api/jobs/' + r.id);
            const res = j.results[0];
            if (!res || ['pending', 'running', 'queued'].includes(res.status)) return setTimeout(poll, 1000);
            mount(out, h('div', { class: 'stack' }, h('div', badge(res.status, res.status === 'success' ? 'ok' : 'crit'), ` exit code ${res.exit_code}`), h('pre', res.stdout || '(no output)'), res.stderr ? h('pre', { style: { color: 'var(--crit)' } }, res.stderr) : null));
            e.target.disabled = false; loadHist();
          };
          poll();
        } catch (err) { mount(out, errorBox(err)); e.target.disabled = false; }
      },
    }, '▶ Run')), out);
  } else mount(runner, h('p', { class: 'muted' }, 'You can view script history only.'));
  mount(el, h('div', { class: 'grid g2' }, runner, h('div', { class: 'card' }, h('h2', 'History'), hist)));
  loadHist();
}

// ---------- virtualization ----------
async function virt(el, ctx) {
  if (!ctx.online) return mount(el, offline(ctx));
  const { id, P } = ctx;
  const gs = (await rpc(id, 'virt.list')) || [];
  const children = state.devices.filter((x) => x.parent_id === id);
  const act = async (g, a) => { try { await rpc(id, 'virt.action', { type: g.type, id: g.id, action: a }); toast(`${a}: ${g.name}`, 'ok'); virt(el, ctx); } catch (e) { toastErr(e); } };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'VMs & containers on this host'), h('button', { class: 'btn', onclick: () => virt(el, ctx) }, '⟳ Refresh')),
    h('p', { class: 'muted small' }, 'Docker, Podman, libvirt/KVM, Proxmox VE (VMs + LXC), LXC and Hyper-V are detected automatically. Guests running their own agent are linked under this host by MAC address / UUID / container ID.'),
    table({
      rows: gs.map((g) => ({ ...g, id: g.type + g.id })), emptyText: 'No VMs or containers found',
      columns: [
        { key: 'name', label: 'Name', render: (g) => { const dev = children.find((c) => c.name === g.name || c.hostname === g.name || (g.id && c.hostname && g.id.startsWith(c.hostname))); return h('span', g.name, dev ? [' ', h('a', { href: '#/devices/' + dev.id }, '→ agent')] : null); } },
        { key: 'type', label: 'Type', render: (g) => badge(g.type) },
        { key: 'state', label: 'State', render: (g) => badge(g.state, /running|up/.test(g.state) ? 'ok' : '') },
        { key: 'image', label: 'Image / ID', render: (g) => h('span', { class: 'small mono' }, g.image || g.id.slice(0, 24)) },
        {
          key: 'x', label: '', sort: false, render: (g) => P('virt.manage') ? h('span', { class: 'row', style: { flexWrap: 'nowrap' } },
            ['start', 'shutdown', 'restart'].map((a) => h('button', { class: 'btn sm', onclick: () => act(g, a) }, a)),
            h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Force stop ${g.name}?`, { danger: true })) act(g, 'kill'); } }, 'kill')) : '',
        },
      ],
    }).el));
}

// ---------- IPMI ----------
async function ipmi(el, ctx) {
  const tid = ctx.ipmiTarget;
  const P = (p) => ctx.P(p);
  const call = (op, body) => post(`/api/devices/${tid}/ipmi/${op}`, body || {});
  const powerCard = h('div', { class: 'card' });
  const drawPower = async () => {
    mount(powerCard, h('h2', 'Power'), spinner());
    try {
      const r = await call('power', { action: 'status' });
      const act = async (a, label) => {
        if (!await confirmDlg(`${label} via BMC?`, { danger: a !== 'on', okLabel: label })) return;
        try { await call('power', { action: a }); toast(label + ' sent', 'ok'); setTimeout(drawPower, 3000); } catch (e) { toastErr(e); }
      };
      const boot = select([['pxe', 'Network (PXE)'], ['disk', 'Disk'], ['cdrom', 'CD/DVD / virtual media'], ['bios', 'BIOS setup'], ['none', 'Clear override']], 'pxe');
      mount(powerCard, h('div', { class: 'row between' }, h('h2', 'Power'), badge('via ' + r.protocol, 'accent')),
        h('div', { class: 'stat' }, h('div', { class: 'l' }, 'Chassis power'), h('div', { class: 'v' }, badge(r.state || 'unknown', r.state === 'on' ? 'ok' : 'crit'))),
        P('ipmi.power') ? [h('div', { class: 'row' },
          h('button', { class: 'btn', onclick: () => act('on', 'Power on') }, 'Power on'),
          h('button', { class: 'btn', onclick: () => act('soft', 'Graceful shutdown') }, 'Graceful shutdown'),
          h('button', { class: 'btn danger', onclick: () => act('off', 'Power off (hard)') }, 'Power off'),
          h('button', { class: 'btn danger', onclick: () => act('cycle', 'Power cycle') }, 'Power cycle'),
          h('button', { class: 'btn danger', onclick: () => act('reset', 'Hard reset') }, 'Reset')),
        h('div', { class: 'row', style: { marginTop: '12px' } }, h('span', 'Next boot from'), boot, h('button', { class: 'btn', onclick: async () => { try { await call('bootdev', { device: boot.value }); toast('Boot device set (once)', 'ok'); } catch (e) { toastErr(e); } } }, 'Set'))] : null);
    } catch (e) { mount(powerCard, h('h2', 'Power'), errorBox(e)); }
  };
  const probeCard = h('div', { class: 'card' }, h('h2', 'Protocols'), h('p', { class: 'muted small' }, '"Auto" probes Redfish, IPMI lanplus and lan and uses the fastest one that answers.'),
    h('button', {
      class: 'btn', onclick: async (e) => {
        e.target.disabled = true;
        try {
          const r = await call('probe');
          e.target.after(table({ rows: r.results.map((x) => ({ ...x, id: x.protocol })), columns: [{ key: 'protocol', label: 'Protocol', render: (x) => h('b', x.protocol, x.protocol === r.best ? ' ★' : '') }, { key: 'ok', label: 'Works', render: (x) => badge(x.ok ? 'yes' : 'no', x.ok ? 'ok' : 'crit') }, { key: 'ms', label: 'Time', render: (x) => x.ms + ' ms' }, { key: 'error', label: '', render: (x) => h('span', { class: 'small muted' }, (x.error || '').slice(0, 100)) }] }).el);
        } catch (err) { toastErr(err); }
      },
    }, 'Probe protocols'));
  const sensorsCard = h('div', { class: 'card' });
  const drawSensors = async () => {
    mount(sensorsCard, h('h2', 'Sensors'), spinner());
    try {
      const r = await call('sensors');
      mount(sensorsCard, h('div', { class: 'row between' }, h('h2', 'Sensors'), h('button', { class: 'btn sm', onclick: drawSensors }, '⟳')),
        table({ rows: r.sensors.map((s, i) => ({ ...s, id: i })), tall: true, columns: [{ key: 'name', label: 'Sensor' }, { key: 'value', label: 'Reading', render: (s) => `${s.value} ${s.unit}` }, { key: 'status', label: 'Status', render: (s) => s.status ? badge(s.status, /ok|OK/.test(s.status) ? 'ok' : /cr|nr|Critical/i.test(s.status) ? 'crit' : 'warn') : '' }] }).el);
    } catch (e) { mount(sensorsCard, h('h2', 'Sensors'), errorBox(e)); }
  };
  const selCard = h('div', { class: 'card' });
  const drawSEL = async () => {
    mount(selCard, h('h2', 'System event log'), spinner());
    try {
      const r = await call('sel');
      mount(selCard, h('div', { class: 'row between' }, h('h2', 'System event log'), h('span', { class: 'row' }, h('button', { class: 'btn sm', onclick: drawSEL }, '⟳'),
        P('ipmi.manage') ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg('Clear the BMC event log?', { danger: true })) { await call('sel', { clear: true }); drawSEL(); } } }, 'Clear') : null)),
        table({ rows: (r.events || []).slice().reverse().map((x, i) => ({ ...x, id: i })), tall: true, emptyText: 'Event log is empty', columns: [{ key: 'time', label: 'Time' }, { key: 'severity', label: 'Severity/State' }, { key: 'message', label: 'Event' }] }).el);
    } catch (e) { mount(selCard, h('h2', 'System event log'), errorBox(e)); }
  };
  const fruCard = h('div', { class: 'card' });
  const drawFRU = async () => {
    try {
      const r = await call('fru');
      mount(fruCard, h('h2', 'Hardware (FRU)'), h('dl', { class: 'kv' }, Object.entries(r.fru || {}).map(([k, v]) => [h('dt', k), h('dd', v)])));
    } catch (e) { mount(fruCard, h('h2', 'Hardware (FRU)'), errorBox(e)); }
  };
  const solCard = P('ipmi.console') ? h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Serial-over-LAN console'),
    h('button', {
      class: 'btn primary', onclick: (e) => {
        const box = h('div', { class: 'term', style: { height: '50vh' } });
        e.target.closest('.card').append(box);
        e.target.remove();
        const sol = xtermSession(box, wsURL(`/api/devices/${tid}/ipmi/sol`), 'Opening SOL session (lanplus)… type ~. to leave');
        box.before(h('div', { style: { margin: '8px 0' } }, termClipBar(() => sol)));
      },
    }, 'Open console')),
    h('p', { class: 'muted small' }, 'Requires ipmitool on the proxy agent and SOL enabled in the BMC / BIOS console redirection.')) : null;
  const rawCard = P('ipmi.console') ? (() => {
    const inp = h('input', { class: 'mono', placeholder: 'e.g. "mc info", "lan print 1", "sdr type Fan" — or a Redfish path /redfish/v1/Managers', style: { flex: 1 } });
    const out = h('div');
    return h('div', { class: 'card' }, h('h2', 'Raw command'), h('div', { class: 'row' }, inp, h('button', { class: 'btn', onclick: async () => { try { const r = await call('raw', { args: inp.value }); mount(out, h('pre', r.output ?? JSON.stringify(r, null, 2))); } catch (e) { mount(out, errorBox(e)); } } }, 'Run')), out);
  })() : null;
  mount(el, tid !== ctx.id ? h('p', 'BMC: ', h('a', { href: '#/devices/' + tid }, state.devices.find((x) => x.id === tid)?.name || tid)) : null,
    h('div', { class: 'grid g2' }, h('div', powerCard, probeCard, fruCard), h('div', sensorsCard)), h('div', { style: { marginTop: '16px' } }, solCard), selCard, rawCard);
  drawPower(); drawSensors(); drawSEL(); drawFRU();
}

// ---------- remote access ----------
async function remote(el, ctx) {
  if (!ctx.online) return mount(el, offline(ctx));
  const { id, d } = ctx;
  // port check
  const host = h('input', { value: '127.0.0.1', style: { width: '160px' } });
  const scanOut = h('div');
  const scan = async () => {
    mount(scanOut, spinner());
    try {
      const r = await rpc(id, 'tunnel.check', { host: host.value });
      const names = { 22: 'SSH', 80: 'HTTP', 443: 'HTTPS', 3389: 'RDP', 5900: 'VNC', 5901: 'VNC :1', 445: 'SMB', 8006: 'Proxmox', 9090: 'Cockpit' };
      mount(scanOut, h('div', { class: 'row' }, Object.entries(r).map(([p, v]) => badge(`${names[p] || p} :${p} ${v.open ? '✔' : '✕'}`, v.open ? 'ok' : ''))));
    } catch (e) { mount(scanOut, errorBox(e)); }
  };
  // VNC
  const vhost = h('input', { value: '127.0.0.1', style: { width: '150px' } });
  const vport = h('input', { type: 'number', value: 5900, style: { width: '90px' } });
  const vpass = h('input', { type: 'password', placeholder: 'VNC password (if any)', autocomplete: 'off' });
  const screen = h('div', { class: 'vnc hidden' });
  let rfb = null;
  // clipboard: VNC carries it in-protocol (works with TightVNC, x11vnc, TigerVNC, macOS)
  let share = clipPref.get('vncShare', false);
  let lastRemote = '', lastSent = '';
  const clipText = h('textarea', { placeholder: 'Device clipboard appears here. Type or paste text and click "Send to device".', style: { minHeight: '70px', fontFamily: 'var(--mono)', fontSize: '12px' } });
  const sendToDevice = (t) => {
    if (!rfb || t === undefined || t === null) return;
    rfb.clipboardPasteFrom(t); lastSent = t;
  };
  const pushLocal = async () => {
    if (!share || !rfb) return;
    const t = await clipRead();
    if (t !== null && t !== lastSent && t !== lastRemote) { sendToDevice(t); clipText.value = t; }
  };
  const shareCb = checkbox(h('span', h('b', 'Share clipboard'), h('span', { class: 'muted small' }, ' — device copies land in your clipboard; your clipboard is sent when you click into the remote screen')), share,
    { onchange: async (e) => { share = e.target.checked; clipPref.set('vncShare', share); if (share) pushLocal(); } });
  const clipBar = h('div', { class: 'stack hidden', style: { marginTop: '10px' } },
    shareCb.el, clipText,
    h('div', { class: 'row' },
      h('button', { class: 'btn sm', onclick: () => { sendToDevice(clipText.value); toast('Sent to device clipboard', 'ok'); } }, '⇧ Send to device'),
      h('button', { class: 'btn sm', onclick: async () => { const t = await clipRead(); if (t === null) pasteDialog('Send to device clipboard', (x) => { clipText.value = x; sendToDevice(x); }); else { clipText.value = t; sendToDevice(t); toast('Sent your clipboard to the device', 'ok'); } } }, '📋 Send my clipboard'),
      h('button', { class: 'btn sm', onclick: async () => { if (await clipWrite(clipText.value)) toast('Copied to your clipboard', 'ok'); } }, '⧉ Copy device clipboard'),
      h('span', { class: 'small muted' }, 'Text only.')));
  screen.addEventListener('mouseenter', pushLocal);
  window.addEventListener('focus', () => { if (screen.isConnected) pushLocal(); });
  const vnc = () => {
    if (rfb) { try { rfb.disconnect(); } catch {} }
    screen.classList.remove('hidden'); screen.replaceChildren();
    try {
      rfb = new RFB(screen, wsURL(`/api/devices/${id}/tunnel?host=${encodeURIComponent(vhost.value)}&port=${vport.value}`), { credentials: { password: vpass.value }, wsProtocols: ['binary'] });
      rfb.scaleViewport = true; rfb.resizeSession = vmode === 'virtual';
      rfb.addEventListener('disconnect', (e) => { clipBar.classList.add('hidden'); toast(e.detail.clean ? 'VNC disconnected' : 'VNC connection failed', e.detail.clean ? 'info' : 'error'); });
      rfb.addEventListener('connect', () => { clipBar.classList.remove('hidden'); pushLocal(); });
      rfb.addEventListener('clipboard', (e) => {
        const t = e.detail.text; lastRemote = t; clipText.value = t;
        if (share) clipWrite(t);
      });
      rfb.addEventListener('credentialsrequired', () => { const p = window.prompt('VNC password'); if (p !== null) rfb.sendCredentials({ password: p }); });
    } catch (e) { toastErr(e); }
  };
  // native client tunnel
  const presets = [['3389', 'RDP (Remote Desktop)'], ['22', 'SSH / SFTP'], ['445', 'SMB file shares'], ['5900', 'VNC'], ['443', 'HTTPS web UI'], ['8006', 'Proxmox web UI'], ['80', 'HTTP']];
  const tport = select(presets, d.os === 'windows' ? '3389' : '22');
  const thost = h('input', { value: '127.0.0.1', style: { width: '150px' } });
  const lport = h('input', { type: 'number', value: 13389, style: { width: '100px' } });
  const cmdOut = h('div');
  const meta = state.meta;
  const drawCmd = () => {
    const pin = meta.cert_pin ? ` --pin ${meta.cert_pin}` : '';
    const cmd = `poskill-agent tunnel --server ${location.origin} --api-token <YOUR_API_TOKEN> --device ${id} --target ${thost.value}:${tport.value} --listen 127.0.0.1:${lport.value}${pin}`;
    const how = { 3389: `then open Remote Desktop (mstsc) to 127.0.0.1:${lport.value}`, 22: `then: ssh -p ${lport.value} user@127.0.0.1`, 445: 'then map \\\\127.0.0.1 (choose a free local port; Windows needs 445 so use a Linux/mac client or a loopback adapter)', 5900: `then point any VNC viewer at 127.0.0.1:${lport.value}` }[tport.value] || `then open https://127.0.0.1:${lport.value}`;
    mount(cmdOut, h('div', { class: 'cmd' }, h('pre', cmd), copyBtn(cmd)), h('p', { class: 'small muted' }, how));
  };
  [tport, thost, lport].forEach((x) => x.addEventListener('input', drawCmd));
  tport.addEventListener('change', () => { lport.value = 10000 + Number(tport.value) % 10000 + (Number(tport.value) < 1024 ? 3000 : 0); drawCmd(); });
  drawCmd();
  let vncInfo = { configured: false };
  try { vncInfo = await get(`/api/devices/${id}/vnc`); } catch {}
  if (vncInfo.configured) { vport.value = vncInfo.port; vpass.value = vncInfo.password; }
  const canInstall = ctx.P('software.manage') && ctx.has('software');
  const vncHint = vncInfo.configured
    ? h('p', { class: 'small' }, badge('VNC server installed by PoskillRMM', 'ok'), ' Port and password are filled in for you.')
    : h('div', { class: 'row', style: { margin: '6px 0 10px' } }, h('span', { class: 'small muted' }, 'No VNC server set up by PoskillRMM yet.'),
      canInstall ? h('button', {
        class: 'btn sm', onclick: async (e) => {
          e.target.disabled = true; e.target.replaceChildren(h('span', { class: 'spin' }), ' Installing VNC…');
          try {
            const r = await runTask(`/api/devices/${id}/apps/vnc`, {}, (s) => { e.target.replaceChildren(h('span', { class: 'spin' }), ` Installing VNC… ${s}s`); });
            if (r.error) { modal({ title: 'VNC install failed', size: 'wide', body: h('div', h('p', r.error), h('pre', r.output || '')), actions: [{ label: 'Close' }] }); }
            else { toast('VNC server installed', 'ok'); remote(el, ctx); return; }
          } catch (err) { toastErr(err); }
          e.target.disabled = false; e.target.textContent = 'Install VNC server';
        },
      }, 'Install VNC server') : null);
  // Physical screen vs hidden virtual desktop
  const vd = vncInfo.vdesktop || { configured: false };
  const isLinux = ctx.d.os === 'linux';
  let vmode = 'physical';
  const vdHint = h('div');
  const applyMode = () => {
    if (vmode === 'virtual') {
      vhost.value = '127.0.0.1';
      if (vd.configured) { vport.value = vd.port; vpass.value = vd.password; }
      mount(vdHint, vd.configured
        ? h('p', { class: 'small' }, badge('Virtual desktop', 'accent'), ' A separate, hidden session — the physical screen is not touched. It resizes to your browser window. ',
          canInstall ? h('a', { onclick: async () => { if (await confirmDlg('Stop and remove the virtual desktop?', { danger: true })) { try { await del(`/api/devices/${id}/apps/vdesktop`); toast('Removed', 'ok'); remote(el, ctx); } catch (e) { toastErr(e); } } } }, 'Remove') : null)
        : h('div', { class: 'row', style: { margin: '6px 0 10px' } }, h('span', { class: 'small muted' }, 'No virtual desktop yet. It starts a hidden desktop (e.g. KDE Plasma on X11) next to the user\'s real session.'),
          canInstall ? h('button', {
            class: 'btn sm primary', onclick: async (e) => {
              e.target.disabled = true;
              try {
                const r = await runTask(`/api/devices/${id}/apps/vdesktop`, {}, (sec) => { e.target.replaceChildren(h('span', { class: 'spin' }), ` Setting up… ${sec}s`); });
                if (r.error) modal({ title: 'Virtual desktop failed', size: 'wide', body: h('div', h('p', badge(r.error, 'crit')), h('pre', r.output || '')), actions: [{ label: 'Close' }] });
                else { toast('Virtual desktop ready', 'ok'); remote(el, ctx); return; }
              } catch (err) { toastErr(err); }
              e.target.disabled = false; e.target.textContent = 'Set up virtual desktop';
            },
          }, 'Set up virtual desktop') : null));
      vncHint.classList.add('hidden');
    } else {
      if (vncInfo.configured) { vport.value = vncInfo.port; vpass.value = vncInfo.password; } else { vport.value = 5900; vpass.value = ''; }
      mount(vdHint);
      vncHint.classList.remove('hidden');
    }
  };
  const modeSel = isLinux ? segmented([['physical', 'Physical screen'], ['virtual', 'Virtual desktop']], vmode, (v) => { vmode = v; applyMode(); }) : null;
  if (isLinux && vd.configured && !vncInfo.configured) { vmode = 'virtual'; }

  applyMode();
  if (modeSel && vmode === 'virtual') modeSel.querySelectorAll('button')[1].click();
  mount(el,
    h('div', { class: 'card' }, h('h2', 'Reachable services'), h('p', { class: 'muted small' }, 'Check which ports the agent can reach — on the device itself (127.0.0.1) or any host on its LAN (jump-box style).'),
      h('div', { class: 'row' }, host, h('button', { class: 'btn', onclick: scan }, 'Check common ports')), h('div', { style: { marginTop: '10px' } }, scanOut)),
    h('div', { class: 'card' }, h('h2', 'Remote desktop in the browser (VNC)'),
      h('p', { class: 'muted small' }, 'Tunnels VNC through the agent\'s outbound connection — no port forwarding. Needs a VNC server on the target (e.g. TigerVNC, x11vnc, macOS Screen Sharing, TightVNC/UltraVNC on Windows).'),
      modeSel ? h('div', { style: { marginBottom: '8px' } }, modeSel) : null,
      vncHint, vdHint,
      h('div', { class: 'row' }, vhost, vport, vpass, h('button', { class: 'btn primary', onclick: vnc }, 'Connect'),
        h('button', { class: 'btn', onclick: () => rfb && rfb.sendCtrlAltDel() }, 'Send Ctrl+Alt+Del'),
        h('button', { class: 'btn', onclick: () => screen.requestFullscreen && screen.requestFullscreen() }, '⤢ Fullscreen')),
      h('div', { style: { marginTop: '10px' } }, screen), clipBar),
    h('div', { class: 'card' }, h('h2', 'Native clients (RDP, SSH, SMB, web UIs…)'),
      h('p', { class: 'muted small' }, 'Run the agent binary on your own computer as a tunnel client. Create an API token under Profile. Works with mstsc, PuTTY/OpenSSH, WinSCP, browsers, etc.'),
      h('div', { class: 'row' }, h('span', 'Service'), tport, h('span', 'on'), thost, h('span', 'local port'), lport), h('div', { style: { marginTop: '10px' } }, cmdOut)));
}

// ---------- alerts ----------
async function alerts(el, ctx) {
  const rows = await get(`/api/alerts?status=all&device=${ctx.id}`);
  mount(el, h('div', { class: 'card' }, table({
    rows, emptyText: 'No alerts for this device',
    columns: [
      { key: 'severity', label: 'Severity', render: (a) => badge(a.severity, a.severity) },
      { key: 'status', label: 'Status', render: (a) => badge(a.status, a.status === 'resolved' ? 'ok' : a.status === 'ack' ? 'info' : 'crit') },
      { key: 'message', label: 'Message' }, { key: 'opened_at', label: 'Opened', render: (a) => fmtTime(a.opened_at) },
      { key: 'resolved_at', label: 'Resolved', render: (a) => a.resolved_at ? fmtTime(a.resolved_at) : '' },
      {
        key: 'x', label: '', sort: false, render: (a) => a.status !== 'resolved' && ctx.P('alerts.ack') ? h('span', { class: 'row' },
          a.status === 'open' ? h('button', { class: 'btn sm', onclick: async () => { await post(`/api/alerts/${a.id}/ack`); alerts(el, ctx); } }, 'Ack') : null,
          h('button', { class: 'btn sm', onclick: async () => { await post(`/api/alerts/${a.id}/resolve`); alerts(el, ctx); } }, 'Resolve')) : '',
      },
    ],
  }).el));
}

// ---------- settings ----------
async function settings(el, ctx) {
  const { d, id, P, info } = ctx;
  await loadGroups();
  const cards = [];
  if (P('devices.edit')) {
    const name = h('input', { value: d.name });
    const notes = h('textarea', {}, d.notes || '');
    const tags = h('input', { value: (d.tags || []).join(', '), placeholder: 'comma separated' });
    const parents = state.devices.filter((x) => x.id !== id);
    const parent = select([['', '— none —'], ...parents.map((x) => [x.id, `${x.name} (${x.kind})`])], d.parent_id || '');
    const custom = state.groups.filter((g) => !g.auto_kind);
    const gcb = custom.map((g) => ({ g, cb: checkbox(g.name, d.groups.includes(g.id)) }));
    cards.push(h('div', { class: 'card' }, h('h2', 'General'), field('Display name', name), field('Tags', tags), field('Notes', notes),
      field('Parent device', parent, d.parent_auto ? 'Currently linked automatically (VM/container detected on that host). Choosing a parent here overrides it.' : 'BMC → host OS → VMs/containers'),
      field('Groups', h('div', { class: 'row', style: { gap: '4px 16px' } }, gcb.map((x) => x.cb.el), custom.length ? null : h('span', { class: 'muted small' }, 'No custom groups yet')),
        'Automatic type groups (IPMI / Host / VM / Container) are managed for you.'),
      h('button', {
        class: 'btn primary', onclick: async () => {
          try {
            await patch('/api/devices/' + id, { name: name.value, notes: notes.value, tags: tags.value.split(',').map((t) => t.trim()).filter(Boolean), parent_id: parent.value, groups: gcb.filter((x) => x.cb.input.checked).map((x) => x.g.id) });
            toast('Saved', 'ok'); await loadDevices();
          } catch (e) { toastErr(e); }
        },
      }, 'Save')));
  }
  if (P('ipmi.manage') && d.kind === 'bmc') {
    const addr = h('input', { value: d.ipmi_address });
    const port = h('input', { type: 'number', value: d.ipmi_port || '' });
    const user = h('input', { value: d.ipmi_user, autocomplete: 'off' });
    const pass = h('input', { type: 'password', placeholder: d.has_ipmi_password ? '(unchanged)' : '', autocomplete: 'new-password' });
    const proto = select([['auto', 'Auto'], ['redfish', 'Redfish'], ['lanplus', 'IPMI lanplus'], ['lan', 'IPMI lan'], ['local', 'In-band']], d.ipmi_protocol || 'auto');
    const proxy = select(state.devices.filter((x) => x.kind !== 'bmc').map((x) => [x.id, x.name]), d.ipmi_proxy_id);
    cards.push(h('div', { class: 'card' }, h('h2', 'BMC connection'), h('div', { class: 'grid g2' }, h('div', field('Address', addr), field('Port', port), field('Protocol', proto)), h('div', field('Username', user), field('Password', pass), field('Proxy agent', proxy))),
      h('button', { class: 'btn primary', onclick: async () => { try { await patch('/api/devices/' + id, { ipmi_address: addr.value, ipmi_port: Number(port.value) || 0, ipmi_user: user.value, ipmi_password: pass.value, ipmi_protocol: proto.value, ipmi_proxy_id: proxy.value }); toast('Saved', 'ok'); } catch (e) { toastErr(e); } } }, 'Save')));
  }
  if (d.kind === 'host' && can('ipmi.manage') && ctx.parent?.kind !== 'bmc') {
    cards.push(h('div', { class: 'card' }, h('h2', 'BMC for this host'), h('p', { class: 'muted small' }, 'Link this server\'s iDRAC / iLO / XClarity / IPMI to get power control, sensors and SOL. If the host has /dev/ipmi0 you can also use in-band access through this agent.'),
      h('button', { class: 'btn', onclick: () => addBMCDialog(id) }, '+ Add BMC for this host')));
  }
  if (d.kind !== 'bmc') {
    const pol = info.policy.features || {};
    cards.push(h('div', { class: 'card' }, h('h2', 'Agent'),
      h('dl', { class: 'kv' }, h('dt', 'Version'), h('dd', d.agent_version || '–', agentOutdated(d) ? [' ', badge(`outdated — server is ${state.meta.version}`, 'warn')] : [' ', badge('up to date', 'ok')]), h('dt', 'Transport'), h('dd', ctx.online ? info.connection.transport : 'offline'),
        h('dt', 'Policy'), h('dd', `metrics every ${info.policy.metrics_interval}s, transport ${info.policy.transport || 'auto'}`)),
      h('h3', { style: { marginTop: '12px' } }, 'Features'),
      table({
        rows: state.meta.features.map((f) => ({ ...f, id: f.key })), columns: [
          { key: 'key', label: 'Feature', render: (f) => h('b', f.key) },
          { key: 'built', label: 'Compiled in', render: (f) => (d.features || []).includes(f.key) ? badge('yes', 'ok') : badge('no') },
          { key: 'policy', label: 'Policy', render: (f) => f.key === 'metrics' || pol[f.key] ? badge('allowed', 'ok') : badge('disabled', 'warn') },
          { key: 'local', label: 'Local', render: (f) => (d.local_disabled || []).includes(f.key) ? badge('hard-disabled', 'crit') : '' },
          { key: 'desc', label: '', render: (f) => h('span', { class: 'small muted' }, f.desc) },
        ],
      }).el,
      P('agent.manage') ? h('div', { class: 'row', style: { marginTop: '12px' } },
        h('button', { class: 'btn', disabled: !ctx.online, onclick: async () => { try { toast('Building & sending update…'); await runTask(`/api/devices/${id}/agent/update`); toast('Update sent — agent will restart', 'ok'); } catch (e) { toastErr(e); } } }, 'Update agent'),
        h('button', { class: 'btn', disabled: !ctx.online, onclick: async () => { try { await post(`/api/devices/${id}/agent/restart`); toast('Restarting agent', 'ok'); } catch (e) { toastErr(e); } } }, 'Restart agent'),
        h('button', { class: 'btn', disabled: !ctx.online, onclick: async () => { await post(`/api/devices/${id}/agent/policy`); toast('Policy pushed', 'ok'); } }, 'Push policy'),
        h('button', { class: 'btn danger', disabled: !ctx.online, onclick: async () => { if (await confirmDlg('Uninstall the agent from this device? It will go offline permanently.', { danger: true, okLabel: 'Uninstall' })) { await post(`/api/devices/${id}/agent/uninstall`); toast('Uninstall sent', 'ok'); } } }, 'Uninstall agent')) : null));
  }
  mount(el, h('div', { class: 'grid g2' }, cards));
}

// ---------- quick install ----------
async function quickInstall(el, ctx) {
  const { id } = ctx;
  let cat;
  try { cat = await rpc(id, 'apps.catalog'); } catch (e) {
    return mount(el, errorBox(new Error(/not supported/.test(e.message) ? 'This agent is too old for Quick install — update it from Settings → Update agent.' : e.message)));
  }
  const install = async (a, btn) => {
    btn.disabled = true; btn.replaceChildren(h('span', { class: 'spin' }), ' Installing…');
    try {
      const r = await runTask(`/api/devices/${id}/apps/${a.id}`, {}, (s) => { btn.replaceChildren(h('span', { class: 'spin' }), ` Installing… ${s}s`); });
      if (r.error) modal({ title: `${a.name}: failed`, size: 'wide', body: h('div', h('p', badge(r.error, 'crit')), h('pre', r.output || '(no output)')), actions: [{ label: 'Close' }] });
      else {
        modal({
          title: `${a.name} installed`, size: 'wide', body: h('div', { class: 'stack' },
            a.id === 'vnc' ? h('p', 'Open ', h('a', { href: `#/devices/${id}/remote` }, 'Remote access'), ' and click Connect — port and password are filled in automatically.') : null,
            h('details', h('summary', { class: 'small muted' }, 'Output'), h('pre', r.output || ''))), actions: [{ label: 'OK', class: 'primary' }],
        });
      }
    } catch (e) { toastErr(e); }
    quickInstall(el, ctx);
  };
  mount(el, h('div', { class: 'card' }, h('h2', 'Quick install'),
    h('p', { class: 'muted small' }, 'Installs and configures common tools on this device in one click. Runs as root / SYSTEM in the background.'),
    table({
      rows: cat.map((a) => ({ ...a, id: a.id })), columns: [
        { key: 'name', label: 'Application', render: (a) => h('span', h('b', a.name), h('div', { class: 'small muted' }, a.description), a.note ? h('div', { class: 'small muted' }, a.note) : null) },
        { key: 'installed', label: 'Status', render: (a) => a.installed ? badge('installed / running', 'ok') : a.supported ? badge('not installed') : badge('not available', 'warn') },
        {
          key: 'x', label: '', sort: false, render: (a) => a.supported && ctx.online ? h('button', {
            class: 'btn sm ' + (a.installed ? '' : 'primary'), onclick: (e) => install(a, e.target),
          }, a.installed ? (a.id === 'vnc' ? 'Reinstall / reset password' : 'Reinstall') : 'Install') : '',
        },
      ],
    }).el));
}
