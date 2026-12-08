// Generic "call any JSON API and show numbers from it" widget.
const AUTH = [
  { key: 'authType', label: 'Authentication', type: 'select', default: 'none', options: [['none', 'None'], ['bearer', 'Bearer token'], ['basic', 'Username + password (Basic)'], ['header', 'API key in custom header']] },
  { key: 'authUser', label: 'Username', type: 'text', showIf: { authType: 'basic' } },
  { key: 'authHeaderName', label: 'Header name', type: 'text', placeholder: 'X-Api-Key', showIf: { authType: 'header' } },
  { key: 'authSecret', label: 'Token / password / key', type: 'secret', showIf: { authType: ['bearer', 'basic', 'header'] }, help: 'Stored on the server only – never sent to browsers.' },
];

export default {
  type: 'api-stats',
  name: 'API Stats',
  icon: '📈',
  description: 'Poll any JSON API (TrueNAS, Proxmox, *arr, AdGuard…) and display values from it, with history sparkline.',
  defaultSize: { w: 4, h: 3 },
  refresh: 60,
  testable: true,
  schema: [
    { key: 'url', label: 'API URL', type: 'url', required: true, placeholder: 'https://truenas.local/api/v2.0/system/info' },
    { key: 'method', label: 'Method', type: 'select', default: 'GET', options: ['GET', 'POST'] },
    { key: 'body', label: 'Request body (JSON)', type: 'textarea', showIf: { method: 'POST' } },
    ...AUTH,
    { key: 'headers', label: 'Extra headers', type: 'kv' },
    { key: 'insecure', label: 'Ignore TLS certificate errors (self-signed)', type: 'checkbox', default: true },
    {
      key: 'fields', label: 'Values to show', type: 'list', addLabel: 'Add value',
      help: 'Path into the JSON response, e.g. data.cpu, items[0].name, results.length, disks.*.size.$sum. Use "Test" to see every available path.',
      fields: [
        { key: 'label', label: 'Label', type: 'text' },
        { key: 'path', label: 'JSON path', type: 'text', required: true },
        { key: 'format', label: 'Format', type: 'select', default: 'auto', options: [['auto', 'Auto'], ['number', 'Number'], ['bytes', 'Bytes'], ['percent', 'Percent (0-100)'], ['ratio', 'Percent (0-1)'], ['duration', 'Duration (seconds)'], ['boolean', 'Up / down'], ['date', 'Date'], ['text', 'Text']] },
        { key: 'unit', label: 'Unit suffix', type: 'text', placeholder: '°C, req/s…' },
        { key: 'scale', label: 'Multiply by', type: 'number', placeholder: '1' },
        { key: 'decimals', label: 'Decimals', type: 'number', placeholder: 'auto' },
        { key: 'warn', label: 'Warn above', type: 'number' },
      ],
    },
    { key: 'layout', label: 'Layout', type: 'select', default: 'tiles', options: [['tiles', 'Big number tiles'], ['list', 'Compact list']] },
    { key: 'sparkline', label: 'Show history chart of the first value', type: 'checkbox', default: false },
    { key: 'showLatency', label: 'Show response time', type: 'checkbox', default: false },
    { key: 'refresh', label: 'Refresh every (seconds)', type: 'number', default: 60, min: 5 },
  ],
  presets: [
    {
      name: 'TrueNAS SCALE – system info',
      help: 'Create an API key in TrueNAS (top-right user menu → API Keys) and paste it as the token.',
      config: { url: 'https://truenas.local/api/v2.0/system/info', authType: 'bearer', fields: [
        { label: 'Uptime', path: 'uptime_seconds', format: 'duration' },
        { label: 'Load (1m)', path: 'loadavg[0]', format: 'number', decimals: 2 },
        { label: 'Memory', path: 'physmem', format: 'bytes' },
      ] },
    },
    {
      name: 'Proxmox VE – node status',
      help: 'Change "pve" in the URL to your node name. Secret = PVEAPIToken=user@pam!tokenid=SECRET-UUID',
      config: { url: 'https://proxmox.local:8006/api2/json/nodes/pve/status', authType: 'header', authHeaderName: 'Authorization', sparkline: true, fields: [
        { label: 'CPU', path: 'data.cpu', format: 'ratio', warn: 85 },
        { label: 'RAM used', path: 'data.memory.used', format: 'bytes' },
        { label: 'Uptime', path: 'data.uptime', format: 'duration' },
      ] },
    },
    {
      name: 'Proxmox VE – running guests',
      help: 'Secret = PVEAPIToken=user@pam!tokenid=SECRET-UUID',
      config: { url: 'https://proxmox.local:8006/api2/json/cluster/resources?type=vm', authType: 'header', authHeaderName: 'Authorization', fields: [
        { label: 'Guests', path: 'data.length', format: 'number' },
      ] },
    },
    {
      name: 'AdGuard Home – stats',
      config: { url: 'http://adguard.local/control/stats', authType: 'basic', fields: [
        { label: 'DNS queries', path: 'num_dns_queries', format: 'number' },
        { label: 'Blocked', path: 'num_blocked_filtering', format: 'number' },
        { label: 'Avg time', path: 'avg_processing_time', format: 'number', scale: 1000, unit: 'ms', decimals: 1 },
      ] },
    },
    {
      name: 'Sonarr / Radarr – queue',
      config: { url: 'http://sonarr.local:8989/api/v3/queue', authType: 'header', authHeaderName: 'X-Api-Key', fields: [
        { label: 'Queue', path: 'totalRecords', format: 'number' },
      ] },
    },
    {
      name: 'Jellyfin – active sessions',
      config: { url: 'http://jellyfin.local:8096/Sessions?activeWithinSeconds=600', authType: 'header', authHeaderName: 'X-Emby-Token', fields: [
        { label: 'Active sessions', path: 'length', format: 'number' },
      ] },
    },
    {
      name: 'Uptime Kuma – status page',
      config: { url: 'http://uptime-kuma.local:3001/api/status-page/heartbeat/default', fields: [
        { label: 'Monitors', path: 'uptimeList', format: 'text' },
      ] },
    },
  ],
  async fetch(c, { http, history, test }) {
    if (!c.url) throw new Error('No URL configured');
    const r = await http.request(c.url, {
      method: c.method || 'GET',
      headers: { ...http.authHeaders(c), ...(c.method === 'POST' ? { 'Content-Type': 'application/json' } : {}) },
      body: c.method === 'POST' ? c.body || undefined : undefined,
      insecure: !!c.insecure,
    });
    if (!r.ok) throw new Error(`HTTP ${r.status}${r.json?.message ? ` – ${r.json.message}` : ''}`);
    const src = r.json ?? r.text;
    const values = (c.fields || []).map((f) => {
      let v = http.getPath(src, f.path);
      const numeric = typeof v === 'number' || (typeof v === 'string' && v.trim() !== '' && !Number.isNaN(Number(v)) && f.format !== 'text');
      if (numeric && f.format !== 'text' && f.format !== 'date') {
        v = Number(v);
        if (f.scale !== undefined && f.scale !== '' && f.scale !== null) v *= Number(f.scale);
      }
      return { label: f.label || f.path, value: v ?? null, format: f.format || 'auto', unit: f.unit || '', decimals: f.decimals, warn: f.warn };
    });
    if (c.sparkline && typeof values[0]?.value === 'number') history.push(values[0].value);
    const out = { values, ms: r.ms, history: c.sparkline ? history.get(60) : null };
    if (test) out.raw = src;
    return out;
  },
};
