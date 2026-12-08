export default {
  type: 'service-status',
  name: 'Service Status',
  icon: '🟢',
  description: 'Up/down checks with response times for a list of services.',
  defaultSize: { w: 3, h: 4 },
  refresh: 30,
  schema: [
    {
      key: 'items', label: 'Services', type: 'list', addLabel: 'Add service',
      fields: [
        { key: 'name', label: 'Name', type: 'text', required: true },
        { key: 'url', label: 'URL to check', type: 'url', required: true },
        { key: 'icon', label: 'Icon', type: 'icon' },
        { key: 'link', label: 'Open link (blank = same URL)', type: 'url' },
      ],
    },
    { key: 'showLatency', label: 'Show response time', type: 'checkbox', default: true },
    { key: 'insecure', label: 'Ignore TLS certificate errors (self-signed)', type: 'checkbox', default: true },
    { key: 'refresh', label: 'Check every (seconds)', type: 'number', default: 30, min: 10 },
  ],
  async fetch(config, { http }) {
    return Promise.all((config.items || []).map((i) => (i.url ? http.ping(i.url, { insecure: config.insecure }) : { up: false, error: 'No URL' })));
  },
};
