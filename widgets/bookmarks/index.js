export default {
  type: 'bookmarks',
  name: 'Bookmarks / Apps',
  icon: '🔖',
  description: 'A grid or list of links with icons, with optional up/down status dots.',
  defaultSize: { w: 4, h: 3 },
  refresh: 60,
  schema: [
    {
      key: 'items', label: 'Links', type: 'list', addLabel: 'Add link',
      fields: [
        { key: 'name', label: 'Name', type: 'text', required: true },
        { key: 'url', label: 'URL', type: 'url', required: true },
        { key: 'icon', label: 'Icon', type: 'icon' },
        { key: 'description', label: 'Description', type: 'text' },
      ],
    },
    { key: 'layout', label: 'Layout', type: 'select', default: 'grid', options: [['grid', 'Icon grid'], ['list', 'List'], ['compact', 'Compact chips']] },
    { key: 'iconSize', label: 'Icon size', type: 'select', default: 'md', options: [['sm', 'Small'], ['md', 'Medium'], ['lg', 'Large']] },
    { key: 'newTab', label: 'Open in new tab', type: 'checkbox', default: true },
    { key: 'statusCheck', label: 'Show online status dots', type: 'checkbox', default: false, help: 'The server pings each URL.' },
    { key: 'insecure', label: 'Ignore TLS certificate errors (self-signed)', type: 'checkbox', default: true, showIf: { statusCheck: true } },
    { key: 'refresh', label: 'Status refresh (seconds)', type: 'number', default: 60, min: 10, showIf: { statusCheck: true } },
  ],
  async fetch(config, { http }) {
    if (!config.statusCheck) return null;
    return Promise.all((config.items || []).map((i) => (i.url ? http.ping(i.url, { insecure: config.insecure }) : null)));
  },
};
