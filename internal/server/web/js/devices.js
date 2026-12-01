import {
  state, get, post, put, patch, del, h, mount, can, canGlobal, on, toast, toastErr, field, select, checkbox, modal, confirmDlg,
  agentOutdated, fmtAgo, fmtPct, statusDot, kindTag, badge, table, loadGroups, loadDevices, osName, meter, segmented, empty,
} from './core.js';

const KINDS = [['', 'All kinds'], ['bmc', 'IPMI / BMC'], ['host', 'Host OS'], ['vm', 'Virtual machines'], ['container', 'Containers']];

// order devices as a tree: BMC -> host OS -> VMs / containers
function treeOrder(devs) {
  const byParent = new Map();
  const ids = new Set(devs.map((d) => d.id));
  devs.forEach((d) => {
    const p = d.parent_id && ids.has(d.parent_id) ? d.parent_id : '';
    if (!byParent.has(p)) byParent.set(p, []);
    byParent.get(p).push(d);
  });
  const out = [];
  const walk = (p, depth, seen) => {
    for (const d of (byParent.get(p) || [])) {
      if (seen.has(d.id)) continue;
      seen.add(d.id);
      out.push({ ...d, _depth: depth });
      walk(d.id, depth + 1, seen);
    }
  };
  walk('', 0, new Set());
  return out;
}

export async function devicesPage(c, params) {
  await Promise.all([loadGroups(), loadDevices()]);
  const f = { q: params.get('q') || '', kind: params.get('kind') || '', group: Number(params.get('group')) || 0, status: '', os: '', view: 'tree' };
  const listEl = h('div');
  const bulkBar = h('div', { class: 'row hidden', style: { marginBottom: '10px' } });
  let tbl;

  const filtered = () => {
    let ds = state.devices;
    if (f.group) {
      const gids = new Set(descendants(f.group));
      ds = ds.filter((d) => d.groups.some((g) => gids.has(g)));
    }
    if (f.kind) ds = ds.filter((d) => d.kind === f.kind);
    if (f.status) ds = ds.filter((d) => (f.status === 'online') === d.online);
    if (f.os) ds = ds.filter((d) => d.os === f.os);
    if (f.q) {
      const q = f.q.toLowerCase();
      ds = ds.filter((d) => [d.name, d.hostname, d.platform, ...(d.ips || []), ...(d.tags || [])].join(' ').toLowerCase().includes(q));
    }
    return f.view === 'tree' && !f.q ? treeOrder(ds) : ds;
  };

  const render = () => {
    const rows = filtered();
    tbl = table({
      rows, selectable: can('devices.edit') || can('devices.delete') || can('agent.manage'),
      emptyText: state.devices.length ? 'No devices match the filters' : 'No devices yet — deploy an agent to get started.',
      onRow: (d) => { location.hash = '#/devices/' + d.id; },
      tall: true,
      columns: [
        { key: 'online', label: '', render: (d) => statusDot(d.online), sort: (d) => (d.online ? 0 : 1) },
        {
          key: 'name', label: 'Name', render: (d) => h('span', { class: 'nowrap' },
            d._depth ? h('span', { class: 'tree-indent', style: { width: (d._depth * 18) + 'px' } }, '└') : null,
            h('a', { href: '#/devices/' + d.id }, d.name), d.open_alerts ? [' ', badge('⚠ ' + d.open_alerts, 'crit')] : null),
        },
        { key: 'kind', label: 'Type', render: (d) => kindTag(d.kind) },
        { key: 'os', label: 'OS', render: (d) => h('span', { class: 'small' }, osName(d)) },
        { key: 'ips', label: 'IP', render: (d) => h('span', { class: 'small mono' }, d.kind === 'bmc' ? d.ipmi_address : (d.ips || []).filter((i) => !i.includes(':')).slice(0, 2).join(', ')) },
        { key: 'cpu', label: 'CPU', sort: (d) => d.latest?.cpu || 0, render: (d) => d.online && d.kind !== 'bmc' ? meter(d.latest?.cpu) : '' },
        { key: 'mem', label: 'RAM', sort: (d) => d.latest?.mem_pct || 0, render: (d) => d.online && d.kind !== 'bmc' ? meter(d.latest?.mem_pct) : '' },
        { key: 'disk', label: 'Disk', sort: (d) => d.latest?.disk_pct || 0, render: (d) => d.online && d.kind !== 'bmc' ? meter(d.latest?.disk_pct) : '' },
        { key: 'last_seen', label: 'Last seen', render: (d) => d.kind === 'bmc' ? (d.ipmi_state ? badge('power ' + d.ipmi_state, d.ipmi_state === 'on' ? 'ok' : '') : badge('unreachable')) : (d.online ? badge(d.transport || 'online', 'ok') : h('span', { class: 'small muted' }, fmtAgo(d.last_seen))) },
        { key: 'agent_version', label: 'Agent', render: (d) => agentOutdated(d) ? badge('outdated ' + d.agent_version.split('+')[0], 'warn') : h('span', { class: 'small muted', title: d.agent_version }, (d.agent_version || '').split('+')[0]) },
      ],
    });
    tbl.onSelect = (sel) => drawBulk(sel);
    mount(listEl, tbl.el);
    drawBulk(tbl.selected);
  };

  const drawBulk = (sel) => {
    bulkBar.classList.toggle('hidden', !sel.size);
    if (!sel.size) return;
    const custom = state.groups.filter((g) => !g.auto_kind);
    const gsel = select(custom.map((g) => [g.id, g.name]), '');
    const bulk = async (action, extra = {}) => {
      try {
        const r = await post('/api/devices/bulk', { device_ids: [...sel], action, ...extra });
        const bad = Object.entries(r).filter(([, v]) => v !== 'ok');
        toast(bad.length ? `${bad.length} failed: ${bad[0][1]}` : 'Done', bad.length ? 'error' : 'ok');
        await loadDevices(); render();
      } catch (e) { toastErr(e); }
    };
    mount(bulkBar, h('b', `${sel.size} selected`),
      can('devices.edit') && custom.length ? [gsel, h('button', { class: 'btn sm', onclick: () => bulk('add_group', { group_id: Number(gsel.value) }) }, 'Add to group'),
        h('button', { class: 'btn sm', onclick: () => bulk('remove_group', { group_id: Number(gsel.value) }) }, 'Remove from group')] : null,
      can('agent.manage') ? [h('button', { class: 'btn sm', onclick: () => bulk('update_agent') }, 'Update agents'), h('button', { class: 'btn sm', onclick: () => bulk('restart_agent') }, 'Restart agents')] : null,
      can('scripts.run') ? h('button', { class: 'btn sm', onclick: () => { location.hash = '#/automation/run?devices=' + [...sel].join(','); } }, 'Run script…') : null,
      can('devices.delete') ? h('button', {
        class: 'btn sm danger', onclick: async () => {
          if (await confirmDlg(`Remove ${sel.size} device(s) from PoskillRMM? Agents will keep running until uninstalled.`, { danger: true, okLabel: 'Remove' })) bulk('delete');
        },
      }, 'Remove') : null);
  };

  const groupList = h('div', { class: 'card grouplist' });
  const drawGroups = () => {
    const item = (id, name, count, color, depth = 0) => h('a', {
      class: f.group === id ? 'active' : '', style: { paddingLeft: (8 + depth * 14) + 'px' },
      onclick: () => { f.group = id; drawGroups(); render(); },
    }, h('span', color ? h('span', { class: 'swatch', style: { background: color } }) : null, name), h('span', { class: 'muted small' }, count));
    const tree = [];
    const walk = (pid, depth) => state.groups.filter((g) => (g.parent_id || 0) === pid).forEach((g) => { tree.push(item(g.id, g.name, g.count, g.color, depth)); walk(g.id, depth + 1); });
    walk(0, 0);
    mount(groupList, h('h3', 'Groups'), item(0, 'All devices', state.devices.length), tree,
      canGlobal('groups.manage') ? h('div', { style: { marginTop: '8px' } }, h('a', { href: '#/groups', class: 'small' }, 'Manage groups & policies →')) : null);
  };
  drawGroups();

  const search = h('input', { class: 'search', placeholder: 'Search name, IP, OS, tag…', value: f.q, oninput: (e) => { f.q = e.target.value; render(); } });
  const filters = h('div', { class: 'row', style: { marginBottom: '12px' } }, search,
    select(KINDS, f.kind, { onchange: (e) => { f.kind = e.target.value; render(); } }),
    select([['', 'Any status'], ['online', 'Online'], ['offline', 'Offline']], '', { onchange: (e) => { f.status = e.target.value; render(); } }),
    select([['', 'Any OS'], ['linux', 'Linux'], ['windows', 'Windows'], ['darwin', 'macOS'], ['freebsd', 'FreeBSD']], '', { onchange: (e) => { f.os = e.target.value; render(); } }),
    segmented([['tree', 'Tree'], ['flat', 'Flat']], f.view, (v) => { f.view = v; render(); }));

  c.setActions(
    can('ipmi.manage') ? h('button', { class: 'btn', onclick: () => addBMCDialog() }, '+ Add BMC') : null,
    canGlobal('agent.deploy') ? h('a', { class: 'btn primary', href: '#/deploy' }, '+ Deploy agent') : null);
  mount(c.content, h('div', { class: 'split' }, groupList, h('div', { class: 'card' }, filters, bulkBar, listEl)));
  render();

  let t;
  const refresh = () => { clearTimeout(t); t = setTimeout(async () => { await loadDevices(); render(); }, 800); };
  on(listEl, 'device.online', refresh);
  on(listEl, 'device.offline', refresh);
  on(listEl, 'device.updated', refresh);
  on(listEl, 'device.deleted', refresh);
  let mt;
  on(listEl, 'metrics', (e) => {
    const d = state.devices.find((x) => x.id === e.device_id);
    if (d) { d.latest = e.data; clearTimeout(mt); mt = setTimeout(render, 2000); }
  });
}

function descendants(id) {
  const out = [id];
  for (let i = 0; i < out.length; i++) state.groups.filter((g) => g.parent_id === out[i]).forEach((g) => out.push(g.id));
  return out;
}

export function addBMCDialog(hostId) {
  const proxies = state.devices.filter((d) => d.kind !== 'bmc' && JSON.stringify(d.features || []).includes('ipmi'));
  const hosts = state.devices.filter((d) => d.kind === 'host');
  const name = h('input', { placeholder: 'e.g. r740-01 iDRAC' });
  const addr = h('input', { placeholder: '10.0.10.21 (leave empty for in-band)' });
  const port = h('input', { type: 'number', placeholder: 'default' });
  const user = h('input', { value: 'ADMIN', autocomplete: 'off' });
  const pass = h('input', { type: 'password', autocomplete: 'new-password' });
  const proto = select([['auto', 'Auto (fastest working)'], ['redfish', 'Redfish (HTTPS REST)'], ['lanplus', 'IPMI v2.0 lanplus'], ['lan', 'IPMI v1.5 lan'], ['local', 'In-band (host\'s own BMC)']], 'auto');
  const proxy = select(proxies.map((d) => [d.id, `${d.name} ${d.online ? '' : '(offline)'}`]), hostId || '');
  const host = select([['', '— none —'], ...hosts.map((d) => [d.id, d.name])], hostId || '');
  modal({
    title: 'Add IPMI / BMC', size: 'wide',
    body: h('div', h('p', { class: 'muted small' }, 'BMCs are reached through an agent on the same network (no port forwards). The proxy agent must have the IPMI feature; ipmitool is needed for lanplus/lan/SOL, Redfish works without it. Credentials are encrypted at rest and never sent to browsers.'),
      h('div', { class: 'grid g2' },
        h('div', field('Name', name), field('BMC address', addr), field('Port', port, 'Redfish: 443, IPMI: 623'), field('Protocol', proto)),
        h('div', field('Username', user), field('Password', pass), field('Proxy agent', proxy, proxies.length ? 'Agent that talks to the BMC' : 'No agents with the IPMI feature yet'), field('Managed host (optional)', host, 'Nests the host OS under this BMC in the device tree')))),
    actions: [{ label: 'Cancel' }, {
      label: 'Add BMC', class: 'primary', onClick: async () => {
        const r = await post('/api/devices/bmc', { name: name.value, address: addr.value.trim(), port: Number(port.value) || 0, username: user.value, password: pass.value, protocol: proto.value, proxy_id: proxy.value, host_id: host.value });
        await loadDevices();
        location.hash = '#/devices/' + r.id + '/ipmi';
      },
    }],
  });
}

// ---------- groups & policies ----------
export async function groupsPage(c) {
  await Promise.all([loadGroups(), loadDevices()]);
  const meta = state.meta;
  const manage = canGlobal('groups.manage');
  const def = await get('/api/policy/default');

  const policyEditor = (pol, isDefault) => {
    pol = JSON.parse(JSON.stringify(pol || {}));
    pol.features = pol.features || {};
    const el = h('div');
    const feats = meta.features.filter((f) => f.key !== 'metrics').map((f) => {
      const cur = pol.features[f.key];
      if (isDefault) {
        const cb = checkbox(f.key, cur !== false && cur !== undefined ? cur : false, { disabled: !manage, onchange: (e) => { pol.features[f.key] = e.target.checked; } }, f.desc);
        return cb.el;
      }
      const s = select([['', 'inherit'], ['off', 'disable']], cur === false ? 'off' : '', { disabled: !manage, onchange: (e) => { if (e.target.value === 'off') pol.features[f.key] = false; else delete pol.features[f.key]; } });
      return h('div', { class: 'row', style: { justifyContent: 'space-between', borderBottom: '1px solid var(--border)', padding: '4px 0' } }, h('span', h('b', f.key), ' ', h('span', { class: 'muted small' }, f.desc)), s);
    });
    const num = (k, ph) => h('input', { type: 'number', value: pol[k] || '', placeholder: ph, disabled: !manage, oninput: (e) => { pol[k] = Number(e.target.value) || 0; } });
    mount(el,
      h('h3', isDefault ? 'Features enabled by default' : 'Feature overrides (disabling wins over other groups)'), h('div', { class: 'stack' }, feats),
      h('div', { class: 'grid g3', style: { marginTop: '12px' } },
        field('Metrics interval (s)', num('metrics_interval', isDefault ? '15' : 'inherit'), 'Shortest interval among groups wins'),
        field('Inventory refresh (s)', num('inventory_interval', isDefault ? '3600' : 'inherit')),
        field('Auto speed test every (hours)', num('speedtest_interval_hours', isDefault ? '0 = off' : 'inherit')),
        field('Agent transport', select([['auto', isDefault ? 'Auto (WebSocket, fall back to HTTPS)' : 'inherit'], ['wss', 'WebSocket only'], ['https', 'HTTPS long-poll only']], pol.transport || 'auto', { disabled: !manage, onchange: (e) => { pol.transport = e.target.value; } })),
        field('Speed test server', select([['auto', isDefault ? 'Auto (Cloudflare, fall back to RMM server)' : 'inherit'], ['cloudflare', 'Cloudflare (internet)'], ['server', 'This RMM server']], pol.speedtest_provider || 'auto', { disabled: !manage, onchange: (e) => { pol.speedtest_provider = e.target.value; } }))));
    return { el, value: () => pol };
  };

  const editGroup = (g) => {
    g = g || { name: '', kind: 'custom', description: '', parent_id: 0, policy: {}, color: '#2563eb' };
    const name = h('input', { value: g.name });
    const desc = h('input', { value: g.description });
    const kind = select([['custom', 'Custom'], ['host', 'Host OS'], ['vm', 'VMs'], ['container', 'Containers'], ['bmc', 'IPMI / BMC'], ['site', 'Site / location'], ['customer', 'Customer']], g.kind);
    const parent = select([[0, '— top level —'], ...state.groups.filter((x) => x.id !== g.id).map((x) => [x.id, x.name])], g.parent_id || 0);
    const color = h('input', { type: 'color', value: g.color || '#2563eb' });
    const pe = policyEditor(g.policy, false);
    modal({
      title: g.id ? 'Edit group' : 'New group', size: 'wide',
      body: h('div', h('div', { class: 'grid g2' }, h('div', field('Name', name), field('Description', desc)), h('div', field('Type', kind), field('Parent group', parent, 'Permissions and policies on a parent apply to sub-groups'), field('Colour', color))),
        g.auto_kind ? h('p', { class: 'muted small' }, `Devices of type "${g.auto_kind}" join this group automatically.`) : null, h('hr'), pe.el),
      actions: [{ label: 'Cancel' }, {
        label: 'Save', class: 'primary', onClick: async () => {
          const body = { name: name.value, description: desc.value, kind: kind.value, parent_id: Number(parent.value), color: color.value, policy: pe.value() };
          if (g.id) await patch('/api/groups/' + g.id, body); else await post('/api/groups', body);
          toast('Saved', 'ok'); groupsPage(c);
        },
      }],
    });
  };

  const defEd = policyEditor(def, true);
  c.setActions(manage ? h('button', { class: 'btn primary', onclick: () => editGroup() }, '+ New group') : null);
  const rows = [];
  const walk = (pid, depth) => state.groups.filter((g) => (g.parent_id || 0) === pid).forEach((g) => { rows.push({ ...g, _depth: depth }); walk(g.id, depth + 1); });
  walk(0, 0);
  mount(c.content,
    h('div', { class: 'card' }, h('h2', 'Device groups'),
      h('p', { class: 'muted small' }, 'Group devices any way you like (e.g. IPMI → Host OS → VM/container, sites, customers). Groups can be nested. Roles can be scoped to groups, and each group can restrict agent features.'),
      table({
        rows, emptyText: 'No groups',
        columns: [
          { key: 'name', label: 'Name', render: (g) => h('span', h('span', { class: 'tree-indent', style: { width: (g._depth * 18) + 'px' } }), h('span', { class: 'swatch', style: { background: g.color, display: 'inline-block', width: '9px', height: '9px', borderRadius: '2px', marginRight: '6px' } }), h('a', { href: '#/devices?group=' + g.id }, g.name)) },
          { key: 'kind', label: 'Type', render: (g) => g.auto_kind ? badge('auto: ' + g.auto_kind, 'accent') : g.kind },
          { key: 'description', label: 'Description' },
          { key: 'count', label: 'Devices' },
          { key: 'policy', label: 'Disabled features', sort: false, render: (g) => Object.entries(g.policy?.features || {}).filter(([, v]) => !v).map(([k]) => badge(k, 'warn')) },
          {
            key: 'x', label: '', sort: false, render: (g) => manage ? h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
              h('button', { class: 'btn sm', onclick: () => editGroup(g) }, 'Edit'),
              h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete group "${g.name}"? Devices are not deleted.`, { danger: true })) { await del('/api/groups/' + g.id); groupsPage(c); } } }, 'Delete')) : '',
          },
        ],
      }).el),
    h('div', { class: 'card' }, h('h2', 'Default agent policy'),
      h('p', { class: 'muted small' }, 'Applies to every device. Groups can only disable features on top of this. Features can additionally be compiled out of an agent (Deploy Agents) or hard-disabled locally on the device.'),
      defEd.el, manage ? h('button', { class: 'btn primary', onclick: async () => { try { await put('/api/policy/default', defEd.value()); toast('Default policy saved and pushed to agents', 'ok'); } catch (e) { toastErr(e); } } }, 'Save default policy') : null));
}
