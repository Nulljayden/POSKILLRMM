// Core helpers: API client, DOM builder, UI widgets, formatting, charts.

export const state = { me: null, meta: null, groups: [], devices: [] };

// ---------- API ----------
export async function api(method, path, body, opts = {}) {
  const headers = {};
  if (state.me?.csrf) headers['X-CSRF-Token'] = state.me.csrf;
  let payload;
  if (body instanceof Blob || body instanceof File) {
    payload = body;
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    payload = JSON.stringify(body);
  }
  const res = await fetch(path, { method, headers, body: payload, credentials: 'same-origin' });
  if (opts.raw) return res;
  let data = null;
  const text = await res.text();
  try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!res.ok) {
    let msg = data && data.error;
    if (!msg) {
      const hint = { 502: 'server or tunnel unreachable', 503: 'server unavailable', 504: 'gateway timeout', 524: 'Cloudflare timeout', 413: 'upload too large for the proxy' }[res.status];
      msg = `HTTP ${res.status}${res.statusText ? ' ' + res.statusText : ''}${hint ? ' — ' + hint : ''}`;
    }
    if (res.status === 401 && !opts.noRedirect && !path.startsWith('/api/auth')) {
      location.hash = '#/login';
    }
    const err = new Error(msg);
    err.status = res.status;
    throw err;
  }
  return data;
}
export const get = (p, o) => api('GET', p, undefined, o);
export const post = (p, b, o) => api('POST', p, b ?? {}, o);
export const put = (p, b) => api('PUT', p, b);
export const patch = (p, b) => api('PATCH', p, b);
export const del = (p) => api('DELETE', p);
export const rpc = (id, method, params) => post(`/api/devices/${id}/rpc/${method}`, params || {});

// runTask starts a background operation (POST ...?async=1) and polls until it
// finishes, so long jobs survive proxies that cut requests at ~100 s.
export async function runTask(path, body, onTick) {
  const { task } = await post(path + (path.includes('?') ? '&' : '?') + 'async=1', body || {});
  for (;;) {
    await new Promise((r) => setTimeout(r, 2000));
    let t;
    try { t = await get('/api/tasks/' + task); } catch (e) { if (e.status === 404) throw new Error('task lost (server restarted?)'); continue; }
    if (onTick) onTick(t.elapsed);
    if (t.done) {
      if (t.error) { const e = new Error(t.error); e.status = t.status; throw e; }
      return t.result;
    }
  }
}
export const rpcAsync = (id, method, params, onTick) => runTask(`/api/devices/${id}/rpc/${method}`, params, onTick);

export function wsURL(path) {
  return (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + path;
}

// can(perm): has the permission anywhere (all devices or some groups)
export function can(perm) {
  if (!state.me) return false;
  if (state.me.superadmin) return true;
  return !!state.me.permissions?.[perm];
}
export function canGlobal(perm) {
  if (!state.me) return false;
  return state.me.superadmin || state.me.permissions?.[perm] === true;
}

// ---------- live events ----------
export const bus = new EventTarget();
let evWS = null, evRetry = 1000;
export function connectEvents() {
  if (evWS) return;
  const ws = new WebSocket(wsURL('/api/events'));
  evWS = ws;
  ws.onopen = () => { evRetry = 1000; bus.dispatchEvent(new CustomEvent('conn', { detail: true })); };
  ws.onmessage = (m) => {
    try {
      const e = JSON.parse(m.data);
      bus.dispatchEvent(new CustomEvent(e.type, { detail: e }));
      bus.dispatchEvent(new CustomEvent('*', { detail: e }));
    } catch {}
  };
  ws.onclose = () => {
    evWS = null;
    bus.dispatchEvent(new CustomEvent('conn', { detail: false }));
    if (state.me) setTimeout(connectEvents, evRetry = Math.min(evRetry * 2, 30000));
  };
}
export function disconnectEvents() { if (evWS) { const w = evWS; evWS = null; w.onclose = null; w.close(); } }

// Subscribe to bus events, automatically removed when `owner` leaves the DOM.
export function on(owner, type, fn) {
  const h = (e) => {
    if (!owner.isConnected) { bus.removeEventListener(type, h); return; }
    fn(e.detail);
  };
  bus.addEventListener(type, h);
}

// ---------- DOM ----------
export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  if (attrs && (typeof attrs !== 'object' || attrs instanceof Node || Array.isArray(attrs))) {
    children.unshift(attrs);
    attrs = null;
  }
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2).toLowerCase(), v);
    else if (k === 'class') el.className = v;
    else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = !!v;
    else if (k === 'html') el.innerHTML = v; // only used with trusted static strings
    else el.setAttribute(k, v === true ? '' : v);
  }
  append(el, children);
  return el;
}
function append(el, children) {
  for (const c of children.flat(Infinity)) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
}
export function mount(el, ...children) { el.replaceChildren(); append(el, children); return el; }
export const text = (s) => document.createTextNode(s ?? '');

// ---------- formatting ----------
export function fmtBytes(n, dec = 1) {
  if (n === null || n === undefined || isNaN(n)) return '–';
  const u = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let i = 0;
  n = Number(n);
  while (Math.abs(n) >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(i ? dec : 0)} ${u[i]}`;
}
export function fmtRate(bps) {
  if (bps === null || bps === undefined) return '–';
  const bits = bps * 8;
  if (bits >= 1e9) return (bits / 1e9).toFixed(2) + ' Gb/s';
  if (bits >= 1e6) return (bits / 1e6).toFixed(1) + ' Mb/s';
  if (bits >= 1e3) return (bits / 1e3).toFixed(0) + ' Kb/s';
  return bits.toFixed(0) + ' b/s';
}
export const fmtPct = (v) => (v === null || v === undefined || isNaN(v)) ? '–' : `${Number(v).toFixed(v < 10 ? 1 : 0)}%`;
export function fmtAgo(ts) {
  if (!ts) return 'never';
  const s = Math.floor(Date.now() / 1000 - ts);
  if (s < 0) return 'in ' + fmtDur(-s);
  if (s < 10) return 'just now';
  return fmtDur(s) + ' ago';
}
export function fmtDur(s) {
  s = Math.floor(s);
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  if (s < 86400) return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm';
  return Math.floor(s / 86400) + 'd ' + Math.floor((s % 86400) / 3600) + 'h';
}
export const fmtTime = (ts) => ts ? new Date(ts * 1000).toLocaleString() : '–';
// agentOutdated: agent's base version differs from the server's
export const agentOutdated = (d) => d.kind !== 'bmc' && d.agent_version && state.meta?.version && d.agent_version.split('+')[0] !== state.meta.version;
export const osName = (d) => d.kind === 'bmc' ? 'BMC' : [d.platform || d.os, d.platform_version].filter(Boolean).join(' ') || d.os || '–';

// ---------- widgets ----------
export function toast(msg, type = 'info') {
  let box = document.querySelector('.toasts');
  if (!box) { box = h('div', { class: 'toasts' }); document.body.append(box); }
  const t = h('div', { class: 'toast ' + type }, msg);
  box.append(t);
  setTimeout(() => t.remove(), type === 'error' ? 7000 : 3500);
}
export const toastErr = (e) => toast(e.message || String(e), 'error');

export function modal({ title, body, actions = [], size = '', onClose }) {
  const close = () => { bg.remove(); onClose && onClose(); };
  const footer = actions.length ? h('footer', actions.map((a) => h('button', {
    class: 'btn ' + (a.class || ''), onclick: async (ev) => {
      if (!a.onClick) return close();
      ev.target.disabled = true;
      try { const r = await a.onClick(); if (r !== false) close(); } catch (e) { toastErr(e); } finally { ev.target.disabled = false; }
    },
  }, a.label))) : null;
  const m = h('div', { class: 'modal ' + size },
    h('header', h('span', title), h('button', { class: 'btn ghost sm', onclick: close, 'aria-label': 'Close' }, '✕')),
    h('div', { class: 'body' }, body), footer);
  const bg = h('div', { class: 'modal-bg', onmousedown: (e) => { if (e.target === bg) close(); } }, m);
  document.body.append(bg);
  const first = m.querySelector('input,select,textarea');
  if (first) setTimeout(() => first.focus(), 30);
  return { close, el: m };
}

export function confirmDlg(message, { title = 'Confirm', okLabel = 'OK', danger = false } = {}) {
  return new Promise((resolve) => {
    let done = false;
    modal({
      title, body: h('p', { style: { margin: 0 } }, message),
      onClose: () => { if (!done) resolve(false); },
      actions: [
        { label: 'Cancel', onClick: () => { done = true; resolve(false); } },
        { label: okLabel, class: danger ? 'danger' : 'primary', onClick: () => { done = true; resolve(true); } },
      ],
    });
  });
}

export function field(label, input, help) {
  return h('div', { class: 'field' }, label ? h('label', label) : null, input, help ? h('div', { class: 'help' }, help) : null);
}
export function select(options, value, attrs = {}) {
  const s = h('select', attrs, options.map((o) => {
    const [v, l] = Array.isArray(o) ? o : (typeof o === 'object' ? [o.value, o.label] : [o, o]);
    return h('option', { value: v, selected: String(v) === String(value) }, l);
  }));
  return s;
}
export function checkbox(label, checked, attrs = {}, help) {
  const i = h('input', { type: 'checkbox', checked, ...attrs });
  return { el: h('label', { class: 'check' }, i, h('span', label, help ? h('div', { class: 'help small muted' }, help) : null)), input: i };
}

export function badge(text, cls = '') { return h('span', { class: 'badge ' + cls }, text); }
export function statusDot(on, title) { return h('span', { class: 'dot' + (on ? ' on' : ''), title: title || (on ? 'online' : 'offline') }); }
export function kindTag(k) { return h('span', { class: 'kind ' + k }, { host: 'Host', vm: 'VM', container: 'CT', bmc: 'BMC' }[k] || k); }
export function meter(pct) {
  const p = Math.max(0, Math.min(100, Number(pct) || 0));
  const cls = p >= 90 ? 'crit' : p >= 75 ? 'warn' : '';
  return h('div', { class: 'meter' }, h('div', { class: 'bar ' + cls }, h('i', { style: { width: p + '%' } })), h('span', fmtPct(pct)));
}
export function spinner() { return h('div', { class: 'loading' }, h('span', { class: 'spin' })); }
export function empty(msg) { return h('div', { class: 'empty' }, msg); }
export function errorBox(e) { return h('div', { class: 'empty' }, h('span', { class: 'badge crit' }, 'Error'), ' ', e.message || String(e)); }

// table({columns:[{key,label,render(row),sort:(row)=>val,class}], rows, onRow, selectable, empty})
export function table({ columns, rows, onRow, selectable, emptyText = 'Nothing here', rowClass, tall }) {
  let sortKey = null, sortDir = 1;
  const selected = new Set();
  const wrap = h('div', { class: 'tablewrap' + (tall ? ' tall' : '') });
  const api = { selected, el: wrap, setRows: (r) => { rows = r; render(); }, onSelect: null };
  function render() {
    let data = rows.slice();
    if (sortKey) {
      const col = columns.find((c) => c.key === sortKey);
      const fn = col.sort || ((r) => r[col.key]);
      data.sort((a, b) => {
        const x = fn(a), y = fn(b);
        return (x > y ? 1 : x < y ? -1 : 0) * sortDir;
      });
    }
    if (!data.length) { mount(wrap, empty(emptyText)); return; }
    const allBox = selectable ? h('input', {
      type: 'checkbox', checked: data.length && data.every((r) => selected.has(r.id)),
      onchange: (e) => { data.forEach((r) => e.target.checked ? selected.add(r.id) : selected.delete(r.id)); render(); api.onSelect && api.onSelect(selected); },
    }) : null;
    const thead = h('thead', h('tr', selectable ? h('th', { style: { width: '28px' } }, allBox) : null,
      columns.map((c) => h('th', {
        class: (c.sort !== false ? 'sortable ' : '') + (c.class || ''),
        onclick: () => { if (c.sort === false) return; if (sortKey === c.key) sortDir = -sortDir; else { sortKey = c.key; sortDir = 1; } render(); },
      }, c.label, sortKey === c.key ? (sortDir > 0 ? ' ▲' : ' ▼') : ''))));
    const tbody = h('tbody', data.map((r) => h('tr', {
      class: (onRow ? 'click ' : '') + (selected.has(r.id) ? 'sel ' : '') + (rowClass ? rowClass(r) : ''),
      onclick: (e) => { if (onRow && !e.target.closest('button,input,a,select')) onRow(r, e); },
    },
      selectable ? h('td', h('input', {
        type: 'checkbox', checked: selected.has(r.id),
        onchange: (e) => { e.target.checked ? selected.add(r.id) : selected.delete(r.id); e.target.closest('tr').classList.toggle('sel', e.target.checked); api.onSelect && api.onSelect(selected); },
      })) : null,
      columns.map((c) => h('td', { class: c.class || '' }, c.render ? c.render(r) : (r[c.key] ?? ''))))));
    mount(wrap, h('table', { class: 't' }, thead, tbody));
  }
  render();
  return api;
}

export function tabs(items, active, onChange, cls = '') {
  const bar = h('div', { class: 'tabs ' + cls });
  const draw = () => mount(bar, items.map((it) => h('a', {
    class: it.key === active ? 'active' : '', onclick: () => { active = it.key; draw(); onChange(it.key); },
  }, it.label)));
  draw();
  return bar;
}

export function segmented(options, value, onChange) {
  const g = h('div', { class: 'btn-group' });
  const draw = () => mount(g, options.map(([v, l]) => h('button', { class: 'btn sm' + (v === value ? ' on' : ''), onclick: () => { value = v; draw(); onChange(v); } }, l)));
  draw();
  return g;
}

export function copyBtn(textFn) {
  return h('button', {
    class: 'btn sm', onclick: async () => {
      const t = typeof textFn === 'function' ? textFn() : textFn;
      try { await navigator.clipboard.writeText(t); toast('Copied', 'ok'); } catch {
        const ta = h('textarea', { style: { position: 'fixed', opacity: 0 } }, t); document.body.append(ta); ta.select(); document.execCommand('copy'); ta.remove(); toast('Copied', 'ok');
      }
    },
  }, 'Copy');
}

export function download(url) {
  const a = h('a', { href: url, download: '' });
  document.body.append(a); a.click(); a.remove();
}

// ---------- chart ----------
const cssVar = (n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim();
export const palette = () => ['--c1', '--c2', '--c3', '--c4', '--c5', '--c6'].map(cssVar);

// lineChart({ ts:[unix], series:[{label, data:[], color?}], format:(v)=>str, max?, height? })
export function lineChart(opts) {
  const wrap = h('div', { class: 'chart' });
  const canvas = h('canvas', { style: { height: (opts.height || 180) + 'px' } });
  const tip = h('div', { class: 'tip hidden' });
  const legend = h('div', { class: 'legend' });
  wrap.append(canvas, tip, legend);
  let o = opts;
  const fmt = (v) => (o.format ? o.format(v) : (Math.round(v * 10) / 10).toString());
  function draw(hoverX) {
    const cols = palette();
    const dpr = window.devicePixelRatio || 1;
    const W = canvas.clientWidth || 600, H = canvas.clientHeight || 180;
    canvas.width = W * dpr; canvas.height = H * dpr;
    const ctx = canvas.getContext('2d');
    ctx.scale(dpr, dpr);
    ctx.clearRect(0, 0, W, H);
    const pad = { l: 56, r: 10, t: 8, b: 22 };
    const ts = o.ts || [];
    const muted = cssVar('--muted'), grid = cssVar('--border');
    ctx.font = '11px system-ui, sans-serif';
    if (!ts.length) {
      ctx.fillStyle = muted; ctx.textAlign = 'center'; ctx.fillText('No data yet', W / 2, H / 2);
      mount(legend);
      return;
    }
    let max = o.max || 0;
    if (!o.max) for (const s of o.series) for (const v of s.data) if (v > max) max = v;
    if (max <= 0) max = 1;
    if (!o.max) { const mag = Math.pow(10, Math.floor(Math.log10(max))); max = Math.ceil(max / mag * 1.1) * mag; }
    const t0 = ts[0], t1 = ts[ts.length - 1] === t0 ? t0 + 1 : ts[ts.length - 1];
    const X = (t) => pad.l + ((t - t0) / (t1 - t0)) * (W - pad.l - pad.r);
    const Y = (v) => H - pad.b - (v / max) * (H - pad.t - pad.b);
    // grid
    ctx.strokeStyle = grid; ctx.lineWidth = 1; ctx.fillStyle = muted; ctx.textAlign = 'right';
    for (let i = 0; i <= 4; i++) {
      const v = (max / 4) * i, y = Math.round(Y(v)) + 0.5;
      ctx.beginPath(); ctx.moveTo(pad.l, y); ctx.lineTo(W - pad.r, y); ctx.stroke();
      ctx.fillText(fmt(v), pad.l - 6, y + 4);
    }
    const span = t1 - t0;
    const nLab = Math.max(2, Math.min(6, Math.floor((W - pad.l - pad.r) / 90)));
    for (let i = 0; i < nLab; i++) {
      const t = t0 + (span / (nLab - 1)) * i;
      const d = new Date(t * 1000);
      const lab = span > 2 * 86400 ? d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) : d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
      ctx.textAlign = i === 0 ? 'left' : i === nLab - 1 ? 'right' : 'center';
      ctx.fillText(lab, X(t), H - 6);
    }
    // series
    o.series.forEach((s, si) => {
      const c = s.color || cols[si % cols.length];
      ctx.strokeStyle = c; ctx.lineWidth = 1.6; ctx.lineJoin = 'round';
      ctx.beginPath();
      s.data.forEach((v, i) => { const x = X(ts[i]), y = Y(v ?? 0); i ? ctx.lineTo(x, y) : ctx.moveTo(x, y); });
      ctx.stroke();
      if (o.fill !== false && o.series.length <= 2) {
        ctx.lineTo(X(ts[ts.length - 1]), Y(0)); ctx.lineTo(X(ts[0]), Y(0)); ctx.closePath();
        ctx.globalAlpha = 0.08; ctx.fillStyle = c; ctx.fill(); ctx.globalAlpha = 1;
      }
    });
    mount(legend, o.series.map((s, si) => h('span', h('i', { style: { background: s.color || cols[si % cols.length] } }), s.label)));
    // hover
    if (hoverX !== undefined) {
      let best = 0, bd = Infinity;
      ts.forEach((t, i) => { const d = Math.abs(X(t) - hoverX); if (d < bd) { bd = d; best = i; } });
      const x = X(ts[best]);
      ctx.strokeStyle = muted; ctx.setLineDash([3, 3]); ctx.beginPath(); ctx.moveTo(x, pad.t); ctx.lineTo(x, H - pad.b); ctx.stroke(); ctx.setLineDash([]);
      mount(tip, h('div', { class: 'muted' }, new Date(ts[best] * 1000).toLocaleString()),
        o.series.map((s, si) => h('div', h('span', { style: { color: s.color || cols[si % cols.length] } }, '● '), s.label + ': ', h('b', fmt(s.data[best] ?? 0)))));
      tip.classList.remove('hidden');
      const left = x + 12 + tip.offsetWidth > W ? x - tip.offsetWidth - 12 : x + 12;
      tip.style.left = left + 'px'; tip.style.top = '8px';
    } else tip.classList.add('hidden');
  }
  canvas.addEventListener('mousemove', (e) => draw(e.offsetX));
  canvas.addEventListener('mouseleave', () => draw());
  const ro = new ResizeObserver(() => draw());
  ro.observe(canvas);
  wrap.update = (n) => { o = { ...o, ...n }; draw(); };
  setTimeout(() => draw(), 0);
  return wrap;
}

// device picker / target picker helpers
export function groupName(id) { return state.groups.find((g) => g.id === id)?.name || `#${id}`; }

export async function loadGroups() {
  try { state.groups = await get('/api/groups'); } catch { state.groups = []; }
  return state.groups;
}
export async function loadDevices() {
  try { state.devices = await get('/api/devices'); } catch { state.devices = []; }
  return state.devices;
}

// targetPicker: returns {el, value()} for {all, devices, groups, os}
export function targetPicker(initial = {}) {
  const t = { all: !!initial.all, devices: [...(initial.devices || [])], groups: [...(initial.groups || [])], os: initial.os || '' };
  const el = h('div');
  const draw = () => {
    const allCb = checkbox('All devices', t.all, { onchange: (e) => { t.all = e.target.checked; draw(); } });
    const gsel = h('div', { class: 'row', style: { gap: '4px 14px' } }, state.groups.map((g) => checkbox(g.name, t.groups.includes(g.id), {
      onchange: (e) => { e.target.checked ? t.groups.push(g.id) : t.groups.splice(t.groups.indexOf(g.id), 1); },
    }).el));
    const search = h('input', { placeholder: 'Filter devices…', class: 'search' });
    const dl = h('div', { style: { maxHeight: '180px', overflow: 'auto', border: '1px solid var(--border)', borderRadius: '6px', padding: '4px 8px', marginTop: '6px' } });
    const drawDevs = () => {
      const q = search.value.toLowerCase();
      mount(dl, state.devices.filter((d) => d.kind !== 'bmc' && (!q || d.name.toLowerCase().includes(q))).map((d) => checkbox(
        h('span', statusDot(d.online), ' ', d.name, ' ', h('span', { class: 'muted small' }, osName(d))), t.devices.includes(d.id), {
          onchange: (e) => { e.target.checked ? t.devices.push(d.id) : t.devices.splice(t.devices.indexOf(d.id), 1); },
        }).el));
    };
    search.oninput = drawDevs;
    drawDevs();
    mount(el, allCb.el, t.all ? null : [
      field('Device groups (includes sub-groups)', gsel),
      field('Devices', h('div', search, dl)),
    ], field('Only this OS', select([['', 'Any OS'], ['linux', 'Linux'], ['windows', 'Windows'], ['darwin', 'macOS'], ['freebsd', 'FreeBSD']], t.os, { onchange: (e) => { t.os = e.target.value; } })));
  };
  draw();
  return { el, value: () => ({ ...t }) };
}

export function describeTarget(t) {
  if (!t) return '–';
  if (t.all) return 'All devices' + (t.os ? ` (${t.os})` : '');
  const parts = [];
  if (t.groups?.length) parts.push(t.groups.map(groupName).join(', '));
  if (t.devices?.length) parts.push(`${t.devices.length} device(s)`);
  return (parts.join(' + ') || 'nothing') + (t.os ? ` (${t.os})` : '');
}

// ---------- clipboard ----------
export const clipPref = {
  get: (k, d) => { try { const v = localStorage.getItem('clip.' + k); return v === null ? d : v === '1'; } catch { return d; } },
  set: (k, v) => { try { localStorage.setItem('clip.' + k, v ? '1' : '0'); } catch {} },
};
// clipWrite puts text on the local clipboard (falls back to execCommand).
export async function clipWrite(text) {
  try { await navigator.clipboard.writeText(text); return true; } catch {
    try {
      const ta = h('textarea', { style: { position: 'fixed', opacity: 0 } }, text);
      document.body.append(ta); ta.select(); const ok = document.execCommand('copy'); ta.remove(); return ok;
    } catch { return false; }
  }
}
// clipRead reads the local clipboard; null when the browser does not allow it
// (e.g. Firefox), in which case callers offer a paste box instead.
export async function clipRead() {
  if (!navigator.clipboard || !navigator.clipboard.readText) return null;
  try { return await navigator.clipboard.readText(); } catch { return null; }
}
// pasteDialog lets the user paste with Ctrl+V when direct clipboard access is blocked.
export function pasteDialog(title, onText) {
  const ta = h('textarea', { placeholder: 'Press Ctrl+V / Cmd+V here', style: { minHeight: '160px' } });
  modal({ title, body: h('div', h('p', { class: 'small muted', style: { marginTop: 0 } }, 'Your browser does not allow reading the clipboard directly — paste it here.'), ta),
    actions: [{ label: 'Cancel' }, { label: 'Send', class: 'primary', onClick: () => onText(ta.value) }] });
}
