import {
  state, get, post, put, del, h, mount, can, canGlobal, on, toast, toastErr, field, select, checkbox, modal, confirmDlg,
  fmtAgo, fmtTime, badge, table, spinner, errorBox, tabs, targetPicker, describeTarget, loadDevices, loadGroups,
} from './core.js';

const LANGS = ['bash', 'sh', 'zsh', 'python', 'powershell', 'cmd', 'perl'];
const statusBadge = (s) => badge(s, s === 'success' ? 'ok' : ['failed', 'error', 'timeout'].includes(s) ? 'crit' : s === 'offline' ? '' : 'info');

const EXAMPLES = [
  { name: 'Disk usage report', category: 'Diagnostics', language: 'bash', os_filter: 'linux', content: 'df -hT -x tmpfs -x devtmpfs\necho\ndu -xh / --max-depth=1 2>/dev/null | sort -rh | head -15' },
  { name: 'Clear temp files', category: 'Maintenance', language: 'powershell', os_filter: 'windows', content: '$p = @($env:TEMP, "C:\\Windows\\Temp")\nforeach ($d in $p) { Get-ChildItem $d -Recurse -Force -ErrorAction SilentlyContinue | Where-Object { $_.LastWriteTime -lt (Get-Date).AddDays(-7) } | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue }\n"Done"' },
  { name: 'Pending reboot check', category: 'Diagnostics', language: 'powershell', os_filter: 'windows', content: '$r = (Test-Path "HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Component Based Servicing\\RebootPending") -or (Test-Path "HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\WindowsUpdate\\Auto Update\\RebootRequired")\nif ($r) { "Reboot pending"; exit 1 } else { "No reboot pending" }' },
  { name: 'ZFS pool health', category: 'Storage', language: 'sh', os_filter: '', content: 'zpool status -x\nzpool list' },
  { name: 'Docker cleanup', category: 'Maintenance', language: 'bash', os_filter: 'linux', content: 'docker system prune -af --filter "until=168h"\ndocker system df' },
];

export async function automationPage(c, tab, sub) {
  await Promise.all([loadDevices(), loadGroups()]);
  const items = [
    ['scripts', 'Script library', can('scripts.view')],
    ['run', 'Run', can('scripts.run')],
    ['jobs', 'Job history', can('jobs.view')],
    ['schedules', 'Schedules', can('automation.view')],
  ].filter((x) => x[2]);
  if (!items.find((x) => x[0] === tab)) tab = items[0]?.[0];
  const body = h('div');
  mount(c.content, tabs(items.map(([k, l]) => ({ key: k, label: l })), tab, (k) => { history.replaceState(null, '', '#/automation/' + k); show(k); }), body);
  const show = (k, arg) => { mount(body, spinner()); ({ scripts, run, jobs, schedules })[k](body, arg).catch((e) => mount(body, errorBox(e))); };
  const params = new URLSearchParams(location.hash.split('?')[1] || '');
  if (tab === 'jobs' && sub) show('jobs', sub);
  else if (tab === 'run') show('run', { devices: params.get('devices')?.split(',').filter(Boolean), script: params.get('script') });
  else show(tab);
}

function editScript(s, done) {
  s = s || { name: '', description: '', category: '', language: 'bash', content: '', timeout: 300, os_filter: '' };
  const name = h('input', { value: s.name });
  const cat = h('input', { value: s.category, placeholder: 'e.g. Maintenance' });
  const desc = h('input', { value: s.description });
  const lang = select(LANGS, s.language);
  const os = select([['', 'Any'], ['linux', 'Linux'], ['windows', 'Windows'], ['darwin', 'macOS'], ['freebsd', 'FreeBSD']], s.os_filter);
  const to = h('input', { type: 'number', value: s.timeout });
  const code = h('textarea', { class: 'code', style: { minHeight: '45vh' } }, s.content);
  code.addEventListener('keydown', (e) => { if (e.key === 'Tab') { e.preventDefault(); const p = code.selectionStart; code.setRangeText('    ', p, code.selectionEnd, 'end'); } });
  modal({
    title: s.id ? 'Edit script' : 'New script', size: 'xwide',
    body: h('div', h('div', { class: 'grid g3' }, field('Name', name), field('Category', cat), field('Description', desc), field('Language', lang), field('OS', os), field('Timeout (seconds)', to)),
      field('Script', code, 'Runs as root / SYSTEM. Exit code 0 = success. Arguments are passed as $1.. / $args.')),
    actions: [{ label: 'Cancel' }, {
      label: 'Save', class: 'primary', onClick: async () => {
        const b = { name: name.value, category: cat.value, description: desc.value, language: lang.value, os_filter: os.value, timeout: Number(to.value), content: code.value };
        if (s.id) await put('/api/scripts/' + s.id, b); else await post('/api/scripts', b);
        toast('Saved', 'ok'); done();
      },
    }],
  });
}

async function scripts(el) {
  const list = await get('/api/scripts');
  const E = canGlobal('scripts.edit');
  const reload = () => scripts(el);
  mount(el, h('div', { class: 'card' },
    h('div', { class: 'row between', style: { marginBottom: '10px' } }, h('h2', { style: { margin: 0 } }, 'Script library'),
      E ? h('div', { class: 'row' },
        list.length ? null : h('button', { class: 'btn', onclick: async () => { for (const s of EXAMPLES) await post('/api/scripts', { ...s, timeout: 300 }); reload(); } }, 'Add example scripts'),
        h('button', { class: 'btn primary', onclick: () => editScript(null, reload) }, '+ New script')) : null),
    table({
      rows: list, emptyText: 'No scripts yet',
      columns: [
        { key: 'name', label: 'Name', render: (s) => h('span', h('b', s.name), s.description ? h('div', { class: 'small muted' }, s.description) : null) },
        { key: 'category', label: 'Category' }, { key: 'language', label: 'Language', render: (s) => badge(s.language) },
        { key: 'os_filter', label: 'OS', render: (s) => s.os_filter || 'any' }, { key: 'updated_at', label: 'Updated', render: (s) => fmtAgo(s.updated_at) },
        {
          key: 'x', label: '', sort: false, render: (s) => h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
            can('scripts.run') ? h('a', { class: 'btn sm primary', href: '#/automation/run?script=' + s.id }, '▶ Run') : null,
            h('button', { class: 'btn sm', onclick: () => E ? editScript(s, reload) : modal({ title: s.name, size: 'wide', body: h('pre', s.content), actions: [{ label: 'Close' }] }) }, E ? 'Edit' : 'View'),
            E ? h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete script "${s.name}"?`, { danger: true })) { await del('/api/scripts/' + s.id); reload(); } } }, 'Delete') : null),
        },
      ],
    }).el));
}

async function run(el, pre = {}) {
  let lib = [];
  try { if (can('scripts.view')) lib = await get('/api/scripts'); } catch {}
  const adhoc = can('scripts.run_adhoc');
  const sel = select([['', adhoc ? '— ad-hoc script —' : '— choose a script —'], ...lib.map((s) => [s.id, `${s.category ? s.category + ' / ' : ''}${s.name} (${s.language})`])], pre.script || '');
  const lang = select(LANGS, 'bash');
  const code = h('textarea', { class: 'code' });
  const args = h('input', { placeholder: 'optional arguments, space separated' });
  const to = h('input', { type: 'number', value: 300 });
  const queue = checkbox('Queue for offline devices (runs when they reconnect, up to 24h)', true);
  const tp = targetPicker({ devices: pre.devices || [] });
  const adhocBox = h('div', field('Language', lang), field('Script', code));
  const toggle = () => adhocBox.classList.toggle('hidden', !!sel.value || !adhoc);
  sel.onchange = toggle; toggle();
  mount(el, h('div', { class: 'grid g2' },
    h('div', { class: 'card' }, h('h2', 'What'), field('Script', sel), adhocBox, field('Arguments', args), field('Timeout (seconds)', to)),
    h('div', { class: 'card' }, h('h2', 'Where'), tp.el, queue.el,
      h('button', {
        class: 'btn primary', onclick: async () => {
          try {
            const b = sel.value ? { script_id: Number(sel.value) } : { language: lang.value, content: code.value };
            const r = await post('/api/jobs', { ...b, args: args.value.split(/\s+/).filter(Boolean), timeout: Number(to.value), target: tp.value(), queue: queue.input.checked });
            if (r.denied?.length) toast(`${r.denied.length} device(s) skipped (no permission)`, 'error');
            location.hash = '#/automation/jobs/' + r.id;
          } catch (e) { toastErr(e); }
        },
      }, '▶ Run now'))));
}

async function jobs(el, openId) {
  const list = await get('/api/jobs');
  const reload = () => jobs(el);
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Job history'), h('button', { class: 'btn sm', onclick: reload }, '⟳')),
    table({
      rows: list, emptyText: 'No jobs yet', onRow: (j) => showJob(j.id),
      columns: [
        { key: 'id', label: '#' }, { key: 'name', label: 'Name' }, { key: 'trigger', label: 'Trigger', render: (j) => badge(j.trigger) },
        { key: 'created_by', label: 'By' }, { key: 'created_at', label: 'When', render: (j) => fmtAgo(j.created_at) },
        { key: 'result', label: 'Results', sort: false, render: (j) => h('span', { class: 'row' }, j.success ? badge(`${j.success} ok`, 'ok') : null, j.failed ? badge(`${j.failed} failed`, 'crit') : null, j.running ? badge(`${j.running} running`, 'info') : null, j.offline ? badge(`${j.offline} offline`) : null) },
      ],
    }).el));
  if (openId) showJob(openId);
}

export async function showJob(id) {
  const body = h('div', spinner());
  const m = modal({ title: `Job #${id}`, size: 'xwide', body, actions: [{ label: 'Close' }] });
  const draw = async () => {
    const j = await get('/api/jobs/' + id);
    const sel = { cur: j.results[0]?.device_id };
    const out = h('div');
    const showOut = (r) => mount(out, r ? h('div', { class: 'stack' }, h('div', h('b', r.device_name), ' ', statusBadge(r.status), r.exit_code !== null ? ` exit ${r.exit_code}` : '', r.finished_at ? h('span', { class: 'muted small' }, ' · ' + fmtTime(r.finished_at)) : ''),
      h('pre', r.stdout || '(no output)'), r.stderr ? h('pre', { style: { color: 'var(--crit)' } }, r.stderr) : null) : null);
    mount(body, h('div', { class: 'muted small', style: { marginBottom: '8px' } }, `${j.job.name} · ${j.job.language} · by ${j.job.created_by} · ${fmtTime(j.job.created_at)}`),
      h('div', { class: 'grid g2' },
        table({ rows: j.results.map((r) => ({ ...r, id: r.device_id })), onRow: (r) => showOut(r), columns: [{ key: 'device_name', label: 'Device' }, { key: 'status', label: 'Status', render: (r) => statusBadge(r.status) }, { key: 'exit_code', label: 'Exit' }] }).el,
        out), h('details', h('summary', { class: 'muted small' }, 'Script'), h('pre', j.job.content)));
    showOut(j.results.find((r) => r.device_id === sel.cur));
    return j.results.some((r) => ['pending', 'running'].includes(r.status));
  };
  const loop = async () => { if (!m.el.isConnected) return; if (await draw().catch(() => false)) setTimeout(loop, 2000); };
  loop();
}

async function schedules(el) {
  const [list, lib] = await Promise.all([get('/api/schedules'), can('scripts.view') ? get('/api/scripts') : []]);
  const M = canGlobal('automation.manage');
  const reload = () => schedules(el);
  const ACTIONS = [['script', 'Run script'], ['speedtest', 'Internet speed test'], ['software_update', 'Install all software / OS updates'], ['reboot', 'Reboot (60 s warning)'], ['agent_update', 'Update agents']];
  const edit = (s) => {
    s = s || { name: '', action: 'script', script_id: 0, cron: '0 3 * * *', target: { all: true }, enabled: true };
    const name = h('input', { value: s.name });
    const action = select(ACTIONS, s.action);
    const script = select([[0, '— choose —'], ...lib.map((x) => [x.id, x.name])], s.script_id);
    const cron = h('input', { value: s.cron, class: 'mono' });
    const en = checkbox('Enabled', s.enabled);
    const tp = targetPicker(s.target);
    const scriptField = field('Script', script);
    const tog = () => scriptField.classList.toggle('hidden', action.value !== 'script');
    action.onchange = tog; tog();
    modal({
      title: s.id ? 'Edit schedule' : 'New schedule', size: 'wide',
      body: h('div', { class: 'grid g2' }, h('div', field('Name', name), field('Action', action), scriptField,
        field('When (cron)', cron, h('span', 'minute hour day month weekday — e.g. ', h('code', '0 3 * * 0'), ' = Sundays 03:00, ', h('code', '@hourly'), ', ', h('code', '*/15 * * * *'))), en.el),
        h('div', h('h3', 'Targets'), tp.el)),
      actions: [{ label: 'Cancel' }, {
        label: 'Save', class: 'primary', onClick: async () => {
          const b = { name: name.value, action: action.value, script_id: Number(script.value), cron: cron.value, target: tp.value(), enabled: en.input.checked };
          if (s.id) await put('/api/schedules/' + s.id, b); else await post('/api/schedules', b);
          toast('Saved', 'ok'); reload();
        },
      }],
    });
  };
  mount(el, h('div', { class: 'card' }, h('div', { class: 'row between' }, h('h2', 'Schedules'), M ? h('button', { class: 'btn primary', onclick: () => edit() }, '+ New schedule') : null),
    table({
      rows: list, emptyText: 'No schedules',
      columns: [
        { key: 'name', label: 'Name' },
        { key: 'action', label: 'Action', render: (s) => (ACTIONS.find((a) => a[0] === s.action)?.[1] || s.action) + (s.action === 'script' ? ': ' + (lib.find((x) => x.id === s.script_id)?.name || '#' + s.script_id) : '') },
        { key: 'cron', label: 'When', render: (s) => h('code', s.cron) }, { key: 'target', label: 'Targets', render: (s) => describeTarget(s.target) },
        { key: 'enabled', label: 'Status', render: (s) => s.enabled ? badge('enabled', 'ok') : badge('disabled') },
        { key: 'last_run', label: 'Last run', render: (s) => fmtAgo(s.last_run) }, { key: 'next_run', label: 'Next run', render: (s) => s.next_run ? fmtTime(s.next_run) : '–' },
        {
          key: 'x', label: '', sort: false, render: (s) => M ? h('span', { class: 'row', style: { justifyContent: 'flex-end' } },
            h('button', { class: 'btn sm', onclick: async () => { await post(`/api/schedules/${s.id}/run`); toast('Started', 'ok'); } }, 'Run now'),
            h('button', { class: 'btn sm', onclick: () => edit(s) }, 'Edit'),
            h('button', { class: 'btn sm danger', onclick: async () => { if (await confirmDlg(`Delete schedule "${s.name}"?`, { danger: true })) { await del('/api/schedules/' + s.id); reload(); } } }, 'Delete')) : '',
        },
      ],
    }).el));
}
