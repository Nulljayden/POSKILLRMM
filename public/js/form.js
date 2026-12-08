// Builds forms from a JSON schema – used by widget editors, app sources, themes, etc.
// Field: { key, label, type, default, help, placeholder, required, options, showIf, fields (list), min, max, step, rows }
// Types: text url email number textarea checkbox select color secret icon list kv checklist theme-preset section
import { h, icon } from './ui.js';
import { PRESETS } from './theme.js';

export const MASK = '__portico_secret__';

export function buildForm(schema, values = {}, opts = {}) {
  const fields = [];
  const el = h('div', { class: 'form' });
  for (const f of schema) {
    if (f.type === 'section') {
      el.append(h('div', { class: 'form-section' }, f.label));
      continue;
    }
    const v = values[f.key] !== undefined ? values[f.key] : f.default;
    const ctl = control(f, v, opts);
    const wrap = h('div', { class: 'field' },
      f.type !== 'checkbox' ? h('label', { class: 'lbl' }, f.label, f.required ? ' *' : '') : null,
      ctl.el,
      f.help ? h('div', { class: 'help' }, f.help) : null);
    fields.push({ f, ctl, wrap });
    el.append(wrap);
  }
  const read = () => {
    const out = { ...(opts.keepUnknown ? values : {}) };
    for (const { f, ctl, wrap } of fields) if (!wrap.classList.contains('hidden') || opts.keepHidden !== false) out[f.key] = ctl.get();
    return out;
  };
  const updateVisibility = () => {
    const cur = {};
    for (const { f, ctl } of fields) cur[f.key] = ctl.get();
    for (const { f, wrap } of fields) {
      if (!f.showIf) continue;
      const vis = Object.entries(f.showIf).every(([k, want]) => (Array.isArray(want) ? want.includes(cur[k]) : (cur[k] ?? false) === want));
      wrap.classList.toggle('hidden', !vis);
    }
  };
  el.addEventListener('input', updateVisibility);
  el.addEventListener('change', updateVisibility);
  updateVisibility();
  const validate = () => {
    for (const { f, ctl, wrap } of fields) {
      if (wrap.classList.contains('hidden')) continue;
      const v = ctl.get();
      if (f.required && (v === '' || v == null)) throw new Error(`"${f.label}" is required`);
      if (f.type === 'list') for (const row of v) for (const sf of f.fields) if (sf.required && !row[sf.key]) throw new Error(`"${sf.label}" is required in ${f.label}`);
    }
  };
  const set = (vals) => {
    for (const { f, ctl } of fields) if (vals[f.key] !== undefined && ctl.set) ctl.set(vals[f.key]);
    updateVisibility();
  };
  return { el, read, validate, set };
}

function control(f, v, opts) {
  const t = f.type || 'text';
  if (t === 'checkbox') {
    const i = h('input', { type: 'checkbox', checked: !!v });
    return { el: h('label', { class: 'check' }, i, f.label), get: () => i.checked, set: (x) => (i.checked = !!x) };
  }
  if (t === 'select') {
    const s = h('select', {}, (f.options || []).map((o) => {
      const [val, label] = Array.isArray(o) ? o : [o, o];
      return h('option', { value: val }, label);
    }));
    s.value = v ?? (Array.isArray(f.options?.[0]) ? f.options[0][0] : f.options?.[0]);
    return { el: s, get: () => s.value, set: (x) => (s.value = x) };
  }
  if (t === 'textarea') {
    const ta = h('textarea', { rows: f.rows || 4, placeholder: f.placeholder || '' });
    ta.value = v ?? '';
    return { el: ta, get: () => ta.value, set: (x) => (ta.value = x ?? '') };
  }
  if (t === 'number') {
    const i = h('input', { type: 'number', placeholder: f.placeholder || '', step: f.step ?? 'any', min: f.min, max: f.max });
    i.value = v ?? '';
    return { el: i, get: () => (i.value === '' ? '' : Number(i.value)), set: (x) => (i.value = x ?? '') };
  }
  if (t === 'secret') {
    const i = h('input', { type: 'password', autocomplete: 'new-password', placeholder: v === MASK ? '•••••• saved (type to replace · re-enter if the URL host changes)' : f.placeholder || '' });
    i.value = v === MASK ? '' : v ?? '';
    return { el: i, get: () => (i.value === '' && v === MASK ? MASK : i.value) };
  }
  if (t === 'color') {
    const txt = h('input', { type: 'text', placeholder: f.placeholder || 'default', value: v || '' });
    const pick = h('input', { type: 'color', value: /^#[0-9a-f]{6}$/i.test(v || '') ? v : '#4f8cff' });
    pick.addEventListener('input', () => { txt.value = pick.value; txt.dispatchEvent(new Event('input', { bubbles: true })); });
    txt.addEventListener('input', () => { if (/^#[0-9a-f]{6}$/i.test(txt.value)) pick.value = txt.value; });
    const clear = h('button', { class: 'icon-btn', type: 'button', title: 'Reset to default', onclick: () => { txt.value = ''; txt.dispatchEvent(new Event('input', { bubbles: true })); } }, '↺');
    return { el: h('div', { class: 'color-input' }, pick, txt, clear), get: () => txt.value.trim(), set: (x) => (txt.value = x || '') };
  }
  if (t === 'icon') {
    const prev = h('span', { class: 'icon-preview' });
    const i = h('input', { type: 'text', placeholder: 'e.g. plex, 🎬, or https://…/icon.png', value: v || '' });
    const upd = () => { prev.replaceChildren(icon(i.value, '?')); };
    i.addEventListener('input', upd);
    upd();
    return { el: h('div', { class: 'icon-input' }, prev, i), get: () => i.value.trim(), set: (x) => { i.value = x || ''; upd(); } };
  }
  if (t === 'theme-preset') {
    let cur = v || '';
    const wrap = h('div', { class: 'theme-swatches' });
    const draw = () => {
      wrap.replaceChildren(
        ...(f.allowInherit ? [h('button', { type: 'button', class: 'swatch' + (!cur ? ' on' : ''), onclick: () => { cur = ''; draw(); wrap.dispatchEvent(new Event('change', { bubbles: true })); } },
          h('div', { class: 'sw-preview', style: { background: 'repeating-linear-gradient(45deg,#8883 0 6px,transparent 6px 12px)' } }), h('div', { class: 'sw-name' }, 'Default'))] : []),
        ...Object.entries(PRESETS).map(([k, p]) => h('button', {
          type: 'button', class: 'swatch' + (cur === k ? ' on' : ''),
          onclick: () => { cur = k; draw(); wrap.dispatchEvent(new Event('change', { bubbles: true })); },
        }, h('div', { class: 'sw-preview', style: { background: p.bg } },
          h('span', { style: { background: p.surface } }), h('span', { style: { background: p.accent } })), h('div', { class: 'sw-name' }, p.name))),
      );
    };
    draw();
    return { el: wrap, get: () => cur, set: (x) => { cur = x || ''; draw(); } };
  }
  if (t === 'checklist') {
    const items = (typeof f.options === 'function' ? f.options() : f.options) || [];
    const sel = new Set((v || []).map(String));
    const boxes = items.map(([val, label]) => {
      const i = h('input', { type: 'checkbox', checked: sel.has(String(val)), value: String(val) });
      return { i, val, el: h('label', { class: 'check' }, i, label) };
    });
    return {
      el: boxes.length ? h('div', { class: 'check-list' }, boxes.map((b) => b.el)) : h('div', { class: 'muted small' }, f.emptyText || 'Nothing to choose from yet.'),
      get: () => boxes.filter((b) => b.i.checked).map((b) => b.val),
    };
  }
  if (t === 'kv') {
    const rows = h('div');
    const addRow = (k = '', val = '') => {
      const ki = h('input', { type: 'text', placeholder: 'Header', value: k });
      const vi = h('input', { type: 'text', placeholder: 'Value', value: val });
      const row = h('div', { class: 'kv-row' }, ki, vi, h('button', { type: 'button', class: 'icon-btn', onclick: () => row.remove() }, '✕'));
      row._get = () => [ki.value.trim(), vi.value];
      rows.append(row);
    };
    for (const [k, val] of Object.entries(v || {})) addRow(k, val);
    return {
      el: h('div', {}, rows, h('button', { type: 'button', class: 'btn sm', onclick: () => addRow() }, '+ Add header')),
      get: () => Object.fromEntries([...rows.children].map((r) => r._get()).filter(([k]) => k)),
    };
  }
  if (t === 'list') {
    const rows = h('div', { class: 'list-rows' });
    const addRow = (val = {}) => {
      const sub = buildForm(f.fields || [], val);
      const row = h('div', { class: 'list-row' }, sub.el,
        h('div', { class: 'list-row-tools' },
          h('button', { type: 'button', class: 'icon-btn', title: 'Move up', onclick: () => row.previousElementSibling && rows.insertBefore(row, row.previousElementSibling) }, '↑'),
          h('button', { type: 'button', class: 'icon-btn', title: 'Move down', onclick: () => row.nextElementSibling && rows.insertBefore(row.nextElementSibling, row) }, '↓'),
          h('button', { type: 'button', class: 'icon-btn', title: 'Remove', onclick: () => row.remove() }, '✕')));
      row._get = sub.read;
      rows.append(row);
      return row;
    };
    (Array.isArray(v) ? v : []).forEach((x) => addRow(x));
    const ctl = {
      el: h('div', {}, rows, h('button', { type: 'button', class: 'btn sm', style: { marginTop: '.5rem' }, onclick: () => addRow().querySelector('input')?.focus() }, '+ ' + (f.addLabel || 'Add'))),
      get: () => [...rows.children].map((r) => r._get()),
      set: (arr) => { rows.replaceChildren(); (arr || []).forEach((x) => addRow(x)); },
    };
    return ctl;
  }
  // text, url, email, default
  const i = h('input', { type: ['url', 'email'].includes(t) ? 'text' : 'text', inputmode: t === 'url' ? 'url' : undefined, placeholder: f.placeholder || '', value: v ?? '' });
  return { el: i, get: () => i.value.trim(), set: (x) => (i.value = x ?? '') };
}

// Flatten a JSON value into [path, preview] rows – powers the "Test" button's path picker.
export function flattenPaths(obj, prefix = '', out = [], depth = 0) {
  if (out.length > 400 || depth > 8) return out;
  if (Array.isArray(obj)) {
    out.push([prefix ? prefix + '.length' : 'length', obj.length]);
    obj.slice(0, 5).forEach((v, i) => flattenPaths(v, `${prefix}[${i}]`, out, depth + 1));
  } else if (obj && typeof obj === 'object') {
    for (const [k, v] of Object.entries(obj)) flattenPaths(v, prefix ? `${prefix}.${k}` : k, out, depth + 1);
  } else out.push([prefix, obj]);
  return out;
}
