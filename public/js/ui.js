// Small DOM + UI helper library shared by the app and by widget client code.

export function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
    else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
    else if (k === 'html') el.innerHTML = v;
    else if (k in el && typeof v !== 'string') el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  const add = (c) => {
    if (c == null || c === false) return;
    if (Array.isArray(c)) c.forEach(add);
    else el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  };
  children.forEach(add);
  return el;
}

// Icon spec: URL → image, "name" (lowercase-with-dashes) → dashboard-icons CDN, anything else → text/emoji.
export function iconUrl(spec) {
  if (!spec) return null;
  spec = String(spec).trim();
  if (/^(https?:)?\/\//.test(spec) || spec.startsWith('/') || spec.startsWith('data:image')) return spec;
  if (/^[a-z0-9][a-z0-9-]*(\.(png|svg|webp))?$/.test(spec)) {
    const m = spec.match(/\.(png|svg|webp)$/);
    const ext = m ? m[1] : 'png';
    return `https://cdn.jsdelivr.net/gh/walkxcode/dashboard-icons/${ext}/${spec.replace(/\.(png|svg|webp)$/, '')}.${ext}`;
  }
  return null;
}
export function icon(spec, fallback) {
  const url = iconUrl(spec);
  if (url) {
    const img = h('img', { src: url, alt: '', loading: 'lazy', referrerpolicy: 'no-referrer' });
    img.onerror = () => img.replaceWith(document.createTextNode(fallback ?? initials(spec)));
    return img;
  }
  if (!spec) return document.createTextNode(fallback ?? '');
  // Words that aren't icon names get initials so tiles never look empty.
  return document.createTextNode(/^[\p{L}\p{N} ]{3,}$/u.test(spec) ? initials(spec) : spec);
}
const initials = (s = '') => String(s).replace(/[^\p{L}\p{N} ]/gu, '').split(/[\s-]+/).filter(Boolean).slice(0, 2).map((w) => w[0].toUpperCase()).join('') || '•';

// ---------- formatting
export const fmt = {
  number(n, decimals) {
    if (typeof n !== 'number' || !Number.isFinite(n)) return String(n ?? '–');
    const d = decimals !== undefined && decimals !== '' && decimals !== null ? Number(decimals) : Math.abs(n) >= 100 || Number.isInteger(n) ? 0 : Math.abs(n) >= 10 ? 1 : 2;
    return n.toLocaleString(undefined, { minimumFractionDigits: d, maximumFractionDigits: d });
  },
  compact(n) {
    return typeof n === 'number' ? n.toLocaleString(undefined, { notation: 'compact', maximumFractionDigits: 1 }) : String(n);
  },
  bytes(n, decimals) {
    if (typeof n !== 'number') return String(n ?? '–');
    const u = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
    let i = 0;
    while (Math.abs(n) >= 1024 && i < u.length - 1) { n /= 1024; i++; }
    return `${fmt.number(n, decimals ?? (i === 0 ? 0 : n >= 100 ? 0 : 1))} ${u[i]}`;
  },
  duration(s) {
    if (typeof s !== 'number') return String(s ?? '–');
    const d = Math.floor(s / 86400), hh = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
    if (d) return `${d}d ${hh}h`;
    if (hh) return `${hh}h ${m}m`;
    if (m) return `${m}m`;
    return `${Math.round(s)}s`;
  },
  value(v, { format = 'auto', unit = '', decimals } = {}) {
    if (v === null || v === undefined) return '–';
    let out;
    switch (format) {
      case 'bytes': out = fmt.bytes(Number(v), decimals); break;
      case 'percent': out = fmt.number(Number(v), decimals ?? 1) + '%'; break;
      case 'ratio': out = fmt.number(Number(v) * 100, decimals ?? 1) + '%'; break;
      case 'duration': out = fmt.duration(Number(v)); break;
      case 'boolean': out = v && v !== 'false' && v !== '0' ? '🟢 Up' : '🔴 Down'; break;
      case 'date': { const d = new Date(typeof v === 'number' && v < 1e12 ? v * 1000 : v); out = isNaN(d) ? String(v) : d.toLocaleString(); break; }
      case 'number': out = fmt.number(Number(v), decimals); break;
      case 'text': out = typeof v === 'object' ? JSON.stringify(v) : String(v); break;
      default:
        if (typeof v === 'number') out = fmt.number(v, decimals);
        else if (typeof v === 'boolean') out = v ? 'Yes' : 'No';
        else if (Array.isArray(v)) out = v.length + ' items';
        else if (typeof v === 'object') out = JSON.stringify(v);
        else out = String(v);
    }
    if (out.length > 80) out = out.slice(0, 77) + '…';
    return unit ? `${out} ${unit}` : out;
  },
};

export function meter(pct) {
  const p = Math.max(0, Math.min(100, Number(pct) || 0));
  return h('div', { class: 'meter' + (p > 90 ? ' crit' : p > 75 ? ' warn' : '') }, h('div', { style: { width: p + '%' } }));
}

export function sparkline(values) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('class', 'sparkline');
  svg.setAttribute('viewBox', '0 0 100 30');
  svg.setAttribute('preserveAspectRatio', 'none');
  if (values.length < 2) return svg;
  const min = Math.min(...values), max = Math.max(...values), span = max - min || 1;
  const pts = values.map((v, i) => [(i / (values.length - 1)) * 100, 28 - ((v - min) / span) * 26]);
  const line = pts.map((p) => p.map((n) => n.toFixed(2)).join(',')).join(' ');
  const area = document.createElementNS(ns, 'polygon');
  area.setAttribute('points', `0,30 ${line} 100,30`);
  area.setAttribute('fill', 'currentColor');
  area.setAttribute('opacity', '.15');
  const pl = document.createElementNS(ns, 'polyline');
  pl.setAttribute('points', line);
  pl.setAttribute('fill', 'none');
  pl.setAttribute('stroke', 'currentColor');
  pl.setAttribute('stroke-width', '2');
  pl.setAttribute('vector-effect', 'non-scaling-stroke');
  pl.setAttribute('stroke-linejoin', 'round');
  svg.append(area, pl);
  const t = document.createElementNS(ns, 'title');
  t.textContent = `min ${fmt.number(min)} · max ${fmt.number(max)} · now ${fmt.number(values.at(-1))}`;
  svg.append(t);
  return svg;
}

// ---------- toast / modal / popover
export function toast(msg, kind = '') {
  let box = document.querySelector('.toasts');
  if (!box) document.body.append((box = h('div', { class: 'toasts' })));
  const t = h('div', { class: `toast ${kind}` }, msg);
  box.append(t);
  setTimeout(() => t.remove(), kind === 'error' ? 6000 : 3000);
}

export function modal({ title, body, actions = [], wide = false, onClose }) {
  const close = () => {
    overlay.remove();
    document.removeEventListener('keydown', onKey);
    onClose?.();
  };
  const onKey = (e) => e.key === 'Escape' && close();
  const foot = actions.length
    ? h('div', { class: 'modal-foot' }, actions.map((a) =>
        h('button', {
          class: `btn ${a.class || ''}`,
          type: 'button',
          onclick: async (e) => {
            const btn = e.currentTarget;
            btn.disabled = true;
            try {
              const r = await a.onClick?.();
              if (r !== false && !a.keepOpen) close();
            } catch (err) {
              toast(err.message, 'error');
            } finally {
              btn.disabled = false;
            }
          },
        }, a.label)))
    : null;
  const box = h('div', { class: 'modal' + (wide ? ' wide' : '') },
    h('div', { class: 'modal-head' }, h('h3', {}, title), h('button', { class: 'icon-btn', onclick: close, title: 'Close' }, '✕')),
    h('div', { class: 'modal-body' }, body),
    foot);
  const overlay = h('div', { class: 'modal-overlay', onmousedown: (e) => e.target === overlay && close() }, box);
  document.body.append(overlay);
  document.addEventListener('keydown', onKey);
  box.querySelector('input, select, textarea')?.focus();
  return { close, el: box };
}

export function confirmDialog(message, { danger = true, okLabel = 'Delete' } = {}) {
  return new Promise((resolve) => {
    let done = false;
    modal({
      title: 'Are you sure?',
      body: h('p', { style: { margin: 0 } }, message),
      onClose: () => !done && resolve(false),
      actions: [
        { label: 'Cancel', onClick: () => { done = true; resolve(false); } },
        { label: okLabel, class: danger ? 'primary danger-bg' : 'primary', onClick: () => { done = true; resolve(true); } },
      ],
    });
  });
}

let openPop = null;
export function popover(anchor, content, { align = 'right', className = '' } = {}) {
  closePopover();
  const pop = h('div', { class: 'popover ' + className }, content);
  document.body.append(pop);
  const r = anchor.getBoundingClientRect();
  pop.style.top = r.bottom + 6 + 'px';
  if (align === 'right') pop.style.right = Math.max(8, window.innerWidth - r.right) + 'px';
  else pop.style.left = Math.max(8, r.left) + 'px';
  const off = (e) => { if (!pop.contains(e.target) && !anchor.contains(e.target)) closePopover(); };
  const esc = (e) => e.key === 'Escape' && closePopover();
  setTimeout(() => document.addEventListener('mousedown', off));
  document.addEventListener('keydown', esc);
  openPop = { pop, off, esc };
  return pop;
}
export function closePopover() {
  if (!openPop) return;
  openPop.pop.remove();
  document.removeEventListener('mousedown', openPop.off);
  document.removeEventListener('keydown', openPop.esc);
  openPop = null;
}

export function download(filename, text) {
  const a = h('a', { href: URL.createObjectURL(new Blob([text], { type: 'application/json' })), download: filename });
  document.body.append(a);
  a.click();
  a.remove();
}
