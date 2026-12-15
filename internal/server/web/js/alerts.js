import {
  state, get, post, put, del, h, mount, can, canGlobal, on, toast, field, select, checkbox, modal, confirmDlg,
  fmtAgo, fmtTime, badge, table, spinner, errorBox, tabs, targetPicker, describeTarget, loadDevices, loadGroups,
} from './core.js';

export async function alertsPage(c, tab) {
  await Promise.all([loadDevices(), loadGroups()]);
  const items = [['active', 'Active'], ['all', 'History'], ...(can('alerts.view') ? [['rules', 'Rules']] : [])];
  const body = h('div');
  const show = (k) => { mount(body, spinner()); (k === 'rules' ? rules(body) : list(body, k)).catch((e) => mount(body, errorBox(e))); };
  mount(c.content, tabs(items.map(([k, l]) => ({ key: k, label: l })), tab, (k) => { history.replaceState(null, '', '#/alerts/' + k); show(k); }), body);
  show(tab);
}

async function list(el, status) {
  const rows = await get('/api/alerts?status=' + status);
  const reload = () => list(el, status);
  const t = table({
    rows, emptyText: status === 'active' ? 'No active alerts 🎉' : 'No alerts', selectable: can('alerts.ack'),
    columns: [
      { key: 'severity', label: 'Severity', render: (a) => badge(a.severity, a.severity) },
      { key: 'status', label: 'Status', render: (a) => badge(a.status === 'ack' ? 'acknowledged by ' + a.acked_by : a.status, a.status === 'resolved' ? 'ok' : a.status === 'ack' ? 'info' : 'crit') },
      { key: 'device_name', label: 'Device', render: (a) => h('a', { href: '#/devices/' + a.device_id }, a.device_name) },
      { key: 'message', label: 'Message' },
      { key: 'opened_at', label: 'Opened', render: (a) => h('span', { title: fmtTime(a.opened_at) }, fmtAgo(a.opened_at)) },
      { key: 'resolved_at', label: 'Resolved', render: (a) => a.resolved_at ? fmtAgo(a.resolved_at) : '' },
      {
        key: 'x', label: '', sort: false, render: (a) => a.status !== 'resolved' && can('alerts.ack') ? h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
          a.status === 'open' ? h('button', { class: 'btn sm', onclick: async () => { await post(`/api/alerts/${a.id}/ack`); reload(); } }, 'Ack') : null,
          h('button', { class: 'btn sm', onclick: async () => { await post(`/api/alerts/${a.id}/resolve`); reload(); } }, 'Resolve')) : '',
      },
    ],
  });
  const bulk = async (action) => { for (const id of t.selected) await post(`/api/alerts/${id}/${action}`).catch(() => {}); reload(); };
  mount(el, h('div', { class: 'card' }, can('alerts.ack') ? h('div', { class: 'row', style: { marginBottom: '10px' } }, h('button', { class: 'btn sm', onclick: () => bulk('ack') }, 'Ack selected'), h('button', { class: 'btn sm', onclick: () => bulk('resolve') }, 'Resolve selected')) : null, t.el));
  on(el.firstChild, 'alert.open', () => status === 'active' && reload());
}

async function rules(el) {
  const [rs, scripts, ugroups] = await Promise.all([get('/api/alert-rules'), can('scripts.view') ? get('/api/scripts') : [], canGlobal('users.view') ? get('/api/user-groups').catch(() => []) : []]);
  const M = canGlobal('alerts.manage');
  const metrics = state.meta.metrics;
  const reload = () => rules(el);
  const edit = (r) => {
    r = r || { name: '', metric: 'cpu', op: '>', threshold: 90, duration: 300, severity: 'warning', target: { all: true }, enabled: true, notify: true, script_id: 0, emails: '', email_groups: [] };
    const emails = h('input', { value: r.emails || '', placeholder: 'extra addresses, comma separated' });
    const egs = ugroups.map((g) => ({ g, cb: checkbox(g.name, (r.email_groups || []).includes(g.id)) }));
    const name = h('input', { value: r.name, placeholder: 'e.g. High CPU' });
    const metric = select(metrics.map((m) => [m.key, `${m.label}${m.unit ? ' (' + m.unit + ')' : ''}`]), r.metric);
    const op = select(['>', '>=', '<', '<=', '='], r.op);
    const thr = h('input', { type: 'number', value: r.threshold, step: 'any' });
    const dur = h('input', { type: 'number', value: r.duration });
    const sev = select([['info', 'Info'], ['warning', 'Warning'], ['critical', 'Critical']], r.severity);
    const en = checkbox('Enabled', r.enabled);
    const no = checkbox('Send notifications (email and webhooks)', r.notify);
    const sc = select([[0, '— none —'], ...scripts.map((s) => [s.id, s.name])], r.script_id);
    const tp = targetPicker(r.target);
    const condRow = h('div', { class: 'row' }, op, thr);
    const syncMetric = () => condRow.classList.toggle('hidden', metric.value === 'offline');
    metric.onchange = syncMetric; syncMetric();
    modal({
      title: r.id ? 'Edit alert rule' : 'New alert rule', size: 'wide',
      body: h('div', { class: 'grid g2' }, h('div', field('Name', name), field('Metric', metric), field('Condition', condRow), field('For at least (seconds)', dur, 'Condition must hold this long before alerting (offline: how long offline)'),
        field('Severity', sev), field('Auto-remediation script', sc, 'Runs on the device when the alert fires'), en.el, no.el,
        h('h3', { style: { marginTop: '12px' } }, 'Email'),
        field('Also email', emails, 'On top of the global list and users who subscribed in their profile.'),
        egs.length ? field('Email members of these user groups', h('div', { class: 'row', style: { gap: '4px 14px' } }, egs.map((x) => x.cb.el)), 'Only members who can see the device are emailed.') : null),
        h('div', h('h3', 'Applies to'), tp.el)),
      actions: [{ label: 'Cancel' }, {
        label: 'Save', class: 'primary', onClick: async () => {
          const b = { name: name.value, metric: metric.value, op: op.value, threshold: Number(thr.value), duration: Number(dur.value), severity: sev.value, target: tp.value(), enabled: en.input.checked, notify: no.input.checked, script_id: Number(sc.value), emails: emails.value, email_groups: egs.filter((x) => x.cb.input.checked).map((x) => x.g.id) };
          if (r.id) await put('/api/alert-rules/' + r.id, b); else await post('/api/alert-rules', b);
          toast('Saved', 'ok'); reload();
        },
      }],
    });
  };
  const presets = async () => {
    const ps = [
      { name: 'Device offline', metric: 'offline', op: '>', threshold: 0, duration: 300, severity: 'critical' },
      { name: 'High CPU', metric: 'cpu', op: '>', threshold: 95, duration: 600, severity: 'warning' },
      { name: 'Low memory', metric: 'mem', op: '>', threshold: 95, duration: 300, severity: 'warning' },
      { name: 'Disk almost full', metric: 'disk', op: '>', threshold: 90, duration: 60, severity: 'critical' },
      { name: 'Running hot', metric: 'temp', op: '>', threshold: 85, duration: 300, severity: 'warning' },
      { name: 'Slow internet', metric: 'speed_down', op: '<', threshold: 50, duration: 0, severity: 'info' },
    ];
    for (const p of ps) await post('/api/alert-rules', { ...p, target: { all: true }, enabled: true, notify: true });
    reload();
  };
  const label = (k) => metrics.find((m) => m.key === k);
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Alert rules'), M ? h('div', { class: 'row' }, rs.length ? null : h('button', { class: 'btn', onclick: presets }, 'Add recommended rules'), h('button', { class: 'btn primary', onclick: () => edit() }, '+ New rule')) : null),
    table({
      rows: rs, emptyText: 'No alert rules yet',
      columns: [
        { key: 'name', label: 'Name' },
        { key: 'metric', label: 'Condition', render: (r) => r.metric === 'offline' ? `offline > ${r.duration}s` : `${label(r.metric)?.label || r.metric} ${r.op} ${r.threshold}${label(r.metric)?.unit || ''}${r.duration ? ` for ${r.duration}s` : ''}` },
        { key: 'severity', label: 'Severity', render: (r) => badge(r.severity, r.severity) },
        { key: 'target', label: 'Applies to', render: (r) => describeTarget(r.target) },
        { key: 'notify', label: 'Notify', render: (r) => !r.notify ? badge('silent') : h('span', { class: 'row', style: { gap: '3px' } }, badge('✉ email', 'info'), r.emails ? badge('+' + r.emails.split(',').filter(Boolean).length + ' addr') : null, (r.email_groups || []).length ? badge('+' + r.email_groups.length + ' group') : null) },
        { key: 'enabled', label: '', render: (r) => r.enabled ? badge('on', 'ok') : badge('off') },
        { key: 'x', label: '', sort: false, render: (r) => M ? h('span', { class: 'row', style: { justifyContent: 'flex-end' } }, h('button', { class: 'btn sm', onclick: () => edit(r) }, 'Edit'), h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete rule "${r.name}"?`, { danger: true })) { await del('/api/alert-rules/' + r.id); reload(); } } }, 'Delete')) : '' },
      ],
    }).el));
}
