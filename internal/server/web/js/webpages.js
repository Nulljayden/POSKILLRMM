import { state, get, post, put, del, h, mount, can, toast, toastErr, field, select, modal, confirmDlg, badge, table, statusDot, copyBtn, download, loadDevices, errorBox } from './core.js';

const PRESETS = [
  ['', 'Custom…'], ['https|8006|/', 'Proxmox VE (8006)'], ['https|443|/', 'TrueNAS / HTTPS (443)'], ['http|80|/', 'HTTP (80)'],
  ['https|9443|/', 'Portainer (9443)'], ['http|8123|/', 'Home Assistant (8123)'], ['https|9090|/', 'Cockpit (9090)'],
  ['http|3000|/', 'Grafana (3000)'], ['http|9000|/', 'MinIO / Portainer (9000)'], ['http|8080|/', 'Web app (8080)'],
  ['http|81|/', 'Nginx Proxy Manager (81)'], ['http|32400|/web', 'Plex (32400)'], ['http|8096|/', 'Jellyfin (8096)'],
];

export const localURL = (w) => `${w.scheme}://127.0.0.1:${w.local_port}${w.path || '/'}`;

export function editWebDialog(deviceId, w, done) {
  w = w || { name: '', scheme: 'http', host: '127.0.0.1', port: '', path: '/', local_port: 0 };
  const name = h('input', { value: w.name, placeholder: 'e.g. Portainer' });
  const scheme = select([['http', 'http'], ['https', 'https']], w.scheme);
  const host = h('input', { value: w.host, class: 'mono' });
  const port = h('input', { type: 'number', value: w.port, style: { width: '110px' } });
  const path = h('input', { value: w.path, class: 'mono' });
  const lport = h('input', { type: 'number', value: w.local_port || '', placeholder: 'auto', style: { width: '110px' } });
  const preset = select(PRESETS, '', {
    onchange: (e) => {
      if (!e.target.value) return;
      const [sc, pt, pa] = e.target.value.split('|');
      scheme.value = sc; port.value = pt; path.value = pa;
      if (!name.value) name.value = e.target.selectedOptions[0].textContent.replace(/ \(.*/, '');
    },
  });
  modal({
    title: w.id ? 'Edit web page' : 'Add web page', size: 'wide',
    body: h('div', w.id ? null : field('Preset', preset),
      h('div', { class: 'grid g2' },
        h('div', field('Name', name), field('Protocol', scheme), field('Host (as seen from the device)', host, '127.0.0.1 = the device itself. Use a container / VM IP to reach it through its host.')),
        h('div', field('Port', port), field('Path', path), field('Local port on your computer', lport, 'Used by the connector: open http(s)://127.0.0.1:<this port>. Leave empty to pick automatically.')))),
    actions: [{ label: 'Cancel' }, {
      label: 'Save', class: 'primary', onClick: async () => {
        const b = { name: name.value, scheme: scheme.value, host: host.value.trim(), port: Number(port.value), path: path.value || '/', local_port: Number(lport.value) || 0 };
        if (w.id) await put('/api/web-services/' + w.id, b); else await post(`/api/devices/${deviceId}/web-services`, b);
        toast('Saved', 'ok'); done();
      },
    }],
  });
}

async function openInBrowser(w) {
  const win = window.open('about:blank', '_blank'); // open synchronously to avoid popup blockers
  try {
    const r = await post(`/api/web-services/${w.id}/open`);
    if (win) win.location = r.url; else location.href = r.url;
  } catch (e) { if (win) win.close(); toastErr(e); }
}

export function webTable(list, info, { showDevice, onChange }) {
  return table({
    rows: list, emptyText: 'No web pages yet',
    columns: [
      showDevice ? { key: 'device_name', label: 'Device', render: (w) => h('span', statusDot(w.online), ' ', h('a', { href: `#/devices/${w.device_id}/web` }, w.device_name)) } : null,
      { key: 'name', label: 'Web page', render: (w) => h('b', w.name) },
      { key: 'target', label: 'Target (from the device)', render: (w) => h('code', { class: 'small' }, `${w.scheme}://${w.host}:${w.port}${w.path}`) },
      { key: 'local_port', label: 'On your computer (connector)', render: (w) => h('span', { class: 'row', style: { flexWrap: 'nowrap' } }, h('code', { class: 'small' }, localURL(w)), copyBtn(localURL(w))) },
      {
        key: 'x', label: '', sort: false, render: (w) => h('span', { class: 'row', style: { justifyContent: 'flex-end', flexWrap: 'nowrap' } },
          info.proxy ? h('button', { class: 'btn sm primary', disabled: !w.online, onclick: () => openInBrowser(w) }, '↗ Open') : null,
          can('devices.edit') ? h('button', { class: 'btn sm', onclick: () => editWebDialog(w.device_id, w, onChange) }, 'Edit') : null,
          can('devices.edit') ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Remove web page "${w.name}"?`, { danger: true })) { await del('/api/web-services/' + w.id); onChange(); } } }, 'Remove') : null),
      },
    ].filter(Boolean),
  }).el;
}

export function connectorCard() {
  const plat = navigator.userAgent.includes('Windows') ? ['windows', 'amd64'] : navigator.userAgent.includes('Mac') ? ['darwin', 'arm64'] : ['linux', 'amd64'];
  const targets = [['windows', 'amd64', 'Windows'], ['darwin', 'arm64', 'macOS (Apple Silicon)'], ['darwin', 'amd64', 'macOS (Intel)'], ['linux', 'amd64', 'Linux x64'], ['linux', 'arm64', 'Linux ARM64']];
  const cmd = `poskill-agent connect --server ${location.origin} --api-token <YOUR_API_TOKEN>${state.meta.cert_pin ? ' --pin ' + state.meta.cert_pin : ''} --save`;
  return h('div', { class: 'card' }, h('h2', 'Use them at 127.0.0.1 on your computer'),
    h('p', { class: 'muted small' }, 'The connector runs on your PC/laptop (no install, no admin rights). It opens every web page you can access at ', h('code', 'http(s)://127.0.0.1:<port>'),
      ' and tunnels it through PoskillRMM to the device — works from anywhere, including WebSockets, logins and HTTPS services.'),
    h('div', { class: 'row' }, targets.map(([os, arch, label]) => h('button', {
      class: 'btn sm' + (os === plat[0] && arch === plat[1] ? ' primary' : ''),
      onclick: () => { toast('Preparing connector… (first download can take ~30 s)'); download(`/api/connector?os=${os}&arch=${arch}`); },
    }, '⇩ ' + label))),
    h('ol', { class: 'small', style: { paddingLeft: '18px', lineHeight: 1.7 } },
      h('li', 'Create a personal API token: ', h('a', { href: '#/profile' }, 'Profile → API tokens'), '.'),
      h('li', 'Windows: double-click the downloaded file and paste the token once (it is remembered). macOS/Linux: ', h('code', 'chmod +x'), ' it and run:'),
      h('li', { style: { listStyle: 'none' } }, h('div', { class: 'cmd' }, h('pre', cmd), copyBtn(cmd))),
      h('li', 'Keep it running and open the 127.0.0.1 links shown here (or printed by the connector). New web pages appear automatically.')));
}

export async function webPagesPage(c) {
  await loadDevices();
  const load = async () => {
    const info = await get('/api/web-services');
    mount(c.content,
      h('div', { class: 'card' }, h('h2', 'Web pages'),
        h('p', { class: 'muted small' }, 'Services running on devices (container dashboards, VM web UIs, admin panels…). Add them from a device\'s ', h('b', 'Web pages'), ' tab.'),
        info.proxy ? null : h('p', { class: 'small' }, badge('in-browser Open not configured', 'warn'), ' Set RMM_WEB_URLS (see README → Web pages) to open pages directly in the browser. The connector below always works.'),
        webTable(info.services, info, { showDevice: true, onChange: load })),
      connectorCard());
  };
  await load();
}

export async function deviceWebTab(el, ctx) {
  const load = async () => {
    let info;
    try { info = await get(`/api/devices/${ctx.id}/web-services`); } catch (e) { return mount(el, errorBox(e)); }
    mount(el, h('div', { class: 'card' },
      h('div', { class: 'row between' }, h('h2', 'Web pages on this device'),
        can('devices.edit') ? h('button', { class: 'btn primary', onclick: () => editWebDialog(ctx.id, null, load) }, '+ Add web page') : null),
      h('p', { class: 'muted small' }, 'Reach web UIs that only listen on the device (127.0.0.1) or on its private network — e.g. containers on this host. Traffic goes through the agent\'s outbound connection; nothing is exposed.'),
      info.proxy ? null : h('p', { class: 'small' }, badge('in-browser Open not configured', 'warn'), ' Use the connector below, or set RMM_WEB_URLS.'),
      webTable(info.services, info, { showDevice: false, onChange: load })), connectorCard());
  };
  await load();
}
